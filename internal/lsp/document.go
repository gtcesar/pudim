package lsp

import (
	"context"
	"encoding/json"
	"strings"
)

// Position is a zero-based line and UTF-16 code unit offset, as LSP defines it.
type Position struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}

// CompletionItem is the subset of an LSP completion item the editor uses.
type CompletionItem struct {
	Label      string `json:"label"`
	Kind       int    `json:"kind"`
	Detail     string `json:"detail"`
	InsertText string `json:"insertText"`
	SortText   string `json:"sortText"`
	FilterText string `json:"filterText"`
	TextEdit   *struct {
		NewText string `json:"newText"`
	} `json:"textEdit"`
}

// Text returns what should be inserted when the item is accepted.
func (it CompletionItem) Text() string {
	switch {
	case it.TextEdit != nil && it.TextEdit.NewText != "":
		return it.TextEdit.NewText
	case it.InsertText != "":
		return it.InsertText
	}
	return it.Label
}

// DidOpen tells the server the editor now owns the contents of path.
func (c *Client) DidOpen(path, text string) error {
	return c.Notify("textDocument/didOpen", map[string]any{
		"textDocument": map[string]any{
			"uri": FileURI(path), "languageId": "go", "version": 1, "text": text,
		},
	})
}

// DidChange replaces the whole document. Full sync is enough for now;
// incremental sync is an optimisation for large files.
func (c *Client) DidChange(path string, version int, text string) error {
	return c.Notify("textDocument/didChange", map[string]any{
		"textDocument":   map[string]any{"uri": FileURI(path), "version": version},
		"contentChanges": []map[string]any{{"text": text}},
	})
}

// DidSave tells the server the document was written to disk.
func (c *Client) DidSave(path string) error {
	return c.Notify("textDocument/didSave", map[string]any{
		"textDocument": map[string]any{"uri": FileURI(path)},
	})
}

// DidClose tells the server the editor no longer owns the document, so the
// file on disk is the truth again.
func (c *Client) DidClose(path string) error {
	return c.Notify("textDocument/didClose", map[string]any{
		"textDocument": map[string]any{"uri": FileURI(path)},
	})
}

// DidChangeWatchedFiles tells the server that files changed on disk outside
// the editor, such as go.mod after "go get". Without it the server keeps
// working from what it last read.
func (c *Client) DidChangeWatchedFiles(paths ...string) error {
	return c.FilesChanged(nil, paths, nil)
}

// FilesChanged tells the server which files were created, changed or
// deleted on disk.
func (c *Client) FilesChanged(created, changed, deleted []string) error {
	var changes []map[string]any
	for kind, paths := range map[int][]string{1: created, 2: changed, 3: deleted} {
		for _, p := range paths {
			changes = append(changes, map[string]any{"uri": FileURI(p), "type": kind})
		}
	}
	if len(changes) == 0 {
		return nil
	}
	return c.Notify("workspace/didChangeWatchedFiles", map[string]any{"changes": changes})
}

// Completion asks for the proposals at pos.
func (c *Client) Completion(ctx context.Context, path string, pos Position) ([]CompletionItem, error) {
	var raw json.RawMessage
	err := c.Call(ctx, "textDocument/completion", map[string]any{
		"textDocument": map[string]any{"uri": FileURI(path)},
		"position":     pos,
	}, &raw)
	if err != nil || len(raw) == 0 || string(raw) == "null" {
		return nil, err
	}
	// The result is either a CompletionList or a bare array of items.
	var list struct {
		Items []CompletionItem `json:"items"`
	}
	if raw[0] == '[' {
		err = json.Unmarshal(raw, &list.Items)
	} else {
		err = json.Unmarshal(raw, &list)
	}
	return list.Items, err
}

// Diagnostic severities, as LSP numbers them.
const (
	SeverityError   = 1
	SeverityWarning = 2
	SeverityInfo    = 3
	SeverityHint    = 4
)

// Diagnostic is a problem the server found in a document.
type Diagnostic struct {
	Range    Range  `json:"range"`
	Severity int    `json:"severity"`
	Source   string `json:"source"`
	Message  string `json:"message"`
}

// Location is a place in a file.
type Location struct {
	URI   string `json:"uri"`
	Range Range  `json:"range"`
}

