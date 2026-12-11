package goroutes

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/gtcesar/pudim/internal/apiclient"
)

// A path parameter as routers write it: {id}, {id:[0-9]+}, {path...},
// :id, *path.
var pathParam = regexp.MustCompile(`\{\$\}|\{([A-Za-z_][A-Za-z0-9_]*)[^}]*\}|[:*]([A-Za-z_][A-Za-z0-9_]*)`)

// Request builds the request that calls a route: the address under
// {{base}}, each path parameter as a variable of its name, the query
// parameters the handler reads, and the body it decodes.
func (r Route) Request() *apiclient.Request {
	method := r.Method
	if method == Any {
		method = "GET"
	}
	p := pathParam.ReplaceAllStringFunc(r.Path, func(m string) string {
		sub := pathParam.FindStringSubmatch(m)
		if name := sub[1] + sub[2]; name != "" {
			return "{{" + name + "}}"
		}
		return "" // {$} only says the path ends here
	})
	req := &apiclient.Request{Method: method, URL: "{{base}}" + p}
	for _, q := range r.Query {
		// Off until given a value: a handler rarely needs them all.
		req.Params = append(req.Params, apiclient.Pair{Name: q, Disabled: true})
	}
	if r.Body != "" {
		req.Body = &apiclient.Body{Type: apiclient.BodyJSON, Text: r.Body}
	}
	req.Doc = "Handled by " + r.Handler + " (" + r.File + ")."
	return req
}

// words are the segments of a path with what a file name cannot hold
// left out.
func words(routePath string) []string {
	var out []string
	for _, part := range strings.FieldsFunc(routePath, func(c rune) bool { return c == '/' }) {
		part = strings.Map(func(c rune) rune {
			switch {
			case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-', c == '_', c == '.':
				return c
			}
			return -1
		}, part)
		if part = strings.Trim(part, "."); part != "" {
			out = append(out, part)
		}
	}
	return out
}

// Folder is the folder a route's request goes in when a collection is
// made from routes: the first segment of the path, which in most APIs
// is the resource. A route at the root, or one that starts with a
// parameter, goes in none.
func (r Route) Folder() string {
	first, _, _ := strings.Cut(strings.TrimPrefix(r.Path, "/"), "/")
	if first == "" || strings.ContainsAny(first, "{:*") {
		return ""
	}
	if w := words(first); len(w) == 1 && apiclient.CheckID(w[0]) == nil {
		return w[0]
	}
	return ""
}

// Name is what the request of a route is called in a collection: the
// method and the path, with what a file name cannot hold left out.
func (r Route) Name() string {
	words := words(r.Path)
	if len(words) == 0 {
		words = []string{"root"}
	}
	method := r.Method
	if method == Any {
		method = "GET"
	}
	return method + " " + strings.Join(words, " ")
}

// segments splits the path of a route or of a request's address. A
// parameter, or a variable in its place, becomes "".
func segments(p string) []string {
	if i := strings.IndexAny(p, "?#"); i >= 0 {
		p = p[:i]
	}
	var out []string
	for _, part := range strings.Split(strings.Trim(p, "/"), "/") {
		if part == "" || part == "{$}" {
			continue
		}
		if strings.ContainsAny(part, "{:*") {
			part = ""
		}
		out = append(out, part)
	}
	return out
}

// pathOf takes the path out of a request's address, which may start
// with a variable for the server or with a scheme and a host.
func pathOf(address string) string {
	address = strings.TrimSpace(address)
	if i := strings.Index(address, "://"); i >= 0 {
		rest := address[i+3:]
		if j := strings.Index(rest, "/"); j >= 0 {
			return rest[j:]
		}
		return "/"
	}
	if strings.HasPrefix(address, "{{") {
		if i := strings.Index(address, "}}"); i >= 0 {
			return address[i+2:]
		}
	}
	return address
}

