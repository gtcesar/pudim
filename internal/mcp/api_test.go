package mcp

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gtcesar/pudim/internal/apiclient"
	"github.com/gtcesar/pudim/internal/permissions"

	"github.com/coder/websocket"
)

const apiSecretValue = "s3cr3t-token-value-91"

// apiServer echoes what it is sent, so a test can see whether a secret
// that went out comes back to the agent, and counts what reached it.
type apiServer struct {
	*httptest.Server
	mu    sync.Mutex
	calls []string
}

func newAPIServer(t *testing.T) *apiServer {
	t.Helper()
	a := &apiServer{}
	a.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		a.calls = append(a.calls, r.Method+" "+r.URL.Path)
		a.mu.Unlock()
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Echo-Auth", r.Header.Get("Authorization"))
		switch r.URL.Path {
		case "/login":
			fmt.Fprint(w, `{"session":"session-value-4471"}`)
		case "/png":
			w.Header().Set("Content-Type", "image/png")
			w.Write([]byte("\x89PNG\r\n\x1a\n\x00\x00"))
		default:
			json.NewEncoder(w).Encode(map[string]any{"path": r.URL.Path, "auth": r.Header.Get("Authorization"),
				"session": r.Header.Get("X-Session"), "body": string(body)})
		}
	}))
	t.Cleanup(a.Close)
	return a
}

func (a *apiServer) seen() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return strings.Join(a.calls, ",")
}

// apiProject is a workspace with a collection, an environment with a
// secret, and a protected one.
func apiProject(t *testing.T, srv *apiServer) string {
	t.Helper()
	root := t.TempDir()
	goModule(t, root, "example.com/shop")
	store := apiclient.Open(root)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(store.CreateCollection(apiclient.Collection{Name: "shop", Auth: &apiclient.Auth{Type: apiclient.AuthBearer, Token: "{{token}}"}}))
	for _, name := range []string{"local", "prod"} {
		must(store.SaveEnvironment(apiclient.Environment{Name: name, Protected: name == "prod",
			Variables: map[string]string{"base": srv.URL}, Secrets: []string{"token"}}))
		must(store.SetSecret(name, "token", apiSecretValue))
	}
	must(store.SaveRequest("shop/1 login", &apiclient.Request{Method: "POST", URL: "{{base}}/login", Auth: &apiclient.Auth{Type: apiclient.AuthNone},
		Extract: []apiclient.Extract{{Variable: "session", Source: apiclient.SourceJSON, Target: "session"}}}))
	must(store.SaveRequest("shop/2 me", &apiclient.Request{Method: "GET", URL: "{{base}}/me",
		Headers: []apiclient.Pair{{Name: "X-Session", Value: "{{session}}"}},
		Tests:   []apiclient.Check{{Source: apiclient.SourceJSON, Target: "path", Op: apiclient.OpEquals, Value: "/me"}}}))
	must(store.SaveRequest("shop/3 remove", &apiclient.Request{Method: "DELETE", URL: "{{base}}/things/1"}))
	return root
}

func allow(t *testing.T, h *harness, c permissions.Class) {
	t.Helper()
	if err := h.store.Set(h.root, c, permissions.Allow); err != nil {
		t.Fatal(err)
	}
}

func TestAPIReadingNeverShowsASecret(t *testing.T) {
	srv := newAPIServer(t)
	h := connect(t, apiProject(t, srv))
	var list apiListOutput
	res := h.call(t, "api_list", nil, &list)
	if res.IsError || len(list.Items) != 4 || len(list.Environments) != 2 {
		t.Fatalf("api_list: %s %+v", resultText(res), list)
	}
	env := list.Environments[0]
	if env.Name != "local" || env.Variables["base"] != srv.URL || len(env.Secrets) != 1 || !env.Secrets[0].Set || env.Secrets[0].Name != "token" {
		t.Errorf("environment %+v", env)
	}
	var req apiclient.Request
	h.call(t, "api_request_get", map[string]any{"id": "shop/2 me"}, &req)
	if req.Method != "GET" || len(req.Tests) != 1 {
		t.Errorf("request %+v", req)
	}
	var code apiCodeOutput
	h.call(t, "api_code", map[string]any{"id": "shop/2 me", "lang": "curl", "environment": "local"}, &code)
	if !strings.Contains(code.Code, `"$TOKEN"`) {
		t.Errorf("code:\n%s", code.Code)
	}
	for name, v := range map[string]any{"list": list, "request": req, "code": code} {
		raw, _ := json.Marshal(v)
		if strings.Contains(string(raw), apiSecretValue) {
			t.Errorf("%s shows the secret: %s", name, raw)
		}
	}
	if res := h.call(t, "api_request_get", map[string]any{"id": "../../etc/passwd"}, nil); !res.IsError {
		t.Error("an id climbing out of the collections was read")
	}
}

