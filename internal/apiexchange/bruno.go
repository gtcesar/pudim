package apiexchange

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/gtcesar/pudim/internal/apiclient"
)

// Bruno keeps a collection as a folder: bruno.json, one .bru file per
// request, folder.bru and collection.bru for what is shared, and
// environments/*.bru.

const (
	bruMaxFiles = 5000
	bruMaxSize  = 4 << 20
)

// bruBlock is one block of a .bru file: "headers { ... }".
type bruBlock struct {
	name  string
	pairs []bruPair // a dictionary block
	text  string    // a text block: a body, a script, the notes
	list  []string  // a list block: vars:secret [ ... ]
}

type bruPair struct {
	name, value string
	disabled    bool
}

var bruOpen = regexp.MustCompile(`^([A-Za-z][\w:-]*)\s*([{\[])\s*$`)

// bruText are the blocks whose content is not a dictionary.
func bruText(name string) bool {
	switch {
	case name == "tests", name == "docs", strings.HasPrefix(name, "script:"):
		return true
	case name == "body" || strings.HasPrefix(name, "body:"):
		return name != "body:form-urlencoded" && name != "body:multipart-form" && name != "body:file"
	}
	return false
}

// parseBru reads the blocks of a file. A block ends at a closing brace
// in the first column: what is inside is indented.
func parseBru(data string) []bruBlock {
	var out []bruBlock
	lines := strings.Split(strings.ReplaceAll(data, "\r\n", "\n"), "\n")
	for i := 0; i < len(lines); i++ {
		m := bruOpen.FindStringSubmatch(lines[i])
		if m == nil {
			continue
		}
		block := bruBlock{name: m[1]}
		closing := "}"
		if m[2] == "[" {
			closing = "]"
		}
		var body []string
		for i++; i < len(lines) && lines[i] != closing; i++ {
			body = append(body, lines[i])
		}
		switch {
		case m[2] == "[":
			for _, line := range body {
				if item := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(line), ",")); item != "" {
					block.list = append(block.list, strings.TrimPrefix(item, "~"))
				}
			}
		case bruText(block.name):
			for j, line := range body {
				body[j] = strings.TrimPrefix(line, "  ")
			}
			block.text = strings.TrimSpace(strings.Join(body, "\n"))
		default:
			for j := 0; j < len(body); j++ {
				line := strings.TrimSpace(body[j])
				if line == "" {
					continue
				}
				name, value, _ := strings.Cut(line, ":")
				pair := bruPair{name: strings.TrimSpace(name), value: strings.TrimSpace(value)}
				if strings.HasPrefix(pair.name, "~") {
					pair.name, pair.disabled = pair.name[1:], true
				}
				// A value over several lines sits between ''' marks.
				if strings.HasPrefix(pair.value, "'''") && !strings.HasSuffix(strings.TrimPrefix(pair.value, "'''"), "'''") {
					parts := []string{strings.TrimPrefix(pair.value, "'''")}
					for j++; j < len(body); j++ {
						if strings.HasSuffix(strings.TrimSpace(body[j]), "'''") {
							parts = append(parts, strings.TrimSuffix(strings.TrimSpace(body[j]), "'''"))
							break
						}
						parts = append(parts, strings.TrimPrefix(body[j], "    "))
					}
					pair.value = strings.TrimSpace(strings.Join(parts, "\n"))
				} else if len(pair.value) >= 6 && strings.HasPrefix(pair.value, "'''") {
					pair.value = strings.TrimSuffix(strings.TrimPrefix(pair.value, "'''"), "'''")
				}
				block.pairs = append(block.pairs, pair)
			}
		}
		out = append(out, block)
	}
	return out
}

func (b bruBlock) get(name string) string {
	for _, p := range b.pairs {
		if p.name == name {
			return p.value
		}
	}
	return ""
}

type bruStats struct {
	scripts, asserts, vars, auths, other int
}

var bruPathVar = regexp.MustCompile(`/:([A-Za-z_][A-Za-z0-9_]*)`)

