package apiexchange

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/gtcesar/pudim/internal/apiclient"
)

// Postman collections, format v2.0 and v2.1, and Postman environments.

type pmCollection struct {
	Info struct {
		Name        string          `json:"name"`
		Description json.RawMessage `json:"description"`
		Schema      string          `json:"schema"`
	} `json:"info"`
	Item     []pmItem        `json:"item"`
	Variable []pmVariable    `json:"variable"`
	Auth     json.RawMessage `json:"auth"`
	Event    []pmEvent       `json:"event"`
	// An environment file has these instead.
	Name   string       `json:"name"`
	Values []pmVariable `json:"values"`
}

type pmItem struct {
	Name        string            `json:"name"`
	Description json.RawMessage   `json:"description"`
	Item        []pmItem          `json:"item"`
	Request     json.RawMessage   `json:"request"`
	Auth        json.RawMessage   `json:"auth"`
	Event       []pmEvent         `json:"event"`
	Response    []json.RawMessage `json:"response"`
}

type pmVariable struct {
	Key     string          `json:"key"`
	ID      string          `json:"id"`
	Value   json.RawMessage `json:"value"`
	Type    string          `json:"type"`
	Enabled *bool           `json:"enabled"`
}

type pmEvent struct {
	Listen string `json:"listen"`
	Script struct {
		Exec json.RawMessage `json:"exec"`
	} `json:"script"`
}

type pmRequest struct {
	Method      string          `json:"method"`
	Header      json.RawMessage `json:"header"`
	URL         json.RawMessage `json:"url"`
	Body        *pmBody         `json:"body"`
	Auth        json.RawMessage `json:"auth"`
	Description json.RawMessage `json:"description"`
}

type pmPair struct {
	Key      string          `json:"key"`
	Value    json.RawMessage `json:"value"`
	Disabled bool            `json:"disabled"`
	Type     string          `json:"type"`
	Src      json.RawMessage `json:"src"`
}

type pmURL struct {
	Raw      string          `json:"raw"`
	Protocol string          `json:"protocol"`
	Host     json.RawMessage `json:"host"`
	Port     string          `json:"port"`
	Path     json.RawMessage `json:"path"`
	Query    []pmPair        `json:"query"`
	Variable []pmVariable    `json:"variable"`
}

type pmBody struct {
	Mode       string   `json:"mode"`
	Raw        string   `json:"raw"`
	URLEncoded []pmPair `json:"urlencoded"`
	FormData   []pmPair `json:"formdata"`
	File       struct {
		Src json.RawMessage `json:"src"`
	} `json:"file"`
	GraphQL struct {
		Query     string          `json:"query"`
		Variables json.RawMessage `json:"variables"`
	} `json:"graphql"`
	Options struct {
		Raw struct {
			Language string `json:"language"`
		} `json:"raw"`
	} `json:"options"`
	Disabled bool `json:"disabled"`
}

// text reads a value Postman writes as a string, or as anything else
// when somebody typed a number or a boolean.
func text(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []string
	if json.Unmarshal(raw, &parts) == nil {
		return strings.Join(parts, "\n")
	}
	var obj struct {
		Content string `json:"content"`
	}
	if raw[0] == '{' && json.Unmarshal(raw, &obj) == nil {
		return obj.Content
	}
	return string(raw)
}

// joined reads a list Postman writes either whole or in pieces.
func joined(raw json.RawMessage, sep string) string {
	var parts []string
	if json.Unmarshal(raw, &parts) == nil {
		return strings.Join(parts, sep)
	}
	return text(raw)
}

// pmStats counts what a collection had that Pudim has no place for.
type pmStats struct {
	scripts, tests, checks, auth, examples, dynamic int
}

var (
	pmPathVar = regexp.MustCompile(`/:([A-Za-z_][A-Za-z0-9_]*)`)
	pmStatus  = regexp.MustCompile(`(?:to\.have\.status|response\.code\)?\.to\.(?:eql|equal)|responseCode\.code\s*===?)\s*\(?\s*(\d{3})\b`)
	pmDynamic = regexp.MustCompile(`\{\{\s*\$(\w+)\s*\}\}`)
)

