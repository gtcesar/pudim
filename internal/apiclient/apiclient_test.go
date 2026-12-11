package apiclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// newStore makes a project with one collection, "shop".
func newStore(t *testing.T) (*Store, string) {
	t.Helper()
	root := t.TempDir()
	s := Open(root)
	if err := s.CreateCollection(Collection{Name: "shop", Variables: map[string]string{"base": "http://unset"}}); err != nil {
		t.Fatal(err)
	}
	return s, root
}

func TestCheckID(t *testing.T) {
	good := []string{"shop", "shop/users/list", "API v2/Usuários/criar novo", "a.b-c_d"}
	bad := []string{"", "/shop", "shop/", "shop//x", "../x", "shop/../x", "shop/.hidden", "shop/x.json",
		"shop/collection", "shop/Folder", "shop/a\\b", "shop/a:b", "shop/trailing.", strings.Repeat("a", 81)}
	for _, id := range good {
		if err := CheckID(id); err != nil {
			t.Errorf("CheckID(%q) = %v, want nil", id, err)
		}
	}
	for _, id := range bad {
		if err := CheckID(id); err == nil {
			t.Errorf("CheckID(%q) = nil, want an error", id)
		}
	}
}

func TestStoreRoundTrip(t *testing.T) {
	s, root := newStore(t)
	req := &Request{Method: "post", URL: "{{base}}/users", Headers: []Pair{{Name: "X-A", Value: "1"}},
		Body: &Body{Type: BodyJSON, Text: `{"name":"ana"}`}}
	if err := s.SaveRequest("shop/users/create", req); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveRequest("shop/health", &Request{Method: "GET", URL: "{{base}}/health"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveRequest("nope/x", &Request{Method: "GET", URL: "http://x"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("saving into a missing collection: %v", err)
	}
	if err := s.SaveRequest("shop/bad", &Request{Method: "FETCH", URL: "http://x"}); err == nil {
		t.Error("an unknown method was saved")
	}

	got, err := s.Request("shop/users/create")
	if err != nil {
		t.Fatal(err)
	}
	if got.Method != "POST" || got.Name != "create" || got.Body.Text != `{"name":"ana"}` {
		t.Errorf("read back %+v", got)
	}
	// One request per file, where the layout says.
	if _, err := os.Stat(filepath.Join(root, ".pudim", "api", "collections", "shop", "users", "create.json")); err != nil {
		t.Error(err)
	}

	tree, err := s.Tree()
	if err != nil || len(tree) != 1 {
		t.Fatalf("tree %v %v", tree, err)
	}
	kids := tree[0].Children
	if len(kids) != 2 || kids[0].Kind != "folder" || kids[0].ID != "shop/users" || kids[1].ID != "shop/health" {
		t.Errorf("children %+v", kids)
	}
	ids, _ := s.RequestIDs("shop")
	if strings.Join(ids, ",") != "shop/users/create,shop/health" {
		t.Errorf("ids %v", ids)
	}

	dup, err := s.Duplicate("shop/health")
	if err != nil || dup != "shop/health 2" {
		t.Fatalf("duplicate %q %v", dup, err)
	}
	if err := s.Move("shop/health 2", "shop/users/health"); err != nil {
		t.Fatal(err)
	}
	if err := s.Move("shop/health", "shop/users/health"); err == nil {
		t.Error("a move overwrote a request")
	}
	if err := s.Move("shop", "store"); err != nil {
		t.Fatal(err)
	}
	if c, err := s.Collection("store"); err != nil || c.Name != "store" {
		t.Errorf("renamed collection %+v %v", c, err)
	}
	if err := s.Delete("store/users/health"); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete("store/users/health"); !errors.Is(err, ErrNotFound) {
		t.Errorf("deleting twice: %v", err)
	}
	if err := s.Delete("store"); err != nil {
		t.Fatal(err)
	}
	if tree, _ := s.Tree(); len(tree) != 0 {
		t.Errorf("tree after delete %v", tree)
	}
}

func TestSecretsStayLocal(t *testing.T) {
	s, root := newStore(t)
	if err := s.SaveEnvironment(Environment{Name: "staging", Variables: map[string]string{"base": "http://stg"}}); err != nil {
		t.Fatal(err)
	}
	const secret = "s3cr3t-value-42"
	if err := s.SetSecret("staging", "token", secret); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSecret("staging", "base", "x"); err == nil {
		t.Error("a plain variable became a secret without being removed")
	}

	// The value is nowhere under the shared folder.
	shared := filepath.Join(root, ".pudim", "api")
	filepath.WalkDir(shared, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if data, _ := os.ReadFile(path); strings.Contains(string(data), secret) {
				t.Errorf("%s holds the secret's value", path)
			}
		}
		return nil
	})
	env, _ := s.Environment("staging")
	if len(env.Secrets) != 1 || env.Secrets[0] != "token" {
		t.Errorf("the shared file lists %v", env.Secrets)
	}
	local := filepath.Join(root, ".pudim", "local", "api-secrets.json")
	info, err := os.Stat(local)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("the secrets file has mode %v", info.Mode().Perm())
	}
	if set, _ := s.SecretsSet("staging"); !set["token"] {
		t.Error("the secret is not reported as set")
	}

	// Git agrees that it is ignored.
	if _, err := exec.LookPath("git"); err == nil {
		if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
			t.Fatalf("git init: %v %s", err, out)
		}
		out, _ := exec.Command("git", "-C", root, "status", "--porcelain", "-uall").CombinedOutput()
		if strings.Contains(string(out), "api-secrets") || strings.Contains(string(out), "local/") {
			t.Errorf("git sees the local folder:\n%s", out)
		}
		if !strings.Contains(string(out), "environments/staging.json") {
			t.Errorf("git does not see the shared environment:\n%s", out)
		}
	}

	if err := s.RemoveSecret("staging", "token"); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(local); strings.Contains(string(data), secret) {
		t.Error("the value survived RemoveSecret")
	}
	if err := s.SetSecret("staging", "token", secret); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteEnvironment("staging"); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(local); strings.Contains(string(data), secret) {
		t.Error("the value survived DeleteEnvironment")
	}
}

