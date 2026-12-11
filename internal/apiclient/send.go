package apiclient

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// MaxResponseBytes is how much of a response body is kept. A larger body
// is cut there and the response says so.
const MaxResponseBytes = 32 << 20

const defaultTimeout = 30 * time.Second

// Prepared is a request with every variable replaced, ready to go out.
// It holds secret values: show it only through Scope.Redact.
type Prepared struct {
	Method string
	URL    string
	// DisplayURL is URL with each secret's value replaced by its name
	// in braces: the form to show, log and store.
	DisplayURL string
	Header     http.Header
	Body       []byte
	// Missing lists the variables the request uses that nothing defines.
	Missing []string
	// Timeout 0 means the project's default.
	Timeout time.Duration
	// Stream is how long the request says to listen to an event stream.
	Stream StreamOptions
	// WebSocket is set when the address is ws:// or wss://: the request
	// opens a conversation instead of asking one thing. Messages are
	// what it says first.
	WebSocket bool
	Messages  []string
}

// ReadOnly reports whether the method only reads. It is what a front end
// uses to decide whether a protected environment needs a confirmation.
func (p *Prepared) ReadOnly() bool {
	if p.WebSocket {
		// What a message does on the other side cannot be told.
		return false
	}
	switch p.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	}
	return false
}

// Redact makes the error of a failed send fit to show: Go's HTTP errors
// quote the URL, secrets included.
func (p *Prepared) Redact(sc *Scope, err error) string {
	return sc.Redact(strings.ReplaceAll(err.Error(), p.URL, p.DisplayURL))
}

// Prepare resolves the request at id against a scope: variables,
// inherited authentication, query parameters, headers and body.
func (s *Store) Prepare(id string, r *Request, sc *Scope) (*Prepared, error) {
	if err := r.Validate(); err != nil {
		return nil, err
	}
	missing := map[string]bool{}
	ex := func(text string) string { return sc.expand(text, missing) }

	auth := r.Auth
	if auth == nil || auth.Type == "" || auth.Type == AuthInherit {
		auth = s.InheritedAuth(id)
	}
	if auth != nil && auth.Type == AuthAPIKey && auth.Key == "" {
		return nil, fmt.Errorf("apiclient: the API key has no name")
	}
	target, err := requestURL(r, auth, sc, missing)
	if err != nil && len(missing) > 0 {
		// An address that does not parse because a variable in it is
		// undefined: that is the thing to report, not the parse.
		p := &Prepared{Method: strings.ToUpper(r.Method), URL: r.URL, DisplayURL: r.URL}
		for name := range missing {
			p.Missing = append(p.Missing, name)
		}
		sort.Strings(p.Missing)
		return p, nil
	}
	if err != nil {
		// The text may hold a secret that was just substituted.
		return nil, fmt.Errorf("%s", sc.Redact(err.Error()))
	}
	// The same URL built with the secrets' names in place of their
	// values. Searching the finished URL for the values would miss one
	// that escaping changed.
	display, err := requestURL(r, auth, sc.masked(), map[string]bool{})
	if err != nil {
		display = sc.Redact(target)
	}
	display = strings.NewReplacer("%7B%7B", "{{", "%7D%7D", "}}").Replace(display)

	p := &Prepared{Method: strings.ToUpper(r.Method), URL: target, DisplayURL: display, Header: http.Header{},
		Timeout: time.Duration(r.TimeoutSeconds) * time.Second,
		Stream:  StreamOptions{MaxEvents: r.MaxEvents, Listen: time.Duration(r.ListenSeconds) * time.Second}}
	for _, h := range r.Headers {
		if !h.Disabled && h.Name != "" {
			p.Header.Add(ex(h.Name), ex(h.Value))
		}
	}
	var cookies []string
	for _, c := range r.Cookies {
		if !c.Disabled && c.Name != "" {
			cookies = append(cookies, ex(c.Name)+"="+ex(c.Value))
		}
	}
	if len(cookies) > 0 {
		p.Header.Add("Cookie", strings.Join(cookies, "; "))
	}

	// A header the request sets by hand wins over the authentication.
	if auth != nil && p.Header.Get("Authorization") == "" {
		switch auth.Type {
		case AuthBasic:
			cred := ex(auth.Username) + ":" + ex(auth.Password)
			p.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(cred)))
		case AuthBearer:
			p.Header.Set("Authorization", "Bearer "+ex(auth.Token))
		case AuthAPIKey:
			if auth.In != "query" {
				p.Header.Set(ex(auth.Key), ex(auth.Value))
			}
		case AuthOAuth2:
			// Authorize put the token in the scope, as a secret.
			token, ok := sc.values[tokenVar]
			if !ok {
				return nil, ErrNoToken
			}
			p.Header.Set("Authorization", "Bearer "+token)
		}
	}

	if isWebSocket(target) {
		// A WebSocket opens with a GET that has no body.
		p.WebSocket, p.Method = true, http.MethodGet
		for _, m := range r.Messages {
			if !m.Disabled && m.Value != "" {
				p.Messages = append(p.Messages, ex(m.Value))
			}
		}
	} else if err := s.body(p, r.Body, ex); err != nil {
		return nil, err
	}
	for name := range missing {
		p.Missing = append(p.Missing, name)
	}
	sort.Strings(p.Missing)
	return p, nil
}

