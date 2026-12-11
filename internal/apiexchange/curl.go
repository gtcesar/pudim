package apiexchange

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/gtcesar/pudim/internal/apiclient"
)

// isCurl reports whether text is a curl command, as copied from a
// terminal, a browser's network panel or an API's documentation.
func isCurl(text string) bool {
	text = strings.TrimLeft(text, " \t\r\n$>")
	return strings.HasPrefix(text, "curl ") || strings.HasPrefix(text, "curl\t") || strings.HasPrefix(text, "curl.exe ")
}

// shellWords splits a command the way a POSIX shell would, far enough
// for what people paste: quotes, $'...', backslashes and lines continued
// with one. It stops at the end of the first command. Nothing is
// expanded: $HOME stays $HOME, and a command substitution is text.
func shellWords(text string) ([]string, error) {
	var (
		words []string
		cur   strings.Builder
		open  bool // a word has started, even if it is empty ('')
	)
	flush := func() {
		if open {
			words = append(words, cur.String())
			cur.Reset()
			open = false
		}
	}
	r := []rune(text)
	for i := 0; i < len(r); i++ {
		c := r[i]
		switch {
		case c == '\\' && i+1 < len(r):
			i++
			switch {
			case r[i] == '\n':
			case r[i] == '\r' && i+1 < len(r) && r[i+1] == '\n':
				i++
			default:
				cur.WriteRune(r[i])
				open = true
			}
		case c == '^' && i+1 < len(r) && (r[i+1] == '\n' || r[i+1] == '\r'):
			// A line continued the way cmd.exe does it.
		case c == '\'':
			open = true
			end := i + 1
			for end < len(r) && r[end] != '\'' {
				end++
			}
			if end == len(r) {
				return nil, errors.New("a single quote is never closed")
			}
			cur.WriteString(string(r[i+1 : end]))
			i = end
		case c == '$' && i+1 < len(r) && r[i+1] == '\'':
			open = true
			i += 2
			closed := false
			for ; i < len(r); i++ {
				if r[i] == '\'' {
					closed = true
					break
				}
				if r[i] != '\\' || i+1 == len(r) {
					cur.WriteRune(r[i])
					continue
				}
				i++
				switch r[i] {
				case 'n':
					cur.WriteByte('\n')
				case 't':
					cur.WriteByte('\t')
				case 'r':
					cur.WriteByte('\r')
				case 'x', 'u':
					width := 2
					if r[i] == 'u' {
						width = 4
					}
					if i+width < len(r) {
						if n, err := strconv.ParseUint(string(r[i+1:i+1+width]), 16, 32); err == nil {
							cur.WriteRune(rune(n))
							i += width
							continue
						}
					}
					cur.WriteRune(r[i])
				default:
					cur.WriteRune(r[i])
				}
			}
			if !closed {
				return nil, errors.New("a $' quote is never closed")
			}
		case c == '"':
			open = true
			i++
			closed := false
			for ; i < len(r); i++ {
				if r[i] == '"' {
					closed = true
					break
				}
				if r[i] == '\\' && i+1 < len(r) && strings.ContainsRune("\"\\$`\n", r[i+1]) {
					i++
					if r[i] == '\n' {
						continue
					}
				}
				cur.WriteRune(r[i])
			}
			if !closed {
				return nil, errors.New("a double quote is never closed")
			}
		case c == ' ' || c == '\t' || c == '\r':
			flush()
		case c == '\n' || c == ';' || c == '|' || c == '&':
			flush()
			if len(words) > 0 {
				return words, nil
			}
		default:
			cur.WriteRune(c)
			open = true
		}
	}
	flush()
	return words, nil
}

// curlArgs are the options that take a value and that nothing is done
// with; they are listed so that the value is not taken for the URL.
var curlArgs = map[string]bool{
	"o": true, "output": true, "w": true, "write-out": true, "m": true, "max-time": true,
	"connect-timeout": true, "x": true, "proxy": true, "E": true, "cert": true, "key": true,
	"cacert": true, "capath": true, "c": true, "cookie-jar": true, "retry": true, "retry-delay": true,
	"retry-max-time": true, "resolve": true, "connect-to": true, "limit-rate": true, "D": true,
	"dump-header": true, "K": true, "config": true, "z": true, "time-cond": true, "max-redirs": true,
	"U": true, "proxy-user": true, "r": true, "range": true, "T": true, "upload-file": true,
	"cert-type": true, "key-type": true, "pass": true, "ciphers": true, "interface": true,
	"local-port": true, "noproxy": true, "proto": true, "stderr": true, "trace": true,
	"trace-ascii": true, "Y": true, "y": true, "speed-limit": true, "speed-time": true,
	"keepalive-time": true, "max-filesize": true, "tls-max": true, "unix-socket": true,
	"aws-sigv4": true, "C": true, "continue-at": true, "h": true, "help": true,
}

