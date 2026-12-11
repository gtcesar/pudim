package apiclient

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// oauthServer is a token endpoint, an authorization endpoint and an API
// that only takes the tokens it gave.
type oauthServer struct {
	*httptest.Server
	asked, refreshed atomic.Int32
	lastForm         url.Values
	lastBasic        string
	lifetime         int
}

func newOAuthServer(t *testing.T) *oauthServer {
	o := &oauthServer{lifetime: 3600}
	mux := http.NewServeMux()
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		o.lastForm = r.PostForm
		id, secret, _ := r.BasicAuth()
		o.lastBasic = id + ":" + secret
		secret, _ = url.QueryUnescape(secret) // as RFC 6749 has a server do
		w.Header().Set("Content-Type", "application/json")
		switch r.PostForm.Get("grant_type") {
		case "refresh_token":
			if r.PostForm.Get("refresh_token") != "refresh-1" {
				w.WriteHeader(400)
				fmt.Fprint(w, `{"error":"invalid_grant"}`)
				return
			}
			o.refreshed.Add(1)
			fmt.Fprintf(w, `{"access_token":"tok-refreshed-%d","token_type":"Bearer","expires_in":%d}`, o.refreshed.Load(), o.lifetime)
		case "client_credentials", "password":
			if secret != "s3cret&more" && r.PostForm.Get("client_secret") != "s3cret&more" {
				w.WriteHeader(401)
				fmt.Fprint(w, `{"error":"invalid_client","error_description":"who are you","debug":"s3cret&more"}`)
				return
			}
			n := o.asked.Add(1)
			fmt.Fprintf(w, `{"access_token":"tok-asked-%d","token_type":"bearer","expires_in":"%d","refresh_token":"refresh-1"}`, n, o.lifetime)
		case "authorization_code":
			if r.PostForm.Get("code") != "the-code" || len(r.PostForm.Get("code_verifier")) < 43 {
				w.WriteHeader(400)
				fmt.Fprint(w, `{"error":"invalid_grant"}`)
				return
			}
			o.asked.Add(1)
			fmt.Fprint(w, `{"access_token":"tok-from-code","token_type":"Bearer"}`)
		}
	})
	mux.HandleFunc("/api", func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer tok-") {
			w.WriteHeader(401)
			return
		}
		fmt.Fprintf(w, `{"with":%q}`, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	})
	o.Server = httptest.NewServer(mux)
	t.Cleanup(o.Close)
	return o
}

