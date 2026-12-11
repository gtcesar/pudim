package apiexchange

import (
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"

	"github.com/gtcesar/pudim/internal/apiclient"
)

// OpenAPI 3 and Swagger 2, in JSON. A description says what an API
// accepts, not what somebody sent, so reading one makes a request per
// operation with every parameter listed and a body built from the
// schema; writing one describes only what the saved requests show.

type obj = map[string]any

var (
	oaMethods  = []string{"get", "post", "put", "patch", "delete", "head", "options"}
	oaPathVar  = regexp.MustCompile(`\{([^{}/]+)\}`)
	pudimRef   = regexp.MustCompile(`\{\{\s*([A-Za-z_][A-Za-z0-9_.-]*)\s*\}\}`)
	oaMaxDepth = 8
)

type oaDoc struct {
	root     obj
	b        *Bundle
	external int
}

func child(o obj, keys ...string) obj {
	for _, k := range keys {
		next, _ := o[k].(obj)
		if next == nil {
			return nil
		}
		o = next
	}
	return o
}

func str(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case nil:
		return ""
	case float64, bool, json.Number:
		return fmt.Sprint(t)
	}
	return ""
}

// deref follows a reference to another part of the same document.
func (d *oaDoc) deref(o obj) obj {
	for hops := 0; o != nil && hops < 16; hops++ {
		ref, _ := o["$ref"].(string)
		if ref == "" {
			return o
		}
		if !strings.HasPrefix(ref, "#/") {
			d.external++
			return nil
		}
		var cur any = d.root
		for _, part := range strings.Split(ref[2:], "/") {
			part = strings.NewReplacer("~1", "/", "~0", "~").Replace(part)
			m, _ := cur.(obj)
			if m == nil {
				return nil
			}
			cur = m[part]
		}
		o, _ = cur.(obj)
	}
	return o
}