// curlLoud are the ignored options worth telling the user about, since
// the request behaves differently without them.
var curlLoud = map[string]string{
	"k":        "-k (accept any certificate) is a setting of the project, not of a request",
	"insecure": "--insecure (accept any certificate) is a setting of the project, not of a request",
	"x":        "the proxy is not carried over", "proxy": "the proxy is not carried over",
	"E": "the client certificate is a setting of the project", "cert": "the client certificate is a setting of the project",
	"cacert": "the certificate authority is a setting of the project",
	"T":      "the file to upload (-T) is not carried over", "upload-file": "the file to upload (-T) is not carried over",
	"resolve": "--resolve is not carried over", "connect-to": "--connect-to is not carried over",
	"aws-sigv4": "AWS signing is not carried over", "unix-socket": "the unix socket is not carried over",
	"digest": "digest authentication is not supported", "ntlm": "NTLM authentication is not supported",
	"negotiate": "negotiate authentication is not supported",
}

type curlCommand struct {
	method, url        string
	headers            []apiclient.Pair
	data               []string
	encoded            []apiclient.Pair
	parts              []apiclient.Part
	json, get, head    bool
	binary             bool
	user, bearer       string
	cookies            []apiclient.Pair
	dataFile           string
	notes              map[string]bool
	unknown            map[string]bool
	sawData, sawEncode bool
}

func parseCurl(text string) (*Bundle, error) {
	words, err := shellWords(strings.TrimLeft(text, " \t\r\n$>"))
	if err != nil {
		return nil, fmt.Errorf("apiexchange: the curl command cannot be read: %v", err)
	}
	if len(words) == 0 || (words[0] != "curl" && words[0] != "curl.exe") {
		return nil, errors.New("apiexchange: this is not a curl command")
	}
	c := &curlCommand{notes: map[string]bool{}, unknown: map[string]bool{}}
	args := words[1:]
	for i := 0; i < len(args); i++ {
		arg := args[i]
		next := func() (string, bool) {
			if i+1 < len(args) {
				i++
				return args[i], true
			}
			return "", false
		}
		switch {
		case arg == "--":
			if v, ok := next(); ok {
				c.url = v
			}
		case strings.HasPrefix(arg, "--"):
			name, value, attached := strings.Cut(arg[2:], "=")
			c.option(name, func() (string, bool) {
				if attached {
					return value, true
				}
				return next()
			})
		case strings.HasPrefix(arg, "-") && len(arg) > 1:
			// Short options may be glued: -sSL, -XPOST.
			for j := 1; j < len(arg); j++ {
				name := arg[j : j+1]
				rest := arg[j+1:]
				took := false
				c.option(name, func() (string, bool) {
					took = true
					if rest != "" {
						return rest, true
					}
					return next()
				})
				if took {
					break
				}
			}
		case c.url == "":
			c.url = arg
		default:
			c.notes["only the first address of the command was taken"] = true
		}
	}
	if c.url == "" {
		return nil, errors.New("apiexchange: the curl command has no address")
	}
	r, notes := c.request()
	b := &Bundle{loose: true, Requests: []Entry{{Request: r}}}
	for _, n := range notes {
		b.note("%s", n)
	}
	return b, nil
}