func parsePostman(data []byte) (*Bundle, error) {
	var c pmCollection
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("apiexchange: %v", err)
	}
	if len(c.Item) == 0 && c.Info.Name == "" && len(c.Values) > 0 {
		return postmanEnvironment(&c), nil
	}
	if c.Info.Name == "" && len(c.Item) == 0 {
		return nil, fmt.Errorf("apiexchange: this is not a Postman collection (v2.0 or v2.1) nor a Postman environment")
	}
	b := &Bundle{Name: c.Info.Name, Doc: text(c.Info.Description), Variables: map[string]string{}}
	st := &pmStats{}
	for _, v := range c.Variable {
		if key := v.name(); key != "" && v.on() {
			b.Variables[key] = text(v.Value)
		}
	}
	b.Auth = pmAuth(c.Auth, st)
	st.event(c.Event, nil)
	pmWalk(b, st, c.Item, nil)

	b.counted(st.scripts, "one script that runs before a request was left out: Pudim runs no scripts",
		"%d scripts that run before a request were left out: Pudim runs no scripts")
	if st.tests > 0 {
		b.note("%d test script(s) were left out; the %d status check(s) found in them became checks", st.tests, st.checks)
	}
	b.counted(st.auth, "one authentication of a kind Pudim does not have (digest, AWS, OAuth's implicit grant and others) was left out",
		"%d authentications of a kind Pudim does not have (digest, AWS, OAuth's implicit grant and others) were left out")
	b.counted(st.examples, "one saved example response was left out", "%d saved example responses were left out")
	b.counted(st.dynamic, "one of Postman's random values ({{$random...}}) has no equivalent and will be reported as undefined when sent",
		"%d of Postman's random values ({{$random...}}) have no equivalent and will be reported as undefined when sent")
	return b, nil
}

func (v pmVariable) name() string {
	if v.Key != "" {
		return v.Key
	}
	return v.ID
}

func (v pmVariable) on() bool { return v.Enabled == nil || *v.Enabled }

func postmanEnvironment(c *pmCollection) *Bundle {
	env := Env{Name: c.Name, Variables: map[string]string{}, Secrets: map[string]string{}}
	if env.Name == "" {
		env.Name = "Imported"
	}
	for _, v := range c.Values {
		switch key := v.name(); {
		case key == "" || !v.on():
		case v.Type == "secret":
			env.Secrets[key] = text(v.Value)
		default:
			env.Variables[key] = text(v.Value)
		}
	}
	return &Bundle{Environments: []Env{env}}
}

func pmWalk(b *Bundle, st *pmStats, items []pmItem, path []string) {
	for _, it := range items {
		if it.Request == nil {
			sub := append(append([]string{}, path...), it.Name)
			b.Folders = append(b.Folders, FolderInfo{Path: sub, Doc: text(it.Description), Auth: pmAuth(it.Auth, st)})
			st.event(it.Event, nil)
			pmWalk(b, st, it.Item, sub)
			continue
		}
		r := pmToRequest(b, st, it)
		st.examples += len(it.Response)
		st.event(it.Event, r)
		b.Requests = append(b.Requests, Entry{Folder: path, Request: r})
	}
}

// event counts scripts, and turns the status a test script expects into
// a check: it is by far the commonest test, and the only one that can be
// read without running the script.
func (st *pmStats) event(events []pmEvent, r *apiclient.Request) {
	for _, e := range events {
		code := strings.TrimSpace(joined(e.Script.Exec, "\n"))
		if code == "" {
			continue
		}
		if e.Listen != "test" {
			st.scripts++
			continue
		}
		st.tests++
		if r == nil {
			continue
		}
		if m := pmStatus.FindStringSubmatch(code); m != nil {
			r.Tests = append(r.Tests, apiclient.Check{Source: apiclient.SourceStatus, Op: apiclient.OpEquals, Value: m[1]})
			st.checks++
		}
	}
}

