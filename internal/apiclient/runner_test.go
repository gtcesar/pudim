package apiclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func response(status int, header http.Header, body string) *Response {
	if header == nil {
		header = http.Header{}
	}
	return &Response{StatusCode: status, Status: fmt.Sprintf("%d %s", status, http.StatusText(status)),
		Header: header, Body: []byte(body), Size: int64(len(body)), Duration: 42 * time.Millisecond}
}

func TestJSONPath(t *testing.T) {
	var doc any
	json.Unmarshal([]byte(`{"data":{"items":[{"name":"a"},{"name":"b"}],"odd.key":[10,20]},"n":null,"list":[]}`), &doc)
	cases := []struct {
		path, want string
		found      bool
	}{
		{"data.items[0].name", "a", true},
		{"$.data.items[1].name", "b", true},
		{"data.items[-1].name", "b", true},
		{"data.items.length", "2", true},
		{`data["odd.key"][1]`, "20", true},
		{"n", "null", true},
		{"list", "[]", true},
		{"", `{"data"`, true},
		{"data.items[2]", "", false},
		{"data.nothing.deeper", "", false},
		{"data.items.name", "", false},
	}
	for _, c := range cases {
		v, found, err := jsonAt(doc, c.path)
		if err != nil || found != c.found {
			t.Errorf("%q: found=%v err=%v", c.path, found, err)
			continue
		}
		if got := jsonText(v); found && !strings.HasPrefix(got, c.want) {
			t.Errorf("%q = %s, want %s", c.path, got, c.want)
		}
	}
	for _, bad := range []string{"data.", "data[", "data[x]"} {
		if _, _, err := jsonAt(doc, bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

func TestChecks(t *testing.T) {
	s, root := newStore(t)
	os.WriteFile(filepath.Join(root, "user.schema.json"), []byte(`{"type":"object","required":["id","name"],
		"properties":{"id":{"type":"integer"},"name":{"type":"string"}}}`), 0o644)
	res := response(201, http.Header{"Content-Type": {"application/json"}, "X-Request-Id": {"r-1"}},
		`{"id":10000000000000001,"name":"Ana","price":1.50,"tags":["a","b"],"user":{"id":7,"name":"Ana"}}`)
	sc, _ := s.Scope("shop/a", "", map[string]string{"who": "Ana"})

	pass := []Check{
		{Source: SourceStatus, Op: OpEquals, Value: "201"},
		{Source: SourceStatus, Op: OpLess, Value: "300"},
		{Source: SourceTime, Op: OpLess, Value: "100"},
		{Source: SourceSize, Op: OpGreater, Value: "10"},
		{Source: SourceHeader, Target: "content-type", Op: OpContains, Value: "json"},
		{Source: SourceHeader, Target: "X-Missing", Op: OpNotExists},
		{Source: SourceBody, Op: OpMatches, Value: `"name":"A\w+"`},
		{Source: SourceJSON, Target: "name", Op: OpEquals, Value: "{{who}}"},
		{Source: SourceJSON, Target: "id", Op: OpEquals, Value: "10000000000000001"}, // no float rounding
		{Source: SourceJSON, Target: "price", Op: OpEquals, Value: "1.50"},
		{Source: SourceJSON, Target: "tags.length", Op: OpEquals, Value: "2"},
		{Source: SourceJSON, Target: "tags", Op: OpEquals, Value: `["a","b"]`},
		{Source: SourceJSON, Target: "user", Op: OpSchema, Value: "user.schema.json"},
		{Source: SourceJSON, Op: OpSchema, Value: "user.schema.json"},
		{Source: SourceJSON, Target: "nope", Op: OpEquals, Value: "x", Disabled: true},
	}
	results := s.Check(&Request{Tests: pass}, res, sc)
	if len(results) != len(pass)-1 {
		t.Fatalf("%d results for %d checks", len(results), len(pass))
	}
	for _, r := range results {
		if !r.Passed {
			t.Errorf("should pass: %s: %s", r.Name, r.Message)
		}
	}

	failing := []Check{
		{Source: SourceStatus, Op: OpEquals, Value: "200"},
		{Source: SourceJSON, Target: "name", Op: OpEquals, Value: "Bia"},
		{Source: SourceJSON, Target: "nope", Op: OpExists},
		{Source: SourceJSON, Target: "name", Op: OpNotExists},
		{Source: SourceJSON, Target: "name", Op: OpLess, Value: "3"},
		{Source: SourceHeader, Target: "X-Request-Id", Op: OpNotContains, Value: "r-"},
		{Source: SourceBody, Op: OpMatches, Value: "("},
		{Source: SourceJSON, Target: "tags", Op: OpSchema, Value: "user.schema.json"},
		{Source: SourceJSON, Op: OpSchema, Value: "../outside.json"},
		{Source: "cookie", Op: OpEquals},
		{Source: SourceStatus, Op: "roughly"},
	}
	for i, r := range s.Check(&Request{Tests: failing}, res, sc) {
		if r.Passed || r.Message == "" {
			t.Errorf("should fail with a reason: %+v (%+v)", r, failing[i])
		}
	}

	// A request with no check on the status is expected to answer
	// below 400.
	only := s.Check(&Request{}, response(500, nil, "boom"), nil)
	if len(only) != 1 || only[0].Passed || !only[0].Implied {
		t.Errorf("implied status check: %+v", only)
	}
	if r := s.Check(&Request{}, response(204, nil, ""), nil); !Passed(r) {
		t.Errorf("204 with no checks: %+v", r)
	}
	// One that says it expects an error is taken at its word.
	expects404 := &Request{Tests: []Check{{Source: SourceStatus, Op: OpEquals, Value: "404"}}}
	if r := s.Check(expects404, response(404, nil, ""), nil); len(r) != 1 || !Passed(r) {
		t.Errorf("an expected 404: %+v", r)
	}

	// A secret in a failing message is hidden.
	s.SaveEnvironment(Environment{Name: "e"})
	s.SetSecret("e", "token", "tok-secret-1234")
	sc, _ = s.Scope("shop/a", "e", nil)
	leak := s.Check(&Request{Tests: []Check{{Source: SourceBody, Op: OpEquals, Value: "{{token}}"}}},
		response(200, nil, "the token is tok-secret-1234"), sc)
	if text := fmt.Sprint(leak); strings.Contains(text, "tok-secret-1234") {
		t.Errorf("a result shows the secret: %s", text)
	}

	// Checks that make no sense are refused when the request is saved.
	if err := s.SaveRequest("shop/bad", &Request{Method: "GET", Tests: []Check{{Source: SourceHeader, Op: OpExists}}}); err == nil {
		t.Error("a header check with no header was saved")
	}
	if err := s.SaveRequest("shop/bad", &Request{Method: "GET", Extract: []Extract{{Variable: "a b", Source: SourceBody}}}); err == nil {
		t.Error("an extraction into an invalid name was saved")
	}
}

func TestExtracted(t *testing.T) {
	res := response(200, http.Header{"Location": {"/users/9"}}, `{"token":"abc","user":{"id":9}}`)
	values, problems := Extracted(&Request{Extract: []Extract{
		{Variable: "token", Source: SourceJSON, Target: "token"},
		{Variable: "user_id", Source: SourceJSON, Target: "user.id"},
		{Variable: "where", Source: SourceHeader, Target: "location"},
		{Variable: "code", Source: SourceStatus},
		{Variable: "gone", Source: SourceJSON, Target: "nothing"},
		{Variable: "off", Source: SourceStatus, Disabled: true},
	}}, res)
	want := map[string]string{"token": "abc", "user_id": "9", "where": "/users/9", "code": "200"}
	if fmt.Sprint(values) != fmt.Sprint(want) {
		t.Errorf("values %v", values)
	}
	if len(problems) != 1 || !strings.Contains(problems[0], "gone") {
		t.Errorf("problems %v", problems)
	}
}

// shopServer is a small API with a login: everything but /login needs
// the token it hands out.
func shopServer(t *testing.T) (*httptest.Server, *[]string) {
	t.Helper()
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/login":
			fmt.Fprint(w, `{"token":"session-token-777"}`)
		case r.Header.Get("Authorization") != "Bearer session-token-777":
			w.WriteHeader(401)
			fmt.Fprint(w, `{"error":"no token"}`)
		case r.Method == "POST":
			w.WriteHeader(201)
			fmt.Fprint(w, `{"id":5}`)
		case r.URL.Path == "/users/5":
			fmt.Fprint(w, `{"id":5,"name":"Ana"}`)
		default:
			w.WriteHeader(404)
			fmt.Fprint(w, `{"error":"not found"}`)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

func TestRun(t *testing.T) {
	srv, calls := shopServer(t)
	s, root := newStore(t)
	s.SaveEnvironment(Environment{Name: "local", Variables: map[string]string{"base": srv.URL}})
	s.SaveEnvironment(Environment{Name: "prod", Protected: true, Variables: map[string]string{"base": srv.URL}})
	c, _ := s.Collection("shop")
	c.Auth = &Auth{Type: AuthBearer, Token: "{{token}}"}
	s.SaveCollection(c)
	// Folders run first and by name, so the login goes in "1 auth".
	save := func(id string, r *Request) {
		t.Helper()
		if err := s.SaveRequest(id, r); err != nil {
			t.Fatal(err)
		}
	}
	save("shop/1 auth/login", &Request{Method: "POST", URL: "{{base}}/login", Auth: &Auth{Type: AuthNone},
		Tests:   []Check{{Source: SourceStatus, Op: OpEquals, Value: "200"}},
		Extract: []Extract{{Variable: "token", Source: SourceJSON, Target: "token"}}})
	save("shop/2 users/1 create", &Request{Method: "POST", URL: "{{base}}/users",
		Tests:   []Check{{Source: SourceStatus, Op: OpEquals, Value: "201"}},
		Extract: []Extract{{Variable: "user_id", Source: SourceJSON, Target: "id"}}})
	save("shop/2 users/2 read", &Request{Method: "GET", URL: "{{base}}/users/{{user_id}}",
		Tests: []Check{{Source: SourceJSON, Target: "name", Op: OpEquals, Value: "Ana"},
			{Source: SourceJSON, Target: "id", Op: OpEquals, Value: "{{user_id}}"}}})

	var seen []string
	report, err := s.Run(context.Background(), "shop", RunOptions{Environment: "local"}, func(i RunItem) { seen = append(seen, i.ID) })
	if err != nil {
		t.Fatal(err)
	}
	if !report.Passed || report.Requests != 3 || report.Failed != 0 || report.ChecksPassed != 5 || report.ChecksFailed != 0 {
		t.Errorf("report %+v", report)
	}
	if strings.Join(*calls, ",") != "POST /login,POST /users,GET /users/5" {
		t.Errorf("calls %v", *calls)
	}
	if strings.Join(seen, ",") != "shop/1 auth/login,shop/2 users/1 create,shop/2 users/2 read" {
		t.Errorf("progress %v", seen)
	}
	if set := report.Items[0].Set; len(set) != 1 || set[0] != "token" {
		t.Errorf("the login set %v", set)
	}
	// The token the login answered is nowhere in what a run leaves.
	out, _ := json.Marshal(report)
	history, _ := os.ReadFile(filepath.Join(root, ".pudim", "local", "api-history.jsonl"))
	if strings.Contains(string(out)+string(history), "session-token-777") {
		t.Error("the extracted token is in the report or the history")
	}
	if h, _ := s.History(0); len(h) != 3 {
		t.Errorf("history has %d entries", len(h))
	}

	// A folder and a single request are targets too. Alone, the read
	// has no token and no id: it fails as undefined, and nothing leaves.
	*calls = nil
	report, err = s.Run(context.Background(), "shop/2 users/2 read", RunOptions{Environment: "local"}, nil)
	if err != nil || report.Passed || report.Requests != 1 || !strings.Contains(report.Items[0].Error, "undefined variables") || len(*calls) != 0 {
		t.Errorf("a request alone: %+v %v calls=%v", report, err, *calls)
	}

	// A failure: with a wrong check on the login, stop there or go on.
	save("shop/1 auth/login", &Request{Method: "POST", URL: "{{base}}/login", Auth: &Auth{Type: AuthNone},
		Tests: []Check{{Source: SourceStatus, Op: OpEquals, Value: "204"}}})
	report, _ = s.Run(context.Background(), "shop", RunOptions{Environment: "local", StopOnFailure: true}, nil)
	if report.Passed || !report.Stopped || report.Requests != 1 || report.Failed != 1 || report.ChecksFailed != 1 {
		t.Errorf("stop on failure: %+v", report)
	}
	report, _ = s.Run(context.Background(), "shop", RunOptions{Environment: "local"}, nil)
	if report.Passed || report.Stopped || report.Requests != 3 || report.Failed != 3 {
		t.Errorf("going on after a failure: %+v", report)
	}
	junit, err := report.JUnit()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`<testsuite name="shop" tests="3" failures="3"`, `<testcase name="login" classname="shop.1 auth"`,
		`status equals 204: got 200`, `<failure message="undefined variables: token"`} {
		if !strings.Contains(string(junit), want) {
			t.Errorf("the JUnit report lacks %q:\n%s", want, junit)
		}
	}

	// A protected environment refuses the whole run before sending.
	*calls = nil
	_, err = s.Run(context.Background(), "shop", RunOptions{Environment: "prod"}, nil)
	if !errors.Is(err, ErrProtected) || len(*calls) != 0 {
		t.Errorf("protected: %v calls=%v", err, *calls)
	}
	if _, err = s.Run(context.Background(), "shop", RunOptions{Environment: "prod", AllowWrites: true}, nil); err != nil {
		t.Errorf("protected, allowed: %v", err)
	}

	// Cancelled before it starts: nothing is sent.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	*calls = nil
	report, _ = s.Run(ctx, "shop", RunOptions{Environment: "local"}, nil)
	if !report.Stopped || report.Passed || len(*calls) != 0 {
		t.Errorf("cancelled: %+v calls=%v", report, *calls)
	}

	if _, err := s.Run(context.Background(), "nowhere", RunOptions{}, nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown target: %v", err)
	}
}