// option handles one option. value fetches its argument, and is only
// called for the options that have one.
func (c *curlCommand) option(name string, value func() (string, bool)) {
	arg := func() string { v, _ := value(); return v }
	if why, ok := curlLoud[name]; ok {
		c.notes[why] = true
	}
	switch name {
	case "X", "request":
		c.method = strings.ToUpper(arg())
	case "H", "header":
		h := arg()
		n, v, ok := strings.Cut(h, ":")
		if !ok {
			// "Name;" is curl's way of sending a header with no value.
			n, v = strings.TrimSuffix(h, ";"), ""
		}
		if n = strings.TrimSpace(n); n != "" {
			c.headers = append(c.headers, apiclient.Pair{Name: n, Value: strings.TrimSpace(v)})
		}
	case "d", "data", "data-ascii", "data-raw", "data-binary":
		v := arg()
		c.sawData = true
		c.binary = c.binary || name == "data-binary"
		if name != "data-raw" && strings.HasPrefix(v, "@") {
			c.dataFile = v[1:]
			return
		}
		c.data = append(c.data, v)
	case "json":
		c.sawData, c.json = true, true
		c.data = append(c.data, arg())
	case "data-urlencode":
		c.sawData, c.sawEncode = true, true
		n, v, ok := strings.Cut(arg(), "=")
		if !ok {
			n, v = "", n
		}
		c.encoded = append(c.encoded, apiclient.Pair{Name: n, Value: v})
	case "F", "form", "form-string":
		n, v, _ := strings.Cut(arg(), "=")
		part := apiclient.Part{Name: n, Value: v}
		if name != "form-string" && (strings.HasPrefix(v, "@") || strings.HasPrefix(v, "<")) {
			file, _, _ := strings.Cut(v[1:], ";")
			part.Value, part.File = "", strings.Trim(file, `"`)
		}
		c.parts = append(c.parts, part)
	case "u", "user":
		c.user = arg()
	case "oauth2-bearer":
		c.bearer = arg()
	case "b", "cookie":
		v := arg()
		if !strings.Contains(v, "=") {
			c.notes["the cookie file is not carried over"] = true
			return
		}
		for _, piece := range strings.Split(v, ";") {
			if n, val, ok := strings.Cut(strings.TrimSpace(piece), "="); ok {
				c.cookies = append(c.cookies, apiclient.Pair{Name: n, Value: val})
			}
		}
	case "A", "user-agent":
		c.headers = append(c.headers, apiclient.Pair{Name: "User-Agent", Value: arg()})
	case "e", "referer":
		c.headers = append(c.headers, apiclient.Pair{Name: "Referer", Value: arg()})
	case "G", "get":
		c.get = true
	case "I", "head":
		c.head = true
	case "url":
		c.url = arg()
	default:
		if curlArgs[name] {
			arg()
		}
	}
}

func (c *curlCommand) request() (*apiclient.Request, []string) {
	r := &apiclient.Request{URL: c.url}
	header := func(name string) (string, bool) {
		for _, h := range c.headers {
			if strings.EqualFold(h.Name, name) {
				return h.Value, true
			}
		}
		return "", false
	}
	drop := func(name string) {
		kept := c.headers[:0]
		for _, h := range c.headers {
			if !strings.EqualFold(h.Name, name) {
				kept = append(kept, h)
			}
		}
		c.headers = kept
	}

	// Authentication: what -u says, or what an Authorization header does.
	switch value, has := header("Authorization"); {
	case c.bearer != "":
		r.Auth = &apiclient.Auth{Type: apiclient.AuthBearer, Token: c.bearer}
	case c.user != "":
		name, password, _ := strings.Cut(c.user, ":")
		r.Auth = &apiclient.Auth{Type: apiclient.AuthBasic, Username: name, Password: password}
	case has && len(value) > 7 && strings.EqualFold(value[:7], "Bearer "):
		r.Auth = &apiclient.Auth{Type: apiclient.AuthBearer, Token: strings.TrimSpace(value[7:])}
		drop("Authorization")
	case has && len(value) > 6 && strings.EqualFold(value[:6], "Basic "):
		if raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(value[6:])); err == nil {
			if name, password, ok := strings.Cut(string(raw), ":"); ok {
				r.Auth = &apiclient.Auth{Type: apiclient.AuthBasic, Username: name, Password: password}
				drop("Authorization")
			}
		}
	}
	// A Cookie header and -b say the same thing.
	if value, has := header("Cookie"); has {
		for _, piece := range strings.Split(value, ";") {
			if n, v, ok := strings.Cut(strings.TrimSpace(piece), "="); ok {
				c.cookies = append(c.cookies, apiclient.Pair{Name: n, Value: v})
			}
		}
		drop("Cookie")
	}
	r.Cookies = c.cookies

	contentType, hasType := header("Content-Type")
	media := strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0]))
	joined := strings.Join(c.data, "&")
	if c.json {
		joined = strings.Join(c.data, "")
	}
	switch {
	case c.get:
		// -G: what would have been the body goes in the address.
		for _, p := range c.encoded {
			r.Params = append(r.Params, p)
		}
		if joined != "" {
			if pairs, ok := formPairs(joined); ok {
				r.Params = append(r.Params, pairs...)
			} else {
				sep := "?"
				if strings.Contains(r.URL, "?") {
					sep = "&"
				}
				r.URL += sep + joined
			}
		}
	case len(c.parts) > 0:
		r.Body = &apiclient.Body{Type: apiclient.BodyMultipart, Parts: c.parts}
		drop("Content-Type")
	case c.dataFile != "":
		r.Body = &apiclient.Body{Type: apiclient.BodyFile, File: c.dataFile}
		if hasType {
			r.Body.ContentType = contentType
			drop("Content-Type")
		}
		c.notes["the body is the file "+c.dataFile+": it has to be inside the project, and the path relative to it"] = true
	case c.sawData:
		body := &apiclient.Body{}
		switch {
		case c.json || media == "application/json" || strings.HasSuffix(media, "+json"):
			body.Type, body.Text = apiclient.BodyJSON, joined
			if media != "" && media != "application/json" {
				body.ContentType = contentType
			}
		case media == "application/xml" || media == "text/xml" || strings.HasSuffix(media, "+xml"):
			body.Type, body.Text = apiclient.BodyXML, joined
			if media != "application/xml" {
				body.ContentType = contentType
			}
		case media == "" || media == "application/x-www-form-urlencoded":
			// Without a Content-Type curl sends a form, whatever the
			// text looks like.
			pairs, ok := formPairs(joined)
			if ok || joined == "" {
				body.Type, body.Form = apiclient.BodyForm, append(pairs, c.encoded...)
			} else {
				body.Type, body.Text, body.ContentType = apiclient.BodyText, joined, "application/x-www-form-urlencoded"
				if c.sawEncode {
					c.notes["--data-urlencode was mixed with data that is not a form, and was left out"] = true
				}
			}
		default:
			body.Type, body.Text, body.ContentType = apiclient.BodyText, joined, contentType
		}
		r.Body = body
		drop("Content-Type")
	}
	if c.json {
		if _, has := header("Accept"); !has {
			c.headers = append(c.headers, apiclient.Pair{Name: "Accept", Value: "application/json"})
		}
	}
	r.Headers = c.headers

	switch {
	case c.method != "":
		r.Method = c.method
	case c.head:
		r.Method = "HEAD"
	case r.Body != nil:
		r.Method = "POST"
	default:
		r.Method = "GET"
	}
	r.Name = r.Method + " " + addressName(r.URL)

	notes := sortedSet(c.notes)
	return r, notes
}