func pmToRequest(b *Bundle, st *pmStats, it pmItem) *apiclient.Request {
	r := &apiclient.Request{Name: it.Name, Method: "GET"}
	var req pmRequest
	var address string
	if json.Unmarshal(it.Request, &address) == nil {
		// v2.0 allows a request that is only its address.
		r.URL = address
	} else if err := json.Unmarshal(it.Request, &req); err != nil {
		return r
	}
	if req.Method != "" {
		r.Method = strings.ToUpper(req.Method)
	}
	r.Doc = text(req.Description)
	if r.Doc == "" {
		r.Doc = text(it.Description)
	}
	r.Auth = pmAuth(req.Auth, st)

	var headers []pmPair
	if json.Unmarshal(req.Header, &headers) == nil {
		for _, h := range headers {
			if h.Key != "" {
				r.Headers = append(r.Headers, apiclient.Pair{Name: h.Key, Value: text(h.Value), Disabled: h.Disabled})
			}
		}
	} else if s := text(req.Header); s != "" {
		for _, line := range strings.Split(s, "\n") {
			if n, v, ok := strings.Cut(line, ":"); ok {
				r.Headers = append(r.Headers, apiclient.Pair{Name: strings.TrimSpace(n), Value: strings.TrimSpace(v)})
			}
		}
	}

	if len(req.URL) > 0 {
		var u pmURL
		if json.Unmarshal(req.URL, &r.URL) != nil && json.Unmarshal(req.URL, &u) == nil {
			r.URL = u.Raw
			if r.URL == "" {
				r.URL = u.build()
			}
			// Postman lists the parameters apart, switched off ones
			// included, and repeats the ones that are on in the address.
			if len(u.Query) > 0 {
				r.URL, _, _ = strings.Cut(r.URL, "?")
			}
			for _, q := range u.Query {
				if q.Key != "" {
					r.Params = append(r.Params, apiclient.Pair{Name: q.Key, Value: text(q.Value), Disabled: q.Disabled})
				}
			}
			for _, v := range u.Variable {
				if key, value := v.name(), text(v.Value); key != "" && value != "" {
					if _, have := b.Variables[key]; !have {
						b.Variables[key] = value
					}
				}
			}
		}
	}
	// /users/:id is Postman's way of writing /users/{{id}}.
	r.URL = pmPathVar.ReplaceAllString(r.URL, "/{{$1}}")

	if body := req.Body; body != nil && !body.Disabled {
		r.Body = pmToBody(body, r, st)
	}
	// A Content-Type that says what the body's kind already says would
	// only be sent twice.
	if r.Body != nil {
		kept := r.Headers[:0]
		for _, h := range r.Headers {
			if strings.EqualFold(h.Name, "Content-Type") && !h.Disabled {
				if r.Body.Type != apiclient.BodyMultipart && !sameMedia(h.Value, r.Body.Type) {
					r.Body.ContentType = h.Value
				}
				continue
			}
			kept = append(kept, h)
		}
		if r.Headers = kept; len(kept) == 0 {
			r.Headers = nil
		}
	}

	eachText(r, func(s string) string {
		if !strings.Contains(s, "{{$") {
			return s
		}
		return pmDynamic.ReplaceAllStringFunc(s, func(ref string) string {
			switch pmDynamic.FindStringSubmatch(ref)[1] {
			case "guid", "randomUUID":
				return "{{$uuid}}"
			case "timestamp":
				return "{{$timestamp}}"
			case "isoTimestamp":
				return "{{$isoTimestamp}}"
			}
			st.dynamic++
			return ref
		})
	})
	return r
}

func sameMedia(contentType, kind string) bool {
	media := strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0]))
	switch kind {
	case apiclient.BodyJSON:
		return media == "application/json"
	case apiclient.BodyXML:
		return media == "application/xml"
	case apiclient.BodyText:
		return media == "text/plain"
	case apiclient.BodyForm:
		return media == "application/x-www-form-urlencoded"
	}
	return false
}

func (u pmURL) build() string {
	out := ""
	if u.Protocol != "" {
		out = u.Protocol + "://"
	}
	out += joined(u.Host, ".")
	if u.Port != "" {
		out += ":" + u.Port
	}
	if path := joined(u.Path, "/"); path != "" {
		out += "/" + strings.TrimPrefix(path, "/")
	}
	var query []string
	for _, q := range u.Query {
		if !q.Disabled {
			query = append(query, q.Key+"="+text(q.Value))
		}
	}
	if len(query) > 0 {
		out += "?" + strings.Join(query, "&")
	}
	return out
}

