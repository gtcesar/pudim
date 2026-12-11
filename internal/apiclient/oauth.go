package apiclient

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gtcesar/pudim/internal/product"
	"github.com/gtcesar/pudim/internal/workspace"
)

// tokenVar is the name an OAuth 2.0 token has in a scope. It is a
// secret there, so it is redacted like one wherever text is shown.
const tokenVar = "oauth_token"

// ErrNoToken is what Prepare returns for a request with OAuth 2.0 whose
// scope was not through Authorize.
var ErrNoToken = errors.New("apiclient: the request uses OAuth 2.0 and no token was asked for")

// ErrSignIn is returned when a token can only come from the user
// signing in with a browser and nothing here may open one.
var ErrSignIn = errors.New("apiclient: sign in first: this request's OAuth 2.0 needs the user in a browser (the Sign in button of the API client, or `" + product.Command + " api login`)")

// signInTime is how long the user has to finish signing in.
const signInTime = 5 * time.Minute

// AuthorizeOptions say what getting a token may do.
type AuthorizeOptions struct {
	// Open shows an address to the user in a browser. Nil means no
	// browser may be opened, and a grant that needs one fails with
	// ErrSignIn unless a token is remembered.
	Open func(address string) error
	// Fresh asks for a new token even when one is remembered.
	Fresh bool
}

// TokenInfo says what Authorize did, with nothing of the token itself.
type TokenInfo struct {
	// Host is where the token came from.
	Host string `json:"host"`
	// From is "remembered", "refreshed" or "asked".
	From    string    `json:"from"`
	Expires time.Time `json:"expires,omitzero"`
}

// Authorize gets the OAuth 2.0 token the request at id needs and puts
// it in the scope; Prepare then sends it. A request with any other
// authentication is left alone and the result is nil.
//
// Tokens are remembered in .pudim/local, like secrets: on this machine,
// never in the shared files. A remembered token is used until half a
// minute before it expires, then refreshed when the server gave the
// means, then asked for again.
//
// Known limitations: no device grant, no implicit grant, no client
// certificate or signed assertion as the client's identity.
func (s *Store) Authorize(ctx context.Context, sender *Sender, id string, r *Request, sc *Scope, opt AuthorizeOptions) (*TokenInfo, error) {
	auth := r.Auth
	if auth == nil || auth.Type == "" || auth.Type == AuthInherit {
		auth = s.InheritedAuth(id)
	}
	if auth == nil || auth.Type != AuthOAuth2 {
		return nil, nil
	}
	missing := map[string]bool{}
	ex := func(text string) string { return strings.TrimSpace(sc.expand(text, missing)) }
	a := Auth{Grant: auth.Grant, TokenURL: ex(auth.TokenURL), AuthURL: ex(auth.AuthURL), ClientID: ex(auth.ClientID),
		ClientSecret: ex(auth.ClientSecret), Scope: ex(auth.Scope), Audience: ex(auth.Audience),
		RedirectURL: ex(auth.RedirectURL), ClientIn: auth.ClientIn, Username: ex(auth.Username), Password: sc.expand(auth.Password, missing)}
	if len(missing) > 0 {
		return nil, fmt.Errorf("apiclient: undefined variables in the OAuth 2.0 settings: %s", strings.Join(sortedSet(missing), ", "))
	}
	if a.Grant == "" {
		a.Grant = GrantClient
	}
	if err := (&Auth{Type: AuthOAuth2, Grant: a.Grant, ClientIn: a.ClientIn}).validate(); err != nil {
		return nil, err
	}
	endpoint, err := endpointURL(a.TokenURL, "token")
	if err != nil {
		return nil, err
	}
	info := &TokenInfo{Host: endpoint.Host}
	use := func(t token, from string) (*TokenInfo, error) {
		sc.SetRuntime(map[string]string{tokenVar: t.Access})
		info.From, info.Expires = from, t.Expires
		return info, nil
	}

	key := tokenKey(a)
	all, err := s.loadTokens()
	if err != nil {
		return nil, err
	}
	old, have := all[key]
	if have && !opt.Fresh && old.valid() {
		return use(old, "remembered")
	}
	save := func(t token) error {
		// Read again: asking took time, and another request may have
		// stored its own token meanwhile.
		all, err := s.loadTokens()
		if err != nil {
			return err
		}
		all[key] = t
		return s.saveTokens(all)
	}
	fail := func(err error) error { return errors.New(sc.Redact(err.Error())) }

	if have && old.Refresh != "" {
		form := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {old.Refresh}}
		if a.Scope != "" {
			form.Set("scope", a.Scope)
		}
		if t, err := sender.askToken(ctx, endpoint, a, form); err == nil {
			if t.Refresh == "" {
				t.Refresh = old.Refresh // a server may keep the one it gave
			}
			if err := save(t); err != nil {
				return nil, err
			}
			return use(t, "refreshed")
		}
		// A refresh that is refused is not the end: ask from the start.
	}

	form := url.Values{"grant_type": {a.Grant}}
	if a.Scope != "" {
		form.Set("scope", a.Scope)
	}
	if a.Audience != "" {
		form.Set("audience", a.Audience)
	}
	switch a.Grant {
	case GrantClient:
	case GrantPassword:
		form.Set("username", a.Username)
		form.Set("password", a.Password)
	case GrantCode:
		if opt.Open == nil {
			return nil, ErrSignIn
		}
		code, redirect, verifier, err := signIn(ctx, a, opt.Open)
		if err != nil {
			return nil, fail(err)
		}
		form.Del("scope")
		form.Set("code", code)
		form.Set("redirect_uri", redirect)
		form.Set("code_verifier", verifier)
	}
	t, err := sender.askToken(ctx, endpoint, a, form)
	if err != nil {
		return nil, fail(err)
	}
	if err := save(t); err != nil {
		return nil, err
	}
	return use(t, "asked")
}