func TestScopePrecedenceAndRedact(t *testing.T) {
	s, _ := newStore(t)
	s.SaveSettings(Settings{Variables: map[string]string{"base": "http://project", "who": "project", "token": "from-project"}})
	s.SaveEnvironment(Environment{Name: "prod", Protected: true, Variables: map[string]string{"base": "http://prod"}})
	s.SaveEnvironment(Environment{Name: "empty", Secrets: []string{"token"}})
	if err := s.SetSecret("prod", "token", "abcdef123456"); err != nil {
		t.Fatal(err)
	}

	sc, err := s.Scope("shop/x", "prod", map[string]string{"who": "override"})
	if err != nil {
		t.Fatal(err)
	}
	missing := map[string]bool{}
	got := sc.expand("{{base}}/{{ who }}?t={{token}}&n={{nothing}}", missing)
	if got != "http://prod/override?t=abcdef123456&n={{nothing}}" {
		t.Errorf("expanded to %q", got)
	}
	if !missing["nothing"] || len(missing) != 1 {
		t.Errorf("missing %v", missing)
	}
	if !sc.Protected {
		t.Error("the environment's protection was lost")
	}
	if red := sc.Redact(got); strings.Contains(red, "abcdef123456") || !strings.Contains(red, "{{token}}") {
		t.Errorf("redacted to %q", red)
	}

	// Without an environment the collection beats the project.
	sc, _ = s.Scope("shop/x", "", nil)
	if got := sc.expand("{{base}}", missing); got != "http://unset" {
		t.Errorf("collection variable: %q", got)
	}
	// A declared secret with no value here hides a wider variable of
	// the same name instead of letting it through.
	sc, _ = s.Scope("shop/x", "empty", nil)
	missing = map[string]bool{}
	if got := sc.expand("{{token}}", missing); got != "{{token}}" || !missing["token"] {
		t.Errorf("unset secret expanded to %q", got)
	}
	if _, err := s.Scope("shop/x", "nowhere", nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown environment: %v", err)
	}
	if id, _ := dynamic("$uuid"); len(id) != 36 || id[14] != '4' {
		t.Errorf("uuid %q", id)
	}
}

