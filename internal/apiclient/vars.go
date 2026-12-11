package apiclient

import (
	"crypto/rand"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// A variable is written {{name}}. Names starting with $ are computed at
// the moment of sending.
var (
	varRef  = regexp.MustCompile(`\{\{\s*(\$?[A-Za-z_][A-Za-z0-9_.-]*)\s*\}\}`)
	varName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]*$`)
)

func checkVarName(name string) error {
	if !varName.MatchString(name) {
		return fmt.Errorf("apiclient: %q is not a valid variable name", name)
	}
	return nil
}

// Scope is the set of variables one request sees, already merged.
type Scope struct {
	values map[string]string
	// secret holds the names whose values must not be shown or stored.
	secret map[string]bool
	// Protected is the environment's mark.
	Protected bool
	// Environment is the environment's name, or empty.
	Environment string
}

// Scope builds what the request at id sees in an environment. Later
// sources win: project, collection, environment, the environment's
// secrets, then overrides (what a command line or a runner passes).
// envName may be empty.
func (s *Store) Scope(id, envName string, overrides map[string]string) (*Scope, error) {
	sc := &Scope{values: map[string]string{}, secret: map[string]bool{}, Environment: envName}
	settings, err := s.Settings()
	if err != nil {
		return nil, err
	}
	for k, v := range settings.Variables {
		sc.values[k] = v
	}
	if name, _, _ := strings.Cut(id, "/"); name != "" {
		if c, err := s.Collection(name); err == nil {
			for k, v := range c.Variables {
				sc.values[k] = v
			}
		}
	}
	if envName != "" {
		env, err := s.Environment(envName)
		if err != nil {
			return nil, err
		}
		sc.Protected = env.Protected
		for k, v := range env.Variables {
			sc.values[k] = v
		}
		all, err := s.loadSecrets()
		if err != nil {
			return nil, err
		}
		for _, name := range env.Secrets {
			// Declared but not filled in on this machine: drop any
			// value of the same name from a wider scope, so that the
			// request reports it missing instead of sending something
			// else in its place.
			delete(sc.values, name)
			sc.secret[name] = true
			if v, ok := all[envName][name]; ok {
				sc.values[name] = v
			}
		}
	}
	for k, v := range overrides {
		sc.values[k] = v
	}
	return sc, nil
}

// SetRuntime adds values read out of earlier responses. They win over
// everything else and are treated as secrets when text is redacted:
// what a login answers is usually a token.
func (sc *Scope) SetRuntime(values map[string]string) {
	for k, v := range values {
		sc.values[k] = v
		sc.secret[k] = true
	}
}

// Names lists the variables in scope, sorted.
func (sc *Scope) Names() []string {
	out := make([]string, 0, len(sc.values))
	for k := range sc.values {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// expand replaces the variables in text. Names it cannot resolve are
// left as written and added to missing.
func (sc *Scope) expand(text string, missing map[string]bool) string {
	return sc.expandWith(text, missing, nil)
}

// expandWith is expand with each value passed through encode on its way
// in, for places where the value has to be escaped to arrive intact.
func (sc *Scope) expandWith(text string, missing map[string]bool, encode func(string) string) string {
	if !strings.Contains(text, "{{") {
		return text
	}
	return varRef.ReplaceAllStringFunc(text, func(ref string) string {
		name := varRef.FindStringSubmatch(ref)[1]
		v, ok := "", false
		if strings.HasPrefix(name, "$") {
			v, ok = dynamic(name)
		} else {
			v, ok = sc.values[name]
		}
		if !ok {
			missing[name] = true
			return ref
		}
		if encode != nil {
			v = encode(v)
		}
		return v
	})
}

// masked returns the scope with each secret's value replaced by its name
// in braces.
func (sc *Scope) masked() *Scope {
	out := &Scope{values: make(map[string]string, len(sc.values)), secret: sc.secret}
	for k, v := range sc.values {
		if sc.secret[k] {
			v = "{{" + k + "}}"
		}
		out.values[k] = v
	}
	return out
}

// forCode returns the scope generated code is written from: a secret is
// left as a reference to its name, and so is every name in kept — the
// values earlier responses of a run fill in.
func (sc *Scope) forCode(kept map[string]bool) *Scope {
	out := sc.masked()
	for name := range kept {
		delete(out.values, name)
	}
	return out
}

// Redact replaces every secret value found in text with its name in
// braces. It is for text this package did not build, such as an error
// from the network; for a request's URL use Prepared.DisplayURL, which
// does not depend on finding the value. Short values (under four characters) are not searched for:
// they would match by accident all over the text.
func (sc *Scope) Redact(text string) string {
	type pair struct{ name, value string }
	var pairs []pair
	for name := range sc.secret {
		v := sc.values[name]
		if len(v) < 4 {
			continue
		}
		// In a URL the value appears escaped, and which escaping depends
		// on where it sits.
		seen := map[string]bool{}
		for _, form := range []string{v, url.QueryEscape(v), url.PathEscape(v)} {
			if !seen[form] {
				seen[form] = true
				pairs = append(pairs, pair{name, form})
			}
		}
	}
	// Longest first, so a secret that contains another is replaced whole.
	sort.Slice(pairs, func(i, j int) bool { return len(pairs[i].value) > len(pairs[j].value) })
	for _, p := range pairs {
		text = strings.ReplaceAll(text, p.value, "{{"+p.name+"}}")
	}
	return text
}

func dynamic(name string) (string, bool) {
	now := time.Now()
	switch name {
	case "$timestamp":
		return strconv.FormatInt(now.Unix(), 10), true
	case "$isoTimestamp":
		return now.UTC().Format(time.RFC3339), true
	case "$uuid":
		var b [16]byte
		if _, err := rand.Read(b[:]); err != nil {
			return "", false
		}
		b[6] = b[6]&0x0f | 0x40
		b[8] = b[8]&0x3f | 0x80
		return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), true
	}
	return "", false
}