func pmToBody(body *pmBody, r *apiclient.Request, st *pmStats) *apiclient.Body {
	switch body.Mode {
	case "raw":
		kind := apiclient.BodyText
		switch lang := body.Options.Raw.Language; {
		case lang == "json":
			kind = apiclient.BodyJSON
		case lang == "xml":
			kind = apiclient.BodyXML
		case lang == "":
			// Older collections say it only in the Content-Type header.
			for _, h := range r.Headers {
				if strings.EqualFold(h.Name, "Content-Type") {
					switch media := strings.ToLower(h.Value); {
					case strings.Contains(media, "json"):
						kind = apiclient.BodyJSON
					case strings.Contains(media, "xml"):
						kind = apiclient.BodyXML
					}
				}
			}
		}
		if body.Raw == "" {
			return nil
		}
		return &apiclient.Body{Type: kind, Text: body.Raw}
	case "urlencoded":
		out := &apiclient.Body{Type: apiclient.BodyForm}
		for _, p := range body.URLEncoded {
			out.Form = append(out.Form, apiclient.Pair{Name: p.Key, Value: text(p.Value), Disabled: p.Disabled})
		}
		return out
	case "formdata":
		out := &apiclient.Body{Type: apiclient.BodyMultipart}
		for _, p := range body.FormData {
			part := apiclient.Part{Name: p.Key, Disabled: p.Disabled}
			if p.Type == "file" {
				part.File = joined(p.Src, ",")
			} else {
				part.Value = text(p.Value)
			}
			out.Parts = append(out.Parts, part)
		}
		return out
	case "file":
		return &apiclient.Body{Type: apiclient.BodyFile, File: text(body.File.Src)}
	case "graphql":
		return &apiclient.Body{Type: apiclient.BodyGraphQL, Text: body.GraphQL.Query, Variables: strings.TrimSpace(text(body.GraphQL.Variables))}
	}
	return nil
}

// pmAuth reads an authentication. v2.1 writes the fields as a list of
// keys and values, v2.0 as an object.
func pmAuth(raw json.RawMessage, st *pmStats) *apiclient.Auth {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var top map[string]json.RawMessage
	if json.Unmarshal(raw, &top) != nil {
		return nil
	}
	kind := text(top["type"])
	fields := map[string]string{}
	var list []pmPair
	var object map[string]json.RawMessage
	if json.Unmarshal(top[kind], &list) == nil {
		for _, p := range list {
			fields[p.Key] = text(p.Value)
		}
	} else if json.Unmarshal(top[kind], &object) == nil {
		for k, v := range object {
			fields[k] = text(v)
		}
	}
	switch kind {
	case "":
		return nil
	case "noauth":
		return &apiclient.Auth{Type: apiclient.AuthNone}
	case "bearer":
		return &apiclient.Auth{Type: apiclient.AuthBearer, Token: fields["token"]}
	case "basic":
		return &apiclient.Auth{Type: apiclient.AuthBasic, Username: fields["username"], Password: fields["password"]}
	case "apikey":
		a := &apiclient.Auth{Type: apiclient.AuthAPIKey, Key: fields["key"], Value: fields["value"]}
		if fields["in"] == "query" {
			a.In = "query"
		}
		return a
	case "oauth2":
		in := ""
		if fields["client_authentication"] == "body" {
			in = "body"
		}
		if a := oauth2(fields["grant_type"], apiclient.Auth{TokenURL: fields["accessTokenUrl"], AuthURL: fields["authUrl"],
			ClientID: fields["clientId"], ClientSecret: fields["clientSecret"], Scope: fields["scope"], Audience: fields["audience"],
			Username: fields["username"], Password: fields["password"], ClientIn: in}); a != nil {
			return a
		}
	}
	st.auth++
	return nil
}

// ---- writing

const pmSchema = "https://schema.getpostman.com/json/collection/v2.1.0/collection.json"

type pmKV struct {
	Key      string `json:"key"`
	Value    string `json:"value"`
	Type     string `json:"type,omitempty"`
	Disabled bool   `json:"disabled,omitempty"`
	Src      string `json:"src,omitempty"`
	Enabled  *bool  `json:"enabled,omitempty"`
}