// echo answers with what it received.
type echo struct {
	Method string
	Path   string
	Query  map[string][]string
	Header http.Header
	Body   string
	User   string
	Pass   string
}

func echoServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/slow":
			select {
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
			}
			return
		case "/redirect":
			http.Redirect(w, r, "/landed", http.StatusFound)
			return
		case "/big":
			w.Write(make([]byte, 1024))
			return
		}
		body, _ := io.ReadAll(r.Body)
		e := echo{Method: r.Method, Path: r.URL.Path, Query: r.URL.Query(), Header: r.Header, Body: string(body)}
		e.User, e.Pass, _ = r.BasicAuth()
		if r.Header.Get("Content-Type") != "" && strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
			r.Body = io.NopCloser(strings.NewReader(string(body)))
			if err := r.ParseMultipartForm(1 << 20); err == nil {
				f, h, err := r.FormFile("upload")
				if err == nil {
					data, _ := io.ReadAll(f)
					e.Body = fmt.Sprintf("field=%s file=%s content=%s", r.FormValue("note"), h.Filename, data)
				}
			}
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		json.NewEncoder(w).Encode(e)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func send(t *testing.T, s *Store, id, env string, r *Request) (echo, *Response) {
	t.Helper()
	sc, err := s.Scope(id, env, nil)
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.Prepare(id, r, sc)
	if err != nil {
		t.Fatal(err)
	}
	sender, err := s.NewSender()
	if err != nil {
		t.Fatal(err)
	}
	res, err := sender.Send(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	var e echo
	if err := json.Unmarshal(res.Body, &e); err != nil {
		t.Fatalf("%v in %s", err, res.Body)
	}
	return e, res
}

func TestSend(t *testing.T) {
	srv := echoServer(t)
	s, root := newStore(t)
	s.SaveEnvironment(Environment{Name: "local", Variables: map[string]string{"base": srv.URL, "id": "7"}})
	s.SetSecret("local", "token", "tok-123456")

	e, res := send(t, s, "shop/a", "local", &Request{Method: "PUT", URL: "{{base}}/users/{{id}}?a=1",
		Params:  []Pair{{Name: "b", Value: "{{id}}"}, {Name: "off", Value: "x", Disabled: true}},
		Headers: []Pair{{Name: "X-Trace", Value: "t-{{id}}"}},
		Cookies: []Pair{{Name: "sid", Value: "abc"}},
		Auth:    &Auth{Type: AuthBearer, Token: "{{token}}"},
		Body:    &Body{Type: BodyJSON, Text: `{"id":{{id}}}`}})
	if e.Method != "PUT" || e.Path != "/users/7" || e.Query["a"][0] != "1" || e.Query["b"][0] != "7" || e.Query["off"] != nil {
		t.Errorf("request line: %+v", e)
	}
	if e.Header.Get("X-Trace") != "t-7" || e.Header.Get("Cookie") != "sid=abc" ||
		e.Header.Get("Authorization") != "Bearer tok-123456" || e.Header.Get("Content-Type") != "application/json" {
		t.Errorf("headers: %v", e.Header)
	}
	if e.Body != `{"id":7}` {
		t.Errorf("body %q", e.Body)
	}
	if res.StatusCode != 200 || res.ContentType() != "application/json" || res.Size == 0 || res.Duration <= 0 {
		t.Errorf("response %+v", res)
	}

	// Authentication comes from the nearest folder, then the collection.
	c, _ := s.Collection("shop")
	c.Auth = &Auth{Type: AuthBasic, Username: "ana", Password: "{{token}}"}
	s.SaveCollection(c)
	e, _ = send(t, s, "shop/admin/deep/a", "local", &Request{Method: "GET", URL: "{{base}}/x"})
	if e.User != "ana" || e.Pass != "tok-123456" {
		t.Errorf("inherited basic auth: %q %q", e.User, e.Pass)
	}
	s.SaveFolder("shop/admin", Folder{Auth: &Auth{Type: AuthAPIKey, Key: "X-Key", Value: "k1"}})
	e, _ = send(t, s, "shop/admin/deep/a", "local", &Request{Method: "GET", URL: "{{base}}/x", Auth: &Auth{Type: AuthInherit}})
	if e.Header.Get("X-Key") != "k1" || e.Header.Get("Authorization") != "" {
		t.Errorf("folder auth: %v", e.Header)
	}
	e, _ = send(t, s, "shop/admin/a", "local", &Request{Method: "GET", URL: "{{base}}/x", Auth: &Auth{Type: AuthNone}})
	if e.Header.Get("X-Key") != "" || e.Header.Get("Authorization") != "" {
		t.Errorf("auth none still sent: %v", e.Header)
	}
	e, _ = send(t, s, "shop/a", "local", &Request{Method: "GET", URL: "{{base}}/x",
		Auth: &Auth{Type: AuthAPIKey, Key: "key", Value: "q1", In: "query"}})
	if e.Query["key"][0] != "q1" {
		t.Errorf("api key in query: %v", e.Query)
	}

	// Bodies.
	e, _ = send(t, s, "shop/a", "local", &Request{Method: "POST", URL: "{{base}}/f",
		Body: &Body{Type: BodyForm, Form: []Pair{{Name: "a", Value: "1 2"}, {Name: "b", Value: "{{id}}"}}}})
	if e.Body != "a=1+2&b=7" || e.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
		t.Errorf("form: %q %q", e.Body, e.Header.Get("Content-Type"))
	}
	os.WriteFile(filepath.Join(root, "note.txt"), []byte("hello"), 0o644)
	e, _ = send(t, s, "shop/a", "local", &Request{Method: "POST", URL: "{{base}}/m",
		Body: &Body{Type: BodyMultipart, Parts: []Part{{Name: "note", Value: "n{{id}}"}, {Name: "upload", File: "note.txt"}}}})
	if e.Body != "field=n7 file=note.txt content=hello" {
		t.Errorf("multipart: %q", e.Body)
	}
	e, _ = send(t, s, "shop/a", "local", &Request{Method: "POST", URL: "{{base}}/b", Body: &Body{Type: BodyFile, File: "note.txt"}})
	if e.Body != "hello" || !strings.HasPrefix(e.Header.Get("Content-Type"), "text/plain") {
		t.Errorf("file body: %q %q", e.Body, e.Header.Get("Content-Type"))
	}
}

