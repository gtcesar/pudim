package lsp

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// These tests talk to a real gopls; they are skipped when it is not installed.

const source = `package main

import "strings"

func main() {
	_ = strings.
}
`

func startInTempModule(t *testing.T) (*Client, string) {
	t.Helper()
	if _, err := exec.LookPath("gopls"); err != nil {
		t.Skip("gopls not installed")
	}
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	write("go.mod", "module example.test/poc\n\ngo 1.21\n")
	path := write("main.go", source)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c, err := Start(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	if err := c.DidOpen(path, source); err != nil {
		t.Fatal(err)
	}
	return c, path
}

func TestCompletion(t *testing.T) {
	c, path := startInTempModule(t)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	// Line 5 is "\t_ = strings."; column 13 is right after the dot.
	began := time.Now()
	items, err := c.Completion(ctx, path, Position{Line: 5, Character: 13})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("cold completion: %d items in %s", len(items), time.Since(began).Round(time.Millisecond))

	found := false
	for _, it := range items {
		if it.Label == "Contains" {
			found = true
			if it.Text() != "Contains" {
				t.Errorf("Text() = %q, want Contains", it.Text())
			}
		}
	}
	if !found {
		t.Fatalf("strings.Contains not among %d completion items", len(items))
	}

	began = time.Now()
	if _, err := c.Completion(ctx, path, Position{Line: 5, Character: 13}); err != nil {
		t.Fatal(err)
	}
	warm := time.Since(began)
	t.Logf("warm completion: %s", warm.Round(time.Millisecond))
}

func TestCallCancelled(t *testing.T) {
	c, path := startInTempModule(t)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := c.Completion(ctx, path, Position{Line: 5, Character: 13})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	// The connection must still be usable after a cancelled call.
	ctx, cancel = context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := c.Completion(ctx, path, Position{Line: 5, Character: 13}); err != nil {
		t.Fatalf("call after cancel: %v", err)
	}
}

func TestCloseStopsProcess(t *testing.T) {
	c, _ := startInTempModule(t)
	c.Close()
	if c.cmd.ProcessState == nil {
		t.Fatal("gopls process was not reaped by Close")
	}
	if err := c.Call(context.Background(), "textDocument/hover", nil, nil); err == nil {
		t.Fatal("Call after Close succeeded")
	}
}
