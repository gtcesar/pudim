package lsp

import (
	"context"
	"encoding/json"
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