func readBruno(root string) (*Bundle, error) {
	b := &Bundle{Name: filepath.Base(root), Variables: map[string]string{}}
	var meta struct {
		Name string `json:"name"`
	}
	if data, err := os.ReadFile(filepath.Join(root, "bruno.json")); err == nil {
		json.Unmarshal(data, &meta)
		if meta.Name != "" {
			b.Name = meta.Name
		}
	}
	st := &bruStats{}
	type found struct {
		folder []string
		seq    int
		r      *apiclient.Request
	}
	var requests []found
	files := 0
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		name := entry.Name()
		if entry.IsDir() {
			if rel != "." && (strings.HasPrefix(name, ".") || name == "node_modules" || rel == "environments") {
				return filepath.SkipDir
			}
			return nil
		}
		// WalkDir does not follow links, and a link to a file is not
		// read either: a collection from somebody else must not be able
		// to point outside itself.
		if !entry.Type().IsRegular() || !strings.HasSuffix(name, ".bru") {
			return nil
		}
		if files++; files > bruMaxFiles {
			return fmt.Errorf("apiexchange: more than %d .bru files", bruMaxFiles)
		}
		info, err := entry.Info()
		if err != nil || info.Size() > bruMaxSize {
			st.other++
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		blocks := parseBru(string(data))
		var folder []string
		if dir := filepath.ToSlash(filepath.Dir(rel)); dir != "." {
			folder = strings.Split(dir, "/")
		}
		switch name {
		case "collection.bru":
			if len(folder) == 0 {
				b.Auth, b.Doc = bruAuth(blocks, st), bruDoc(blocks)
				for _, blk := range blocks {
					if blk.name == "vars:pre-request" {
						for _, p := range blk.pairs {
							if !p.disabled {
								b.Variables[p.name] = p.value
							}
						}
					}
				}
			}
		case "folder.bru":
			if len(folder) > 0 {
				b.Folders = append(b.Folders, FolderInfo{Path: folder, Doc: bruDoc(blocks), Auth: bruAuth(blocks, st)})
			}
		default:
			r, seq := bruRequest(b, blocks, st)
			if r == nil {
				st.other++
				return nil
			}
			if r.Name == "" {
				r.Name = strings.TrimSuffix(name, ".bru")
			}
			requests = append(requests, found{folder, seq, r})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(requests) == 0 {
		return nil, errors.New("apiexchange: no Bruno requests (.bru files) in this folder")
	}
	sort.SliceStable(requests, func(i, j int) bool {
		if a, c := strings.Join(requests[i].folder, "/"), strings.Join(requests[j].folder, "/"); a != c {
			return a < c
		}
		return requests[i].seq < requests[j].seq
	})
	for _, f := range requests {
		b.Requests = append(b.Requests, Entry{Folder: f.folder, Request: f.r})
	}

	envs, _ := os.ReadDir(filepath.Join(root, "environments"))
	for _, entry := range envs {
		if !entry.Type().IsRegular() || !strings.HasSuffix(entry.Name(), ".bru") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(root, "environments", entry.Name()))
		if err != nil {
			continue
		}
		env := Env{Name: strings.TrimSuffix(entry.Name(), ".bru"), Variables: map[string]string{}, Secrets: map[string]string{}}
		for _, blk := range parseBru(string(data)) {
			switch blk.name {
			case "vars":
				for _, p := range blk.pairs {
					if !p.disabled {
						env.Variables[p.name] = p.value
					}
				}
			case "vars:secret":
				// Bruno keeps the values of these outside the folder.
				for _, name := range blk.list {
					env.Secrets[name] = ""
				}
			}
		}
		b.Environments = append(b.Environments, env)
	}

	b.counted(st.scripts, "one script was left out: Pudim runs no scripts", "%d scripts were left out: Pudim runs no scripts")
	b.counted(st.asserts, "one assertion uses a comparison Pudim does not have and was left out",
		"%d assertions use a comparison Pudim does not have and were left out")
	b.counted(st.vars, "one request sets variables of its own, which Pudim does not have; they were left out",
		"%d requests set variables of their own, which Pudim does not have; they were left out")
	b.counted(st.auths, "one authentication of a kind Pudim does not have (digest, AWS, OAuth's implicit grant and others) was left out",
		"%d authentications of a kind Pudim does not have (digest, AWS, OAuth's implicit grant and others) were left out")
	b.counted(st.other, "one file that is not an HTTP request was left out", "%d files that are not HTTP requests were left out")
	if len(b.Requests) > 1 {
		b.note("Bruno orders requests by a number and Pudim by name: a run may go in another order")
	}
	b.finish()
	return b, nil
}

func bruDoc(blocks []bruBlock) string {
	for _, b := range blocks {
		if b.name == "docs" {
			return b.text
		}
	}
	return ""
}

func bruAuth(blocks []bruBlock, st *bruStats) *apiclient.Auth {
	mode := ""
	for _, b := range blocks {
		switch {
		case b.name == "auth":
			mode = b.get("mode")
		case b.name == "auth:bearer":
			return &apiclient.Auth{Type: apiclient.AuthBearer, Token: b.get("token")}
		case b.name == "auth:basic":
			return &apiclient.Auth{Type: apiclient.AuthBasic, Username: b.get("username"), Password: b.get("password")}
		case b.name == "auth:oauth2":
			in := ""
			if b.get("credentials_placement") == "body" {
				in = "body"
			}
			if a := oauth2(b.get("grant_type"), apiclient.Auth{TokenURL: b.get("access_token_url"), AuthURL: b.get("authorization_url"),
				ClientID: b.get("client_id"), ClientSecret: b.get("client_secret"), Scope: b.get("scope"),
				Username: b.get("username"), Password: b.get("password"), ClientIn: in}); a != nil {
				return a
			}
			st.auths++
			return nil
		case b.name == "auth:apikey":
			a := &apiclient.Auth{Type: apiclient.AuthAPIKey, Key: b.get("key"), Value: b.get("value")}
			if strings.HasPrefix(b.get("placement"), "query") {
				a.In = "query"
			}
			return a
		case strings.HasPrefix(b.name, "auth:"):
			st.auths++
		}
	}
	if mode == "none" {
		return &apiclient.Auth{Type: apiclient.AuthNone}
	}
	return nil
}

func bruRequest(b *Bundle, blocks []bruBlock, st *bruStats) (*apiclient.Request, int) {
	r := &apiclient.Request{}
	seq, bodyKind, authMode := 0, "", ""
	pathVars := map[string]string{}
	for _, blk := range blocks {
		switch name := blk.name; {
		case name == "meta":
			r.Name = blk.get("name")
			seq, _ = strconv.Atoi(blk.get("seq"))
			if kind := blk.get("type"); kind != "" && kind != "http" && kind != "graphql" {
				return nil, 0
			}
		case name == "http":
			r.Method, r.URL = strings.ToUpper(blk.get("method")), blk.get("url")
			bodyKind, authMode = blk.get("body"), blk.get("auth")
		case knownMethod(strings.ToUpper(name)), name == "trace", name == "connect":
			r.Method, r.URL = strings.ToUpper(name), blk.get("url")
			bodyKind, authMode = blk.get("body"), blk.get("auth")
		case name == "query", name == "params:query":
			for _, p := range blk.pairs {
				r.Params = append(r.Params, apiclient.Pair{Name: p.name, Value: p.value, Disabled: p.disabled})
			}
		case name == "params:path":
			for _, p := range blk.pairs {
				pathVars[p.name] = p.value
			}
		case name == "headers":
			for _, p := range blk.pairs {
				r.Headers = append(r.Headers, apiclient.Pair{Name: p.name, Value: p.value, Disabled: p.disabled})
			}
		case name == "docs":
			r.Doc = blk.text
		case name == "tests", strings.HasPrefix(name, "script:"):
			if blk.text != "" {
				st.scripts++
			}
		case strings.HasPrefix(name, "vars:"):
			if len(blk.pairs) > 0 {
				st.vars++
			}
		case name == "assert":
			for _, p := range blk.pairs {
				if c, ok := bruCheck(p); ok {
					r.Tests = append(r.Tests, c)
				} else {
					st.asserts++
				}
			}
		}
	}
	if r.Method == "" {
		return nil, 0
	}
	// The address repeats the query the query block lists.
	if len(r.Params) > 0 {
		r.URL, _, _ = strings.Cut(r.URL, "?")
	}
	r.URL = bruPathVar.ReplaceAllString(r.URL, "/{{$1}}")
	for name, value := range pathVars {
		if _, have := b.Variables[name]; !have && value != "" {
			b.Variables[name] = value
		}
	}
	switch authMode {
	case "none":
		r.Auth = &apiclient.Auth{Type: apiclient.AuthNone}
	case "", "inherit":
	default:
		r.Auth = bruAuth(blocks, st)
	}
	for _, blk := range blocks {
		if !strings.HasPrefix(blk.name, "body") {
			continue
		}
		kind := strings.TrimPrefix(strings.TrimPrefix(blk.name, "body"), ":")
		if kind == "" {
			kind = "json"
		}
		// A file may keep several bodies; the request says which is sent.
		if bodyKind != "" && bodyKind != "none" && kind != bodyKind &&
			!(bodyKind == "formUrlEncoded" && kind == "form-urlencoded") && !(bodyKind == "multipartForm" && kind == "multipart-form") &&
			!(bodyKind == "graphql" && strings.HasPrefix(kind, "graphql")) {
			continue
		}
		switch kind {
		case "json":
			r.Body = &apiclient.Body{Type: apiclient.BodyJSON, Text: blk.text}
		case "xml":
			r.Body = &apiclient.Body{Type: apiclient.BodyXML, Text: blk.text}
		case "text", "sparql":
			r.Body = &apiclient.Body{Type: apiclient.BodyText, Text: blk.text}
		case "form-urlencoded":
			body := &apiclient.Body{Type: apiclient.BodyForm}
			for _, p := range blk.pairs {
				body.Form = append(body.Form, apiclient.Pair{Name: p.name, Value: p.value, Disabled: p.disabled})
			}
			r.Body = body
		case "multipart-form":
			body := &apiclient.Body{Type: apiclient.BodyMultipart}
			for _, p := range blk.pairs {
				part := apiclient.Part{Name: p.name, Value: p.value, Disabled: p.disabled}
				if strings.HasPrefix(p.value, "@file(") {
					part.Value, part.File = "", strings.TrimSuffix(strings.TrimPrefix(p.value, "@file("), ")")
				}
				body.Parts = append(body.Parts, part)
			}
			r.Body = body
		case "graphql", "graphql:vars":
			// The query and its variables are two blocks, in any order.
			if r.Body == nil || r.Body.Type != apiclient.BodyGraphQL {
				r.Body = &apiclient.Body{Type: apiclient.BodyGraphQL}
			}
			if kind == "graphql" {
				r.Body.Text = blk.text
			} else {
				r.Body.Variables = blk.text
			}
		}
	}
	if bodyKind == "none" {
		r.Body = nil
	}
	return r, seq
}

// bruCheck turns "res.status: eq 200" into a check.
func bruCheck(p bruPair) (apiclient.Check, bool) {
	c := apiclient.Check{Disabled: p.disabled}
	switch what := p.name; {
	case what == "res.status":
		c.Source = apiclient.SourceStatus
	case what == "res.responseTime":
		c.Source = apiclient.SourceTime
	case what == "res.body":
		c.Source = apiclient.SourceBody
	case strings.HasPrefix(what, "res.body."):
		c.Source, c.Target = apiclient.SourceJSON, strings.TrimPrefix(what, "res.body.")
	case strings.HasPrefix(what, "res.body["):
		c.Source, c.Target = apiclient.SourceJSON, strings.TrimPrefix(what, "res.body")
	case strings.HasPrefix(what, "res.headers."):
		c.Source, c.Target = apiclient.SourceHeader, strings.TrimPrefix(what, "res.headers.")
	case strings.HasPrefix(what, "res.headers['") || strings.HasPrefix(what, `res.headers["`):
		c.Source, c.Target = apiclient.SourceHeader, strings.Trim(strings.TrimPrefix(what, "res.headers"), `[]'"`)
	default:
		return c, false
	}
	op, value, _ := strings.Cut(p.value, " ")
	value = strings.TrimSpace(value)
	if len(value) >= 2 && (value[0] == '"' || value[0] == '\'') && value[len(value)-1] == value[0] {
		value = value[1 : len(value)-1]
	}
	ops := map[string]string{"eq": apiclient.OpEquals, "neq": apiclient.OpNotEquals, "contains": apiclient.OpContains,
		"notContains": apiclient.OpNotContains, "matches": apiclient.OpMatches, "lt": apiclient.OpLess, "gt": apiclient.OpGreater,
		"isDefined": apiclient.OpExists, "isUndefined": apiclient.OpNotExists}
	known, ok := ops[op]
	if !ok {
		return c, false
	}
	c.Op, c.Value = known, value
	return c, true
}

// ---- writing

type bruWriter struct{ strings.Builder }

func (w *bruWriter) dict(name string, pairs ...bruPair) {
	if len(pairs) == 0 {
		return
	}
	w.WriteString(name + " {\n")
	for _, p := range pairs {
		prefix := "  "
		if p.disabled {
			prefix = "  ~"
		}
		value := p.value
		if strings.Contains(value, "\n") {
			value = "'''\n    " + strings.ReplaceAll(value, "\n", "\n    ") + "\n  '''"
		}
		w.WriteString(prefix + strings.ReplaceAll(p.name, "\n", " ") + ": " + value + "\n")
	}
	w.WriteString("}\n\n")
}

func (w *bruWriter) text(name, content string) {
	if content == "" {
		return
	}
	w.WriteString(name + " {\n  " + strings.ReplaceAll(content, "\n", "\n  ") + "\n}\n\n")
}

func (w *bruWriter) auth(a *apiclient.Auth) {
	if a == nil {
		return
	}
	switch a.Type {
	case apiclient.AuthBearer:
		w.dict("auth:bearer", bruPair{name: "token", value: a.Token})
	case apiclient.AuthBasic:
		w.dict("auth:basic", bruPair{name: "username", value: a.Username}, bruPair{name: "password", value: a.Password})
	case apiclient.AuthAPIKey:
		placement := "header"
		if a.In == "query" {
			placement = "queryparams"
		}
		w.dict("auth:apikey", bruPair{name: "key", value: a.Key}, bruPair{name: "value", value: a.Value},
			bruPair{name: "placement", value: placement})
	case apiclient.AuthOAuth2:
		grant := a.Grant
		if grant == "" {
			grant = apiclient.GrantClient
		}
		placement := "basic_auth_header"
		if a.ClientIn == "body" {
			placement = "body"
		}
		pairs := []bruPair{{name: "grant_type", value: grant}, {name: "access_token_url", value: a.TokenURL}}
		if a.Grant == apiclient.GrantCode {
			pairs = append(pairs, bruPair{name: "authorization_url", value: a.AuthURL}, bruPair{name: "pkce", value: "true"})
		}
		if a.Grant == apiclient.GrantPassword {
			pairs = append(pairs, bruPair{name: "username", value: a.Username}, bruPair{name: "password", value: a.Password})
		}
		w.dict("auth:oauth2", append(pairs, bruPair{name: "client_id", value: a.ClientID}, bruPair{name: "client_secret", value: a.ClientSecret},
			bruPair{name: "scope", value: a.Scope}, bruPair{name: "credentials_placement", value: placement})...)
	}
}

func bruMode(a *apiclient.Auth) string {
	if a == nil {
		return "inherit"
	}
	switch a.Type {
	case apiclient.AuthNone:
		return "none"
	case apiclient.AuthBearer, apiclient.AuthBasic, apiclient.AuthAPIKey, apiclient.AuthOAuth2:
		return a.Type
	}
	return "inherit"
}

func writeBruno(b *Bundle) ([]File, error) {
	meta, err := jsonFile("bruno.json", map[string]any{"version": "1", "name": b.Name, "type": "collection",
		"ignore": []string{"node_modules", ".git"}})
	if err != nil {
		return nil, err
	}
	files := []File{meta}

	var root bruWriter
	if mode := bruMode(b.Auth); mode != "inherit" {
		root.dict("auth", bruPair{name: "mode", value: mode})
		root.auth(b.Auth)
	}
	var vars []bruPair
	for _, name := range sortedKeys(b.Variables) {
		vars = append(vars, bruPair{name: name, value: b.Variables[name]})
	}
	root.dict("vars:pre-request", vars...)
	root.text("docs", b.Doc)
	if root.Len() > 0 {
		files = append(files, File{Name: "collection.bru", Data: []byte(root.String())})
	}

	taken := uniquer{}
	dirs := map[string]string{}
	dirOf := func(path []string) string {
		key, dir := "", ""
		for _, part := range path {
			key += "\x00" + part
			known, ok := dirs[key]
			if !ok {
				known = strings.TrimPrefix(dir+"/"+taken.take(dir, FileName(part)), "/")
				dirs[key] = known
			}
			dir = known
		}
		return dir
	}
	for _, f := range b.Folders {
		var w bruWriter
		w.dict("meta", bruPair{name: "name", value: f.Path[len(f.Path)-1]})
		if mode := bruMode(f.Auth); mode != "inherit" {
			w.dict("auth", bruPair{name: "mode", value: mode})
			w.auth(f.Auth)
		}
		w.text("docs", f.Doc)
		files = append(files, File{Name: dirOf(f.Path) + "/folder.bru", Data: []byte(w.String())})
	}
	schema, kept, cookies := 0, 0, 0
	seq := map[string]int{}
	for _, e := range b.Requests {
		r := e.Request
		dir := dirOf(e.Folder)
		seq[dir]++
		var w bruWriter
		kind := "http"
		if r.Body != nil && r.Body.Type == apiclient.BodyGraphQL {
			kind = "graphql"
		}
		w.dict("meta", bruPair{name: "name", value: r.Name}, bruPair{name: "type", value: kind},
			bruPair{name: "seq", value: strconv.Itoa(seq[dir])})
		bodyKind := "none"
		if r.Body != nil {
			bodyKind = map[string]string{apiclient.BodyJSON: "json", apiclient.BodyXML: "xml", apiclient.BodyText: "text",
				apiclient.BodyForm: "formUrlEncoded", apiclient.BodyMultipart: "multipartForm", apiclient.BodyGraphQL: "graphql"}[r.Body.Type]
			if bodyKind == "" {
				bodyKind = "none"
			}
		}
		w.dict(strings.ToLower(r.Method), bruPair{name: "url", value: r.URL}, bruPair{name: "body", value: bodyKind},
			bruPair{name: "auth", value: bruMode(r.Auth)})
		var query, headers []bruPair
		for _, p := range r.Params {
			query = append(query, bruPair{p.Name, p.Value, p.Disabled})
		}
		w.dict("params:query", query...)
		for _, h := range r.Headers {
			headers = append(headers, bruPair{h.Name, h.Value, h.Disabled})
		}
		var jar []string
		for _, c := range r.Cookies {
			if !c.Disabled {
				jar = append(jar, c.Name+"="+c.Value)
			}
		}
		if len(jar) > 0 {
			cookies++
			headers = append(headers, bruPair{name: "Cookie", value: strings.Join(jar, "; ")})
		}
		if r.Body != nil && r.Body.ContentType != "" && r.Body.Type != apiclient.BodyMultipart {
			headers = append(headers, bruPair{name: "Content-Type", value: r.Body.ContentType})
		}
		w.dict("headers", headers...)
		w.auth(r.Auth)
		if body := r.Body; body != nil {
			switch body.Type {
			case apiclient.BodyJSON, apiclient.BodyXML, apiclient.BodyText:
				w.text("body:"+body.Type, body.Text)
			case apiclient.BodyGraphQL:
				w.text("body:graphql", body.Text)
				w.text("body:graphql:vars", body.Variables)
			case apiclient.BodyForm:
				var pairs []bruPair
				for _, p := range body.Form {
					pairs = append(pairs, bruPair{p.Name, p.Value, p.Disabled})
				}
				w.dict("body:form-urlencoded", pairs...)
			case apiclient.BodyMultipart:
				var pairs []bruPair
				for _, p := range body.Parts {
					value := p.Value
					if p.File != "" {
						value = "@file(" + p.File + ")"
					}
					pairs = append(pairs, bruPair{p.Name, value, p.Disabled})
				}
				w.dict("body:multipart-form", pairs...)
			}
		}
		var asserts []bruPair
		for _, c := range r.Tests {
			if p, ok := bruAssert(c); ok {
				asserts = append(asserts, p)
			} else {
				schema++
			}
		}
		w.dict("assert", asserts...)
		if len(r.Extract) > 0 {
			kept++
		}
		w.text("docs", r.Doc)
		files = append(files, File{Name: strings.TrimPrefix(dir+"/"+taken.take(dir, FileName(r.Name))+".bru", "/"),
			Data: []byte(w.String())})
	}
	for _, env := range b.Environments {
		var w bruWriter
		var pairs []bruPair
		for _, name := range sortedKeys(env.Variables) {
			pairs = append(pairs, bruPair{name: name, value: env.Variables[name]})
		}
		w.dict("vars", pairs...)
		if names := sortedKeys(env.Secrets); len(names) > 0 {
			w.WriteString("vars:secret [\n  " + strings.Join(names, ",\n  ") + "\n]\n")
		}
		files = append(files, File{Name: "environments/" + FileName(env.Name) + ".bru", Data: []byte(w.String())})
	}
	b.counted(schema, "one check has no equivalent in Bruno's assertions and was left out",
		"%d checks have no equivalent in Bruno's assertions and were left out")
	b.counted(kept, "one request keeps values of its response, which Bruno does with a script; that was left out",
		"%d requests keep values of their responses, which Bruno does with a script; that was left out")
	b.counted(cookies, "one request's cookies were written as a Cookie header", "the cookies of %d requests were written as Cookie headers")
	if len(b.Environments) > 0 {
		b.note("secrets are exported by name, with no value")
	}
	return files, nil
}

func bruAssert(c apiclient.Check) (bruPair, bool) {
	p := bruPair{disabled: c.Disabled}
	switch c.Source {
	case apiclient.SourceStatus:
		p.name = "res.status"
	case apiclient.SourceTime:
		p.name = "res.responseTime"
	case apiclient.SourceBody:
		p.name = "res.body"
	case apiclient.SourceJSON:
		p.name = "res.body"
		if c.Target != "" {
			p.name += "." + c.Target
		}
	case apiclient.SourceHeader:
		p.name = "res.headers." + strings.ToLower(c.Target)
	default:
		return p, false
	}
	ops := map[string]string{apiclient.OpEquals: "eq", apiclient.OpNotEquals: "neq", apiclient.OpContains: "contains",
		apiclient.OpNotContains: "notContains", apiclient.OpMatches: "matches", apiclient.OpLess: "lt", apiclient.OpGreater: "gt",
		apiclient.OpExists: "isDefined", apiclient.OpNotExists: "isUndefined"}
	op, ok := ops[c.Op]
	if !ok || strings.Contains(c.Value, "\n") {
		return p, false
	}
	p.value = strings.TrimSpace(op + " " + c.Value)
	return p, true
}
