package lsp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Implementation returns, for an interface or one of its methods at
// pos, the types and methods that implement it; for a concrete type or
// method, the interfaces it satisfies. Empty when there is none; an
// error, in the server's words, when the symbol is of a kind that
// cannot have any, such as a plain function.
func (c *Client) Implementation(ctx context.Context, path string, pos Position) ([]Location, error) {
	var raw json.RawMessage
	err := c.Call(ctx, "textDocument/implementation", map[string]any{
		"textDocument": map[string]any{"uri": FileURI(path)},
		"position":     pos,
	}, &raw)
	if err != nil || len(raw) == 0 || string(raw) == "null" {
		return nil, err
	}
	var locs []Location
	if raw[0] == '[' {
		err = json.Unmarshal(raw, &locs)
	} else {
		locs = make([]Location, 1)
		err = json.Unmarshal(raw, &locs[0])
	}
	return locs, err
}

// FindImplementations lists the implementations of the symbol at a
// place in a file, as FindReferences lists its uses.
func FindImplementations(ctx context.Context, root, file string, line, column int) ([]Ref, error) {
	var refs []Ref
	err := session(ctx, root, file, line, column, func(c *Client, path string, pos Position) error {
		locs, err := c.Implementation(ctx, path, pos)
		refs = Refs(locs, nil)
		return err
	})
	return refs, err
}

// Hint kinds, as the protocol numbers them.
const (
	HintType      = 1
	HintParameter = 2
)

// Hint is something the source leaves unsaid that the server can say:
// the type of a variable declared with :=, the name of the parameter an
// argument goes to, the value of a constant.
type Hint struct {
	// Line and Column are 1-based; the column counts bytes.
	Line   int `json:"line"`
	Column int `json:"column"`
	// Label is the text, trimmed: "int", "timeout:", "= 3".
	Label string `json:"label"`
	// Kind is "type", "parameter" or "" for the rest.
	Kind string `json:"kind,omitempty"`
	// Of is the variable a type hint is about, written before it.
	Of string `json:"of,omitempty"`
}

// hintSettings are the hints asked of gopls, which gives none unless
// told which. Composite literal types and function type parameters are
// left out: they repeat what the line already says.
var hintSettings = map[string]bool{
	"assignVariableTypes":    true,
	"rangeVariableTypes":     true,
	"parameterNames":         true,
	"constantValues":         true,
	"compositeLiteralFields": true,
}

// InlayHints returns the hints for lines first to last (0-based,
// inclusive) of a document open in the server; text is its current
// content, used to turn positions into byte columns and to name what a
// type hint is about.
func (c *Client) InlayHints(ctx context.Context, path, text string, first, last int) ([]Hint, error) {
	var raw []struct {
		Position Position        `json:"position"`
		Label    json.RawMessage `json:"label"`
		Kind     int             `json:"kind"`
	}
	lines := strings.Split(text, "\n")
	// The server refuses a range that ends past the file.
	first, last = max(first, 0), min(last, len(lines)-1)
	if first > last {
		return []Hint{}, nil
	}
	end := Position{Line: last, Character: ByteToUTF16(lines[last], len(lines[last]))}
	err := c.Call(ctx, "textDocument/inlayHint", map[string]any{
		"textDocument": map[string]any{"uri": FileURI(path)},
		"range":        Range{Start: Position{Line: first}, End: end},
	}, &raw)
	if err != nil {
		return nil, err
	}
	hints := make([]Hint, 0, len(raw))
	for _, r := range raw {
		// The label is a string or a list of parts with a value each.
		var label string
		if json.Unmarshal(r.Label, &label) != nil {
			var parts []struct {
				Value string `json:"value"`
			}
			if json.Unmarshal(r.Label, &parts) != nil {
				continue
			}
			for _, p := range parts {
				label += p.Value
			}
		}
		// The server answers for the whole declaration the range
		// touches: what is outside the lines asked for is dropped.
		if label = strings.TrimSpace(label); label == "" || r.Position.Line < first || r.Position.Line > last {
			continue
		}
		line := strings.TrimSuffix(lines[r.Position.Line], "\r")
		col := UTF16ToByte(line, r.Position.Character)
		h := Hint{Line: r.Position.Line + 1, Column: col + 1, Label: label}
		switch r.Kind {
		case HintType:
			h.Kind = "type"
		case HintParameter:
			h.Kind = "parameter"
		}
		if r.Kind == HintType {
			h.Of = identBefore(line, col)
		}
		hints = append(hints, h)
	}
	sort.SliceStable(hints, func(i, j int) bool {
		return hints[i].Line < hints[j].Line || hints[i].Line == hints[j].Line && hints[i].Column < hints[j].Column
	})
	return hints, nil
}