func writePostman(b *Bundle) ([]File, error) {
	type node = map[string]any
	root := node{
		"info": node{"name": b.Name, "schema": pmSchema, "description": b.Doc},
	}
	if a := pmAuthOut(b.Auth); a != nil {
		root["auth"] = a
	}
	var vars []pmKV
	for _, name := range sortedKeys(b.Variables) {
		vars = append(vars, pmKV{Key: name, Value: b.Variables[name]})
	}
	if vars != nil {
		root["variable"] = vars
	}

	// Folders are built in the order the bundle lists them, which is the
	// order of the tree.
	folders := map[string]node{"": root}
	root["item"] = []any{}
	folderOf := func(path []string) node {
		parent := root
		key := ""
		for _, part := range path {
			key += "\x00" + part
			f, ok := folders[key]
			if !ok {
				f = node{"name": part, "item": []any{}}
				folders[key] = f
				parent["item"] = append(parent["item"].([]any), f)
			}
			parent = f
		}
		return parent
	}
	for _, f := range b.Folders {
		n := folderOf(f.Path)
		if f.Doc != "" {
			n["description"] = f.Doc
		}
		if a := pmAuthOut(f.Auth); a != nil {
			n["auth"] = a
		}
	}
	lost, schema := 0, 0
	for _, e := range b.Requests {
		r := e.Request
		req := node{"method": r.Method, "url": pmURLOut(r), "header": pmHeaders(r)}
		if r.Doc != "" {
			req["description"] = r.Doc
		}
		if a := pmAuthOut(r.Auth); a != nil {
			req["auth"] = a
		}
		if body := pmBodyOut(r.Body); body != nil {
			req["body"] = body
		}
		item := node{"name": r.Name, "request": req, "response": []any{}}
		lines, missed := pmTests(r)
		schema += missed
		if len(lines) > 0 {
			item["event"] = []any{node{"listen": "test", "script": node{"type": "text/javascript", "exec": lines}}}
		}
		for _, c := range r.Cookies {
			if !c.Disabled {
				lost++
				break
			}
		}
		parent := folderOf(e.Folder)
		parent["item"] = append(parent["item"].([]any), item)
	}
	b.counted(schema, "one check against a JSON schema was left out of the test scripts",
		"%d checks against a JSON schema were left out of the test scripts")
	b.counted(lost, "one request's cookies were written as a Cookie header", "the cookies of %d requests were written as Cookie headers")

	file, err := jsonFile(FileName(b.Name)+".postman_collection.json", root)
	if err != nil {
		return nil, err
	}
	files := []File{file}
	for _, env := range b.Environments {
		var values []pmKV
		on := true
		for _, name := range sortedKeys(env.Variables) {
			values = append(values, pmKV{Key: name, Value: env.Variables[name], Type: "default", Enabled: &on})
		}
		// A secret goes out as a name to fill in: its value never
		// leaves this machine in an export.
		for _, name := range sortedKeys(env.Secrets) {
			values = append(values, pmKV{Key: name, Value: "", Type: "secret", Enabled: &on})
		}
		f, err := jsonFile(FileName(env.Name)+".postman_environment.json",
			node{"name": env.Name, "values": values, "_postman_variable_scope": "environment"})
		if err != nil {
			return nil, err
		}
		files = append(files, f)
	}
	if len(files) > 1 {
		b.note("secrets are exported by name, with no value")
	}
	return files, nil
}

func sortedKeys(m map[string]string) []string {
	set := make(map[string]bool, len(m))
	for k := range m {
		set[k] = true
	}
	return sortedSet(set)
}

