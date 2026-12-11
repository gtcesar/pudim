package lsp

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

const symSrc = `package main

import "fmt"

const limit = 3

// Server é the thing.
type Server struct {
	Addr string
	port int
}

func (s *Server) Listen() error { return nil }

type Runner interface {
	Run() error
}

var é, counter = 1, 2

func main() { fmt.Println(limit, é, counter) }
`

func TestDocumentSymbols(t *testing.T) {
	c, path, _ := startWith(t, symSrc)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	syms, err := c.DocumentSymbols(ctx, path, symSrc)
	if err != nil {
		t.Fatal(err)
	}
	type row struct {
		name, kind string
		line, col  int
		depth      int
		wantDetail bool
	}
	want := []row{
		{"limit", "constant", 5, 7, 0, false},
		{"Server", "struct", 8, 6, 0, false},
		{"Addr", "field", 9, 2, 1, true},
		{"port", "field", 10, 2, 1, true},
		{"(*Server).Listen", "method", 13, 18, 0, true},
		{"Runner", "interface", 15, 6, 0, false},
		{"Run", "method", 16, 2, 1, true},
		{"é", "variable", 19, 5, 0, false},
		{"counter", "variable", 19, 9, 0, false}, // after the two-byte é
		{"main", "function", 21, 6, 0, true},
	}
	if len(syms) != len(want) {
		t.Fatalf("got %d symbols, want %d: %+v", len(syms), len(want), syms)
	}
	for i, w := range want {
		s := syms[i]
		if s.Name != w.name || s.Kind != w.kind || s.Line != w.line || s.Column != w.col || s.Depth != w.depth {
			t.Errorf("symbol %d = %+v, want %+v", i, s, w)
		}
		if w.wantDetail && s.Detail == "" {
			t.Errorf("symbol %s has no detail", s.Name)
		}
	}
}

func TestWorkspaceSymbols(t *testing.T) {
	c, path, _ := startWith(t, symSrc)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	root := filepath.Dir(path)

	syms, err := c.WorkspaceSymbols(ctx, "Listen", root, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(syms) != 1 || syms[0].File != path || syms[0].Line != 13 || syms[0].Column != 18 || syms[0].Kind != "method" {
		t.Errorf("WorkspaceSymbols(Listen) = %+v", syms)
	}
	// Println lives in the standard library: found without a root,
	// filtered out with one.
	in, err := c.WorkspaceSymbols(ctx, "Println", root, nil)
	if err != nil || len(in) != 0 {
		t.Errorf("symbols outside the project were returned: %+v, %v", in, err)
	}
}

func TestOneShotSymbols(t *testing.T) {
	c, path, _ := startWith(t, symSrc)
	c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	root := filepath.Dir(path)
	syms, err := FileSymbols(ctx, root, path)
	if err != nil || len(syms) != 10 {
		t.Errorf("FileSymbols = %d symbols, %v", len(syms), err)
	}
	found, err := FindSymbols(ctx, root, "Runner")
	if err != nil || len(found) == 0 || found[0].Name != "Runner" || found[0].Line != 15 {
		t.Errorf("FindSymbols(Runner) = %+v, %v", found, err)
	}
}
