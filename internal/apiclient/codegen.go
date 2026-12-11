package apiclient

import (
	"fmt"
	"go/format"
	"mime"
	"net/url"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// The kinds of code a request can be written as.
const (
	LangGo     = "go"     // a Go program using net/http
	LangGoTest = "gotest" // a Go test: the requests in order, their checks as assertions
	LangCurl   = "curl"   // a curl command
)

// Langs lists them in the order a front end offers them.
var Langs = []string{LangGo, LangGoTest, LangCurl}

// Code writes target as code. For LangGo and LangCurl target is one
// request; for LangGoTest it may also be a folder or a collection, and
// the test sends its requests in the order a run would.
//
// Variables are written in with the values the environment gives them.
// A secret never is: the code reads it from the process environment,
// under the secret's name in capitals, and so it does with a variable
// nothing defines. In a test, a value an earlier request keeps from its
// response is passed on as a run would.
//
// Known limitations: {{$uuid}} and the other computed variables are
// fixed at the moment the code is written; a secret used in a URL's
// query goes in unescaped; the project's TLS settings and a check
// against a JSON Schema are not carried over (the test says so where
// one was).
func (s *Store) Code(lang, target, env string) (string, error) {
	switch lang {
	case LangGo, LangCurl:
		r, err := s.Request(target)
		if err != nil {
			return "", err
		}
		sc, err := s.Scope(target, env, nil)
		if err != nil {
			return "", err
		}
		c, err := s.forCode(target, r, sc.forCode(nil))
		if err != nil {
			return "", err
		}
		if isWebSocket(c.url) {
			return "", fmt.Errorf("apiclient: code is not written for a WebSocket request")
		}
		if lang == LangCurl {
			return c.curl(), nil
		}
		return c.program()
	case LangGoTest:
		return s.goTest(target, env)
	}
	return "", fmt.Errorf("apiclient: code can be written as %s, not %q", strings.Join(Langs, ", "), lang)
}

// coded is a request resolved for writing as code: what Prepare builds,
// but kept in parts, and with references where secrets would be.
type coded struct {
	req     *Request
	method  string
	url     string
	headers []Pair
	basic   *[2]string
	// text is the body of the kinds that are text; parts and file are
	// the other two kinds.
	hasText bool
	text    string
	parts   []Part
	file    string
}

var unbrace = strings.NewReplacer("%7B%7B", "{{", "%7D%7D", "}}")

func (s *Store) forCode(id string, r *Request, sc *Scope) (*coded, error) {
	if err := r.Validate(); err != nil {
		return nil, err
	}
	missing := map[string]bool{}
	ex := func(text string) string { return sc.expand(text, missing) }
	auth := r.Auth
	if auth == nil || auth.Type == "" || auth.Type == AuthInherit {
		auth = s.InheritedAuth(id)
	}
	address, err := requestURL(r, auth, sc, missing)
	if written := ex(strings.TrimSpace(r.URL)); err != nil || strings.HasPrefix(written, "{{") {
		// With the server's address left as a reference there is no
		// host to parse, and no telling whether it brings its scheme;
		// the address is then written as it stands.
		address = written
		query := url.Values{}
		for _, p := range r.Params {
			if !p.Disabled && p.Name != "" {
				query.Add(ex(p.Name), ex(p.Value))
			}
		}
		if len(query) > 0 {
			sep := "?"
			if strings.Contains(address, "?") {
				sep = "&"
			}
			address += sep + query.Encode()
		}
	}
	c := &coded{req: r, method: strings.ToUpper(r.Method), url: unbrace.Replace(address)}
	set := map[string]bool{}
	add := func(name, value string) {
		c.headers = append(c.headers, Pair{Name: name, Value: value})
		set[strings.ToLower(name)] = true
	}
	for _, h := range r.Headers {
		if !h.Disabled && h.Name != "" {
			add(ex(h.Name), ex(h.Value))
		}
	}
	var cookies []string
	for _, ck := range r.Cookies {
		if !ck.Disabled && ck.Name != "" {
			cookies = append(cookies, ex(ck.Name)+"="+ex(ck.Value))
		}
	}
	if len(cookies) > 0 {
		add("Cookie", strings.Join(cookies, "; "))
	}
	if auth != nil && !set["authorization"] {
		switch auth.Type {
		case AuthBasic:
			c.basic = &[2]string{ex(auth.Username), ex(auth.Password)}
		case AuthBearer:
			add("Authorization", "Bearer "+ex(auth.Token))
		case AuthOAuth2:
			// Code has no place to ask for a token: it takes one from
			// the process environment, like a secret.
			add("Authorization", "Bearer {{"+tokenVar+"}}")
		case AuthAPIKey:
			if auth.In != "query" && auth.Key != "" {
				add(ex(auth.Key), ex(auth.Value))
			}
		}
	}
	if b := r.Body; b != nil && b.Type != "" && b.Type != BodyNone {
		contentType := ""
		switch b.Type {
		case BodyJSON:
			c.hasText, c.text, contentType = true, ex(b.Text), "application/json"
		case BodyXML:
			c.hasText, c.text, contentType = true, ex(b.Text), "application/xml"
		case BodyText:
			c.hasText, c.text, contentType = true, ex(b.Text), "text/plain; charset=utf-8"
		case BodyForm:
			form := url.Values{}
			for _, f := range b.Form {
				if !f.Disabled && f.Name != "" {
					form.Add(ex(f.Name), ex(f.Value))
				}
			}
			c.hasText, c.text, contentType = true, unbrace.Replace(form.Encode()), "application/x-www-form-urlencoded"
		case BodyMultipart:
			for _, part := range b.Parts {
				if !part.Disabled && part.Name != "" {
					c.parts = append(c.parts, Part{Name: ex(part.Name), Value: ex(part.Value), File: ex(part.File)})
				}
			}
		case BodyGraphQL:
			data, err := graphQL(ex(b.Text), ex(b.Variables), ex(b.Operation))
			if err != nil {
				return nil, err
			}
			c.hasText, c.text, contentType = true, string(data), "application/json"
		case BodyFile:
			c.file = ex(b.File)
			if contentType = mime.TypeByExtension(filepath.Ext(c.file)); contentType == "" {
				contentType = "application/octet-stream"
			}
		}
		if b.ContentType != "" && b.Type != BodyMultipart {
			contentType = ex(b.ContentType)
		}
		if contentType != "" && !set["content-type"] {
			add("Content-Type", contentType)
		}
	}
	return c, nil
}

// envName is the name of the process environment variable generated
// code reads a variable from: access_token is ACCESS_TOKEN.
func envName(name string) string {
	return strings.Map(func(c rune) rune {
		if unicode.IsLetter(c) || unicode.IsDigit(c) {
			return unicode.ToUpper(c)
		}
		return '_'
	}, name)
}

// pieces cuts text at the references left in it. Even positions are
// text as it is, odd ones the names of variables.
func pieces(text string) []string {
	var out []string
	last := 0
	for _, m := range varRef.FindAllStringSubmatchIndex(text, -1) {
		out = append(out, text[last:m[0]], text[m[2]:m[3]])
		last = m[1]
	}
	return append(out, text[last:])
}

// refs lists the variables text still refers to.
func refs(into map[string]bool, texts ...string) {
	for _, text := range texts {
		for i, p := range pieces(text) {
			if i%2 == 1 {
				into[p] = true
			}
		}
	}
}

func (c *coded) refs() []string {
	found := map[string]bool{}
	refs(found, c.url, c.text, c.file)
	for _, h := range c.headers {
		refs(found, h.Name, h.Value)
	}
	if c.basic != nil {
		refs(found, c.basic[0], c.basic[1])
	}
	for _, p := range c.parts {
		refs(found, p.Name, p.Value, p.File)
	}
	out := make([]string, 0, len(found))
	for name := range found {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// ---- curl

// shell quotes text for a POSIX shell, with each reference as a shell
// variable.
func shell(text string) string {
	var b strings.Builder
	for i, p := range pieces(text) {
		switch {
		case i%2 == 1:
			b.WriteString(`"$` + envName(p) + `"`)
		case p != "":
			b.WriteString("'" + strings.ReplaceAll(p, "'", `'\''`) + "'")
		}
	}
	if b.Len() == 0 {
		return "''"
	}
	return b.String()
}

func (c *coded) curl() string {
	var lines []string
	switch c.method {
	case "GET":
		lines = append(lines, "curl "+shell(c.url))
	case "HEAD":
		lines = append(lines, "curl --head "+shell(c.url))
	default:
		lines = append(lines, "curl --request "+c.method+" "+shell(c.url))
	}
	if c.basic != nil {
		lines = append(lines, "--user "+shell(c.basic[0]+":"+c.basic[1]))
	}
	for _, h := range c.headers {
		lines = append(lines, "--header "+shell(h.Name+": "+h.Value))
	}
	switch {
	case c.hasText:
		lines = append(lines, "--data-raw "+shell(c.text))
	case c.file != "":
		lines = append(lines, "--data-binary "+shell("@"+c.file))
	}
	for _, p := range c.parts {
		if p.File != "" {
			lines = append(lines, "--form "+shell(p.Name+"=@"+p.File))
		} else {
			lines = append(lines, "--form-string "+shell(p.Name+"="+p.Value))
		}
	}
	if c.req.TimeoutSeconds > 0 {
		lines = append(lines, "--max-time "+strconv.Itoa(c.req.TimeoutSeconds))
	}
	out := ""
	if names := c.refs(); len(names) > 0 {
		for i, name := range names {
			names[i] = "$" + envName(name)
		}
		out = "# Reads " + strings.Join(names, ", ") + " from the environment.\n"
	}
	return out + strings.Join(lines, " \\\n  ") + "\n"
}

// ---- Go

// goWriter collects Go statements and the packages they use.
type goWriter struct {
	b    strings.Builder
	uses map[string]bool
	// ref writes the expression a reference to a variable becomes.
	ref func(name string) string
	// fail is the statement that gives up on an error named err.
	fail string
}

func (g *goWriter) line(format string, args ...any) {
	fmt.Fprintf(&g.b, format+"\n", args...)
}

func (g *goWriter) use(pkgs ...string) {
	for _, p := range pkgs {
		g.uses[p] = true
	}
}

// lit writes text as a Go string literal: between backquotes when it
// has several lines and they allow it, since a body reads better so.
func lit(text string) string {
	if strings.Contains(text, "\n") && !strings.ContainsAny(text, "`\r") && strconv.CanBackquote(strings.ReplaceAll(text, "\n", "")) {
		return "`" + text + "`"
	}
	return strconv.Quote(text)
}

// expr writes text as a Go expression, each reference through g.ref.
func (g *goWriter) expr(text string) string {
	var parts []string
	for i, p := range pieces(text) {
		switch {
		case i%2 == 1:
			parts = append(parts, g.ref(p))
		case p != "":
			parts = append(parts, lit(p))
		}
	}
	if len(parts) == 0 {
		return `""`
	}
	return strings.Join(parts, " + ")
}

// request writes the statements that build the request into a variable
// named req.
func (g *goWriter) request(c *coded) {
	body := "nil"
	switch {
	case c.hasText:
		g.use("strings")
		g.line("body := strings.NewReader(%s)", g.expr(c.text))
		body = "body"
	case c.file != "":
		g.use("os")
		g.line("file, err := os.Open(%s)", g.expr(c.file))
		g.line("if err != nil { %s }", g.fail)
		g.line("defer file.Close()")
		body = "file"
	case len(c.parts) > 0:
		g.use("bytes", "mime/multipart")
		g.line("var form bytes.Buffer")
		g.line("parts := multipart.NewWriter(&form)")
		for i, p := range c.parts {
			if p.File == "" {
				g.line("if err := parts.WriteField(%s, %s); err != nil { %s }", g.expr(p.Name), g.expr(p.Value), g.fail)
				continue
			}
			g.use("os", "io", "path/filepath")
			g.line("file%d, err := os.Open(%s)", i, g.expr(p.File))
			g.line("if err != nil { %s }", g.fail)
			g.line("part%d, err := parts.CreateFormFile(%s, filepath.Base(file%d.Name()))", i, g.expr(p.Name), i)
			g.line("if err != nil { %s }", g.fail)
			g.line("if _, err := io.Copy(part%d, file%d); err != nil { %s }", i, i, g.fail)
			g.line("file%d.Close()", i)
		}
		g.line("if err := parts.Close(); err != nil { %s }", g.fail)
		body = "&form"
	}
	g.use("net/http")
	g.line("req, err := http.NewRequest(%s, %s, %s)", strconv.Quote(c.method), g.expr(c.url), body)
	g.line("if err != nil { %s }", g.fail)
	for _, h := range c.headers {
		g.line("req.Header.Set(%s, %s)", g.expr(h.Name), g.expr(h.Value))
	}
	if len(c.parts) > 0 {
		g.line(`req.Header.Set("Content-Type", parts.FormDataContentType())`)
	}
	if c.basic != nil {
		g.line("req.SetBasicAuth(%s, %s)", g.expr(c.basic[0]), g.expr(c.basic[1]))
	}
}

// file puts a package clause and the imports in front of the code and
// formats the whole, which also proves it parses.
func (g *goWriter) file(header, pkg string) (string, error) {
	var imports []string
	for p := range g.uses {
		imports = append(imports, p)
	}
	sort.Strings(imports)
	var b strings.Builder
	b.WriteString(header + "package " + pkg + "\n\nimport (\n")
	for _, p := range imports {
		b.WriteString("\t" + strconv.Quote(p) + "\n")
	}
	b.WriteString(")\n\n" + g.b.String())
	out, err := format.Source([]byte(b.String()))
	if err != nil {
		return "", fmt.Errorf("apiclient: the code written does not parse: %v", err)
	}
	return string(out), nil
}

func (c *coded) program() (string, error) {
	g := &goWriter{uses: map[string]bool{}, fail: "log.Fatal(err)"}
	g.ref = func(name string) string {
		g.use("os")
		return "os.Getenv(" + strconv.Quote(envName(name)) + ")"
	}
	timeout := c.req.TimeoutSeconds
	if timeout <= 0 {
		timeout = int(defaultTimeout.Seconds())
	}
	g.use("fmt", "io", "log", "time")
	g.line("func main() {")
	g.request(c)
	g.line("")
	g.line("client := &http.Client{Timeout: %d * time.Second}", timeout)
	g.line("res, err := client.Do(req)")
	g.line("if err != nil { log.Fatal(err) }")
	g.line("defer res.Body.Close()")
	g.line("data, err := io.ReadAll(res.Body)")
	g.line("if err != nil { log.Fatal(err) }")
	g.line("fmt.Println(res.Status)")
	g.line("fmt.Println(string(data))")
	g.line("}")
	header := ""
	if names := c.refs(); len(names) > 0 {
		for i, name := range names {
			names[i] = envName(name)
		}
		header = "// Reads " + strings.Join(names, ", ") + " from the environment.\n"
	}
	return g.file(header, "main")
}

// testName makes the name of a test function out of a target's last
// name: "2 users" is Test2Users.
func testName(target string) string {
	name := "Test"
	for _, word := range strings.FieldsFunc(target[strings.LastIndex(target, "/")+1:], func(c rune) bool {
		return !unicode.IsLetter(c) && !unicode.IsDigit(c)
	}) {
		r := []rune(word)
		name += string(unicode.ToUpper(r[0])) + string(r[1:])
	}
	if name == "Test" {
		name = "TestAPI"
	}
	return name
}

func (s *Store) goTest(target, env string) (string, error) {
	ids, err := s.Plan(target)
	if err != nil {
		return "", err
	}
	g := &goWriter{uses: map[string]bool{}, fail: "t.Fatal(err)"}
	usesKept := false
	g.ref = func(name string) string {
		usesKept = true
		return fmt.Sprintf("value(t, kept, %s, %s)", strconv.Quote(name), strconv.Quote(envName(name)))
	}
	g.use("bytes", "encoding/json", "io", "net/http", "os", "regexp", "strconv", "strings", "testing", "time")
	kept := map[string]bool{}
	for _, id := range ids {
		r, err := s.Request(id)
		if err != nil {
			return "", err
		}
		sc, err := s.Scope(id, env, nil)
		if err != nil {
			return "", err
		}
		sc = sc.forCode(kept)
		c, err := s.forCode(id, r, sc)
		if err != nil {
			return "", fmt.Errorf("%s: %w", id, err)
		}
		name := id
		if id != target {
			name = strings.TrimPrefix(id, target+"/")
		}
		g.line("")
		g.line("t.Run(%s, func(t *testing.T) {", strconv.Quote(name))
		g.request(c)
		g.line("r := send(t, client, req)")
		onStatus := false
		for _, check := range r.Tests {
			if check.Disabled || check.validate() != nil {
				continue
			}
			onStatus = onStatus || check.Source == SourceStatus
			if check.Op == OpSchema {
				g.line("// Not carried over: %s", strings.ReplaceAll(check.name(), "\n", " "))
				continue
			}
			g.line("r.check(t, %q, %q, %q, %s%s)", check.Source, check.Target, check.Op,
				g.expr(sc.expand(check.Value, map[string]bool{})), steps(check.Source, check.Target))
		}
		if !onStatus {
			g.line(`r.check(t, "status", "", "lessThan", "400")`)
		}
		for _, x := range r.Extract {
			if x.Disabled || x.validate() != nil {
				continue
			}
			g.line("kept[%q] = r.keep(t, %q, %q%s)", x.Variable, x.Source, x.Target, steps(x.Source, x.Target))
			kept[x.Variable] = true
			usesKept = true
		}
		g.line("})")
	}
	g.line("}")
	g.line("%s", testHelpers)
	// The opening comes last because only now is it known whether
	// anything is kept: Go refuses a variable nothing uses.
	opening := fmt.Sprintf("func %s(t *testing.T) {\n", testName(target))
	if usesKept {
		opening += "// What one request keeps from its response, for the ones after it.\nkept := map[string]string{}\n"
	}
	opening += fmt.Sprintf("client := &http.Client{Timeout: %d * time.Second}\n", int(defaultTimeout.Seconds()))
	body := g.b.String()
	g.b.Reset()
	g.b.WriteString(opening + body)
	where := ""
	if env != "" {
		where = ", with the variables of the environment " + strconv.Quote(env)
	}
	header := "// Written by Pudim from the API requests of " + strconv.Quote(target) + where + ".\n" +
		"// Secrets are not in this file: they are read from the process environment,\n" +
		"// and a test that needs one that is not set is skipped.\n\n"
	return g.file(header, "apitest")
}

// steps writes the path of a JSON value as the arguments the generated
// helpers take: "items[0].name" is , "items", 0, "name".
func steps(source, target string) string {
	if source != SourceJSON {
		return ""
	}
	list, err := splitPath(target)
	if err != nil {
		// The helper then finds nothing, as a run does.
		return `, "\x00"`
	}
	out := ""
	for _, step := range list {
		switch step := step.(type) {
		case string:
			out += ", " + strconv.Quote(step)
		case int:
			out += ", " + strconv.Itoa(step)
		}
	}
	return out
}

// testHelpers is what a generated test needs besides its requests. It
// repeats, in the small, what checks.go does, so that the test depends
// on nothing but the standard library.
const testHelpers = `
// value is a variable the requests use and the environment file does not
// give: one kept from an earlier response, or else one of the process
// environment, where the secrets are.
func value(t *testing.T, kept map[string]string, name, env string) string {
	t.Helper()
	if v, ok := kept[name]; ok {
		return v
	}
	v := os.Getenv(env)
	if v == "" {
		t.Skipf("%s is not set, and no earlier request kept %s", env, name)
	}
	return v
}

type reply struct {
	status int
	header http.Header
	body   []byte
	millis int64
}

func send(t *testing.T, client *http.Client, req *http.Request) reply {
	t.Helper()
	start := time.Now()
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return reply{res.StatusCode, res.Header, body, time.Since(start).Milliseconds()}
}

// read finds what a check looks at. For a JSON value, path is the way to
// it: a string for a key, an int for a position (negative from the end),
// "length" for the size of an array.
func (r reply) read(source, target string, path []any) (string, bool) {
	switch source {
	case "status":
		return strconv.Itoa(r.status), true
	case "time":
		return strconv.FormatInt(r.millis, 10), true
	case "size":
		return strconv.Itoa(len(r.body)), true
	case "header":
		values := r.header.Values(target)
		return strings.Join(values, ", "), len(values) > 0
	case "body":
		return string(r.body), true
	}
	var doc any
	dec := json.NewDecoder(bytes.NewReader(r.body))
	dec.UseNumber()
	if dec.Decode(&doc) != nil {
		return "", false
	}
	for _, step := range path {
		switch v := doc.(type) {
		case map[string]any:
			key, _ := step.(string)
			next, ok := v[key]
			if !ok {
				return "", false
			}
			doc = next
		case []any:
			i, isPosition := step.(int)
			if !isPosition {
				if step != "length" {
					return "", false
				}
				doc = json.Number(strconv.Itoa(len(v)))
				continue
			}
			if i < 0 {
				i += len(v)
			}
			if i < 0 || i >= len(v) {
				return "", false
			}
			doc = v[i]
		default:
			return "", false
		}
	}
	switch v := doc.(type) {
	case string:
		return v, true
	case json.Number:
		return v.String(), true
	case nil:
		return "null", true
	}
	out, _ := json.Marshal(doc)
	return string(out), true
}

func (r reply) check(t *testing.T, source, target, op, want string, path ...any) {
	t.Helper()
	got, found := r.read(source, target, path)
	ok := found
	switch op {
	case "exists":
	case "notExists":
		ok = !found
	case "equals":
		ok = found && got == want
	case "notEquals":
		ok = found && got != want
	case "contains":
		ok = found && strings.Contains(got, want)
	case "notContains":
		ok = found && !strings.Contains(got, want)
	case "matches":
		re, err := regexp.Compile(want)
		ok = found && err == nil && re.MatchString(got)
	case "lessThan", "greaterThan":
		g, err1 := strconv.ParseFloat(got, 64)
		w, err2 := strconv.ParseFloat(want, 64)
		ok = found && err1 == nil && err2 == nil && (op == "lessThan" && g < w || op == "greaterThan" && g > w)
	}
	if ok {
		return
	}
	if !found {
		got = "nothing"
	} else if len(got) > 200 {
		got = got[:200] + "…"
	}
	t.Errorf("%s: want %s %s, got %s", strings.TrimSpace(source+" "+target), op, want, got)
}

func (r reply) keep(t *testing.T, source, target string, path ...any) string {
	t.Helper()
	got, found := r.read(source, target, path)
	if !found {
		t.Errorf("%s is not in the response", strings.TrimSpace(source+" "+target))
	}
	return got
}
`