// identBefore is the identifier that ends at byte col of a line.
func identBefore(line string, col int) string {
	if col > len(line) {
		col = len(line)
	}
	start := col
	for start > 0 {
		r, size := utf8.DecodeLastRuneInString(line[:start])
		if r != '_' && !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			break
		}
		start -= size
	}
	return line[start:col]
}

// LineHints folds hints into one short text per line (1-based), for an
// editor that can write beside a line but not inside it: the types and
// values first, a type after its variable ("n int, err error", "= 10"),
// then the parameter and field names the line's arguments go to, in order ("‹ctx, name›").
func LineHints(hints []Hint) map[int]string {
	type parts struct{ said, params []string }
	by := map[int]*parts{}
	for _, h := range hints {
		p := by[h.Line]
		if p == nil {
			p = &parts{}
			by[h.Line] = p
		}
		switch {
		case h.Kind == "parameter":
			p.params = append(p.params, strings.TrimSuffix(h.Label, ":"))
		case h.Of != "":
			p.said = append(p.said, h.Of+" "+h.Label)
		default:
			p.said = append(p.said, h.Label)
		}
	}
	out := make(map[int]string, len(by))
	for line, p := range by {
		text := strings.Join(p.said, ", ")
		if len(p.params) > 0 {
			if text != "" {
				text += "  "
			}
			text += "‹" + strings.Join(p.params, ", ") + "›"
		}
		out[line] = text
	}
	return out
}

// FileHints starts a server for root just long enough to give the hints
// of a file on disk, for lines from to to (1-based, inclusive; to 0
// means the end of the file).
func FileHints(ctx context.Context, root, file string, from, to int) ([]Hint, error) {
	file, err := filepath.Abs(file)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	text := string(data)
	count := strings.Count(text, "\n") + 1
	if to <= 0 || to > count {
		to = count
	}
	from = max(from, 1)
	if from > to {
		return []Hint{}, nil
	}
	c, err := Start(ctx, root, Options{})
	if err != nil {
		return nil, err
	}
	defer c.Close()
	if err := c.DidOpen(file, text); err != nil {
		return nil, err
	}
	return c.InlayHints(ctx, file, text, from-1, to-1)
}

// FindDefinition says where the symbol at a place in a file is declared.
func FindDefinition(ctx context.Context, root, file string, line, column int) ([]Ref, error) {
	var refs []Ref
	err := session(ctx, root, file, line, column, func(c *Client, path string, pos Position) error {
		locs, err := c.Definition(ctx, path, pos)
		refs = Refs(locs, nil)
		return err
	})
	return refs, err
}

// HoverAt is the server's description of the symbol at a place in a
// file: its declaration and its documentation, as plain text.
func HoverAt(ctx context.Context, root, file string, line, column int) (string, error) {
	var text string
	err := session(ctx, root, file, line, column, func(c *Client, path string, pos Position) error {
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if err := c.DidOpen(path, string(data)); err != nil {
			return err
		}
		text, err = c.Hover(ctx, path, pos)
		return err
	})
	return text, err
}
