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
		sort.Strings(u.Secrets)
	}
	if p, err := s.Prepare(id, r, sc); err == nil && len(p.Missing) == 0 {
		if parsed, err := url.Parse(p.URL); err == nil {
			u.Host = parsed.Host
		}
	}
	return u, nil
}