func parseOpenAPI(data []byte) (*Bundle, error) {
	var root obj
	if err := json.Unmarshal(data, &root); err != nil {
		return nil, fmt.Errorf("apiexchange: %v", err)
	}
	version := str(root["openapi"])
	v2 := version == "" && strings.HasPrefix(str(root["swagger"]), "2")
	if !v2 && !strings.HasPrefix(version, "3") {
		return nil, fmt.Errorf("apiexchange: only OpenAPI 3 and Swagger 2 are read; this says %q", version+str(root["swagger"]))
	}
	b := &Bundle{Variables: map[string]string{}}
	d := &oaDoc{root: root, b: b}
	info := child(root, "info")
	b.Name, b.Doc = str(info["title"]), str(info["description"])

	// Where the API is: one variable, so that an environment can say
	// otherwise.
	base := ""
	if v2 {
		scheme := "https"
		if list, _ := root["schemes"].([]any); len(list) > 0 {
			scheme = str(list[0])
		}
		if host := str(root["host"]); host != "" {
			base = scheme + "://" + host + strings.TrimSuffix(str(root["basePath"]), "/")
		}
	} else if servers, _ := root["servers"].([]any); len(servers) > 0 {
		server, _ := servers[0].(obj)
		base = oaPathVar.ReplaceAllStringFunc(str(server["url"]), func(ref string) string {
			name := ref[1 : len(ref)-1]
			if def := str(child(server, "variables", name)["default"]); def != "" {
				return def
			}
			return ref
		})
		base = strings.TrimSuffix(base, "/")
		if len(servers) > 1 {
			b.note("the description lists %d servers; base is the first", len(servers))
		}
	}
	if base == "" || strings.HasPrefix(base, "/") {
		b.note("the description does not say where the API is: set the variable base")
		base = "http://localhost" + base
	}
	b.Variables["base"] = base

	schemes := child(root, "components", "securitySchemes")
	if v2 {
		schemes = child(root, "securityDefinitions")
	}
	unknownAuth := 0
	authFor := func(requirements any) *apiclient.Auth {
		list, ok := requirements.([]any)
		if !ok {
			return nil
		}
		if len(list) == 0 {
			return &apiclient.Auth{Type: apiclient.AuthNone}
		}
		for _, item := range list {
			req, _ := item.(obj)
			if len(req) == 0 {
				// An empty requirement means: may be sent without any.
				continue
			}
			for _, name := range sortedAny(req) {
				if a := oaAuth(d.deref(child(schemes, name)), v2); a != nil {
					return a
				}
				unknownAuth++
			}
		}
		return nil
	}
	b.Auth = authFor(root["security"])

	paths := child(root, "paths")
	folders := map[string]bool{}
	skipped := 0
	for _, path := range sortedAny(paths) {
		item := d.deref(child(paths, path))
		if item == nil {
			continue
		}
		shared, _ := item["parameters"].([]any)
		for _, method := range oaMethods {
			op := child(item, method)
			if op == nil {
				continue
			}
			r := &apiclient.Request{Method: strings.ToUpper(method), Doc: str(op["description"])}
			r.Name = str(op["summary"])
			if r.Name == "" {
				r.Name = str(op["operationId"])
			}
			if r.Name == "" {
				r.Name = r.Method + " " + strings.Trim(path, "/")
			}
			r.URL = "{{base}}" + oaPathVar.ReplaceAllString(path, "{{$1}}")
			if _, has := op["security"]; has {
				r.Auth = authFor(op["security"])
			}

			own, _ := op["parameters"].([]any)
			var form []obj
			seen := map[string]bool{}
			// The operation's own parameters win over the path's.
			for _, raw := range append(append([]any{}, own...), shared...) {
				p := d.deref(asObj(raw))
				if p == nil {
					continue
				}
				name, in := str(p["name"]), str(p["in"])
				if seen[in+"\x00"+name] {
					continue
				}
				seen[in+"\x00"+name] = true
				value := d.sample(p)
				pair := apiclient.Pair{Name: name, Value: value, Disabled: p["required"] != true}
				switch in {
				case "query":
					r.Params = append(r.Params, pair)
				case "header":
					r.Headers = append(r.Headers, pair)
				case "cookie":
					r.Cookies = append(r.Cookies, pair)
				case "path":
					if _, have := b.Variables[name]; !have && value != "" {
						b.Variables[name] = value
					}
				case "body":
					text := d.example(child(p, "schema"))
					r.Body = &apiclient.Body{Type: apiclient.BodyJSON, Text: text}
				case "formData":
					form = append(form, p)
				}
			}
			if len(form) > 0 {
				consumes, _ := op["consumes"].([]any)
				multipart := false
				for _, c := range consumes {
					multipart = multipart || strings.HasPrefix(str(c), "multipart/")
				}
				r.Body = d.formBody(form, multipart)
			}
			if body := d.deref(child(op, "requestBody")); body != nil {
				r.Body = d.body(child(body, "content"))
			}

			// The first success the description promises becomes the
			// request's check.
			responses := child(op, "responses")
			for _, code := range sortedAny(responses) {
				if len(code) == 3 && code[0] == '2' && strings.Trim(code, "0123456789") == "" {
					r.Tests = []apiclient.Check{{Source: apiclient.SourceStatus, Op: apiclient.OpEquals, Value: code}}
					break
				}
			}

			var folder []string
			if tags, _ := op["tags"].([]any); len(tags) > 0 && str(tags[0]) != "" {
				folder = []string{str(tags[0])}
			} else if first, _, _ := strings.Cut(strings.Trim(path, "/"), "/"); first != "" && !strings.HasPrefix(first, "{") {
				folder = []string{first}
			}
			if len(folder) > 0 && !folders[folder[0]] {
				folders[folder[0]] = true
				b.Folders = append(b.Folders, FolderInfo{Path: folder, Doc: d.tagDoc(folder[0])})
			}
			b.Requests = append(b.Requests, Entry{Folder: folder, Request: r})
		}
		if child(item, "trace") != nil {
			skipped++
		}
	}
	if len(b.Requests) == 0 {
		return nil, fmt.Errorf("apiexchange: the description has no operations")
	}
	b.counted(skipped, "one TRACE operation was left out", "%d TRACE operations were left out")
	b.counted(d.external, "one reference to another file was not followed", "%d references to other files were not followed")
	b.counted(unknownAuth, "one security requirement of a kind Pudim does not have was left out",
		"%d security requirements of a kind Pudim does not have were left out")
	if a := b.Auth; a != nil && a.Type != apiclient.AuthNone {
		b.note("the authentication refers to variables that nothing defines yet: add them to an environment as secrets")
	}
	b.note("parameters that are not required are listed switched off; bodies are examples built from the schemas")
	return b, nil
}