func TestAPISendNeedsTheUserAndHidesSecrets(t *testing.T) {
	srv := newAPIServer(t)
	root := apiProject(t, srv)

	apiclient.Open(root).SaveRequest("shop/2 me", &apiclient.Request{Method: "GET", URL: "{{base}}/me",
		Tests: []apiclient.Check{{Source: apiclient.SourceJSON, Target: "path", Op: apiclient.OpEquals, Value: "/me"}}})

	// Nobody to ask: refused, and nothing leaves the machine.
	h := connect(t, root)
	res := h.call(t, "api_send", map[string]any{"id": "shop/2 me", "environment": "local"}, nil)
	if !res.IsError || !strings.Contains(resultText(res), "network") || srv.seen() != "" {
		t.Fatalf("without a prompt: %s; calls %q", resultText(res), srv.seen())
	}

	// Asked: the prompt says where it goes and what goes with it.
	h = connectAs(t, root, accept)
	var out apiSendOutput
	res = h.call(t, "api_send", map[string]any{"id": "shop/2 me", "environment": "local"}, &out)
	if res.IsError {
		t.Fatalf("api_send: %s", resultText(res))
	}
	host := strings.TrimPrefix(srv.URL, "http://")
	if len(h.prompts) != 1 || !strings.Contains(h.prompts[0], host) || !strings.Contains(h.prompts[0], "carrying the secrets token") ||
		!strings.Contains(h.prompts[0], "in the environment local") {
		t.Errorf("prompt %q", h.prompts)
	}
	if strings.Contains(strings.Join(h.prompts, " "), apiSecretValue) {
		t.Error("the prompt shows the secret")
	}
	if out.StatusCode != 200 || !out.Passed || len(out.Checks) == 0 {
		t.Errorf("output %+v", out)
	}
	// The server echoed the token in a header and in the body; the
	// agent gets its name.
	raw, _ := json.Marshal(res)
	if strings.Contains(string(raw), apiSecretValue) {
		t.Errorf("the response shows the secret: %s", raw)
	}
	if !strings.Contains(out.Body, "Bearer {{token}}") || out.Headers["X-Echo-Auth"][0] != "Bearer {{token}}" {
		t.Errorf("the echo was not replaced by the name: body %s headers %v", out.Body, out.Headers)
	}
	entry := h.lastEntry(t)
	if entry.Tool != "api_send" || entry.Class != permissions.Network || entry.Outcome != permissions.Approved ||
		entry.Params["hosts"] != host || entry.Params["secrets"] != "token" || strings.Contains(entryText(entry), apiSecretValue) {
		t.Errorf("audit entry %+v", entry)
	}

	// Declined: not sent.
	before := srv.seen()
	h = connectAs(t, root, decline)
	if res = h.call(t, "api_send", map[string]any{"id": "shop/2 me", "environment": "local"}, nil); !res.IsError || srv.seen() != before {
		t.Errorf("declined: %s; calls %q", resultText(res), srv.seen())
	}
}