func TestOAuthClientCredentials(t *testing.T) {
	s, root := newStore(t)
	o := newOAuthServer(t)
	if err := s.SaveCollection(Collection{Name: "shop", Auth: &Auth{Type: AuthOAuth2, TokenURL: "{{base}}/token",
		ClientID: "the app", ClientSecret: "{{client_secret}}", Scope: "read write"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveEnvironment(Environment{Name: "dev", Variables: map[string]string{"base": o.URL}}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSecret("dev", "client_secret", "s3cret&more"); err != nil {
		t.Fatal(err)
	}
	req := &Request{Method: "GET", URL: "{{base}}/api"}
	if err := s.SaveRequest("shop/get", req); err != nil {
		t.Fatal(err)
	}
	sender, _ := s.NewSender()
	ctx := context.Background()
	send := func(opt AuthorizeOptions) (*TokenInfo, string) {
		t.Helper()
		sc, err := s.Scope("shop/get", "dev", nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Prepare("shop/get", req, sc); err != ErrNoToken {
			t.Fatalf("prepared without a token: %v", err)
		}
		info, err := s.Authorize(ctx, sender, "shop/get", req, sc, opt)
		if err != nil {
			t.Fatal(err)
		}
		p, err := s.Prepare("shop/get", req, sc)
		if err != nil {
			t.Fatal(err)
		}
		res, err := sender.Send(ctx, p)
		if err != nil || res.StatusCode != 200 {
			t.Fatalf("%v %+v", err, res)
		}
		if shown := sc.Redact(string(res.Body)); strings.Contains(shown, "tok-") {
			t.Errorf("the token shows: %s", shown)
		}
		return info, string(res.Body)
	}

	info, body := send(AuthorizeOptions{})
	if info.From != "asked" || !strings.Contains(body, "tok-asked-1") || info.Expires.IsZero() {
		t.Errorf("%+v %s", info, body)
	}
	// The client's name and secret go form-encoded inside Basic.
	if o.lastBasic != "the+app:s3cret%26more" || o.lastForm.Get("scope") != "read write" || o.lastForm.Get("client_secret") != "" {
		t.Errorf("basic %q form %v", o.lastBasic, o.lastForm)
	}
	if info, body = send(AuthorizeOptions{}); info.From != "remembered" || !strings.Contains(body, "tok-asked-1") || o.asked.Load() != 1 {
		t.Errorf("%+v %s", info, body)
	}

	// On this machine only, private, and nowhere in the shared files.
	local := filepath.Join(root, ".pudim", "local", tokensFile)
	st, err := os.Stat(local)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("%v %v", err, st)
	}
	_ = filepath.WalkDir(filepath.Join(root, ".pudim", "api"), func(path string, d os.DirEntry, _ error) error {
		if data, err := os.ReadFile(path); err == nil && strings.Contains(string(data), "tok-") {
			t.Errorf("a token in %s", path)
		}
		return nil
	})

	// An expired token is refreshed, and a refused refresh asks anew.
	expire := func(refresh string) {
		all, _ := s.loadTokens()
		for k, v := range all {
			v.Expires, v.Refresh = time.Now().Add(10*time.Second), refresh
			all[k] = v
		}
		if err := s.saveTokens(all); err != nil {
			t.Fatal(err)
		}
	}
	expire("refresh-1")
	if info, body = send(AuthorizeOptions{}); info.From != "refreshed" || !strings.Contains(body, "tok-refreshed-1") {
		t.Errorf("%+v %s", info, body)
	}
	expire("refresh-gone")
	if info, body = send(AuthorizeOptions{}); info.From != "asked" || !strings.Contains(body, "tok-asked-2") {
		t.Errorf("%+v %s", info, body)
	}
	if info, _ = send(AuthorizeOptions{Fresh: true}); info.From == "remembered" {
		t.Errorf("fresh gave %+v", info)
	}

	// A refusal names the standard's fields and nothing else of the body.
	if err := s.SetSecret("dev", "client_secret", "wrong-secret"); err != nil {
		t.Fatal(err)
	}
	sc, _ := s.Scope("shop/get", "dev", nil)
	_, err = s.Authorize(ctx, sender, "shop/get", req, sc, AuthorizeOptions{})
	if err == nil || !strings.Contains(err.Error(), "invalid_client: who are you") || strings.Contains(err.Error(), "s3cret") || strings.Contains(err.Error(), "wrong-secret") {
		t.Errorf("refusal: %v", err)
	}

	if use, err := s.Use("shop/get", "dev"); err != nil || use.TokenHost != strings.TrimPrefix(o.URL, "http://") || use.Host != use.TokenHost ||
		strings.Join(use.Secrets, ",") != "client_secret" {
		t.Errorf("use %+v %v", use, err)
	}
	if n, err := s.ForgetTokens(); err != nil || n == 0 {
		t.Errorf("forgot %d %v", n, err)
	}
	if all, _ := s.loadTokens(); len(all) != 0 {
		t.Errorf("still %d", len(all))
	}

	// A run asks for the token itself.
	if err := s.SetSecret("dev", "client_secret", "s3cret&more"); err != nil {
		t.Fatal(err)
	}
	report, err := s.Run(ctx, "shop", RunOptions{Environment: "dev"}, nil)
	if err != nil || !report.Passed || report.Items[0].StatusCode != 200 {
		t.Errorf("run %+v %v", report, err)
	}
}

func TestOAuthSignIn(t *testing.T) {
	s, _ := newStore(t)
	o := newOAuthServer(t)
	auth := &Auth{Type: AuthOAuth2, Grant: GrantCode, TokenURL: o.URL + "/token", AuthURL: o.URL + "/authorize?tenant=x", ClientID: "public", Scope: "openid"}
	if err := s.CreateCollection(Collection{Name: "c"}); err != nil {
		t.Fatal(err)
	}
	req := &Request{Method: "GET", URL: o.URL + "/api", Auth: auth}
	sender, _ := s.NewSender()
	ctx := context.Background()
	sc, _ := s.Scope("c/r", "", nil)
	if _, err := s.Authorize(ctx, sender, "c/r", req, sc, AuthorizeOptions{}); err != ErrSignIn {
		t.Fatalf("without a browser: %v", err)
	}

	// The browser: goes where it is sent and comes back as the
	// authorization server would send it.
	var sent url.Values
	browser := func(answer func(redirect, state string) string) func(string) error {
		return func(address string) error {
			u, err := url.Parse(address)
			if err != nil {
				return err
			}
			sent = u.Query()
			go func() {
				// A stranger on the machine first, without the state.
				if res, err := http.Get(sent.Get("redirect_uri") + "?code=stolen&state=guess"); err == nil {
					res.Body.Close()
				}
				res, err := http.Get(answer(sent.Get("redirect_uri"), sent.Get("state")))
				if err == nil {
					page, _ := io.ReadAll(res.Body)
					res.Body.Close()
					if strings.Contains(string(page), "the-code") || strings.Contains(string(page), "<script") {
						t.Errorf("the page echoes the address: %s", page)
					}
				}
			}()
			return nil
		}
	}
	info, err := s.Authorize(ctx, sender, "c/r", req, sc, AuthorizeOptions{Open: browser(func(redirect, state string) string {
		return redirect + "?code=the-code&state=" + state
	})})
	if err != nil || info.From != "asked" {
		t.Fatalf("%+v %v", info, err)
	}
	if sent.Get("tenant") != "x" || sent.Get("response_type") != "code" || sent.Get("client_id") != "public" || sent.Get("code_challenge_method") != "S256" ||
		sent.Get("scope") != "openid" || !strings.HasPrefix(sent.Get("redirect_uri"), "http://127.0.0.1:") {
		t.Errorf("sent %v", sent)
	}
	// A client without a secret names itself in the body.
	if o.lastForm.Get("client_id") != "public" || o.lastForm.Get("redirect_uri") != sent.Get("redirect_uri") || o.lastBasic != ":" {
		t.Errorf("form %v basic %q", o.lastForm, o.lastBasic)
	}
	p, err := s.Prepare("c/r", req, sc)
	if err != nil || p.Header.Get("Authorization") != "Bearer tok-from-code" {
		t.Fatalf("%v %v", p, err)
	}

	sc, _ = s.Scope("c/r", "", nil)
	_, err = s.Authorize(ctx, sender, "c/r", req, sc, AuthorizeOptions{Fresh: true, Open: browser(func(redirect, state string) string {
		return redirect + "?error=access_denied&error_description=no+thanks&state=" + state
	})})
	if err == nil || !strings.Contains(err.Error(), "access_denied no thanks") {
		t.Errorf("refused sign-in: %v", err)
	}

	for _, bad := range []string{"https://example.com/cb", "http://127.0.0.1/cb", "http://10.0.0.1:9000/cb"} {
		a := *auth
		a.RedirectURL = bad
		if _, err := s.Authorize(ctx, sender, "c/r", &Request{Method: "GET", URL: o.URL, Auth: &a}, sc, AuthorizeOptions{Fresh: true, Open: func(string) error { return nil }}); err == nil || !strings.Contains(err.Error(), "redirect") {
			t.Errorf("%s: %v", bad, err)
		}
	}
	if err := (&Auth{Type: AuthOAuth2, Grant: "implicit"}).validate(); err == nil {
		t.Error("an unknown grant passed")
	}
}

func TestGraphQL(t *testing.T) {
	s, _ := newStore(t)
	var got map[string]any
	answer := `{"data":{"item":{"id":7}}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = nil
		_ = json.NewDecoder(r.Body).Decode(&got)
		got["type"] = r.Header.Get("Content-Type")
		fmt.Fprint(w, answer)
	}))
	defer srv.Close()
	if err := s.CreateCollection(Collection{Name: "g", Variables: map[string]string{"id": "7"}}); err != nil {
		t.Fatal(err)
	}
	req := &Request{Method: "POST", URL: srv.URL, Body: &Body{Type: BodyGraphQL,
		Text: "query Item($id: ID!) {\n  item(id: $id) { id }\n}", Variables: `{"id": {{id}}, "big": 12345678901234567890}`, Operation: "Item"}}
	if err := s.SaveRequest("g/item", req); err != nil {
		t.Fatal(err)
	}
	back, err := s.Request("g/item")
	if err != nil || back.Body.Variables != req.Body.Variables || back.Body.Operation != "Item" {
		t.Fatalf("%+v %v", back.Body, err)
	}
	sc, _ := s.Scope("g/item", "", nil)
	p, err := s.Prepare("g/item", req, sc)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(p.Body), `"big":12345678901234567890`) || strings.Contains(string(p.Body), `>`) {
		t.Errorf("body %s", p.Body)
	}
	sender, _ := s.NewSender()
	res, err := sender.Send(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	vars, _ := got["variables"].(map[string]any)
	if got["type"] != "application/json" || got["operationName"] != "Item" || !strings.Contains(got["query"].(string), "item(id: $id)") || vars["id"] != float64(7) {
		t.Errorf("sent %v", got)
	}
	checks := s.Check(req, res, sc)
	if len(checks) != 2 || !Passed(checks) || checks[1].Name != "no GraphQL errors" {
		t.Errorf("checks %+v", checks)
	}

	// A failed query answers 200: the status alone would pass it.
	answer = `{"errors":[{"message":"Cannot query field \"nope\""},{"message":"another"}],"data":null}`
	res, _ = sender.Send(context.Background(), p)
	checks = s.Check(req, res, sc)
	if Passed(checks) || !strings.Contains(checks[1].Message, "Cannot query field") || !strings.Contains(checks[1].Message, "1 more") {
		t.Errorf("checks %+v", checks)
	}
	// Unless the request says what it expects of the errors itself.
	req.Tests = []Check{{Source: SourceJSON, Target: "errors[0].message", Op: OpContains, Value: "nope"}}
	if checks = s.Check(req, res, sc); len(checks) != 2 || !Passed(checks) {
		t.Errorf("checks %+v", checks)
	}

	req.Body.Variables = `[1]`
	if _, err := s.Prepare("g/item", req, sc); err == nil || !strings.Contains(err.Error(), "JSON object") {
		t.Errorf("variables: %v", err)
	}
	req.Body.Variables = ""
	if err := s.SaveRequest("g/item", req); err != nil {
		t.Fatal(err)
	}
	for _, lang := range Langs {
		code, err := s.Code(lang, "g/item", "")
		if err != nil || !strings.Contains(code, "item(id: $id)") {
			t.Errorf("%s: %v\n%s", lang, err, code)
		}
	}
}

func TestEventStream(t *testing.T) {
	s, _ := newStore(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/plain" {
			fmt.Fprint(w, "data: not a stream\n\n")
			return
		}
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		flush := func() { w.(http.Flusher).Flush() }
		fmt.Fprint(w, ": hello\r\n\r\nretry: 100\nid: 1\ndata: {\"n\": 1,\ndata:  \"of\": 3}\n\n")
		flush()
		fmt.Fprint(w, "event: tick\ndata:{\"n\": 2}\n\n")
		flush()
		if r.URL.Path == "/forever" {
			for i := 3; ; i++ {
				select {
				case <-r.Context().Done():
					return
				case <-time.After(20 * time.Millisecond):
					fmt.Fprintf(w, "data: {\"n\": %d}\n\n", i)
					flush()
				}
			}
		}
		fmt.Fprint(w, "event: done\ndata: {\"n\": 3}\n\ndata: cut off")
	}))
	defer srv.Close()
	if err := s.CreateCollection(Collection{Name: "e"}); err != nil {
		t.Fatal(err)
	}
	sender, _ := s.NewSender()
	sc, _ := s.Scope("e/r", "", nil)
	listen := func(path string, opt StreamOptions, ctx context.Context) (*Request, *Response) {
		t.Helper()
		req := &Request{Method: "GET", URL: srv.URL + path, TimeoutSeconds: 5}
		p, err := s.Prepare("e/r", req, sc)
		if err != nil {
			t.Fatal(err)
		}
		res, err := sender.SendStream(ctx, p, opt)
		if err != nil {
			t.Fatal(err)
		}
		return req, res
	}
	ctx := context.Background()

	var live []string
	req, res := listen("/three", StreamOptions{OnEvent: func(e Event) { live = append(live, e.Type) }}, ctx)
	if res.Ended != EndedClosed || len(res.Events) != 3 || strings.Join(live, ",") != "message,tick,done" {
		t.Fatalf("%s %+v", res.Ended, res.Events)
	}
	first := res.Events[0]
	if first.ID != "1" || first.Data != "{\"n\": 1,\n \"of\": 3}" || res.Events[1].ID != "1" || res.Events[1].Data != `{"n": 2}` {
		t.Errorf("%+v", res.Events)
	}
	if !strings.Contains(string(res.Body), ": hello") || !strings.Contains(string(res.Body), "cut off") {
		t.Errorf("raw %q", res.Body)
	}
	// A check on JSON reads the last event.
	req.Tests = []Check{{Source: SourceJSON, Target: "n", Op: OpEquals, Value: "3"}, {Source: SourceBody, Op: OpContains, Value: "event: tick"}}
	if checks := s.Check(req, res, sc); !Passed(checks) {
		t.Errorf("%+v", checks)
	}

	if _, res = listen("/forever", StreamOptions{MaxEvents: 4}, ctx); res.Ended != EndedLimit || len(res.Events) != 4 {
		t.Errorf("%s %d", res.Ended, len(res.Events))
	}
	start := time.Now()
	if _, res = listen("/forever", StreamOptions{Listen: 150 * time.Millisecond}, ctx); res.Ended != EndedTime || len(res.Events) < 3 || time.Since(start) > 2*time.Second {
		t.Errorf("%s %d %s", res.Ended, len(res.Events), time.Since(start))
	}
	stop, cancel := context.WithCancel(ctx)
	n := 0
	_, res = listen("/forever", StreamOptions{OnEvent: func(Event) {
		if n++; n == 3 {
			cancel()
		}
	}}, stop)
	if res.Ended != EndedCancelled || len(res.Events) < 3 {
		t.Errorf("%s %d", res.Ended, len(res.Events))
	}
	if _, res = listen("/plain", StreamOptions{}, ctx); len(res.Events) != 0 || res.Ended != "" || string(res.Body) != "data: not a stream\n\n" {
		t.Errorf("%+v", res)
	}
}

func TestWebSocket(t *testing.T) {
	s, _ := newStore(t)
	var asked http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/no" {
			http.Error(w, "not for you", http.StatusForbidden)
			return
		}
		asked = r.Header.Clone()
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"v2"}})
		if err != nil {
			return
		}
		defer conn.CloseNow()
		ctx := r.Context()
		_ = conn.Write(ctx, websocket.MessageText, []byte(`{"hello": true}`))
		for {
			kind, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			switch string(data) {
			case "bye":
				conn.Close(websocket.StatusCode(4001), "as asked")
				return
			case "bytes":
				_ = conn.Write(ctx, websocket.MessageBinary, []byte{0, 1, 0xff})
			default:
				_ = conn.Write(ctx, kind, []byte(`{"echo": `+string(data)+`}`))
			}
		}
	}))
	defer srv.Close()
	base := "ws" + strings.TrimPrefix(srv.URL, "http")
	if err := s.SaveCollection(Collection{Name: "shop", Variables: map[string]string{"ws": base, "n": "7"},
		Auth: &Auth{Type: AuthBearer, Token: "tok-ws"}}); err != nil {
		t.Fatal(err)
	}
	sender, _ := s.NewSender()
	ctx := context.Background()
	talk := func(req *Request, opt func(*StreamOptions)) (*Prepared, *Response, *Scope) {
		t.Helper()
		if err := s.SaveRequest("shop/talk", req); err != nil {
			t.Fatal(err)
		}
		sc, _ := s.Scope("shop/talk", "", nil)
		p, err := s.Prepare("shop/talk", req, sc)
		if err != nil {
			t.Fatal(err)
		}
		stream := p.Stream
		if opt != nil {
			opt(&stream)
		}
		res, err := sender.SendStream(ctx, p, stream)
		if err != nil {
			t.Fatal(err)
		}
		return p, res, sc
	}
	kinds := func(res *Response) string {
		var out []string
		for _, e := range res.Events {
			dir := "<"
			if e.Sent {
				dir = ">"
			}
			out = append(out, dir+e.Type+" "+e.Data)
		}
		return strings.Join(out, " | ")
	}

	// What the request says first, the answers, and the other side's goodbye.
	req := &Request{Method: "POST", URL: "{{ws}}/talk", TimeoutSeconds: 5,
		Headers:  []Pair{{Name: "Sec-WebSocket-Protocol", Value: "v1, v2"}, {Name: "X-Trace", Value: "t1"}},
		Body:     &Body{Type: BodyJSON, Text: "never sent"},
		Messages: []Pair{{Name: "first", Value: `{"n": {{n}}}`}, {Value: "skipped", Disabled: true}, {Value: "bytes"}, {Value: "bye"}},
		Tests: []Check{{Source: SourceStatus, Op: OpEquals, Value: "101"}, {Source: SourceBody, Op: OpContains, Value: `"hello"`},
			{Source: SourceJSON, Target: "echo.n", Op: OpEquals, Value: "7"}}}
	p, res, sc := talk(req, nil)
	if !p.WebSocket || p.ReadOnly() || p.Method != "GET" || p.Body != nil || len(p.Messages) != 3 {
		t.Errorf("prepared %+v", p)
	}
	want := `>text {"n": 7} | >text bytes | >text bye | <text {"hello": true} | <text {"echo": {"n": 7}} | <binary AAH/`
	if res.StatusCode != 101 || kinds(res) != want || res.Ended != EndedClosed || res.Closed != "4001 as asked" {
		t.Errorf("%d %s ended %s closed %q", res.StatusCode, kinds(res), res.Ended, res.Closed)
	}
	if asked.Get("Authorization") != "Bearer tok-ws" || asked.Get("X-Trace") != "t1" || res.Header.Get("Sec-WebSocket-Protocol") != "v2" {
		t.Errorf("asked %v answered %v", asked, res.Header)
	}
	if string(res.Body) != "{\"hello\": true}\n{\"echo\": {\"n\": 7}}\nAAH/" {
		t.Errorf("body %q", res.Body)
	}
	// The last text that came in is what a check on JSON reads... here a
	// binary message came last, so say so with one that ends in JSON.
	req.Messages = []Pair{{Value: `{"n": {{n}}}`}, {Value: "bye"}}
	_, res, sc = talk(req, nil)
	if checks := s.Check(req, res, sc); !Passed(checks) {
		t.Errorf("checks %+v", checks)
	}
	if err := s.Record("shop/talk", sc, p, res, nil); err != nil {
		t.Error(err)
	}

	// Limits, as for a stream of events: they count what comes in.
	req.Messages = []Pair{{Value: "1"}, {Value: "2"}, {Value: "3"}}
	if _, res, _ = talk(req, func(o *StreamOptions) { o.MaxEvents = 2 }); res.Ended != EndedLimit || kinds(res) != `>text 1 | >text 2 | >text 3 | <text {"hello": true} | <text {"echo": 1}` {
		t.Errorf("%s %s", res.Ended, kinds(res))
	}
	start := time.Now()
	if _, res, _ = talk(req, func(o *StreamOptions) { o.Listen = 200 * time.Millisecond }); res.Ended != EndedTime || len(res.Events) != 7 || time.Since(start) > 3*time.Second {
		t.Errorf("%s %s", res.Ended, kinds(res))
	}

	// Messages typed while listening.
	live := make(chan string)
	req.Messages = nil
	_, res, _ = talk(req, func(o *StreamOptions) {
		o.Outgoing = live
		o.OnEvent = func(e Event) {
			if e.Data == `{"hello": true}` {
				go func() { live <- `"typed"`; live <- "bye" }()
			}
		}
	})
	if kinds(res) != `<text {"hello": true} | >text "typed" | >text bye | <text {"echo": "typed"}` || res.Ended != EndedClosed {
		t.Errorf("live: %s %s", res.Ended, kinds(res))
	}

	// A refusal is an answer like any other.
	_, res, _ = talk(&Request{Method: "GET", URL: "{{ws}}/no"}, nil)
	if res.StatusCode != 403 || !strings.Contains(string(res.Body), "not for you") || len(res.Events) != 0 {
		t.Errorf("refused: %+v %s", res, res.Body)
	}

	if use, err := s.Use("shop/talk", ""); err != nil || use.ReadOnly || use.Method != "WEBSOCKET" || use.Host != strings.TrimPrefix(base, "ws://") {
		t.Errorf("use %+v %v", use, err)
	}
	if err := s.SaveRequest("shop/later", &Request{Method: "GET", URL: "{{undefined}}/x"}); err != nil {
		t.Fatal(err)
	}
	if use, _ := s.Use("shop/later", ""); use.ReadOnly {
		t.Errorf("an address nobody knows passes for a read: %+v", use)
	}
	if _, err := s.Code(LangCurl, "shop/talk", ""); err == nil || !strings.Contains(err.Error(), "WebSocket") {
		t.Errorf("code: %v", err)
	}
	if _, err := s.Prepare("shop/x", &Request{Method: "GET", URL: "ftp://x.test"}, sc); err == nil {
		t.Error("ftp went through")
	}
}