// formPairs reads name=value&name=value. It reports false for text that
// is not a form, such as JSON sent without saying so.
func formPairs(text string) ([]apiclient.Pair, bool) {
	var out []apiclient.Pair
	for _, piece := range strings.Split(text, "&") {
		if piece == "" {
			continue
		}
		n, v, ok := strings.Cut(piece, "=")
		if !ok || strings.ContainsAny(n, "{}[]\"' \n") {
			return nil, false
		}
		name, err1 := url.QueryUnescape(n)
		value, err2 := url.QueryUnescape(v)
		if err1 != nil || err2 != nil {
			name, value = n, v
		}
		out = append(out, apiclient.Pair{Name: name, Value: value})
	}
	return out, len(out) > 0
}

// addressName is the part of an address worth showing in a name: its
// path, or its host when there is none.
func addressName(address string) string {
	rest := address
	if i := strings.Index(rest, "://"); i >= 0 {
		rest = rest[i+3:]
	}
	rest, _, _ = strings.Cut(rest, "?")
	host, path, _ := strings.Cut(rest, "/")
	path = strings.Trim(path, "/")
	if path == "" {
		return host
	}
	return path
}

// writeCurl writes every request as a curl command, in one shell script.
// Variables are left as {{name}}: a script has no environment to take
// them from, and guessing one would put its values in the file.
func writeCurl(b *Bundle) ([]File, error) {
	var out strings.Builder
	out.WriteString("#!/bin/sh\n# " + oneLine(b.Name) + ", exported by Pudim.\n")
	out.WriteString("# {{name}} marks a variable: replace it before running a command.\n")
	for _, e := range b.Requests {
		r := e.Request
		out.WriteString("\n# " + oneLine(strings.Join(append(append([]string{}, e.Folder...), r.Name), " / ")) + "\n")
		auth := r.Auth
		if auth == nil || auth.Type == apiclient.AuthInherit || auth.Type == "" {
			auth = b.inherited(e.Folder)
		}
		out.WriteString(curlLine(r, auth))
	}
	b.note("variables are written as {{name}} and have to be replaced by hand; pudim api code writes one request with an environment's values")
	return []File{{Name: FileName(b.Name) + ".sh", Data: []byte(out.String())}}, nil
}

// inherited is the authentication a request in a folder gets from the
// nearest folder that sets one, or from the collection.
func (b *Bundle) inherited(folder []string) *apiclient.Auth {
	for n := len(folder); n > 0; n-- {
		for _, f := range b.Folders {
			if len(f.Path) == n && strings.Join(f.Path, "\x00") == strings.Join(folder[:n], "\x00") &&
				f.Auth != nil && f.Auth.Type != apiclient.AuthInherit && f.Auth.Type != "" {
				return f.Auth
			}
		}
	}
	if b.Auth != nil && b.Auth.Type != apiclient.AuthInherit {
		return b.Auth
	}
	return nil
}