func TestAPIKeptValuesStayInTheServer(t *testing.T) {
	srv := newAPIServer(t)
	h := connect(t, apiProject(t, srv))
	allow(t, h, permissions.Network)

	// Before the login nothing defines {{session}}.
	res := h.call(t, "api_send", map[string]any{"id": "shop/2 me", "environment": "local"}, nil)
	if !res.IsError || !strings.Contains(resultText(res), "session") {
		t.Fatalf("an undefined variable: %s", resultText(res))
	}
	var login apiSendOutput
	res = h.call(t, "api_send", map[string]any{"id": "shop/1 login", "environment": "local"}, &login)
	raw, _ := json.Marshal(res)
	if res.IsError || len(login.Kept) != 1 || login.Kept[0] != "session" || strings.Contains(string(raw), "session-value-4471") {
		t.Fatalf("login: %s", raw)
	}
	var me apiSendOutput
	res = h.call(t, "api_send", map[string]any{"id": "shop/2 me", "environment": "local"}, &me)
	raw, _ = json.Marshal(res)
	if res.IsError || !strings.Contains(me.Body, `"session":"{{session}}"`) || strings.Contains(string(raw), "session-value-4471") {
		t.Errorf("the kept value was not used, or was shown: %s", raw)
	}
	// It was kept for the environment it came from only.
	if res = h.call(t, "api_send", map[string]any{"id": "shop/2 me", "environment": "prod"}, nil); !res.IsError {
		t.Error("a value kept in local was used in prod")
	}

	// A body that is not text is not handed over.
	store := apiclient.Open(h.root)
	store.SaveRequest("shop/4 image", &apiclient.Request{Method: "GET", URL: "{{base}}/png", Auth: &apiclient.Auth{Type: apiclient.AuthNone}})
	var image apiSendOutput
	h.call(t, "api_send", map[string]any{"id": "shop/4 image", "environment": "local"}, &image)
	if image.Body != "" || !strings.Contains(image.BodyNote, "image/png") {
		t.Errorf("image %+v", image)
	}
	var history apiHistoryOutput
	h.call(t, "api_history", nil, &history)
	if len(history.Entries) != 3 {
		t.Errorf("history has %d entries", len(history.Entries))
	}
}

func TestAPIProtectedEnvironmentAlwaysAsks(t *testing.T) {
	srv := newAPIServer(t)
	root := apiProject(t, srv)

	// Allowed, and a read: no prompt.
	h := connectAs(t, root, accept)
	allow(t, h, permissions.Network)
	if res := h.call(t, "api_send", map[string]any{"id": "shop/1 login", "environment": "local"}, nil); res.IsError {
		t.Fatal(resultText(res))
	}
	if len(h.prompts) != 0 {
		t.Fatalf("an allowed send to an ordinary environment asked: %q", h.prompts)
	}
	// Allowed, but a DELETE in a protected environment: asked.
	if res := h.call(t, "api_send", map[string]any{"id": "shop/3 remove", "environment": "prod"}, nil); res.IsError {
		t.Fatal(resultText(res))
	}
	if len(h.prompts) != 1 || !strings.Contains(h.prompts[0], "DELETE") || !strings.Contains(h.prompts[0], "prod") {
		t.Errorf("prompts %q", h.prompts)
	}
	if e := h.lastEntry(t); e.Outcome != permissions.Approved {
		t.Errorf("the entry says %s", e.Outcome)
	}
	// A whole run with a write in it: asked too.
	var report apiclient.RunReport
	h.call(t, "api_run", map[string]any{"target": "shop", "environment": "prod"}, &report)
	if len(h.prompts) != 2 || report.Requests != 3 {
		t.Errorf("run: prompts %q report %+v", h.prompts, report)
	}

	// The same with nobody to ask, or a user who says no: nothing sent.
	for _, ans := range []answer{noPrompts, decline} {
		h := connectAs(t, root, ans)
		allow(t, h, permissions.Network)
		before := srv.seen()
		for tool, args := range map[string]map[string]any{
			"api_send": {"id": "shop/3 remove", "environment": "prod"},
			"api_run":  {"target": "shop", "environment": "prod"},
		} {
			if res := h.call(t, tool, args, nil); !res.IsError || srv.seen() != before {
				t.Errorf("%s with answer %q: %s; calls %q", tool, ans, resultText(res), srv.seen())
			}
		}
		// A read there still goes.
		if res := h.call(t, "api_send", map[string]any{"id": "shop/1 login", "environment": "local"}, nil); res.IsError {
			t.Errorf("a read with answer %q: %s", ans, resultText(res))
		}
	}

	// The mark cannot be taken off, and changing a protected
	// environment asks whatever the policy.
	h = connectAs(t, root, accept)
	allow(t, h, permissions.Network)
	var env apiEnvironment
	res := h.call(t, "api_environment_save", map[string]any{"name": "prod", "variables": map[string]any{"base": "http://elsewhere.example"}, "protected": false}, &env)
	if res.IsError || !env.Protected || len(h.prompts) != 1 || !strings.Contains(h.prompts[0], "elsewhere.example") {
		t.Errorf("changing prod: %s %+v prompts %q", resultText(res), env, h.prompts)
	}
	h = connect(t, root)
	allow(t, h, permissions.Network)
	if res := h.call(t, "api_environment_save", map[string]any{"name": "prod", "variables": map[string]any{}}, nil); !res.IsError {
		t.Error("a protected environment was changed with nobody asked")
	}
	if kept, _ := apiclient.Open(root).Environment("prod"); !kept.Protected || kept.Variables["base"] != "http://elsewhere.example" {
		t.Errorf("prod is now %+v", kept)
	}

	// A denied class is denied, user willing or not.
	h = connectAs(t, root, accept)
	if err := h.store.Set(h.root, permissions.Network, permissions.Deny); err != nil {
		t.Fatal(err)
	}
	if res := h.call(t, "api_send", map[string]any{"id": "shop/1 login", "environment": "local"}, nil); !res.IsError || len(h.prompts) != 0 {
		t.Errorf("denied: %s prompts %q", resultText(res), h.prompts)
	}
}