func asObj(v any) obj { o, _ := v.(obj); return o }

func sortedAny(m obj) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (d *oaDoc) tagDoc(name string) string {
	tags, _ := d.root["tags"].([]any)
	for _, t := range tags {
		if tag := asObj(t); str(tag["name"]) == name {
			return str(tag["description"])
		}
	}
	return ""
}

// oaAuth turns a security scheme into an authentication whose
// credentials are variables: a description never holds them.
func oaAuth(scheme obj, v2 bool) *apiclient.Auth {
	switch str(scheme["type"]) {
	case "http":
		switch strings.ToLower(str(scheme["scheme"])) {
		case "bearer":
			return &apiclient.Auth{Type: apiclient.AuthBearer, Token: "{{token}}"}
		case "basic":
			return &apiclient.Auth{Type: apiclient.AuthBasic, Username: "{{username}}", Password: "{{password}}"}
		}
	case "basic":
		if v2 {
			return &apiclient.Auth{Type: apiclient.AuthBasic, Username: "{{username}}", Password: "{{password}}"}
		}
	case "apiKey":
		a := &apiclient.Auth{Type: apiclient.AuthAPIKey, Key: str(scheme["name"]), Value: "{{api_key}}"}
		switch str(scheme["in"]) {
		case "query":
			a.In = "query"
		case "cookie":
			return nil
		}
		return a
	case "oauth2":
		// The client's own name and secret are never in a description.
		settings := func(flow string, from obj) *apiclient.Auth {
			var scopes []string
			if list, ok := from["scopes"].(obj); ok {
				for name := range list {
					scopes = append(scopes, name)
				}
				sort.Strings(scopes)
			}
			address := func(a string) string {
				if strings.HasPrefix(a, "/") {
					return "{{base}}" + a // relative to the server
				}
				return a
			}
			return oauth2(flow, apiclient.Auth{TokenURL: address(str(from["tokenUrl"])), AuthURL: address(str(from["authorizationUrl"])),
				ClientID: "{{client_id}}", ClientSecret: "{{client_secret}}", Scope: strings.Join(scopes, " "),
				Username: "{{username}}", Password: "{{password}}"})
		}
		if v2 {
			if a := settings(str(scheme["flow"]), scheme); a != nil {
				return a
			}
		} else if flows, ok := scheme["flows"].(obj); ok {
			for _, flow := range []string{"clientCredentials", "authorizationCode", "password"} {
				if from, ok := flows[flow].(obj); ok {
					if a := settings(flow, from); a != nil {
						return a
					}
				}
			}
		}
		// Only a grant Pudim does not have: what it ends in is still a
		// bearer token.
		return &apiclient.Auth{Type: apiclient.AuthBearer, Token: "{{token}}"}
	case "openIdConnect":
		return &apiclient.Auth{Type: apiclient.AuthBearer, Token: "{{token}}"}
	}
	return nil
}

// sample is a value for a parameter: the example the description
// gives, or nothing.
func (d *oaDoc) sample(p obj) string {
	schema := d.deref(child(p, "schema"))
	if schema == nil {
		schema = p // Swagger 2 writes the type on the parameter itself
	}
	for _, v := range []any{p["example"], schema["example"], schema["default"]} {
		if v != nil {
			return scalar(v)
		}
	}
	if examples := child(p, "examples"); len(examples) > 0 {
		if v := d.deref(child(examples, sortedAny(examples)[0]))["value"]; v != nil {
			return scalar(v)
		}
	}
	if enum, _ := schema["enum"].([]any); len(enum) > 0 {
		return scalar(enum[0])
	}
	return ""
}