func oneLine(text string) string { return strings.Join(strings.Fields(text), " ") }

func quote(text string) string {
	return "'" + strings.ReplaceAll(text, "'", `'\''`) + "'"
}

func curlLine(r *apiclient.Request, auth *apiclient.Auth) string {
	address := r.URL
	query := url.Values{}
	var order []string
	for _, p := range r.Params {
		if !p.Disabled {
			if _, seen := query[p.Name]; !seen {
				order = append(order, p.Name)
			}
			query.Add(p.Name, p.Value)
		}
	}
	first := "curl"
	if r.Method != "GET" {
		first += " --request " + r.Method
	}
	if auth != nil && auth.Type == apiclient.AuthAPIKey && auth.In == "query" {
		order = append(order, auth.Key)
		query.Add(auth.Key, auth.Value)
	}
	if len(order) > 0 {
		var pieces []string
		for _, name := range order {
			for _, v := range query[name] {
				pieces = append(pieces, queryEscape(name)+"="+queryEscape(v))
			}
		}
		sep := "?"
		if strings.Contains(address, "?") {
			sep = "&"
		}
		address += sep + strings.Join(pieces, "&")
	}
	args := []string{first + " " + quote(address)}
	if r.Method != "GET" {
		args = []string{first, quote(address)}
	}
	if auth != nil {
		switch auth.Type {
		case apiclient.AuthBasic:
			args = append(args, "--user "+quote(auth.Username+":"+auth.Password))
		case apiclient.AuthBearer:
			args = append(args, "--header "+quote("Authorization: Bearer "+auth.Token))
		case apiclient.AuthOAuth2:
			// A script has nowhere to ask for the token.
			args = append(args, "--header "+quote("Authorization: Bearer {{oauth_token}}"))
		case apiclient.AuthAPIKey:
			if auth.In != "query" {
				args = append(args, "--header "+quote(auth.Key+": "+auth.Value))
			}
		}
	}
	for _, h := range r.Headers {
		if !h.Disabled {
			args = append(args, "--header "+quote(h.Name+": "+h.Value))
		}
	}
	var cookies []string
	for _, c := range r.Cookies {
		if !c.Disabled {
			cookies = append(cookies, c.Name+"="+c.Value)
		}
	}
	if len(cookies) > 0 {
		args = append(args, "--cookie "+quote(strings.Join(cookies, "; ")))
	}
	if b := r.Body; b != nil {
		contentType := b.ContentType
		switch b.Type {
		case apiclient.BodyJSON, apiclient.BodyXML, apiclient.BodyText:
			if contentType == "" {
				contentType = map[string]string{apiclient.BodyJSON: "application/json", apiclient.BodyXML: "application/xml",
					apiclient.BodyText: "text/plain"}[b.Type]
			}
			args = append(args, "--header "+quote("Content-Type: "+contentType), "--data-raw "+quote(b.Text))
		case apiclient.BodyGraphQL:
			args = append(args, "--header "+quote("Content-Type: application/json"), "--data-raw "+quote(graphQLJSON(b)))
		case apiclient.BodyForm:
			for _, p := range b.Form {
				if !p.Disabled {
					args = append(args, "--data-urlencode "+quote(p.Name+"="+p.Value))
				}
			}
		case apiclient.BodyMultipart:
			for _, p := range b.Parts {
				switch {
				case p.Disabled:
				case p.File != "":
					args = append(args, "--form "+quote(p.Name+"=@"+p.File))
				default:
					args = append(args, "--form-string "+quote(p.Name+"="+p.Value))
				}
			}
		case apiclient.BodyFile:
			if contentType != "" {
				args = append(args, "--header "+quote("Content-Type: "+contentType))
			}
			args = append(args, "--data-binary "+quote("@"+b.File))
		}
	}
	return strings.Join(args, " \\\n  ") + "\n"
}

// queryEscape escapes a query value but leaves {{name}} readable.
func queryEscape(text string) string {
	if !strings.Contains(text, "{{") {
		return url.QueryEscape(text)
	}
	var out strings.Builder
	last := 0
	for _, loc := range reference.FindAllStringIndex(text, -1) {
		out.WriteString(url.QueryEscape(text[last:loc[0]]))
		out.WriteString(text[loc[0]:loc[1]])
		last = loc[1]
	}
	out.WriteString(url.QueryEscape(text[last:]))
	return out.String()
}