// requestURL builds the address: the URL as written, the request's
// parameters added to its query, and an API key that goes in the query.
//
// A variable used in the query part of the written URL is escaped as it
// goes in, so that a value with a plus sign, a space or an ampersand
// arrives as it is. Before the question mark values go in as they are,
// which is what lets {{base}} hold a whole address.
//
// Known limitation: a variable cannot hold several parameters at once
// ("a=1&b=2"); it would arrive as one value.
func requestURL(r *Request, auth *Auth, sc *Scope, missing map[string]bool) (string, error) {
	ex := func(text string) string { return sc.expand(text, missing) }
	written := strings.TrimSpace(r.URL)
	raw := ex(written)
	if before, query, found := strings.Cut(written, "?"); found {
		raw = ex(before) + "?" + sc.expandWith(query, missing, url.QueryEscape)
	}
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("apiclient: the URL is not valid: %v", err)
	}
	switch u.Scheme {
	case "http", "https", "ws", "wss":
	default:
		return "", fmt.Errorf("apiclient: only http, https, ws and wss are supported, not %q", u.Scheme)
	}
	if u.Host == "" {
		return "", fmt.Errorf("apiclient: the URL has no host")
	}
	query := u.Query()
	for _, p := range r.Params {
		if !p.Disabled && p.Name != "" {
			query.Add(ex(p.Name), ex(p.Value))
		}
	}
	if auth != nil && auth.Type == AuthAPIKey && auth.In == "query" {
		query.Set(ex(auth.Key), ex(auth.Value))
	}
	u.RawQuery = query.Encode()
	return u.String(), nil
}