func pmAuthOut(a *apiclient.Auth) any {
	if a == nil {
		return nil
	}
	kv := func(pairs ...string) []pmKV {
		var out []pmKV
		for i := 0; i < len(pairs); i += 2 {
			out = append(out, pmKV{Key: pairs[i], Value: pairs[i+1], Type: "string"})
		}
		return out
	}
	switch a.Type {
	case apiclient.AuthNone:
		return map[string]any{"type": "noauth"}
	case apiclient.AuthBearer:
		return map[string]any{"type": "bearer", "bearer": kv("token", a.Token)}
	case apiclient.AuthBasic:
		return map[string]any{"type": "basic", "basic": kv("username", a.Username, "password", a.Password)}
	case apiclient.AuthAPIKey:
		in := "header"
		if a.In == "query" {
			in = "query"
		}
		return map[string]any{"type": "apikey", "apikey": kv("key", a.Key, "value", a.Value, "in", in)}
	case apiclient.AuthOAuth2:
		grant := map[string]string{"": "client_credentials", apiclient.GrantClient: "client_credentials",
			apiclient.GrantPassword: "password_credentials", apiclient.GrantCode: "authorization_code_with_pkce"}[a.Grant]
		in := "header"
		if a.ClientIn == "body" {
			in = "body"
		}
		return map[string]any{"type": "oauth2", "oauth2": kv("grant_type", grant, "accessTokenUrl", a.TokenURL, "authUrl", a.AuthURL,
			"clientId", a.ClientID, "clientSecret", a.ClientSecret, "scope", a.Scope, "audience", a.Audience,
			"username", a.Username, "password", a.Password, "client_authentication", in, "addTokenTo", "header")}
	}
	return nil
}

func pmHeaders(r *apiclient.Request) []pmKV {
	out := []pmKV{}
	for _, h := range r.Headers {
		out = append(out, pmKV{Key: h.Name, Value: h.Value, Disabled: h.Disabled})
	}
	var cookies []string
	for _, c := range r.Cookies {
		if !c.Disabled {
			cookies = append(cookies, c.Name+"="+c.Value)
		}
	}
	if len(cookies) > 0 {
		out = append(out, pmKV{Key: "Cookie", Value: strings.Join(cookies, "; ")})
	}
	if b := r.Body; b != nil && b.ContentType != "" && b.Type != apiclient.BodyMultipart {
		out = append(out, pmKV{Key: "Content-Type", Value: b.ContentType})
	}
	return out
}

// pmURLOut writes the address in pieces as well as whole: Postman shows
// the pieces.
func pmURLOut(r *apiclient.Request) any {
	address, query, _ := strings.Cut(r.URL, "?")
	var pairs []pmKV
	var on []string
	if query != "" {
		for _, piece := range strings.Split(query, "&") {
			k, v, _ := strings.Cut(piece, "=")
			pairs = append(pairs, pmKV{Key: k, Value: v})
			on = append(on, piece)
		}
	}
	for _, p := range r.Params {
		pairs = append(pairs, pmKV{Key: p.Name, Value: p.Value, Disabled: p.Disabled})
		if !p.Disabled {
			on = append(on, p.Name+"="+p.Value)
		}
	}
	raw := address
	if len(on) > 0 {
		raw += "?" + strings.Join(on, "&")
	}
	out := map[string]any{"raw": raw}
	rest := address
	if i := strings.Index(rest, "://"); i >= 0 {
		out["protocol"] = rest[:i]
		rest = rest[i+3:]
	}
	host, path, _ := strings.Cut(rest, "/")
	if h, port, ok := strings.Cut(host, ":"); ok && !strings.Contains(port, "}") {
		host = h
		out["port"] = port
	}
	if strings.Contains(host, "{{") {
		out["host"] = []string{host}
	} else {
		out["host"] = strings.Split(host, ".")
	}
	if path != "" {
		out["path"] = strings.Split(path, "/")
	}
	if pairs != nil {
		out["query"] = pairs
	}
	return out
}

func pmBodyOut(b *apiclient.Body) any {
	if b == nil {
		return nil
	}
	switch b.Type {
	case apiclient.BodyJSON, apiclient.BodyXML, apiclient.BodyText:
		return map[string]any{"mode": "raw", "raw": b.Text, "options": map[string]any{"raw": map[string]any{"language": b.Type}}}
	case apiclient.BodyGraphQL:
		return map[string]any{"mode": "graphql", "graphql": map[string]any{"query": b.Text, "variables": b.Variables}}
	case apiclient.BodyForm:
		list := []pmKV{}
		for _, p := range b.Form {
			list = append(list, pmKV{Key: p.Name, Value: p.Value, Type: "text", Disabled: p.Disabled})
		}
		return map[string]any{"mode": "urlencoded", "urlencoded": list}
	case apiclient.BodyMultipart:
		list := []pmKV{}
		for _, p := range b.Parts {
			if p.File != "" {
				list = append(list, pmKV{Key: p.Name, Type: "file", Src: p.File, Disabled: p.Disabled})
			} else {
				list = append(list, pmKV{Key: p.Name, Value: p.Value, Type: "text", Disabled: p.Disabled})
			}
		}
		return map[string]any{"mode": "formdata", "formdata": list}
	case apiclient.BodyFile:
		return map[string]any{"mode": "file", "file": map[string]any{"src": b.File}}
	}
	return nil
}