func TestUploadsStayInsideTheProject(t *testing.T) {
	s, root := newStore(t)
	outside := filepath.Join(t.TempDir(), "private.key")
	os.WriteFile(outside, []byte("KEY"), 0o600)
	os.Symlink(outside, filepath.Join(root, "link.txt"))
	sc, _ := s.Scope("shop/a", "", nil)
	rel, _ := filepath.Rel(root, outside)
	for _, name := range []string{outside, rel, "link.txt"} {
		_, err := s.Prepare("shop/a", &Request{Method: "POST", URL: "http://example.invalid", Body: &Body{Type: BodyFile, File: name}}, sc)
		if err == nil || !strings.Contains(err.Error(), "outside the project") {
			t.Errorf("uploading %s: %v", name, err)
		}
	}
}

func TestSendFailures(t *testing.T) {
	srv := echoServer(t)
	s, _ := newStore(t)
	sender, _ := s.NewSender()
	sc, _ := s.Scope("shop/a", "", map[string]string{"base": srv.URL})
	prep := func(r *Request) *Prepared {
		t.Helper()
		p, err := s.Prepare("shop/a", r, sc)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}

	// An undefined variable stops the request before it leaves.
	p := prep(&Request{Method: "GET", URL: "{{base}}/{{ghost}}"})
	if len(p.Missing) != 1 || p.Missing[0] != "ghost" {
		t.Errorf("missing %v", p.Missing)
	}
	if _, err := sender.Send(context.Background(), p); err == nil || !strings.Contains(err.Error(), "ghost") {
		t.Errorf("sent with an undefined variable: %v", err)
	}

	// Also when the variable is the address itself, which then does
	// not even parse.
	if p, err := s.Prepare("shop/a", &Request{Method: "GET", URL: "{{host}}/x"}, sc); err != nil || len(p.Missing) != 1 {
		t.Errorf("an undefined address: %+v %v", p, err)
	}

	// Timeout and cancellation.
	p = prep(&Request{Method: "GET", URL: "{{base}}/slow", TimeoutSeconds: 1})
	start := time.Now()
	if _, err := sender.Send(context.Background(), p); err == nil || !strings.Contains(err.Error(), "no answer within") {
		t.Errorf("timeout: %v", err)
	}
	if time.Since(start) > 3*time.Second {
		t.Error("the timeout did not cut the request")
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(100 * time.Millisecond); cancel() }()
	start = time.Now()
	if _, err := sender.Send(ctx, prep(&Request{Method: "GET", URL: "{{base}}/slow"})); !errors.Is(err, context.Canceled) {
		t.Errorf("cancel: %v", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Error("cancelling did not stop the request")
	}

	// Redirects are followed unless the project says otherwise.
	res, err := sender.Send(context.Background(), prep(&Request{Method: "GET", URL: "{{base}}/redirect"}))
	if err != nil || res.StatusCode != 200 {
		t.Errorf("redirect followed: %v %v", res, err)
	}
	s.SaveSettings(Settings{NoRedirects: true})
	sender, _ = s.NewSender()
	res, err = sender.Send(context.Background(), prep(&Request{Method: "GET", URL: "{{base}}/redirect"}))
	if err != nil || res.StatusCode != 302 || res.Header.Get("Location") != "/landed" {
		t.Errorf("redirect not followed: %v %v", res, err)
	}

	for _, bad := range []string{"ftp://example.com/x", "file:///etc/passwd", "http://"} {
		if _, err := s.Prepare("shop/a", &Request{Method: "GET", URL: bad}, sc); err == nil {
			t.Errorf("%s was accepted", bad)
		}
	}
	if !prep(&Request{Method: "GET", URL: "{{base}}"}).ReadOnly() || prep(&Request{Method: "DELETE", URL: "{{base}}"}).ReadOnly() {
		t.Error("ReadOnly is wrong")
	}
}

func TestHistoryKeepsNoSecrets(t *testing.T) {
	srv := echoServer(t)
	s, root := newStore(t)
	s.SaveEnvironment(Environment{Name: "local", Variables: map[string]string{"base": srv.URL}})
	s.SetSecret("local", "key", "very secret/key+1=")
	sc, _ := s.Scope("shop/a", "local", nil)
	p, err := s.Prepare("shop/a", &Request{Method: "GET", URL: "{{base}}/x?api_key={{key}}"}, sc)
	if err != nil {
		t.Fatal(err)
	}
	sender, _ := s.NewSender()
	res, err := sender.Send(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	var e echo
	json.Unmarshal(res.Body, &e)
	if got := e.Query["api_key"]; len(got) != 1 || got[0] != "very secret/key+1=" {
		t.Errorf("the secret arrived as %q", got)
	}
	if err := s.Record("shop/a", sc, p, res, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Record("shop/a", sc, p, nil, fmt.Errorf("Get %q: refused", p.URL)); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(root, ".pudim", "local", "api-history.jsonl"))
	if strings.Contains(string(data), "very secret") || strings.Contains(string(data), "very+secret") ||
		strings.Contains(string(data), "very%20secret") {
		t.Errorf("the history holds the secret:\n%s", data)
	}
	h, err := s.History(0)
	if err != nil || len(h) != 2 {
		t.Fatalf("history %v %v", h, err)
	}
	if h[0].Error == "" || h[1].StatusCode != 200 || !strings.HasSuffix(h[1].URL, "/x?api_key={{key}}") {
		t.Errorf("entries %+v", h)
	}
	if err := s.ClearHistory(); err != nil {
		t.Fatal(err)
	}
	if h, _ := s.History(0); len(h) != 0 {
		t.Error("history survived a clear")
	}
}