func scalar(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case obj, []any:
		data, _ := json.Marshal(t)
		return string(data)
	}
	return fmt.Sprint(v)
}

func (d *oaDoc) body(content obj) *apiclient.Body {
	if len(content) == 0 {
		return nil
	}
	pick := ""
	for _, media := range sortedAny(content) {
		lower := strings.ToLower(media)
		if lower == "application/json" || strings.HasSuffix(lower, "+json") {
			pick = media
			break
		}
	}
	if pick == "" {
		for _, want := range []string{"application/x-www-form-urlencoded", "multipart/form-data", "application/xml", "text/plain"} {
			if _, ok := content[want]; ok {
				pick = want
				break
			}
		}
	}
	if pick == "" {
		pick = sortedAny(content)[0]
	}
	media := child(content, pick)
	schema := d.deref(child(media, "schema"))
	lower := strings.ToLower(pick)
	switch {
	case lower == "application/json" || strings.HasSuffix(lower, "+json"):
		body := &apiclient.Body{Type: apiclient.BodyJSON, Text: d.mediaExample(media)}
		if lower != "application/json" {
			body.ContentType = pick
		}
		return body
	case lower == "application/x-www-form-urlencoded", lower == "multipart/form-data":
		var fields []obj
		required := map[string]bool{}
		for _, name := range anyStrings(schema["required"]) {
			required[name] = true
		}
		props := child(schema, "properties")
		for _, name := range sortedAny(props) {
			prop := d.deref(child(props, name))
			if prop == nil {
				prop = obj{}
			}
			field := obj{"name": name, "schema": prop, "required": required[name]}
			fields = append(fields, field)
		}
		return d.formBody(fields, lower == "multipart/form-data")
	case strings.Contains(lower, "xml"):
		body := &apiclient.Body{Type: apiclient.BodyXML, Text: str(media["example"])}
		if lower != "application/xml" {
			body.ContentType = pick
		}
		return body
	}
	return &apiclient.Body{Type: apiclient.BodyText, Text: str(media["example"]), ContentType: pick}
}

func anyStrings(v any) []string {
	list, _ := v.([]any)
	out := make([]string, 0, len(list))
	for _, item := range list {
		out = append(out, str(item))
	}
	return out
}

func (d *oaDoc) formBody(fields []obj, multipart bool) *apiclient.Body {
	body := &apiclient.Body{Type: apiclient.BodyForm}
	if multipart {
		body.Type = apiclient.BodyMultipart
	}
	for _, f := range fields {
		name, value := str(f["name"]), d.sample(f)
		schema := d.deref(child(f, "schema"))
		if schema == nil {
			schema = f
		}
		file := str(schema["type"]) == "file" || str(schema["format"]) == "binary"
		off := f["required"] != true
		switch {
		case multipart && file:
			body.Parts = append(body.Parts, apiclient.Part{Name: name, File: "path/to/file", Disabled: off})
		case multipart:
			body.Parts = append(body.Parts, apiclient.Part{Name: name, Value: value, Disabled: off})
		default:
			body.Form = append(body.Form, apiclient.Pair{Name: name, Value: value, Disabled: off})
		}
	}
	return body
}

func (d *oaDoc) mediaExample(media obj) string {
	if v, ok := media["example"]; ok && v != nil {
		return pretty(v)
	}
	if examples := child(media, "examples"); len(examples) > 0 {
		if v := d.deref(child(examples, sortedAny(examples)[0]))["value"]; v != nil {
			return pretty(v)
		}
	}
	return d.example(child(media, "schema"))
}

func pretty(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	f, _ := jsonFile("", v)
	return strings.TrimSpace(string(f.Data))
}

// example writes a JSON value a schema would accept.
func (d *oaDoc) example(schema obj) string {
	return pretty(d.build(schema, 0, map[string]bool{}))
}