// pmTests writes the checks as a test script, and the values a request
// keeps as variables of the collection. It reports how many checks have
// no way of being written.
func pmTests(r *apiclient.Request) (lines []string, missed int) {
	q := strconv.Quote
	needJSON := false
	for _, c := range r.Tests {
		if !c.Disabled && c.Source == apiclient.SourceJSON {
			needJSON = true
		}
	}
	for _, e := range r.Extract {
		if !e.Disabled && e.Source == apiclient.SourceJSON {
			needJSON = true
		}
	}
	if needJSON {
		lines = append(lines, "const body = pm.response.json();",
			"const at = (path) => path.split(/[.\\[\\]]+/).filter(Boolean).reduce((v, k) => v == null ? undefined : v[k], body);")
	}
	for _, c := range r.Tests {
		if c.Disabled {
			continue
		}
		var got, name string
		switch c.Source {
		case apiclient.SourceStatus:
			got, name = "pm.response.code", "status"
		case apiclient.SourceTime:
			got, name = "pm.response.responseTime", "time"
		case apiclient.SourceSize:
			got, name = "pm.response.responseSize", "size"
		case apiclient.SourceHeader:
			got, name = "pm.response.headers.get("+q(c.Target)+")", "header "+c.Target
		case apiclient.SourceBody:
			got, name = "pm.response.text()", "body"
		case apiclient.SourceJSON:
			got, name = "at("+q(c.Target)+")", "json "+c.Target
			if c.Target == "" {
				got, name = "body", "json"
			}
		}
		want := q(c.Value)
		numeric := c.Source == apiclient.SourceStatus || c.Source == apiclient.SourceTime || c.Source == apiclient.SourceSize
		if _, err := strconv.ParseFloat(c.Value, 64); err == nil && numeric {
			want = c.Value
		}
		var expect string
		switch c.Op {
		case apiclient.OpEquals:
			expect = "pm.expect(String(" + got + ")).to.eql(String(" + want + "))"
			if numeric {
				expect = "pm.expect(" + got + ").to.eql(" + want + ")"
			}
		case apiclient.OpNotEquals:
			expect = "pm.expect(String(" + got + ")).to.not.eql(String(" + want + "))"
		case apiclient.OpContains:
			expect = "pm.expect(String(" + got + ")).to.include(" + q(c.Value) + ")"
		case apiclient.OpNotContains:
			expect = "pm.expect(String(" + got + ")).to.not.include(" + q(c.Value) + ")"
		case apiclient.OpMatches:
			expect = "pm.expect(String(" + got + ")).to.match(new RegExp(" + q(c.Value) + "))"
		case apiclient.OpLess:
			expect = "pm.expect(Number(" + got + ")).to.be.below(Number(" + want + "))"
		case apiclient.OpGreater:
			expect = "pm.expect(Number(" + got + ")).to.be.above(Number(" + want + "))"
		case apiclient.OpExists:
			expect = "pm.expect(" + got + ").to.exist"
		case apiclient.OpNotExists:
			expect = "pm.expect(" + got + ").to.not.exist"
		default:
			missed++
			continue
		}
		lines = append(lines, "pm.test("+q(strings.TrimSpace(name+" "+c.Op+" "+c.Value))+", () => { "+expect+"; });")
	}
	for _, e := range r.Extract {
		if e.Disabled {
			continue
		}
		var got string
		switch e.Source {
		case apiclient.SourceJSON:
			got = "at(" + q(e.Target) + ")"
		case apiclient.SourceHeader:
			got = "pm.response.headers.get(" + q(e.Target) + ")"
		case apiclient.SourceBody:
			got = "pm.response.text()"
		case apiclient.SourceStatus:
			got = "pm.response.code"
		default:
			continue
		}
		lines = append(lines, "pm.collectionVariables.set("+q(e.Variable)+", "+got+");")
	}
	return lines, missed
}