func (s *Store) body(p *Prepared, b *Body, ex func(string) string) error {
	if b == nil || b.Type == "" || b.Type == BodyNone {
		return nil
	}
	contentType := ""
	switch b.Type {
	case BodyJSON:
		p.Body, contentType = []byte(ex(b.Text)), "application/json"
	case BodyXML:
		p.Body, contentType = []byte(ex(b.Text)), "application/xml"
	case BodyText:
		p.Body, contentType = []byte(ex(b.Text)), "text/plain; charset=utf-8"
	case BodyForm:
		form := url.Values{}
		for _, f := range b.Form {
			if !f.Disabled && f.Name != "" {
				form.Add(ex(f.Name), ex(f.Value))
			}
		}
		p.Body, contentType = []byte(form.Encode()), "application/x-www-form-urlencoded"
	case BodyMultipart:
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		for _, part := range b.Parts {
			if part.Disabled || part.Name == "" {
				continue
			}
			if part.File == "" {
				if err := w.WriteField(ex(part.Name), ex(part.Value)); err != nil {
					return err
				}
				continue
			}
			data, path, err := s.readProjectFile(ex(part.File))
			if err != nil {
				return err
			}
			fw, err := w.CreateFormFile(ex(part.Name), filepath.Base(path))
			if err != nil {
				return err
			}
			if _, err := fw.Write(data); err != nil {
				return err
			}
		}
		if err := w.Close(); err != nil {
			return err
		}
		p.Body, contentType = buf.Bytes(), w.FormDataContentType()
	case BodyFile:
		data, path, err := s.readProjectFile(ex(b.File))
		if err != nil {
			return err
		}
		p.Body = data
		if contentType = mime.TypeByExtension(filepath.Ext(path)); contentType == "" {
			contentType = "application/octet-stream"
		}
	case BodyGraphQL:
		data, err := graphQL(ex(b.Text), ex(b.Variables), ex(b.Operation))
		if err != nil {
			return err
		}
		p.Body, contentType = data, "application/json"
	default:
		return fmt.Errorf("apiclient: unknown body type %q", b.Type)
	}
	if b.ContentType != "" && b.Type != BodyMultipart {
		contentType = ex(b.ContentType)
	}
	if p.Header.Get("Content-Type") == "" {
		p.Header.Set("Content-Type", contentType)
	}
	return nil
}

// readProjectFile reads a file a request uploads. Request files come
// with the repository, so a path is only followed inside the project: a
// request in a cloned repository must not be able to send a private key
// from the user's home to somebody's server.
//
// Known limitation: a file outside the project cannot be uploaded.
func (s *Store) readProjectFile(name string) ([]byte, string, error) {
	if name == "" {
		return nil, "", fmt.Errorf("apiclient: the body names no file")
	}
	path := name
	if !filepath.IsAbs(path) {
		path = filepath.Join(s.root, path)
	}
	root, err := filepath.EvalSymlinks(s.root)
	if err != nil {
		return nil, "", err
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, "", fmt.Errorf("apiclient: cannot read %s: %w", name, err)
	}
	rel, err := filepath.Rel(root, real)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil, "", fmt.Errorf("apiclient: %s is outside the project", name)
	}
	// Where the secrets and the history are: never a thing to send,
	// whoever asks.
	local, _ := filepath.Rel(s.root, filepath.Join(filepath.Dir(s.base()), "local"))
	if rel == local || strings.HasPrefix(rel, local+string(filepath.Separator)) {
		return nil, "", fmt.Errorf("apiclient: %s is in the folder that holds this machine's secrets and cannot be sent", name)
	}
	if s.guarded {
		for _, part := range strings.Split(rel, string(filepath.Separator)) {
			if strings.HasPrefix(part, ".") {
				return nil, "", fmt.Errorf("apiclient: %s is hidden, and hidden files are not sent on an agent's behalf", name)
			}
		}
	}
	data, err := os.ReadFile(real)
	return data, real, err
}

// Response is what came back.
type Response struct {
	Status     string        `json:"status"`
	StatusCode int           `json:"statusCode"`
	Proto      string        `json:"proto"`
	Header     http.Header   `json:"headers"`
	Body       []byte        `json:"-"`
	Size       int64         `json:"size"`
	Duration   time.Duration `json:"-"`
	// Truncated is set when the body was longer than MaxResponseBytes.
	Truncated bool `json:"truncated,omitempty"`
	// Events are what a server-sent event stream delivered, and Ended
	// says why the listening stopped. Body holds the stream as it came.
	Events []Event `json:"events,omitempty"`
	Ended  string  `json:"ended,omitempty"`
	// Closed is the code and reason a WebSocket's other side closed with.
	Closed string `json:"closed,omitempty"`
}

// ContentType is the response's media type without parameters, in lower
// case: "application/json".
func (r *Response) ContentType() string {
	t, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil {
		return ""
	}
	return t
}