// Find returns the route a request calls: same method, same path, a
// parameter matching anything. Among several the closest wins: a fixed
// segment beats a parameter for a request that names it, as in a
// router, and a parameter beats a fixed segment for a request that has
// a variable there. The server part of the address is not looked at.
func Find(routes []Route, method, address string) (Route, bool) {
	want := segments(pathOf(address))
	best, bestScore := -1, -1
	for i, r := range routes {
		if r.Method != Any && !strings.EqualFold(r.Method, method) {
			continue
		}
		have := segments(r.Path)
		if len(have) != len(want) {
			continue
		}
		score, ok := 0, true
		for j := range have {
			switch {
			case have[j] == want[j]:
				score += 2 // the same text, or a parameter where the request has a variable
			case have[j] == "":
				score++ // a parameter taking the request's text
			case want[j] == "":
				// The variable may hold this text, but nothing says so.
			default:
				ok = false
			}
		}
		if ok && score > bestScore {
			best, bestScore = i, score
		}
	}
	if best < 0 {
		return Route{}, false
	}
	return routes[best], true
}

// Imported says what Import did.
type Imported struct {
	// Created lists the ids of the new requests; Existing the routes
	// the collection already had a request for.
	Created  []string `json:"created"`
	Existing int      `json:"existing"`
}

// Import adds a request to a collection for each route it has none for,
// creating the collection if need be. New requests go in a folder per
// first segment of the path (see Route.Folder). A route counts as there when a
// request of the collection calls it, whatever its name, so requests
// that were renamed, moved into folders or edited stay as they are.
//
// When the collection is new and the code says where the server
// listens, the collection's base variable is set to that address.
func Import(store *apiclient.Store, collection string, routes []Route, listen []string) (*Imported, error) {
	if err := apiclient.CheckID(collection); err != nil || strings.Contains(collection, "/") {
		return nil, fmt.Errorf("goroutes: %q is not a collection's name", collection)
	}
	if _, err := store.Collection(collection); err != nil {
		c := apiclient.Collection{Name: collection}
		if base := BaseURL(listen); base != "" {
			c.Variables = map[string]string{"base": base}
		}
		if err := store.CreateCollection(c); err != nil {
			return nil, err
		}
	}
	ids, err := store.RequestIDs(collection)
	if err != nil {
		return nil, err
	}
	// Each request is asked which route it calls, among all of them:
	// asked of /users/{id} alone, a request for /users/export would
	// pass for it.
	key := func(r Route) string { return r.Method + " " + r.Path }
	covered := map[string]bool{}
	names := map[string]bool{}
	for _, id := range ids {
		names[strings.ToLower(id)] = true
		if r, err := store.Request(id); err == nil {
			if route, ok := Find(routes, r.Method, r.URL); ok {
				covered[key(route)] = true
			}
		}
	}
	out := &Imported{}
	for _, route := range routes {
		if covered[key(route)] {
			out.Existing++
			continue
		}
		base := collection + "/" + route.Name()
		if folder := route.Folder(); folder != "" {
			base = collection + "/" + folder + "/" + route.Name()
		}
		id := base
		for n := 2; names[strings.ToLower(id)]; n++ {
			id = fmt.Sprintf("%s %d", base, n)
		}
		if err := store.SaveRequest(id, route.Request()); err != nil {
			return out, err
		}
		names[strings.ToLower(id)] = true
		covered[key(route)] = true
		out.Created = append(out.Created, id)
	}
	return out, nil
}

// BaseURL turns the first address the code listens on into the address
// to call it at on this machine: ":8080" is http://localhost:8080.
func BaseURL(listen []string) string {
	if len(listen) == 0 {
		return ""
	}
	addr := listen[0]
	if strings.HasPrefix(addr, ":") || strings.HasPrefix(addr, "0.0.0.0:") {
		addr = "localhost" + addr[strings.Index(addr, ":"):]
	}
	return "http://" + addr
}
