package apiclient

import (
	"net/url"
	"sort"
	"strings"
)

// Use says what sending a request would do, without sending it: enough
// for a front end to ask the user before it goes.
type Use struct {
	Method string `json:"method"`
	// Host is where it would go, port included. Empty when the address
	// depends on a variable nothing defines yet.
	Host     string `json:"host,omitempty"`
	ReadOnly bool   `json:"readOnly"`
	// TokenHost is where an OAuth 2.0 token would be asked for first,
	// with the client's credentials, when it is another host.
	TokenHost string `json:"tokenHost,omitempty"`
	// Secrets names the secrets the request would carry.
	Secrets []string `json:"secrets,omitempty"`
	// Protected is the environment's mark.
	Protected bool `json:"protected,omitempty"`
}

// Use describes the request at id in an environment.
func (s *Store) Use(id, envName string) (*Use, error) {
	r, err := s.Request(id)
	if err != nil {
		return nil, err
	}
	sc, err := s.Scope(id, envName, nil)
	if err != nil {
		return nil, err
	}
	u := &Use{Method: strings.ToUpper(r.Method), Protected: sc.Protected}
	u.ReadOnly = (&Prepared{Method: u.Method}).ReadOnly()
	// With the secrets left as references, every one the request would
	// carry shows in what is built, inherited authentication included.
	if c, err := s.forCode(id, r, sc.forCode(nil)); err == nil {
		for _, name := range c.refs() {
			if sc.secret[name] {
				u.Secrets = append(u.Secrets, name)
			}
		}
		// The secrets an OAuth 2.0 token is asked with go to the token
		// host, not with the request, but they leave the machine too.
		auth := r.Auth
		if auth == nil || auth.Type == "" || auth.Type == AuthInherit {
			auth = s.InheritedAuth(id)
		}
		if auth != nil && auth.Type == AuthOAuth2 {
			found := map[string]bool{}
			refs(found, auth.TokenURL, auth.AuthURL, auth.ClientID, auth.ClientSecret, auth.Scope, auth.Audience, auth.Username, auth.Password)
			for name := range found {
				if sc.secret[name] && !contains(u.Secrets, name) {
					u.Secrets = append(u.Secrets, name)
				}
			}
		}
		sort.Strings(u.Secrets)
	}
	u.TokenHost = s.TokenHost(id, r, sc)
	// Only the address matters here, so any token will do.
	sc.SetRuntime(map[string]string{tokenVar: "x"})
	if p, err := s.Prepare(id, r, sc); err == nil && len(p.Missing) == 0 {
		if parsed, err := url.Parse(p.URL); err == nil {
			u.Host = parsed.Host
		}
		if p.WebSocket {
			u.Method, u.ReadOnly = "WEBSOCKET", false
		}
	} else if written := strings.TrimSpace(r.URL); isWebSocket(written) || strings.HasPrefix(written, "{{") {
		// The address is not known yet, and neither is whether it opens
		// a WebSocket: what cannot be told does not pass for a read.
		u.ReadOnly = false
	}
	return u, nil
}