// UsesOAuth reports whether sending the request at id takes an OAuth
// 2.0 token, its own or the one its folder or collection sets.
func (s *Store) UsesOAuth(id string, r *Request) bool {
	auth := r.Auth
	if auth == nil || auth.Type == "" || auth.Type == AuthInherit {
		auth = s.InheritedAuth(id)
	}
	return auth != nil && auth.Type == AuthOAuth2
}

// TokenHost is the host the request's OAuth 2.0 settings would ask for
// a token in an environment, or "" when it has none or the address
// depends on something undefined. It is for saying where a send goes.
func (s *Store) TokenHost(id string, r *Request, sc *Scope) string {
	auth := r.Auth
	if auth == nil || auth.Type == "" || auth.Type == AuthInherit {
		auth = s.InheritedAuth(id)
	}
	if auth == nil || auth.Type != AuthOAuth2 {
		return ""
	}
	u, err := endpointURL(strings.TrimSpace(sc.expand(auth.TokenURL, map[string]bool{})), "token")
	if err != nil {
		return ""
	}
	return u.Host
}

func endpointURL(address, what string) (*url.URL, error) {
	if address == "" {
		return nil, fmt.Errorf("apiclient: the OAuth 2.0 settings have no %s address", what)
	}
	u, err := url.Parse(address)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("apiclient: the OAuth 2.0 %s address is not an http or https address", what)
	}
	return u, nil
}

// token is what is remembered of an answer of a token endpoint.
type token struct {
	Access  string    `json:"access"`
	Refresh string    `json:"refresh,omitempty"`
	Expires time.Time `json:"expires,omitzero"`
}

// valid allows half a minute for the request to get there.
func (t token) valid() bool {
	return t.Access != "" && (t.Expires.IsZero() || time.Until(t.Expires) > 30*time.Second)
}

// tokenKey tells one remembered token from another by everything that
// decides which token a server would give. The secrets are part of it,
// hashed, so that changing a password does not keep the old user's
// token.
func tokenKey(a Auth) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{a.Grant, a.TokenURL, a.AuthURL, a.ClientID, a.ClientSecret,
		a.Scope, a.Audience, a.Username, a.Password}, "\x00")))
	return hex.EncodeToString(sum[:12])
}

