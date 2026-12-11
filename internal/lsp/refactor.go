package lsp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/gtcesar/pudim/internal/product"
)

// This file turns the server's answers into things a front end can show
// or apply without knowing the protocol: 1-based lines, byte columns, and
// whole new file contents.

// Overlay supplies the text of files the caller holds in memory and that
// may differ from disk, such as unsaved editor buffers. It may be nil.
type Overlay func(path string) (text string, ok bool)

func readThrough(overlay Overlay, path string) (string, error) {
	if overlay != nil {
		if text, ok := overlay(path); ok {
			return text, nil
		}
	}
	data, err := os.ReadFile(path)
	return string(data), err
}

// PositionAt converts a 1-based line and 1-based byte column in text, the
// way compilers and editors report them, to a protocol position.
func PositionAt(text string, line, column int) (Position, error) {
	if line < 1 || column < 1 {
		return Position{}, errors.New("lsp: line and column start at 1")
	}
	lines := strings.Split(text, "\n")
	if line > len(lines) {
		return Position{}, fmt.Errorf("lsp: line %d is past the end of the file", line)
	}
	l := strings.TrimSuffix(lines[line-1], "\r")
	if column > len(l)+1 {
		return Position{}, fmt.Errorf("lsp: column %d is past the end of line %d", column, line)
	}
	return Position{Line: line - 1, Character: ByteToUTF16(l, column-1)}, nil
}

// Ref is one place a symbol is used.
type Ref struct {
	File string `json:"file"`
	// Line is 1-based; Column is a 1-based byte offset, as compilers print.
	Line   int `json:"line"`
	Column int `json:"column"`
	// Text is the line, trimmed, for display.
	Text string `json:"text"`
}

// Refs describes locations for display, sorted by file and position. A
// file that cannot be read still yields its references, without text.
func Refs(locs []Location, overlay Overlay) []Ref {
	lines := map[string][]string{}
	refs := make([]Ref, 0, len(locs))
	for _, loc := range locs {
		path := loc.Path()
		if _, done := lines[path]; !done {
			text, _ := readThrough(overlay, path)
			lines[path] = strings.Split(text, "\n")
		}
		ref := Ref{File: path, Line: loc.Range.Start.Line + 1, Column: loc.Range.Start.Character + 1}
		if n := loc.Range.Start.Line; n < len(lines[path]) {
			l := strings.TrimSuffix(lines[path][n], "\r")
			ref.Column = UTF16ToByte(l, loc.Range.Start.Character) + 1
			ref.Text = strings.TrimSpace(l)
		}
		refs = append(refs, ref)
	}
	sort.SliceStable(refs, func(i, j int) bool {
		a, b := refs[i], refs[j]
		if a.File != b.File {
			return a.File < b.File
		}
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		return a.Column < b.Column
	})
	return refs
}

// Rewrite is one file's contents after a refactoring.
type Rewrite struct {
	Path  string
	Text  string
	Edits int
}

// ErrOutsideWorkspace means a refactoring would change a file that is not
// in the project, such as the standard library or a dependency.
var ErrOutsideWorkspace = errors.New("lsp: the change reaches files outside the project")

// PlanRewrites computes the new contents of every file the edits touch,
// without changing anything. It fails as a whole if any file is outside
// root or any edit does not fit its file, so a refactoring is never half
// applied because of a problem that could have been seen in advance.
func PlanRewrites(root string, edits []FileEdit, overlay Overlay) ([]Rewrite, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, err
	}
	out := make([]Rewrite, 0, len(edits))
	for _, fe := range edits {
		if len(fe.Edits) == 0 {
			continue
		}
		real, err := filepath.EvalSymlinks(fe.Path)
		if err != nil {
			return nil, err
		}
		if rel, err := filepath.Rel(realRoot, real); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return nil, fmt.Errorf("%w: %s", ErrOutsideWorkspace, fe.Path)
		}
		old, err := readThrough(overlay, fe.Path)
		if err != nil {
			return nil, err
		}
		text, err := ApplyEdits(old, fe.Edits)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", fe.Path, err)
		}
		out = append(out, Rewrite{Path: fe.Path, Text: text, Edits: len(fe.Edits)})
	}
	return out, nil
}

// Write replaces the file on disk with the rewrite's text, keeping its
// permissions. The swap is a rename, so a crash leaves the old file or the
// new one, never a truncated mix.
func (r Rewrite) Write() error {
	info, err := os.Stat(r.Path)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(r.Path), "."+product.Command+"-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(r.Text); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), info.Mode().Perm()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), r.Path)
}

// session starts a server for root just long enough to answer about one
// position, given as a 1-based line and byte column of the file on disk.
// It is what the command line and the MCP server use; the editor keeps
// its own long-lived client. Starting gopls costs a few seconds per call.
func session(ctx context.Context, root, file string, line, column int, ask func(*Client, string, Position) error) error {
	file, err := filepath.Abs(file)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	pos, err := PositionAt(string(data), line, column)
	if err != nil {
		return err
	}
	c, err := Start(ctx, root, Options{})
	if err != nil {
		return err
	}
	defer c.Close()
	return ask(c, file, pos)
}

// FindReferences lists the uses of the symbol at a place in a file.
func FindReferences(ctx context.Context, root, file string, line, column int) ([]Ref, error) {
	var refs []Ref
	err := session(ctx, root, file, line, column, func(c *Client, path string, pos Position) error {
		locs, err := c.References(ctx, path, pos)
		refs = Refs(locs, nil)
		return err
	})
	return refs, err
}

// PlanRename computes, without writing anything, the files a rename of
// the symbol at a place in a file would change.
func PlanRename(ctx context.Context, root, file string, line, column int, newName string) ([]Rewrite, error) {
	var plan []Rewrite
	err := session(ctx, root, file, line, column, func(c *Client, path string, pos Position) error {
		edits, err := c.Rename(ctx, path, pos, newName)
		if err != nil {
			return err
		}
		plan, err = PlanRewrites(root, edits, nil)
		return err
	})
	return plan, err
}
