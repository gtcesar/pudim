package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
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
	// InsertTextFormat is 2 when the text is a snippet: text with
	// places to fill in, written $1 or ${1:default}, and $0 for where
	// the cursor ends.
	InsertTextFormat int `json:"insertTextFormat"`
	TextEdit         *struct {
		NewText string `json:"newText"`
	} `json:"textEdit"`
}

// IsSnippet says whether Text is a snippet rather than plain text.
func (it CompletionItem) IsSnippet() bool { return it.InsertTextFormat == 2 }

// Plain is Text for an editor that has no snippets: the places to fill
// in are replaced by their defaults.
func (it CompletionItem) Plain() string {
	if it.IsSnippet() {
		return PlainSnippet(it.Text())
	}
	return it.Text()
}

// PlainSnippet turns a snippet into the text it inserts when nothing
// is filled in: "${1:name}" becomes "name", "$1" and "$0" nothing, and
// an escaped "\$" a dollar sign.
func PlainSnippet(s string) string {
	var b strings.Builder
	depth := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\\' && i+1 < len(s) && strings.IndexByte("$}\\", s[i+1]) >= 0:
			i++
			b.WriteByte(s[i])
		case c == '$' && i+1 < len(s) && s[i+1] >= '0' && s[i+1] <= '9':
			for i+1 < len(s) && s[i+1] >= '0' && s[i+1] <= '9' {
				i++
			}
		case c == '$' && i+1 < len(s) && s[i+1] == '{':
			j := i + 2
			for j < len(s) && s[j] >= '0' && s[j] <= '9' {
				j++
			}
			if j == i+2 || j >= len(s) || s[j] != ':' && s[j] != '}' {
				b.WriteByte(c)
				continue
			}
			if s[j] == ':' {
				depth++
			}
			i = j
		case c == '}' && depth > 0:
			depth--
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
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
	// Raw is the diagnostic exactly as the server sent it.
	Raw json.RawMessage `json:"-"`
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

// References returns every place the symbol at pos is used in the
// workspace, its declaration included.
func (c *Client) References(ctx context.Context, path string, pos Position) ([]Location, error) {
	var locs []Location
	err := c.Call(ctx, "textDocument/references", map[string]any{
		"textDocument": map[string]any{"uri": FileURI(path)},
		"position":     pos,
		"context":      map[string]any{"includeDeclaration": true},
	}, &locs)
	return locs, err
}

// PrepareRename reports whether the symbol at pos can be renamed, and if
// so its current name. The server's refusal ("no identifier here") comes
// back as the error.
func (c *Client) PrepareRename(ctx context.Context, path string, pos Position) (name string, ok bool, err error) {
	var res *struct {
		Placeholder string `json:"placeholder"`
	}
	err = c.Call(ctx, "textDocument/prepareRename", map[string]any{
		"textDocument": map[string]any{"uri": FileURI(path)},
		"position":     pos,
	}, &res)
	if err != nil || res == nil || res.Placeholder == "" {
		return "", false, err
	}
	return res.Placeholder, true, nil
}

// FileEdit is the set of edits a refactoring makes to one file.
type FileEdit struct {
	Path  string
	Edits []TextEdit
}

// Rename returns the edits that rename the symbol at pos to newName
// everywhere it is used. Nothing is changed: applying them is the caller's
// business.
//
// Known limitation: a rename that needs files or directories moved, such
// as renaming a package, is refused rather than half applied.
func (c *Client) Rename(ctx context.Context, path string, pos Position, newName string) ([]FileEdit, error) {
	var raw json.RawMessage
	err := c.Call(ctx, "textDocument/rename", map[string]any{
		"textDocument": map[string]any{"uri": FileURI(path)},
		"position":     pos,
		"newName":      newName,
	}, &raw)
	if err != nil {
		return nil, err
	}
	return parseWorkspaceEdit(raw)
}

// parseWorkspaceEdit reads a WorkspaceEdit in either of its two shapes
// into per-file edits, in the order the server gave. An edit that creates,
// renames or deletes files is refused rather than half applied.
func parseWorkspaceEdit(raw json.RawMessage) ([]FileEdit, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var res struct {
		Changes         map[string][]TextEdit `json:"changes"`
		DocumentChanges []struct {
			Kind         string `json:"kind"` // set on create, rename and delete operations
			TextDocument struct {
				URI string `json:"uri"`
			} `json:"textDocument"`
			Edits []TextEdit `json:"edits"`
		} `json:"documentChanges"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, err
	}
	byPath := map[string][]TextEdit{}
	var order []string
	add := func(uri string, edits []TextEdit) {
		p := PathFromURI(uri)
		if _, seen := byPath[p]; !seen {
			order = append(order, p)
		}
		byPath[p] = append(byPath[p], edits...)
	}
	for _, dc := range res.DocumentChanges {
		if dc.Kind != "" {
			return nil, errors.New("lsp: this change creates or moves files, which is not supported yet")
		}
		add(dc.TextDocument.URI, dc.Edits)
	}
	if len(res.DocumentChanges) == 0 {
		uris := make([]string, 0, len(res.Changes))
		for uri := range res.Changes {
			uris = append(uris, uri)
		}
		sort.Strings(uris)
		for _, uri := range uris {
			add(uri, res.Changes[uri])
		}
	}
	out := make([]FileEdit, 0, len(order))
	for _, p := range order {
		out = append(out, FileEdit{Path: p, Edits: byPath[p]})
	}
	return out, nil
}