// askToken posts form to the token endpoint, with the project's TLS
// settings, and reads the answer.
func (sd *Sender) askToken(ctx context.Context, endpoint *url.URL, a Auth, form url.Values) (token, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()
	basic := a.ClientIn != "body" && a.ClientSecret != ""
	if !basic {
		// A client without a secret has nothing to prove and only says
		// who it is.
		form.Set("client_id", a.ClientID)
		if a.ClientSecret != "" {
			form.Set("client_secret", a.ClientSecret)
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), strings.NewReader(form.Encode()))
	if err != nil {
		return token{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent)
	if basic {
		// RFC 6749 has both parts form-encoded before the usual Basic.
		req.SetBasicAuth(url.QueryEscape(a.ClientID), url.QueryEscape(a.ClientSecret))
	}
	res, err := sd.client.Do(req)
	if err != nil {
		return token{}, fmt.Errorf("apiclient: asking %s for a token: %v", endpoint.Host, err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return token{}, fmt.Errorf("apiclient: reading the answer of %s: %v", endpoint.Host, err)
	}
	fields := map[string]string{}
	if t, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type")); t == "application/x-www-form-urlencoded" || t == "text/plain" {
		// Some servers answer the way they were asked.
		if values, err := url.ParseQuery(string(data)); err == nil {
			for k := range values {
				fields[k] = values.Get(k)
			}
		}
	} else {
		var raw map[string]any
		dec := json.NewDecoder(strings.NewReader(string(data)))
		dec.UseNumber()
		if dec.Decode(&raw) == nil {
			for k, v := range raw {
				switch v := v.(type) {
				case string:
					fields[k] = v
				case json.Number:
					fields[k] = v.String()
				}
			}
		}
	}
	if fields["error"] != "" || res.StatusCode >= 400 || fields["access_token"] == "" {
		// Only the two fields the standard defines are quoted: the rest
		// of a body is not known to be free of secrets.
		why := fields["error"]
		if d := fields["error_description"]; d != "" {
			why = strings.TrimSpace(why + ": " + d)
		}
		if why == "" {
			why = "no access token in the answer"
		}
		return token{}, fmt.Errorf("apiclient: %s refused the token (%s): %s", endpoint.Host, res.Status, short(why))
	}
	if kind := fields["token_type"]; kind != "" && !strings.EqualFold(kind, "bearer") {
		return token{}, fmt.Errorf("apiclient: %s gave a %q token; only bearer tokens are supported", endpoint.Host, short(kind))
	}
	t := token{Access: fields["access_token"], Refresh: fields["refresh_token"]}
	if seconds, err := strconv.ParseFloat(fields["expires_in"], 64); err == nil && seconds > 0 {
		t.Expires = time.Now().Add(time.Duration(seconds * float64(time.Second))).UTC().Truncate(time.Second)
	}
	return t, nil
}

// signIn sends the user to the authorization address and waits, on an
// address of this machine only, for the browser to come back with a
// code. It uses PKCE, so a code somebody else catches is of no use.
func signIn(ctx context.Context, a Auth, open func(string) error) (code, redirect, verifier string, err error) {
	target, err := endpointURL(a.AuthURL, "authorization")
	if err != nil {
		return "", "", "", err
	}
	listenOn, path := "127.0.0.1:0", "/callback"
	if a.RedirectURL != "" {
		u, err := url.Parse(a.RedirectURL)
		if err != nil || u.Scheme != "http" || u.Port() == "" || (u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost") {
			return "", "", "", fmt.Errorf("apiclient: the redirect address has to be http://127.0.0.1 or http://localhost with a port: the browser comes back to this machine")
		}
		listenOn, path = net.JoinHostPort("127.0.0.1", u.Port()), u.Path
		if path == "" {
			path = "/"
		}
	}
	listener, err := net.Listen("tcp", listenOn)
	if err != nil {
		return "", "", "", fmt.Errorf("apiclient: cannot wait for the browser on %s: %v", listenOn, err)
	}
	defer listener.Close()
	redirect = a.RedirectURL
	if redirect == "" {
		redirect = "http://" + listener.Addr().String() + path
	}

	state, verifier := random(16), random(32)
	challenge := sha256.Sum256([]byte(verifier))
	query := target.Query()
	query.Set("response_type", "code")
	query.Set("client_id", a.ClientID)
	query.Set("redirect_uri", redirect)
	query.Set("state", state)
	query.Set("code_challenge", base64.RawURLEncoding.EncodeToString(challenge[:]))
	query.Set("code_challenge_method", "S256")
	if a.Scope != "" {
		query.Set("scope", a.Scope)
	}
	if a.Audience != "" {
		query.Set("audience", a.Audience)
	}
	target.RawQuery = query.Encode()

	type answer struct {
		code string
		err  error
	}
	done := make(chan answer, 1)
	server := &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != path {
			http.NotFound(w, r)
			return
		}
		q := r.URL.Query()
		var got answer
		switch {
		case q.Get("state") != state:
			// Not the answer to this sign-in: anything on the machine
			// can call this address.
			http.Error(w, "This is not the sign-in "+product.Name+" is waiting for.", http.StatusBadRequest)
			return
		case q.Get("error") != "":
			got.err = fmt.Errorf("apiclient: the sign-in was refused: %s", short(strings.TrimSpace(q.Get("error")+" "+q.Get("error_description"))))
		case q.Get("code") == "":
			got.err = fmt.Errorf("apiclient: the browser came back without a code")
		default:
			got.code = q.Get("code")
		}
		// Fixed text only: nothing from the address is written back.
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		message := "Signed in. You can close this tab and go back to " + product.Name + "."
		if got.err != nil {
			message = "The sign-in did not work. Go back to " + product.Name + " for the reason."
		}
		fmt.Fprintf(w, "<!doctype html><meta charset=utf-8><title>%s</title><body style=\"font:16px system-ui;margin:4em auto;max-width:30em\"><p>%s</p>", product.Name, message)
		select {
		case done <- got:
		default:
		}
	})}
	go server.Serve(listener)
	defer server.Close()

	if err := open(target.String()); err != nil {
		return "", "", "", fmt.Errorf("apiclient: cannot open the browser: %v", err)
	}
	timer := time.NewTimer(signInTime)
	defer timer.Stop()
	select {
	case got := <-done:
		return got.code, redirect, verifier, got.err
	case <-timer.C:
		return "", "", "", fmt.Errorf("apiclient: nobody signed in within %s", signInTime)
	case <-ctx.Done():
		return "", "", "", fmt.Errorf("apiclient: the sign-in was cancelled")
	}
}

