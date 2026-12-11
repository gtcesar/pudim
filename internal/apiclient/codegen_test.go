package apiclient

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCodeCurlAndGo(t *testing.T) {
	s, _ := newStore(t)
	s.SaveEnvironment(Environment{Name: "local", Variables: map[string]string{"base": "http://localhost:8080", "page": "2"}})
	s.SetSecret("local", "token", "tok-secret-1234")
	c, _ := s.Collection("shop")
	c.Auth = &Auth{Type: AuthBearer, Token: "{{token}}"}
	s.SaveCollection(c)
	s.SaveRequest("shop/create", &Request{Method: "POST", URL: "{{base}}/users?page={{page}}",
		Params:  []Pair{{Name: "q", Value: "it's"}, {Name: "off", Value: "x", Disabled: true}},
		Headers: []Pair{{Name: "X-Trace", Value: "{{nobody}}"}},
		Body:    &Body{Type: BodyJSON, Text: "{\n  \"name\": \"Ana\"\n}"}, TimeoutSeconds: 5})

	curl, err := s.Code(LangCurl, "shop/create", "local")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"# Reads $NOBODY, $TOKEN from the environment.",
		`curl --request POST 'http://localhost:8080/users?page=2&q=it%27s'`,
		`--header 'X-Trace: '"$NOBODY"`,
		`--header 'Authorization: Bearer '"$TOKEN"`,
		`--header 'Content-Type: application/json'`,
		"--data-raw '{\n  \"name\": \"Ana\"\n}'",
		"--max-time 5",
	} {
		if !strings.Contains(curl, want) {
			t.Errorf("curl lacks %q:\n%s", want, curl)
		}
	}
	program, err := s.Code(LangGo, "shop/create", "local")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"package main",
		`http.NewRequest("POST", "http://localhost:8080/users?page=2&q=it%27s", body)`,
		`req.Header.Set("Authorization", "Bearer "+os.Getenv("TOKEN"))`,
		"strings.NewReader(`{\n  \"name\": \"Ana\"\n}`)",
		"Timeout: 5 * time.Second",
	} {
		if !strings.Contains(program, want) {
			t.Errorf("the program lacks %q:\n%s", want, program)
		}
	}
	for _, text := range []string{curl, program} {
		if strings.Contains(text, "tok-secret-1234") {
			t.Errorf("the secret is in the code:\n%s", text)
		}
	}

	// The other kinds of body, basic authentication, a quote to escape.
	s.SaveRequest("shop/upload", &Request{Method: "PUT", URL: "https://example.com/files",
		Auth: &Auth{Type: AuthBasic, Username: "ana", Password: "{{token}}"},
		Body: &Body{Type: BodyMultipart, Parts: []Part{{Name: "note", Value: "o'clock"}, {Name: "doc", File: "docs/a.pdf"}}}})
	s.SaveRequest("shop/raw", &Request{Method: "POST", URL: "https://example.com/raw", Auth: &Auth{Type: AuthNone},
		Body: &Body{Type: BodyFile, File: "data/in.bin"}})
	s.SaveRequest("shop/form", &Request{Method: "POST", URL: "https://example.com/form", Auth: &Auth{Type: AuthNone},
		Body: &Body{Type: BodyForm, Form: []Pair{{Name: "a", Value: "1 2"}, {Name: "key", Value: "{{token}}"}}}})
	curl, _ = s.Code(LangCurl, "shop/upload", "local")
	for _, want := range []string{`--user 'ana:'"$TOKEN"`, `--form-string 'note=o'\''clock'`, `--form 'doc=@docs/a.pdf'`} {
		if !strings.Contains(curl, want) {
			t.Errorf("curl lacks %q:\n%s", want, curl)
		}
	}
	if strings.Contains(curl, "Content-Type") {
		t.Errorf("a multipart body was given a content type by hand:\n%s", curl)
	}
	if curl, _ = s.Code(LangCurl, "shop/raw", ""); !strings.Contains(curl, "--data-binary '@data/in.bin'") ||
		!strings.Contains(curl, "application/octet-stream") {
		t.Errorf("a file body:\n%s", curl)
	}
	if curl, _ = s.Code(LangCurl, "shop/form", "local"); !strings.Contains(curl, `--data-raw 'a=1+2&key='"$TOKEN"`) {
		t.Errorf("a form body:\n%s", curl)
	}
	for _, id := range []string{"shop/upload", "shop/raw", "shop/form"} {
		program, err := s.Code(LangGo, id, "local")
		if err != nil {
			t.Errorf("%s: %v", id, err)
		}
		if id == "shop/upload" && (!strings.Contains(program, `req.SetBasicAuth("ana", os.Getenv("TOKEN"))`) ||
			!strings.Contains(program, "parts.FormDataContentType()")) {
			t.Errorf("upload:\n%s", program)
		}
	}

	// A server's address nothing defines is a reference too, and must
	// not be given a scheme it may already bring.
	s.SaveRequest("shop/elsewhere", &Request{Method: "GET", URL: "{{server}}/users", Auth: &Auth{Type: AuthNone},
		Params: []Pair{{Name: "q", Value: "a b"}}})
	curl, _ = s.Code(LangCurl, "shop/elsewhere", "")
	if !strings.Contains(curl, `curl "$SERVER"'/users?q=a+b'`) {
		t.Errorf("an undefined server:\n%s", curl)
	}

	if _, err := s.Code("cobol", "shop/create", ""); err == nil {
		t.Error("an unknown language was accepted")
	}
	if _, err := s.Code(LangGo, "shop", ""); err == nil {
		t.Error("a collection was written as one program")
	}
}

