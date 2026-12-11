package lsp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// Symbol is a declaration: a function, type, method, field, variable or
// constant. Lines are 1-based and columns 1-based byte offsets.
type Symbol struct {
	Name string `json:"name"`
	// Kind is a lower-case word such as "function", "method" or "struct".
	Kind string `json:"kind"`
	// Detail is the signature or type, when the server gives one.
	Detail string `json:"detail,omitempty"`
	// File is set for workspace symbols; document symbols belong to the
	// file that was asked about.
	File   string `json:"file,omitempty"`
	Line   int    `json:"line"`
	Column int    `json:"column"`
	// Depth is the nesting inside a document: 0 for top-level
	// declarations, 1 for the fields and methods of a type.
	Depth int `json:"depth,omitempty"`
	// Container is the package or type a workspace symbol belongs to.
	Container string `json:"container,omitempty"`
}

var symbolKinds = map[int]string{
	1: "file", 2: "module", 3: "namespace", 4: "package", 5: "class", 6: "method", 7: "property",
	8: "field", 9: "constructor", 10: "enum", 11: "interface", 12: "function", 13: "variable",
	14: "constant", 15: "string", 16: "number", 17: "boolean", 18: "array", 19: "object", 20: "key",
	21: "null", 22: "enum member", 23: "struct", 24: "event", 25: "operator", 26: "type parameter",
}

func kindName(k int) string {
	if name, ok := symbolKinds[k]; ok {
		return name
	}
	return "symbol"
}

type documentSymbol struct {
	Name           string           `json:"name"`
	Detail         string           `json:"detail"`
	Kind           int              `json:"kind"`
	SelectionRange Range            `json:"selectionRange"`
	Children       []documentSymbol `json:"children"`
}

// DocumentSymbols returns the declarations of a document in source order,
// nested ones after their parent with a greater Depth. text is the
// document as the server has it, used to turn positions into byte columns.
func (c *Client) DocumentSymbols(ctx context.Context, path, text string) ([]Symbol, error) {
	var syms []documentSymbol
	err := c.Call(ctx, "textDocument/documentSymbol", map[string]any{
		"textDocument": map[string]any{"uri": FileURI(path)},
	}, &syms)
	if err != nil {
		return nil, err
	}
	lines := strings.Split(text, "\n")
	var out []Symbol
	var add func([]documentSymbol, int)
	add = func(list []documentSymbol, depth int) {
		for _, s := range list {
			line, col := place(lines, s.SelectionRange.Start)
			out = append(out, Symbol{Name: s.Name, Kind: kindName(s.Kind), Detail: s.Detail, Line: line, Column: col, Depth: depth})
			add(s.Children, depth+1)
		}
	}
	add(syms, 0)
	return out, nil
}

// place converts a protocol position to a 1-based line and byte column.
func place(lines []string, pos Position) (line, column int) {
	if pos.Line < len(lines) {
		return pos.Line + 1, UTF16ToByte(strings.TrimSuffix(lines[pos.Line], "\r"), pos.Character) + 1
	}
	return pos.Line + 1, pos.Character + 1
}

// WorkspaceSymbols finds declarations by name across the workspace, best
// match first as the server ranks them. Only symbols in files under root
// are returned, which leaves out the standard library and dependencies;
// an empty root returns everything.
func (c *Client) WorkspaceSymbols(ctx context.Context, query, root string, overlay Overlay) ([]Symbol, error) {
	var raw []struct {
		Name          string          `json:"name"`
		Kind          int             `json:"kind"`
		ContainerName string          `json:"containerName"`
		Location      json.RawMessage `json:"location"`
	}
	if err := c.Call(ctx, "workspace/symbol", map[string]any{"query": query}, &raw); err != nil {
		return nil, err
	}
	files := map[string][]string{}
	out := make([]Symbol, 0, len(raw))
	for _, s := range raw {
		var loc Location
		if json.Unmarshal(s.Location, &loc) != nil || loc.URI == "" {
			continue
		}
		path := loc.Path()
		if root != "" {
			if rel, err := filepath.Rel(root, path); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				continue
			}
		}
		if _, read := files[path]; !read {
			text, _ := readThrough(overlay, path)
			files[path] = strings.Split(text, "\n")
		}
		line, col := place(files[path], loc.Range.Start)
		out = append(out, Symbol{Name: s.Name, Kind: kindName(s.Kind), File: path, Line: line, Column: col, Container: s.ContainerName})
	}
	return out, nil
}

// FileSymbols returns the outline of a file on disk, starting a server
// for the purpose; see session for the cost.
func FileSymbols(ctx context.Context, root, file string) ([]Symbol, error) {
	file, err := filepath.Abs(file)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	c, err := Start(ctx, root, Options{})
	if err != nil {
		return nil, err
	}
	defer c.Close()
	return c.DocumentSymbols(ctx, file, string(data))
}

// FindSymbols searches the project's declarations by name, starting a
// server for the purpose.
func FindSymbols(ctx context.Context, root, query string) ([]Symbol, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}
	c, err := Start(ctx, root, Options{})
	if err != nil {
		return nil, err
	}
	defer c.Close()
	return c.WorkspaceSymbols(ctx, query, root, nil)
}
