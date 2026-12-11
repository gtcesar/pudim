package lsp

import (
	"context"
	"encoding/json"
	"strings"
)

// Signature describes the call the cursor is inside.
type Signature struct {
	// Label is the function's signature, such as "add(a int, b int) int".
	Label string
	// Doc is the function's documentation, possibly empty.
	Doc string
	// ParamStart and ParamEnd are byte offsets in Label of the parameter
	// being typed; both are zero when it is not known.
	ParamStart, ParamEnd int
}

// SignatureHelp returns the signature of the call around pos, or nil when
// pos is not inside the arguments of a call.
func (c *Client) SignatureHelp(ctx context.Context, path string, pos Position) (*Signature, error) {
	var res *struct {
		Signatures []struct {
			Label         string          `json:"label"`
			Documentation json.RawMessage `json:"documentation"`
			Parameters    []struct {
				// A string here: label offsets are not asked for.
				Label json.RawMessage `json:"label"`
			} `json:"parameters"`
			ActiveParameter *int `json:"activeParameter"`
		} `json:"signatures"`
		ActiveSignature int `json:"activeSignature"`
		ActiveParameter int `json:"activeParameter"`
	}
	err := c.Call(ctx, "textDocument/signatureHelp", map[string]any{
		"textDocument": map[string]any{"uri": FileURI(path)},
		"position":     pos,
	}, &res)
	if err != nil || res == nil || len(res.Signatures) == 0 {
		return nil, err
	}
	i := res.ActiveSignature
	if i < 0 || i >= len(res.Signatures) {
		i = 0
	}
	s := res.Signatures[i]
	sig := &Signature{Label: s.Label}
	// Documentation is a string or {kind, value}.
	var text string
	var marked struct {
		Value string `json:"value"`
	}
	if json.Unmarshal(s.Documentation, &text) == nil {
		sig.Doc = strings.TrimSpace(text)
	} else if json.Unmarshal(s.Documentation, &marked) == nil {
		sig.Doc = strings.TrimSpace(marked.Value)
	}

	active := res.ActiveParameter
	if s.ActiveParameter != nil {
		active = *s.ActiveParameter
	}
	// Each parameter's text is looked for after the previous one, so two
	// parameters spelled alike are told apart.
	from := 0
	for n, p := range s.Parameters {
		var label string
		if json.Unmarshal(p.Label, &label) != nil || label == "" {
			break
		}
		at := strings.Index(s.Label[from:], label)
		if at < 0 {
			break
		}
		start := from + at
		from = start + len(label)
		if n == active {
			sig.ParamStart, sig.ParamEnd = start, from
			break
		}
	}
	return sig, nil
}
