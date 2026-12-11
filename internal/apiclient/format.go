package apiclient

import (
	"bytes"
	"encoding/json"
	"strings"
	"unicode/utf8"
)

// Body kinds for display.
const (
	KindJSON   = "json"
	KindXML    = "xml"
	KindHTML   = "html"
	KindImage  = "image"
	KindText   = "text"
	KindBinary = "binary"
)

// Kind says how a body is best shown, from its media type and, when that
// says little, from the bytes themselves.
func Kind(contentType string, body []byte) string {
	t := strings.ToLower(contentType)
	switch {
	case t == "application/json" || strings.HasSuffix(t, "+json"):
		return KindJSON
	case t == "text/html":
		return KindHTML
	case t == "application/xml" || t == "text/xml" || strings.HasSuffix(t, "+xml") && t != "image/svg+xml":
		return KindXML
	case strings.HasPrefix(t, "image/"):
		return KindImage
	}
	if !utf8.Valid(body) {
		return KindBinary
	}
	// Servers that label everything text/plain, or nothing at all.
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) > 0 && (trimmed[0] == '{' || trimmed[0] == '[') && json.Valid(trimmed) {
		return KindJSON
	}
	return KindText
}

// Pretty lays a JSON or XML body out for reading. ok is false when the
// body is of another kind or does not parse; the caller then shows it as
// it came. Nothing is changed but white space: key order, number
// spelling and tag text stay the server's.
func Pretty(kind string, body []byte) (text string, ok bool) {
	switch kind {
	case KindJSON:
		var buf bytes.Buffer
		if err := json.Indent(&buf, bytes.TrimSpace(body), "", "  "); err != nil {
			return "", false
		}
		return buf.String(), true
	case KindXML:
		return prettyXML(string(body))
	}
	return "", false
}

// prettyXML indents a document by its tags. It is a layout pass, not a
// parser: it trusts that the document is well formed, and gives up
// (ok false) when the tags do not balance.
//
// Known limitation: an element that mixes text and child elements is
// split over lines, which changes the white space inside it.
func prettyXML(src string) (string, bool) {
	type token struct {
		text string
		kind byte // 'o' open, 'c' close, 's' self-contained, 't' text
	}
	var tokens []token
	for len(src) > 0 {
		lt := strings.IndexByte(src, '<')
		if lt < 0 {
			lt = len(src)
		}
		if text := strings.TrimSpace(src[:lt]); text != "" {
			tokens = append(tokens, token{text, 't'})
		}
		src = src[lt:]
		if src == "" {
			break
		}
		end, kind := -1, byte('o')
		switch {
		case strings.HasPrefix(src, "<!--"):
			end, kind = closing(src, "-->"), 's'
		case strings.HasPrefix(src, "<![CDATA["):
			end, kind = closing(src, "]]>"), 't'
		case strings.HasPrefix(src, "<?"):
			end, kind = closing(src, "?>"), 's'
		case strings.HasPrefix(src, "<!"):
			end, kind = closing(src, ">"), 's'
		default:
			end = tagEnd(src)
			if end > 0 {
				switch {
				case src[1] == '/':
					kind = 'c'
				case src[end-2] == '/':
					kind = 's'
				}
			}
		}
		if end < 0 {
			return "", false
		}
		tokens = append(tokens, token{src[:end], kind})
		src = src[end:]
	}

	var out strings.Builder
	depth := 0
	line := func(text string) {
		out.WriteString(strings.Repeat("  ", depth))
		out.WriteString(text)
		out.WriteByte('\n')
	}
	for i := 0; i < len(tokens); i++ {
		t := tokens[i]
		switch t.kind {
		case 'o':
			// <a>text</a> and <a></a> stay on one line.
			if i+2 < len(tokens) && tokens[i+1].kind == 't' && tokens[i+2].kind == 'c' {
				line(t.text + tokens[i+1].text + tokens[i+2].text)
				i += 2
				continue
			}
			if i+1 < len(tokens) && tokens[i+1].kind == 'c' {
				line(t.text + tokens[i+1].text)
				i++
				continue
			}
			line(t.text)
			depth++
		case 'c':
			if depth--; depth < 0 {
				return "", false
			}
			line(t.text)
		default:
			line(t.text)
		}
	}
	if depth != 0 || out.Len() == 0 {
		return "", false
	}
	return out.String(), true
}

// closing returns the index just past the first occurrence of mark.
func closing(s, mark string) int {
	i := strings.Index(s, mark)
	if i < 0 {
		return -1
	}
	return i + len(mark)
}

// tagEnd returns the index just past the tag that s starts with,
// skipping any ">" inside a quoted attribute value.
func tagEnd(s string) int {
	var quote byte
	for i := 1; i < len(s); i++ {
		switch c := s[i]; {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '>':
			return i + 1
		}
	}
	return -1
}
