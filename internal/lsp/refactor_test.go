package lsp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gtcesar/pudim/internal/product"
)

const refSrc = "package main\n\n// é: a non-ASCII rune before the call shifts byte columns.\nfunc helper() int { return 1 }\n\nfunc main() {\n\t_, é := helper(), helper()\n\t_ = é\n}\n"

func TestReferencesAndRename(t *testing.T) {
	c, path, _ := startWith(t, refSrc)
	dir := filepath.Dir(path)
	other := filepath.Join(dir, "other.go")
	if err := os.WriteFile(other, []byte("package main\n\nvar _ = helper()\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	c.FilesChanged([]string{other}, nil, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	pos, err := PositionAt(refSrc, 4, 6) // "helper" in its declaration
	if err != nil || pos != (Position{Line: 3, Character: 5}) {
		t.Fatalf("PositionAt = %+v, %v", pos, err)
	}
	var refs []Ref
	// The second file reaches the server asynchronously.
	for deadline := time.Now().Add(60 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		locs, err := c.References(ctx, path, pos)
		if err != nil {
			t.Fatal(err)
		}
		if refs = Refs(locs, nil); len(refs) == 4 || time.Now().After(deadline) {
			break
		}
	}
	if len(refs) != 4 {
		t.Fatalf("References = %+v, want 4", refs)
	}
	// Sorted by file then position; main.go before other.go.
	want := []Ref{
		{path, 4, 6, "func helper() int { return 1 }"},
		{path, 7, 11, "_, é := helper(), helper()"}, // é is two bytes: byte column 11, UTF-16 column 10
		{path, 7, 21, "_, é := helper(), helper()"},
		{other, 3, 9, "var _ = helper()"},
	}
	for i, w := range want {
		if refs[i] != w {
			t.Errorf("ref %d = %+v, want %+v", i, refs[i], w)
		}
	}

	name, ok, err := c.PrepareRename(ctx, path, pos)
	if err != nil || !ok || name != "helper" {
		t.Errorf("PrepareRename = %q, %v, %v", name, ok, err)
	}
	if _, ok, _ := c.PrepareRename(ctx, path, Position{Line: 1, Character: 0}); ok {
		t.Error("PrepareRename on a blank line said yes")
	}

	edits, err := c.Rename(ctx, path, pos, "assist")
	if err != nil || len(edits) != 2 {
		t.Fatalf("Rename = %+v, %v", edits, err)
	}
	// Nothing is on disk yet.
	if data, _ := os.ReadFile(other); strings.Contains(string(data), "assist") {
		t.Fatal("Rename changed a file by itself")
	}
	plan, err := PlanRewrites(dir, edits, func(p string) (string, bool) { return refSrc, p == path })
	if err != nil || len(plan) != 2 {
		t.Fatalf("PlanRewrites = %+v, %v", plan, err)
	}
	for _, r := range plan {
		if strings.Contains(r.Text, "helper") || !strings.Contains(r.Text, "assist()") {
			t.Errorf("%s after rename:\n%s", r.Path, r.Text)
		}
	}
	if err := WriteRewrites(plan); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(other); info.Mode().Perm() != 0o640 {
		t.Errorf("mode after Write = %v, want 0640", info.Mode().Perm())
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "."+product.Command+"-*")); len(left) != 0 {
		t.Errorf("temporary files left behind: %v", left)
	}

	// An invalid identifier is the server's to refuse.
	if _, err := c.Rename(ctx, path, pos, "not valid"); err == nil {
		t.Error("renaming to an invalid identifier succeeded")
	}
}

func TestPlanRewritesRefusesOutsideAndBadEdits(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	outside, _ := filepath.EvalSymlinks(t.TempDir())
	in := filepath.Join(root, "a.go")
	out := filepath.Join(outside, "b.go")
	os.WriteFile(in, []byte("package a\n"), 0o644)
	os.WriteFile(out, []byte("package b\n"), 0o644)
	os.Symlink(out, filepath.Join(root, "link.go"))
	edit := []TextEdit{{Range: Range{Start: Position{0, 8}, End: Position{0, 9}}, NewText: "z"}}

	if plan, err := PlanRewrites(root, []FileEdit{{in, edit}}, nil); err != nil || plan[0].Text != "package z\n" {
		t.Fatalf("plan = %+v, %v", plan, err)
	}
	for _, p := range []string{out, filepath.Join(root, "link.go")} {
		if _, err := PlanRewrites(root, []FileEdit{{in, edit}, {p, edit}}, nil); !errors.Is(err, ErrOutsideWorkspace) {
			t.Errorf("edit to %s: %v, want ErrOutsideWorkspace", p, err)
		}
	}
	// A relative root, as the command line passes, means the same thing.
	t.Chdir(root)
	if plan, err := PlanRewrites(".", []FileEdit{{in, edit}}, nil); err != nil || len(plan) != 1 {
		t.Errorf("plan with a relative root = %+v, %v", plan, err)
	}
	far := []TextEdit{{Range: Range{Start: Position{9, 0}, End: Position{9, 1}}, NewText: "z"}}
	if _, err := PlanRewrites(root, []FileEdit{{in, far}}, nil); err == nil {
		t.Error("an edit past the end of the file was planned")
	}
	if data, _ := os.ReadFile(in); string(data) != "package a\n" {
		t.Error("planning changed a file")
	}
}

func TestPositionAt(t *testing.T) {
	for _, bad := range [][2]int{{0, 1}, {1, 0}, {3, 1}, {1, 5}} {
		if _, err := PositionAt("abc\nd", bad[0], bad[1]); err == nil {
			t.Errorf("PositionAt(%v) succeeded", bad)
		}
	}
	if p, err := PositionAt("aé𝄞x\r\n", 1, 8); err != nil || p != (Position{0, 4}) {
		t.Errorf("PositionAt after wide runes = %+v, %v", p, err)
	}
}