func (d *oaDoc) build(schema obj, depth int, inside map[string]bool) any {
	if ref, _ := schema["$ref"].(string); ref != "" {
		// A schema that contains itself ends here.
		if inside[ref] || depth > oaMaxDepth {
			return nil
		}
		inside[ref] = true
		defer delete(inside, ref)
	}
	schema = d.deref(schema)
	if schema == nil || depth > oaMaxDepth {
		return nil
	}
	for _, key := range []string{"example", "default"} {
		if v, ok := schema[key]; ok && v != nil {
			return v
		}
	}
	if enum, _ := schema["enum"].([]any); len(enum) > 0 {
		return enum[0]
	}
	if all, _ := schema["allOf"].([]any); len(all) > 0 {
		merged := orderedMap{}
		for _, part := range all {
			if m, ok := d.build(asObj(part), depth+1, inside).(orderedMap); ok {
				merged = append(merged, m...)
			}
		}
		if own, ok := d.object(schema, depth, inside).(orderedMap); ok {
			merged = append(merged, own...)
		}
		return merged
	}
	for _, key := range []string{"oneOf", "anyOf"} {
		if list, _ := schema[key].([]any); len(list) > 0 {
			return d.build(asObj(list[0]), depth+1, inside)
		}
	}
	kind := str(schema["type"])
	if list, _ := schema["type"].([]any); len(list) > 0 {
		// OpenAPI 3.1 writes ["string", "null"].
		for _, k := range list {
			if str(k) != "null" {
				kind = str(k)
				break
			}
		}
	}
	if kind == "" && schema["properties"] != nil {
		kind = "object"
	}
	switch kind {
	case "object":
		return d.object(schema, depth, inside)
	case "array":
		return []any{d.build(child(schema, "items"), depth+1, inside)}
	case "integer", "number":
		return 0
	case "boolean":
		return false
	case "string":
		switch str(schema["format"]) {
		case "date-time":
			return "2026-01-01T00:00:00Z"
		case "date":
			return "2026-01-01"
		case "uuid":
			return "00000000-0000-0000-0000-000000000000"
		case "email":
			return "user@example.com"
		}
		return ""
	}
	return nil
}

func (d *oaDoc) object(schema obj, depth int, inside map[string]bool) any {
	props := child(schema, "properties")
	out := orderedMap{}
	for _, name := range sortedAny(props) {
		prop := child(props, name)
		if d.deref(prop)["readOnly"] == true {
			continue
		}
		out = append(out, field{name, d.build(prop, depth+1, inside)})
	}
	return out
}

// orderedMap is a JSON object whose fields keep their order. The reader
// sorts them by name, since Go's decoder loses the order they had.
type orderedMap []field

type field struct {
	name  string
	value any
}

func (m orderedMap) MarshalJSON() ([]byte, error) {
	var out strings.Builder
	out.WriteByte('{')
	seen := map[string]bool{}
	first := true
	for _, f := range m {
		if seen[f.name] {
			continue
		}
		seen[f.name] = true
		if !first {
			out.WriteByte(',')
		}
		first = false
		key, _ := json.Marshal(f.name)
		value, err := json.Marshal(f.value)
		if err != nil {
			return nil, err
		}
		out.Write(key)
		out.WriteByte(':')
		out.Write(value)
	}
	out.WriteByte('}')
	return []byte(out.String()), nil
}

// ---- writing