func TestAPIChangingRequestsAndEnvironments(t *testing.T) {
	srv := newAPIServer(t)
	root := apiProject(t, srv)
	h := connect(t, root)

	// Saving is not reading: it needs the network class.
	save := map[string]any{"id": "new/items/create", "request": map[string]any{"method": "post", "url": "{{base}}/items",
		"body":  map[string]any{"type": "json", "text": `{"name":"x"}`},
		"tests": []any{map[string]any{"source": "status", "op": "equals", "value": "200"}}}}
	if res := h.call(t, "api_request_save", save, nil); !res.IsError {
		t.Fatal("a request was saved with nobody asked")
	}
	allow(t, h, permissions.Network)
	var saved apiSavedOutput
	if res := h.call(t, "api_request_save", save, &saved); res.IsError || !saved.Created {
		t.Fatalf("save: %s", resultText(res))
	}
	store := apiclient.Open(root)
	if r, err := store.Request("new/items/create"); err != nil || r.Method != "POST" || len(r.Tests) != 1 {
		t.Errorf("saved request %+v %v", r, err)
	}
	h.call(t, "api_request_save", save, &saved)
	if saved.Created {
		t.Error("replacing was reported as creating")
	}
	for name, bad := range map[string]map[string]any{
		"a collection's id": {"id": "new", "request": map[string]any{"method": "GET"}},
		"a climbing id":     {"id": "new/../../x", "request": map[string]any{"method": "GET"}},
		"an unknown method": {"id": "new/x", "request": map[string]any{"method": "FETCH"}},
		"a bad check":       {"id": "new/x", "request": map[string]any{"method": "GET", "tests": []any{map[string]any{"source": "cookie", "op": "equals"}}}},
	} {
		if res := h.call(t, "api_request_save", bad, nil); !res.IsError {
			t.Errorf("%s was accepted", name)
		}
	}

	// Environments: variables replaced, secret names only added, and no
	// way to give a secret a value or to share one as a variable.
	var env apiEnvironment
	res := h.call(t, "api_environment_save", map[string]any{"name": "local", "variables": map[string]any{"base": srv.URL, "page": "2"},
		"secrets": []any{"api_key"}}, &env)
	if res.IsError || len(env.Variables) != 2 || len(env.Secrets) != 2 || env.Protected {
		t.Fatalf("environment: %s %+v", resultText(res), env)
	}
	for _, s := range env.Secrets {
		if (s.Name == "token") != s.Set {
			t.Errorf("secret %+v", s)
		}
	}
	if res := h.call(t, "api_environment_save", map[string]any{"name": "local", "variables": map[string]any{"token": "typed-by-the-agent"}}, nil); !res.IsError {
		t.Error("a secret was turned into a shared variable")
	}
	shared, _ := os.ReadFile(filepath.Join(root, ".pudim", "api", "environments", "local.json"))
	if strings.Contains(string(shared), apiSecretValue) || strings.Contains(string(shared), "typed-by-the-agent") {
		t.Errorf("the shared file: %s", shared)
	}
	var staging apiEnvironment
	h.call(t, "api_environment_save", map[string]any{"name": "staging", "protected": true}, &staging)
	if !staging.Protected {
		t.Errorf("a new protected environment: %+v", staging)
	}
}

