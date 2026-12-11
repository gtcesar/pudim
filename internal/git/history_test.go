package git

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBranches(t *testing.T) {
	root, ctx := repo(t)
	names := func() string {
		bs, err := Branches(ctx, root)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, b := range bs {
			n := b.Name
			if b.Current {
				n = "*" + n
			}
			out = append(out, n)
		}
		return strings.Join(out, " ")
	}
	if got := names(); got != "*main" {
		t.Fatalf("branches = %q", got)
	}
	// Uncommitted work comes along to a new branch.
	put(t, root, "a.txt", "one\nedited\n")
	if err := CreateBranch(ctx, root, "feature/x"); err != nil {
		t.Fatal(err)
	}
	if got := names(); got != "*feature/x main" {
		t.Errorf("after creating: %q", got)
	}
	if data, _ := os.ReadFile(filepath.Join(root, "a.txt")); string(data) != "one\nedited\n" {
		t.Errorf("the edit was lost: %q", data)
	}
	if err := CreateBranch(ctx, root, "feature/x"); err == nil {
		t.Error("creating a branch that exists succeeded")
	}
	if err := Switch(ctx, root, "main"); err != nil {
		t.Fatal(err)
	}
	if got := names(); got != "*main feature/x" {
		t.Errorf("after switching back: %q", got)
	}

	// A switch that would overwrite uncommitted work is refused, and the
	// work is still there.
	Stage(ctx, root, "a.txt")
	Commit(ctx, root, "edit on main")
	Switch(ctx, root, "feature/x")
	put(t, root, "a.txt", "precious\n")
	if err := Switch(ctx, root, "main"); err == nil {
		t.Error("a switch over conflicting changes succeeded")
	}
	if data, _ := os.ReadFile(filepath.Join(root, "a.txt")); string(data) != "precious\n" {
		t.Errorf("the refused switch changed the file: %q", data)
	}

	for _, bad := range []string{"", "-f", "--orphan=x", "a b", "a..b", "x\ny", "nope"} {
		if err := Switch(ctx, root, bad); err == nil {
			t.Errorf("Switch(%q) succeeded", bad)
		}
	}
	for _, bad := range []string{"", "-D", "a b", "a..b", "ends.lock"} {
		if err := CreateBranch(ctx, root, bad); !errors.Is(err, ErrBadRef) {
			t.Errorf("CreateBranch(%q) = %v, want ErrBadRef", bad, err)
		}
	}
	// A tag with a branch-like name is not a branch to switch to.
	run(ctx, root, "tag", "v1")
	if err := Switch(ctx, root, "v1"); err == nil {
		t.Error("switched to a tag")
	}
}

func TestLogAndShow(t *testing.T) {
	root, ctx := repo(t)
	put(t, root, "a.txt", "one\ntwo\n")
	Stage(ctx, root, "a.txt")
	Commit(ctx, root, "second: with \x1f and \"quotes\"")
	put(t, root, "dir/b.txt", "bee two\n")
	Stage(ctx, root, "dir/b.txt")
	Commit(ctx, root, "third")

	log, err := Log(ctx, root, 0, "")
	if err != nil || len(log) != 3 || log[0].Subject != "third" || log[2].Subject != "first" {
		t.Fatalf("Log = %+v, %v", log, err)
	}
	c := log[0]
	if len(c.Hash) < 40 || !strings.HasPrefix(c.Hash, c.Short) || c.Author != "T" || !strings.Contains(c.Date, "T") {
		t.Errorf("commit = %+v", c)
	}
	if log, _ := Log(ctx, root, 2, ""); len(log) != 2 {
		t.Errorf("Log with n=2 returned %d", len(log))
	}
	if log, _ := Log(ctx, root, 0, filepath.Join(root, "a.txt")); len(log) != 2 || log[0].Subject == "third" {
		t.Errorf("Log of a.txt = %+v", log)
	}
	if _, err := Log(ctx, root, 0, "/etc/passwd"); !errors.Is(err, ErrBadPath) {
		t.Errorf("Log of an outside path: %v", err)
	}

	out, err := Show(ctx, root, log[0].Short)
	if err != nil || !strings.Contains(out, "third") || !strings.Contains(out, "+bee two") || !strings.Contains(out, "dir/b.txt") {
		t.Errorf("Show = %q, %v", out, err)
	}
	for _, bad := range []string{"", "main", "HEAD", "--output=/tmp/x", "abc", "zzzzzzz", "1234567"} {
		if _, err := Show(ctx, root, bad); err == nil {
			t.Errorf("Show(%q) succeeded", bad)
		}
	}

	empty, _ := filepath.EvalSymlinks(t.TempDir())
	run(ctx, empty, "init", "-q")
	if log, err := Log(ctx, empty, 0, ""); err != nil || len(log) != 0 {
		t.Errorf("Log of a repository without commits = %+v, %v", log, err)
	}
	if _, err := Log(ctx, t.TempDir(), 0, ""); !errors.Is(err, ErrNotRepo) {
		t.Errorf("Log outside a repository: %v", err)
	}
}

func TestDiscard(t *testing.T) {
	root, ctx := repo(t)
	read := func(name string) string {
		data, _ := os.ReadFile(filepath.Join(root, name))
		return string(data)
	}
	// One staged edit plus a later unstaged one: only the latter goes.
	put(t, root, "a.txt", "staged\n")
	Stage(ctx, root, "a.txt")
	put(t, root, "a.txt", "staged\nunstaged\n")
	put(t, root, "dir/b.txt", "changed\n")
	put(t, root, "new.txt", "untracked\n")

	if err := Discard(ctx, root, "a.txt"); err != nil {
		t.Fatal(err)
	}
	if read("a.txt") != "staged\n" {
		t.Errorf("a.txt = %q, want the staged version", read("a.txt"))
	}
	st, _ := GetStatus(ctx, root)
	if f := byPath(st)["a.txt"]; !f.Staged() || f.Unstaged() {
		t.Errorf("a.txt after discard: %+v", f)
	}
	// Other files are untouched.
	if read("dir/b.txt") != "changed\n" || read("new.txt") != "untracked\n" {
		t.Error("Discard touched files it was not given")
	}
	// An untracked file is refused and survives, and nothing else given
	// in the same call is discarded either.
	if err := Discard(ctx, root, "dir/b.txt", "new.txt"); err == nil {
		t.Error("discarding an untracked file succeeded")
	}
	if read("new.txt") != "untracked\n" || read("dir/b.txt") != "changed\n" {
		t.Error("a refused Discard changed files")
	}
	for _, bad := range []string{"", "../x", "/etc/passwd"} {
		if err := Discard(ctx, root, bad); !errors.Is(err, ErrBadPath) {
			t.Errorf("Discard(%q) = %v", bad, err)
		}
	}
	// A deleted tracked file comes back.
	os.Remove(filepath.Join(root, "dir", "b.txt"))
	if err := Discard(ctx, root, "dir/b.txt"); err != nil || read("dir/b.txt") != "bee\n" {
		t.Errorf("restoring a deleted file: %v, %q", err, read("dir/b.txt"))
	}
}