func writeOpenAPI(b *Bundle) ([]File, error) {
	// Where the API is: the collection's base when it is written out,
	// otherwise whatever the addresses start with.
	server := b.Variables["base"]
	if strings.Contains(server, "{{") {
		server = ""
	}
	paths := orderedMap{}
	byPath := map[string]*orderedMap{}
	tags := map[string]bool{}
	duplicates, elsewhere := 0, 0
	ids := map[string]bool{}
	for _, e := range b.Requests {
		r := e.Request
		address, query, _ := strings.Cut(r.URL, "?")
		path := address
		switch {
		case strings.HasPrefix(address, "{{"):
			// {{base}}/users: the variable is the server.
			end := strings.Index(address, "}}")
			path = address[end+2:]
		case strings.Contains(address, "://"):
			rest := address[strings.Index(address, "://")+3:]
			host, p, _ := strings.Cut(rest, "/")
			origin := address[:strings.Index(address, "://")+3] + host
			path = "/" + p
			switch {
			case server == "":
				server = origin
			case !strings.HasPrefix(server, origin):
				elsewhere++
			}
		}
		if !strings.HasPrefix(path, "/") {
			path = "/" + path
		}
		var params []any
		path = pudimRef.ReplaceAllStringFunc(path, func(ref string) string {
			name := pudimRef.FindStringSubmatch(ref)[1]
			params = append(params, obj{"name": name, "in": "path", "required": true, "schema": obj{"type": "string"}})
			return "{" + name + "}"
		})
		add := func(in string, pairs []apiclient.Pair) {
			for _, p := range pairs {
				param := obj{"name": p.Name, "in": in, "schema": obj{"type": "string"}}
				if !p.Disabled {
					param["required"] = true
				}
				if p.Value != "" && !strings.Contains(p.Value, "{{") {
					param["example"] = p.Value
				}
				params = append(params, param)
			}
		}
		if query != "" {
			var inline []apiclient.Pair
			for _, piece := range strings.Split(query, "&") {
				k, v, _ := strings.Cut(piece, "=")
				if name, err := url.QueryUnescape(k); err == nil {
					k = name
				}
				if value, err := url.QueryUnescape(v); err == nil {
					v = value
				}
				inline = append(inline, apiclient.Pair{Name: k, Value: v})
			}
			add("query", inline)
		}
		add("query", r.Params)
		add("header", r.Headers)
		add("cookie", r.Cookies)

		op := orderedMap{{"summary", r.Name}}
		id := opID(r.Name)
		for n := 2; ids[id]; n++ {
			id = fmt.Sprintf("%s%d", opID(r.Name), n)
		}
		ids[id] = true
		op = append(op, field{"operationId", id})
		if r.Doc != "" {
			op = append(op, field{"description", r.Doc})
		}
		if len(e.Folder) > 0 {
			op = append(op, field{"tags", []string{e.Folder[0]}})
			tags[e.Folder[0]] = true
		}
		if params != nil {
			op = append(op, field{"parameters", params})
		}
		if body := oaBodyOut(r.Body); body != nil {
			op = append(op, field{"requestBody", body})
		}
		if r.Auth != nil && r.Auth.Type == apiclient.AuthNone {
			op = append(op, field{"security", []any{}})
		}
		status := "200"
		for _, c := range r.Tests {
			if !c.Disabled && c.Source == apiclient.SourceStatus && c.Op == apiclient.OpEquals && len(c.Value) == 3 {
				status = c.Value
				break
			}
		}
		op = append(op, field{"responses", obj{status: obj{"description": "As the saved request expects."}}})

		methods := byPath[path]
		if methods == nil {
			methods = &orderedMap{}
			byPath[path] = methods
			paths = append(paths, field{path, methods})
		}
		method := strings.ToLower(r.Method)
		taken := false
		for _, f := range *methods {
			taken = taken || f.name == method
		}
		if taken {
			duplicates++
			continue
		}
		*methods = append(*methods, field{method, op})
	}
	if server == "" {
		server = "http://localhost"
	}
	doc := orderedMap{
		{"openapi", "3.0.3"},
		{"info", orderedMap{{"title", b.Name}, {"version", "1.0.0"}, {"description", b.Doc}}},
		{"servers", []any{obj{"url": server}}},
	}
	if len(tags) > 0 {
		var list []any
		for _, name := range sortedSet(tags) {
			list = append(list, obj{"name": name})
		}
		doc = append(doc, field{"tags", list})
	}
	doc = append(doc, field{"paths", paths})
	if scheme := oaSchemeOut(b.Auth); scheme != nil {
		doc = append(doc, field{"components", obj{"securitySchemes": obj{"default": scheme}}},
			field{"security", []any{obj{"default": []any{}}}})
	}
	b.note("this describes what the saved requests show, not everything the API accepts: every parameter is a string, and responses have no schema")
	b.counted(duplicates, "one request repeats the method and path of another and was left out",
		"%d requests repeat the method and path of another and were left out")
	b.counted(elsewhere, "one request goes to another host than the rest; a description has one server",
		"%d requests go to another host than the rest; a description has one server")
	f, err := jsonFile(FileName(b.Name)+".openapi.json", doc)
	return []File{f}, err
}