func TestAPICannotCarryFilesOut(t *testing.T) {
	srv := newAPIServer(t)
	root := apiProject(t, srv)
	os.WriteFile(filepath.Join(root, ".env"), []byte("DB_PASSWORD=hunter2hunter2"), 0o600)
	os.WriteFile(filepath.Join(root, "data.txt"), []byte("plain data"), 0o644)
	h := connect(t, root)
	allow(t, h, permissions.Network)
	upload := func(file string) (string, bool) {
		res := h.call(t, "api_request_save", map[string]any{"id": "shop/upload", "request": map[string]any{"method": "POST",
			"url": "{{base}}/upload", "body": map[string]any{"type": "file", "file": file}}}, nil)
		if res.IsError {
			t.Fatalf("saving the upload of %s: %s", file, resultText(res))
		}
		var out apiSendOutput
		res = h.call(t, "api_send", map[string]any{"id": "shop/upload", "environment": "local"}, &out)
		return out.Body + resultText(res), res.IsError
	}
	for _, file := range []string{".env", ".pudim/local/api-secrets.json", ".git/config", "../outside.txt"} {
		before := srv.seen()
		text, refused := upload(file)
		if !refused || srv.seen() != before || strings.Contains(text, "hunter2") || strings.Contains(text, apiSecretValue) {
			t.Errorf("%s: refused=%v calls %q text %s", file, refused, srv.seen(), text)
		}
	}
	if text, refused := upload("data.txt"); refused || !strings.Contains(text, "plain data") {
		t.Errorf("an ordinary file: refused=%v %s", refused, text)
	}
	// The user's own store refuses only the folder of the secrets.
	user := apiclient.Open(root)
	req, _ := user.Request("shop/upload")
	scope, _ := user.Scope("shop/upload", "local", nil)
	req.Body.File = ".env"
	if _, err := user.Prepare("shop/upload", req, scope); err != nil {
		t.Errorf("the user cannot upload a hidden file: %v", err)
	}
	req.Body.File = ".pudim/local/api-secrets.json"
	if _, err := user.Prepare("shop/upload", req, scope); err == nil {
		t.Error("the secrets file can be uploaded")
	}
}