// Path is the location's file path.
func (l Location) Path() string { return PathFromURI(l.URI) }

// Definition returns where the symbol at pos is defined. The result is
// empty when there is nothing to jump to.
func (c *Client) Definition(ctx context.Context, path string, pos Position) ([]Location, error) {
	var raw json.RawMessage
	err := c.Call(ctx, "textDocument/definition", map[string]any{
		"textDocument": map[string]any{"uri": FileURI(path)},
		"position":     pos,
	}, &raw)
	if err != nil || len(raw) == 0 || string(raw) == "null" {
		return nil, err
	}
	// The result is one Location or an array of them.
	var locs []Location
	if raw[0] == '[' {
		err = json.Unmarshal(raw, &locs)
	} else {
		locs = make([]Location, 1)
		err = json.Unmarshal(raw, &locs[0])
	}
	return locs, err
}

// Hover returns the server's description of the symbol at pos: usually its
// declaration followed by its documentation, as plain text. It is empty
// when there is nothing to say.
func (c *Client) Hover(ctx context.Context, path string, pos Position) (string, error) {
	var res *struct {
		Contents struct {
			Value string `json:"value"`
		} `json:"contents"`
	}
	err := c.Call(ctx, "textDocument/hover", map[string]any{
		"textDocument": map[string]any{"uri": FileURI(path)},
		"position":     pos,
	}, &res)
	if err != nil || res == nil {
		return "", err
	}
	return strings.TrimSpace(res.Contents.Value), nil
}

// FoldingRange is a block that can be collapsed: lines StartLine+1 through
// EndLine are hidden and StartLine stays visible. Lines are zero-based.
type FoldingRange struct {
	StartLine int    `json:"startLine"`
	EndLine   int    `json:"endLine"`
	Kind      string `json:"kind,omitempty"` // "comment", "imports" or empty
}

// FoldingRanges returns the collapsible blocks of the document as the
// server currently sees it.
func (c *Client) FoldingRanges(ctx context.Context, path string) ([]FoldingRange, error) {
	var ranges []FoldingRange
	err := c.Call(ctx, "textDocument/foldingRange", map[string]any{
		"textDocument": map[string]any{"uri": FileURI(path)},
	}, &ranges)
	return ranges, err
}

// Formatting returns the edits that gofmt the document as the server
// currently sees it. It fails when the document does not parse.
func (c *Client) Formatting(ctx context.Context, path string) ([]TextEdit, error) {
	var edits []TextEdit
	err := c.Call(ctx, "textDocument/formatting", map[string]any{
		"textDocument": map[string]any{"uri": FileURI(path)},
		"options":      map[string]any{"tabSize": 4, "insertSpaces": false},
	}, &edits)
	return edits, err
}

// OrganizeImports returns the edits that add missing imports and remove
// unused ones in the document, or nothing when the imports are already
// right.
func (c *Client) OrganizeImports(ctx context.Context, path string) ([]TextEdit, error) {
	uri := FileURI(path)
	var actions []struct {
		Kind string `json:"kind"`
		Edit *struct {
			Changes         map[string][]TextEdit `json:"changes"`
			DocumentChanges []struct {
				TextDocument struct {
					URI string `json:"uri"`
				} `json:"textDocument"`
				Edits []TextEdit `json:"edits"`
			} `json:"documentChanges"`
		} `json:"edit"`
	}
	err := c.Call(ctx, "textDocument/codeAction", map[string]any{
		"textDocument": map[string]any{"uri": uri},
		"range":        Range{},
		"context": map[string]any{
			"diagnostics": []any{},
			"only":        []string{"source.organizeImports"},
		},
	}, &actions)
	if err != nil {
		return nil, err
	}
	var edits []TextEdit
	for _, a := range actions {
		if a.Kind != "source.organizeImports" || a.Edit == nil {
			continue
		}
		// Servers use either shape; only edits to this document are taken.
		edits = append(edits, a.Edit.Changes[uri]...)
		for _, dc := range a.Edit.DocumentChanges {
			if dc.TextDocument.URI == uri {
				edits = append(edits, dc.Edits...)
			}
		}
	}
	return edits, nil
}