// The generated test is compiled and run against a real server: that it
// parses says little about whether it works.
func TestCodeGoTestRuns(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the go command")
	}
	goTool, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go command")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/login":
			if r.Header.Get("X-Api-Key") != "key-from-the-environment" {
				w.WriteHeader(403)
				return
			}
			fmt.Fprint(w, `{"token":"session-token-777"}`)
		case r.Header.Get("Authorization") != "Bearer session-token-777":
			w.WriteHeader(401)
		case r.Method == "POST":
			body, _ := io.ReadAll(r.Body)
			var in map[string]any
			json.Unmarshal(body, &in)
			w.WriteHeader(201)
			fmt.Fprintf(w, `{"id":5,"name":%q,"tags":["a","b"]}`, in["name"])
		case r.URL.Path == "/users/5":
			fmt.Fprint(w, `{"id":5,"items":[{"n":1},{"n":2}]}`)
		default:
			w.WriteHeader(404)
			fmt.Fprint(w, `{"error":"not found"}`)
		}
	}))
	defer srv.Close()

	s, _ := newStore(t)
	s.SaveEnvironment(Environment{Name: "local", Variables: map[string]string{"base": srv.URL}})
	s.SetSecret("local", "api_key", "never-written")
	c, _ := s.Collection("shop")
	c.Auth = &Auth{Type: AuthBearer, Token: "{{token}}"}
	s.SaveCollection(c)
	must := func(id string, r *Request) {
		t.Helper()
		if err := s.SaveRequest(id, r); err != nil {
			t.Fatal(err)
		}
	}
	must("shop/1 auth/login", &Request{Method: "POST", URL: "{{base}}/login", Auth: &Auth{Type: AuthAPIKey, Key: "X-Api-Key", Value: "{{api_key}}"},
		Extract: []Extract{{Variable: "token", Source: SourceJSON, Target: "token"}}})
	must("shop/2 users/1 create", &Request{Method: "POST", URL: "{{base}}/users", Body: &Body{Type: BodyJSON, Text: `{"name": "Ana"}`},
		Tests: []Check{{Source: SourceStatus, Op: OpEquals, Value: "201"}, {Source: SourceJSON, Target: "name", Op: OpEquals, Value: "Ana"},
			{Source: SourceJSON, Target: "tags.length", Op: OpGreater, Value: "1"}, {Source: SourceJSON, Target: "tags[-1]", Op: OpMatches, Value: "^b$"},
			{Source: SourceHeader, Target: "content-type", Op: OpContains, Value: "json"}, {Source: SourceJSON, Op: OpSchema, Value: "s.json"}},
		Extract: []Extract{{Variable: "user_id", Source: SourceJSON, Target: "id"}}})
	must("shop/2 users/2 read", &Request{Method: "GET", URL: "{{base}}/users/{{user_id}}",
		Tests: []Check{{Source: SourceJSON, Target: "id", Op: OpEquals, Value: "{{user_id}}"}, {Source: SourceJSON, Target: "items[1].n", Op: OpEquals, Value: "2"},
			{Source: SourceJSON, Target: "nothing", Op: OpNotExists}, {Source: SourceTime, Op: OpLess, Value: "5000"}}})
	must("shop/3 gone", &Request{Method: "GET", URL: "{{base}}/missing",
		Tests: []Check{{Source: SourceStatus, Op: OpEquals, Value: "404"}, {Source: SourceBody, Op: OpContains, Value: "not found"}}})

	code, err := s.Code(LangGoTest, "shop", "local")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(code, "never-written") {
		t.Fatal("the secret is in the test")
	}
	if !strings.Contains(code, "func TestShop(t *testing.T)") || !strings.Contains(code, "// Not carried over: json matches the schema s.json") {
		t.Errorf("the test:\n%s", code)
	}

	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module apitest\n\ngo 1.22\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "api_test.go"), []byte(code), 0o644)
	run := func(env ...string) (string, error) {
		cmd := exec.Command(goTool, "test", "-count=1", "-v", "./...")
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), append([]string{"GOWORK=off", "GOFLAGS=-mod=mod"}, env...)...)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	out, err := run("API_KEY=key-from-the-environment")
	if err != nil || !strings.Contains(out, "--- PASS: TestShop/2_users/2_read") || strings.Contains(out, "SKIP") {
		t.Fatalf("the generated test did not pass: %v\n%s\n%s", err, out, code)
	}
	// Without the secret the login is skipped, not failed; with a wrong
	// one the checks fail.
	if out, err = run("API_KEY="); err != nil || !strings.Contains(out, "API_KEY is not set") {
		t.Errorf("without the secret: %v\n%s", err, out)
	}
	if out, err = run("API_KEY=wrong"); err == nil || !strings.Contains(out, "status: want lessThan 400, got 403") {
		t.Errorf("with a wrong secret: %v\n%s", err, out)
	}

	// One with nothing kept still compiles.
	code, err = s.Code(LangGoTest, "shop/3 gone", "local")
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "api_test.go"), []byte(code), 0o644)
	if out, err = run(); err != nil || !strings.Contains(out, "--- PASS: Test3Gone") {
		t.Errorf("a single request: %v\n%s", err, out)
	}
}