// Sender sends prepared requests with a project's settings.
type Sender struct {
	client   *http.Client
	settings Settings
}

// NewSender builds the HTTP client for a project. The proxy comes from
// the environment (HTTP_PROXY, HTTPS_PROXY, NO_PROXY), as for any Go
// program.
//
// Known limitations: there is no cookie jar, so a cookie a response sets
// is not sent back by the next request; and HTTP/2 is used when the
// server offers it, with no way to force a version.
func (s *Store) NewSender() (*Sender, error) {
	settings, err := s.Settings()
	if err != nil {
		return nil, err
	}
	conf := &tls.Config{InsecureSkipVerify: settings.InsecureSkipVerify}
	abs := func(p string) string {
		if filepath.IsAbs(p) {
			return p
		}
		return filepath.Join(s.root, p)
	}
	if settings.CAFile != "" {
		pem, err := os.ReadFile(abs(settings.CAFile))
		if err != nil {
			return nil, fmt.Errorf("apiclient: certificate authorities: %w", err)
		}
		pool, err := x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("apiclient: %s holds no certificate", settings.CAFile)
		}
		conf.RootCAs = pool
	}
	if settings.ClientCert != "" || settings.ClientKey != "" {
		cert, err := tls.LoadX509KeyPair(abs(settings.ClientCert), abs(settings.ClientKey))
		if err != nil {
			return nil, fmt.Errorf("apiclient: client certificate: %w", err)
		}
		conf.Certificates = []tls.Certificate{cert}
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = conf
	client := &http.Client{Transport: transport}
	if settings.NoRedirects {
		client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	}
	return &Sender{client: client, settings: settings}, nil
}

// Send sends the request and reads the whole response. Cancelling ctx
// stops it. The error of a failed send may quote the URL: pass it
// through Prepared.Redact before showing it.
func (sd *Sender) Send(ctx context.Context, p *Prepared) (*Response, error) {
	return sd.SendStream(ctx, p, p.Stream)
}

// SendStream is Send with a say in how an event stream is listened to.
// A response that is not a stream is read whole, as by Send.
func (sd *Sender) SendStream(ctx context.Context, p *Prepared, opt StreamOptions) (*Response, error) {
	if len(p.Missing) > 0 {
		return nil, fmt.Errorf("apiclient: undefined variables: %s", strings.Join(p.Missing, ", "))
	}
	timeout := p.Timeout
	if timeout <= 0 {
		timeout = time.Duration(sd.settings.TimeoutSeconds) * time.Second
	}
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	if p.WebSocket {
		return sd.converse(ctx, p, opt, timeout)
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var body io.Reader
	if p.Body != nil {
		body = bytes.NewReader(p.Body)
	}
	req, err := http.NewRequestWithContext(ctx, p.Method, p.URL, body)
	if err != nil {
		return nil, err
	}
	req.Header = p.Header.Clone()
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", userAgent)
	}

	start := time.Now()
	res, err := sd.client.Do(req)
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return nil, fmt.Errorf("apiclient: no answer within %s", timeout)
		}
		return nil, err
	}
	defer res.Body.Close()
	if t, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type")); t == "text/event-stream" {
		out := &Response{Status: res.Status, StatusCode: res.StatusCode, Proto: res.Proto, Header: res.Header}
		listen(ctx, cancel, res.Body, out, start, timeout, opt)
		out.Duration = time.Since(start)
		return out, nil
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, MaxResponseBytes+1))
	if err != nil {
		return nil, fmt.Errorf("apiclient: reading the response: %w", err)
	}
	out := &Response{Status: res.Status, StatusCode: res.StatusCode, Proto: res.Proto,
		Header: res.Header, Duration: time.Since(start)}
	if len(data) > MaxResponseBytes {
		data, out.Truncated = data[:MaxResponseBytes], true
	}
	out.Body, out.Size = data, int64(len(data))
	return out, nil
}