var notIdent = regexp.MustCompile(`[^A-Za-z0-9]+`)

// opID makes a name into an identifier: "List users" into "listUsers".
func opID(name string) string {
	words := strings.Fields(notIdent.ReplaceAllString(name, " "))
	for i, w := range words {
		if i == 0 {
			words[i] = strings.ToLower(w[:1]) + w[1:]
		} else {
			words[i] = strings.ToUpper(w[:1]) + w[1:]
		}
	}
	if len(words) == 0 {
		return "operation"
	}
	return strings.Join(words, "")
}

func oaBodyOut(b *apiclient.Body) any {
	if b == nil {
		return nil
	}
	media := func(contentType string, content obj) any {
		if b.ContentType != "" && !strings.Contains(b.ContentType, "{{") {
			contentType = strings.TrimSpace(strings.Split(b.ContentType, ";")[0])
		}
		return obj{"content": obj{contentType: content}}
	}
	switch b.Type {
	case apiclient.BodyJSON:
		content := obj{"schema": obj{"type": "object"}}
		var parsed any
		if json.Unmarshal([]byte(b.Text), &parsed) == nil {
			content["example"] = parsed
			if _, isList := parsed.([]any); isList {
				content["schema"] = obj{"type": "array", "items": obj{}}
			}
		} else if b.Text != "" {
			// A body with variables in it is not JSON until they are
			// filled in.
			content["example"] = b.Text
		}
		return media("application/json", content)
	case apiclient.BodyGraphQL:
		return media("application/json", obj{"schema": obj{"type": "object"}, "example": obj{"query": b.Text}})
	case apiclient.BodyXML:
		return media("application/xml", obj{"schema": obj{"type": "string"}, "example": b.Text})
	case apiclient.BodyText:
		return media("text/plain", obj{"schema": obj{"type": "string"}, "example": b.Text})
	case apiclient.BodyForm:
		props := obj{}
		for _, p := range b.Form {
			props[p.Name] = obj{"type": "string"}
		}
		return media("application/x-www-form-urlencoded", obj{"schema": obj{"type": "object", "properties": props}})
	case apiclient.BodyMultipart:
		props := obj{}
		for _, p := range b.Parts {
			if p.File != "" {
				props[p.Name] = obj{"type": "string", "format": "binary"}
			} else {
				props[p.Name] = obj{"type": "string"}
			}
		}
		return media("multipart/form-data", obj{"schema": obj{"type": "object", "properties": props}})
	case apiclient.BodyFile:
		return media("application/octet-stream", obj{"schema": obj{"type": "string", "format": "binary"}})
	}
	return nil
}

func oaSchemeOut(a *apiclient.Auth) any {
	if a == nil {
		return nil
	}
	switch a.Type {
	case apiclient.AuthBearer:
		return obj{"type": "http", "scheme": "bearer"}
	case apiclient.AuthBasic:
		return obj{"type": "http", "scheme": "basic"}
	case apiclient.AuthAPIKey:
		in := "header"
		if a.In == "query" {
			in = "query"
		}
		return obj{"type": "apiKey", "name": a.Key, "in": in}
	case apiclient.AuthOAuth2:
		scopes := obj{}
		for _, name := range strings.Fields(a.Scope) {
			scopes[name] = ""
		}
		flow := obj{"tokenUrl": a.TokenURL, "scopes": scopes}
		name := "clientCredentials"
		switch a.Grant {
		case apiclient.GrantCode:
			name, flow["authorizationUrl"] = "authorizationCode", a.AuthURL
		case apiclient.GrantPassword:
			name = "password"
		}
		return obj{"type": "oauth2", "flows": obj{name: flow}}
	}
	return nil
}