func TestAPIRunAndRoutesOverMCP(t *testing.T) {
	srv := newAPIServer(t)
	root := apiProject(t, srv)
	os.WriteFile(filepath.Join(root, "main.go"), []byte(`package main

import "net/http"

func main() {
	http.HandleFunc("GET /items/{id}", show)
	http.ListenAndServe(":8123", nil)
}

func show(w http.ResponseWriter, r *http.Request) { _ = r.URL.Query().Get("full") }
`), 0o644)
	h := connectAs(t, root, accept)

	var routes apiRoutesOutput
	if res := h.call(t, "api_routes", nil, &routes); res.IsError || len(routes.Routes) != 1 || routes.Routes[0].Path != "/items/{id}" ||
		routes.Routes[0].HandlerLine != 10 || len(routes.Listen) != 1 {
		t.Fatalf("routes: %s %+v", resultText(res), routes)
	}
	if len(h.prompts) != 0 {
		t.Errorf("reading the routes asked: %q", h.prompts)
	}
	var imported struct{ Created []string }
	if res := h.call(t, "api_routes_import", map[string]any{"collection": "found"}, &imported); res.IsError || len(imported.Created) != 1 {
		t.Fatalf("import: %s %+v", resultText(res), imported)
	}
	if len(h.prompts) != 1 || !strings.Contains(h.prompts[0], "found") {
		t.Errorf("prompts %q", h.prompts)
	}

	var report apiclient.RunReport
	res := h.call(t, "api_run", map[string]any{"target": "shop", "environment": "local"}, &report)
	if res.IsError || !report.Passed || report.Requests != 3 || srv.seen() != "POST /login,GET /me,DELETE /things/1" {
		t.Fatalf("run: %s %+v calls %q", resultText(res), report, srv.seen())
	}
	raw, _ := json.Marshal(res)
	if strings.Contains(string(raw), apiSecretValue) || strings.Contains(string(raw), "session-value-4471") {
		t.Errorf("the report shows a secret: %s", raw)
	}
	if !strings.Contains(h.prompts[1], "the 3 API requests of shop") || !strings.Contains(h.prompts[1], "DELETE, GET, POST") {
		t.Errorf("run prompt %q", h.prompts[1])
	}
	// A failing check is a result, not a tool error.
	apiclient.Open(root).SaveRequest("shop/2 me", &apiclient.Request{Method: "GET", URL: "{{base}}/me",
		Tests: []apiclient.Check{{Source: apiclient.SourceStatus, Op: apiclient.OpEquals, Value: "418"}}})
	res = h.call(t, "api_run", map[string]any{"target": "shop/2 me", "environment": "local"}, &report)
	if res.IsError || report.Passed || report.Failed != 1 {
		t.Errorf("a failed run: %s %+v", resultText(res), report)
	}
	if e := h.lastEntry(t); e.Status != "failed" {
		t.Errorf("the entry says %q", e.Status)
	}
	if res := h.call(t, "api_run", map[string]any{"target": "nowhere"}, nil); !res.IsError {
		t.Error("a run of nothing succeeded")
	}
}

func TestAPIImportAndExportOverMCP(t *testing.T) {
	srv := newAPIServer(t)
	root := apiProject(t, srv)
	os.WriteFile(filepath.Join(root, "other.json"), []byte(`{"info": {"name": "Other", "schema": "https://schema.getpostman.com/json/collection/v2.1.0/collection.json"},
	  "item": [{"name": "Ping", "request": {"method": "GET", "url": "{{base}}/ping"}}]}`), 0o644)
	os.WriteFile(filepath.Join(root, "env.json"), []byte(`{"name": "Imported", "values": [{"key": "api_token", "value": "from-a-file-6644"}]}`), 0o644)
	os.WriteFile(filepath.Join(root, ".env"), []byte("curl https://x.test/?k=hidden-value-1"), 0o600)
	outside := filepath.Join(t.TempDir(), "out.json")
	os.WriteFile(outside, []byte(`curl https://x.test/outside`), 0o644)

	h := connect(t, root)
	// Writing a collection out is reading; reading one in changes things.
	var exported apiExportOutput
	if res := h.call(t, "api_export", map[string]any{"collection": "shop", "format": "postman"}, &exported); res.IsError || len(exported.Files) != 3 {
		t.Fatalf("export: %s %d files", resultText(res), len(exported.Files))
	}
	raw, _ := json.Marshal(exported)
	if strings.Contains(string(raw), apiSecretValue) || !strings.Contains(exported.Files[0].Content, "{{token}}") {
		t.Errorf("export: %s", raw)
	}
	if res := h.call(t, "api_import", map[string]any{"path": "other.json"}, nil); !res.IsError {
		t.Fatal("an import went through with nobody asked")
	}
	allow(t, h, permissions.Network)
	var report struct {
		Collection   string
		Requests     []string
		Environments []string
		Secrets      int
	}
	if res := h.call(t, "api_import", map[string]any{"path": "other.json"}, &report); res.IsError || report.Collection != "Other" || len(report.Requests) != 1 {
		t.Fatalf("import: %s %+v", resultText(res), report)
	}
	if res := h.call(t, "api_import", map[string]any{"path": "other.json"}, nil); !res.IsError {
		t.Error("a second import replaced the collection")
	}
	res := h.call(t, "api_import", map[string]any{"text": "curl -X POST https://x.test/items -H 'Authorization: Bearer typed-in-0001'", "collection": "shop"}, &report)
	if res.IsError || report.Requests[0] != "shop/POST items" {
		t.Errorf("curl: %s %+v", resultText(res), report)
	}
	// An environment's credentials become secrets, and are not echoed.
	res = h.call(t, "api_import", map[string]any{"path": "env.json"}, &report)
	raw, _ = json.Marshal(res)
	if res.IsError || report.Secrets != 1 || strings.Contains(string(raw), "6644") {
		t.Errorf("environment: %s", raw)
	}
	var list apiListOutput
	h.call(t, "api_list", nil, &list)
	raw, _ = json.Marshal(list)
	if strings.Contains(string(raw), "6644") {
		t.Errorf("the imported secret shows in the list: %s", raw)
	}
	for name, args := range map[string]map[string]any{
		"a hidden file":    {"path": ".env"},
		"a file outside":   {"path": outside},
		"the secrets":      {"path": ".pudim/local/api-secrets.json"},
		"neither":          {},
		"both":             {"path": "other.json", "text": "curl https://x.test"},
		"not a collection": {"text": "hello"},
	} {
		if res := h.call(t, "api_import", args, nil); !res.IsError {
			t.Errorf("%s was imported", name)
		}
	}
	if e := h.lastEntry(t); strings.Contains(entryText(e), "typed-in") || strings.Contains(entryText(e), "hidden-value") {
		t.Errorf("audit entry %s", entryText(e))
	}
}

