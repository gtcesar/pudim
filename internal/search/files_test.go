package search

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestFiles(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{
		"main.go", "internal/ui/window.go", "internal/ui/windowing_test.go", "docs/window-notes.md",
		"internal/win/dow.go", ".env", ".git/window.go", "vendor/x/window.go", "node_modules/window.js", "README.md",
	} {
		path := filepath.Join(root, filepath.FromSlash(name))
		os.MkdirAll(filepath.Dir(path), 0o755)
		os.WriteFile(path, []byte("x"), 0o644)
	}
	os.Symlink(filepath.Join(root, "main.go"), filepath.Join(root, "window-link.go"))
	ctx := context.Background()

	got, truncated, err := Files(ctx, root, "Window", 0)
	want := []string{
		"internal/ui/window.go",         // name starts with it, shortest
		"docs/window-notes.md",          //
		"internal/ui/windowing_test.go", //
		"internal/win/dow.go",           // letters in order across the path
	}
	if err != nil || truncated || !reflect.DeepEqual(got, want) {
		t.Errorf("Files(window) = %q, %v, %v", got, truncated, err)
	}
	if got, _, _ := Files(ctx, root, "ui/win", 0); len(got) != 2 || got[0] != "internal/ui/window.go" {
		t.Errorf("Files(ui/win) = %q", got)
	}
	if got, _, _ := Files(ctx, root, "uiwgo", 0); len(got) == 0 || got[0] != "internal/ui/window.go" {
		t.Errorf("Files(uiwgo) = %q", got)
	}
	if got, _, _ := Files(ctx, root, "env", 0); len(got) != 0 {
		t.Errorf("a hidden file was found: %q", got)
	}
	if got, truncated, _ := Files(ctx, root, "o", 2); len(got) != 2 || !truncated {
		t.Errorf("limit: %q truncated=%v", got, truncated)
	}
	if _, _, err := Files(ctx, root, "  ", 0); !errors.Is(err, ErrBadQuery) {
		t.Errorf("empty query: %v", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := Files(cancelled, root, "x", 0); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
}