func random(n int) string {
	b := make([]byte, n)
	// crypto/rand does not fail on the systems Go supports.
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func sortedSet(set map[string]bool) []string {
	m := make(map[string]string, len(set))
	for k := range set {
		m[k] = ""
	}
	return sortedKeys(m)
}

// ---- remembered tokens

// tokensFile is in .pudim/local beside the secrets, with the same
// protection and the same limit: a plain file only the user can read.
const tokensFile = "api-tokens.json"

func (s *Store) loadTokens() (map[string]token, error) {
	all := map[string]token{}
	path := filepath.Join(filepath.Dir(s.base()), "local", tokensFile)
	if err := readJSON(path, &all); err != nil && !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	return all, nil
}

func (s *Store) saveTokens(all map[string]token) error {
	dir, err := workspace.LocalDir(s.root)
	if err != nil {
		return err
	}
	path := filepath.Join(dir, tokensFile)
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		// Private before it holds anything, as for the secrets.
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			return err
		}
	} else if err := os.Chmod(path, 0o600); err != nil {
		return err
	}
	return writeJSON(path, all)
}

// ForgetTokens drops every remembered OAuth 2.0 token of the project
// and reports how many there were. The next request asks again.
func (s *Store) ForgetTokens() (int, error) {
	all, err := s.loadTokens()
	if err != nil || len(all) == 0 {
		return 0, err
	}
	return len(all), s.saveTokens(map[string]token{})
}