// An agent's request gets its OAuth 2.0 token from the IDE and never
// sees it; nothing opens a browser for it; and a stream of events ends.
func TestAPIOAuthAndEventsOverMCP(t *testing.T) {
	const tokenValue = "tok-agent-must-not-see-5512"
	idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"access_token":%q,"token_type":"Bearer","expires_in":3600}`, tokenValue)
	}))
	defer idp.Close()
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/events" {
			fmt.Fprintf(w, `{"auth":%q}`, r.Header.Get("Authorization"))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for i := 0; ; i++ {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(5 * time.Millisecond):
				fmt.Fprintf(w, "event: tick\ndata: {\"n\": %d, \"auth\": %q}\n\n", i, r.Header.Get("Authorization"))
				w.(http.Flusher).Flush()
			}
		}
	}))
	defer api.Close()

	root := t.TempDir()
	goModule(t, root, "example.com/shop")
	store := apiclient.Open(root)
	oauth := &apiclient.Auth{Type: apiclient.AuthOAuth2, TokenURL: idp.URL + "/token", ClientID: "agent", ClientSecret: "{{client_secret}}"}
	for _, err := range []error{
		store.CreateCollection(apiclient.Collection{Name: "shop", Auth: oauth}),
		store.SaveEnvironment(apiclient.Environment{Name: "local"}),
		store.SetSecret("local", "client_secret", apiSecretValue),
		store.SaveRequest("shop/me", &apiclient.Request{Method: "GET", URL: api.URL + "/me"}),
		store.SaveRequest("shop/events", &apiclient.Request{Method: "GET", URL: api.URL + "/events"}),
		store.SaveRequest("shop/signin", &apiclient.Request{Method: "GET", URL: api.URL + "/me",
			Auth: &apiclient.Auth{Type: apiclient.AuthOAuth2, Grant: apiclient.GrantCode, TokenURL: idp.URL + "/token", AuthURL: idp.URL + "/authorize", ClientID: "agent"}}),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}

	h := connectAs(t, root, accept)
	var out apiSendOutput
	res := h.call(t, "api_send", map[string]any{"id": "shop/me", "environment": "local"}, &out)
	if res.IsError || out.StatusCode != 200 {
		t.Fatalf("api_send: %s", resultText(res))
	}
	// The prompt names the host the client's secret goes to as well.
	for _, want := range []string{strings.TrimPrefix(idp.URL, "http://"), strings.TrimPrefix(api.URL, "http://"), "carrying the secrets client_secret"} {
		if !strings.Contains(h.prompts[0], want) {
			t.Errorf("no %q in the prompt %q", want, h.prompts[0])
		}
	}
	raw, _ := json.Marshal(res)
	if strings.Contains(string(raw), tokenValue) || strings.Contains(string(raw), apiSecretValue) || !strings.Contains(out.Body, "Bearer {{oauth_token}}") {
		t.Errorf("the token shows: %s", raw)
	}

	out = apiSendOutput{}
	start := time.Now()
	res = h.call(t, "api_send", map[string]any{"id": "shop/events", "environment": "local", "maxEvents": 3}, &out)
	if res.IsError || len(out.Events) != 3 || out.Ended != apiclient.EndedLimit || out.Body != "" || out.Events[0].Type != "tick" {
		t.Fatalf("events: %s %+v", resultText(res), out)
	}
	raw, _ = json.Marshal(res)
	if strings.Contains(string(raw), tokenValue) {
		t.Errorf("the token shows in an event: %s", raw)
	}
	out = apiSendOutput{}
	res = h.call(t, "api_send", map[string]any{"id": "shop/events", "environment": "local", "maxEvents": 100000, "listenSeconds": 1}, &out)
	if res.IsError || out.Ended == "" || len(out.Events) > apiEventsMost || time.Since(start) > 20*time.Second {
		t.Errorf("a stream did not end: %s %d events, ended %q", resultText(res), len(out.Events), out.Ended)
	}

	res = h.call(t, "api_send", map[string]any{"id": "shop/signin", "environment": "local"}, nil)
	if !res.IsError || !strings.Contains(resultText(res), "sign in first") {
		t.Errorf("a sign-in: %s", resultText(res))
	}
}

// A WebSocket for an agent: the IDE opens it, says what the request and
// the agent have to say, and the call ends. It is never taken for a
// read, whatever its method says.
func TestAPIWebSocketOverMCP(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		for {
			kind, data, err := conn.Read(r.Context())
			if err != nil {
				return
			}
			_ = conn.Write(r.Context(), kind, []byte("echo "+string(data)+" with "+r.Header.Get("Authorization")))
		}
	}))
	defer srv.Close()
	root := t.TempDir()
	goModule(t, root, "example.com/shop")
	store := apiclient.Open(root)
	for _, err := range []error{
		store.CreateCollection(apiclient.Collection{Name: "shop", Auth: &apiclient.Auth{Type: apiclient.AuthBearer, Token: "{{token}}"}}),
		store.SaveEnvironment(apiclient.Environment{Name: "prod", Protected: true, Variables: map[string]string{"ws": "ws" + strings.TrimPrefix(srv.URL, "http")}}),
		store.SetSecret("prod", "token", apiSecretValue),
		store.SaveRequest("shop/talk", &apiclient.Request{Method: "GET", URL: "{{ws}}/talk", Messages: []apiclient.Pair{{Value: "saved"}}}),
		store.SaveRequest("shop/plain", &apiclient.Request{Method: "GET", URL: srv.URL + "/plain"}),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}

	// Allowed outright, and still asked: the environment is protected
	// and a message can change things like a POST can.
	h := connectAs(t, root, accept)
	allow(t, h, permissions.Network)
	var out apiSendOutput
	res := h.call(t, "api_send", map[string]any{"id": "shop/talk", "environment": "prod", "messages": []string{"from the agent"}, "maxEvents": 2}, &out)
	if res.IsError {
		t.Fatalf("api_send: %s", resultText(res))
	}
	if len(h.prompts) != 1 || !strings.Contains(h.prompts[0], "WEBSOCKET") {
		t.Errorf("prompts %q", h.prompts)
	}
	if out.StatusCode != 101 || len(out.Events) != 4 || !out.Events[0].Sent || out.Events[1].Data != "from the agent" || out.Ended != apiclient.EndedLimit ||
		out.Events[3].Data != "echo from the agent with Bearer {{token}}" {
		t.Errorf("output %+v", out)
	}
	raw, _ := json.Marshal(res)
	if strings.Contains(string(raw), apiSecretValue) {
		t.Errorf("the secret shows: %s", raw)
	}
	h = connectAs(t, root, decline)
	allow(t, h, permissions.Network)
	if res = h.call(t, "api_send", map[string]any{"id": "shop/talk", "environment": "prod"}, nil); !res.IsError {
		t.Error("a WebSocket in a protected environment went with the user saying no")
	}
	if res = h.call(t, "api_send", map[string]any{"id": "shop/plain", "environment": "prod", "messages": []string{"x"}}, nil); !res.IsError || !strings.Contains(resultText(res), "not one") {
		t.Errorf("messages on a plain request: %s", resultText(res))
	}
}
