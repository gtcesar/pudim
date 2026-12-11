package git

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// repo makes a repository with one commit, isolated from the user's and
// the system's Git configuration.
func repo(t *testing.T) (string, context.Context) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, "gitconfig"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, kv := range [][2]string{{"GIT_AUTHOR_NAME", "T"}, {"GIT_AUTHOR_EMAIL", "t@example.test"}, {"GIT_COMMITTER_NAME", "T"}, {"GIT_COMMITTER_EMAIL", "t@example.test"}} {
		t.Setenv(kv[0], kv[1])
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancel)
	if _, err := run(ctx, root, "init", "-q", "-b", "main"); err != nil {
		t.Fatal(err)
	}
	put(t, root, "a.txt", "one\n")
	put(t, root, "dir/b.txt", "bee\n")
	if err := Stage(ctx, root, "a.txt", "dir/b.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := Commit(ctx, root, "first"); err != nil {
		t.Fatal(err)
	}
	return root, ctx
}

func put(t *testing.T, root, name, body string) {
	t.Helper()
	path := filepath.Join(root, name)
	os.MkdirAll(filepath.Dir(path), 0o755)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func byPath(st Status) map[string]File {
	m := map[string]File{}
	for _, f := range st.Files {
		m[f.Path] = f
	}
	return m
}

func TestStatusStageCommit(t *testing.T) {
	root, ctx := repo(t)
	st, err := GetStatus(ctx, filepath.Join(root, "dir")) // from a subdirectory
	if err != nil {
		t.Fatal(err)
	}
	if st.Root != root || st.Branch != "main" || len(st.Files) != 0 {
		t.Fatalf("clean status = %+v", st)
	}

	put(t, root, "a.txt", "one\ntwo\n")
	put(t, root, "new file.txt", "new\n")
	put(t, root, "dir/açúcar.txt", "x\n")
	os.Remove(filepath.Join(root, "dir", "b.txt"))
	st, _ = GetStatus(ctx, root)
	files := byPath(st)
	if f := files["a.txt"]; f.Worktree != "M" || f.Staged() || !f.Unstaged() {
		t.Errorf("a.txt = %+v", f)
	}
	if f := files["dir/b.txt"]; f.Worktree != "D" {
		t.Errorf("dir/b.txt = %+v", f)
	}
	for _, name := range []string{"new file.txt", "dir/açúcar.txt"} {
		if f, ok := files[name]; !ok || !f.Untracked || f.Staged() || !f.Unstaged() {
			t.Errorf("%s = %+v (present=%v)", name, f, ok)
		}
	}

	if err := Stage(ctx, root, "a.txt", filepath.Join(root, "new file.txt"), "dir/b.txt"); err != nil {
		t.Fatal(err)
	}
	st, _ = GetStatus(ctx, root)
	files = byPath(st)
	if f := files["a.txt"]; f.Index != "M" || !f.Staged() || f.Unstaged() {
		t.Errorf("staged a.txt = %+v", f)
	}
	if f := files["new file.txt"]; f.Index != "A" || f.Untracked {
		t.Errorf("staged new file = %+v", f)
	}
	if f := files["dir/b.txt"]; f.Index != "D" {
		t.Errorf("staged deletion = %+v", f)
	}

	if err := Unstage(ctx, root, "a.txt"); err != nil {
		t.Fatal(err)
	}
	st, _ = GetStatus(ctx, root)
	if f := byPath(st)["a.txt"]; f.Staged() || f.Worktree != "M" {
		t.Errorf("unstaged a.txt = %+v", f)
	}
	if data, _ := os.ReadFile(filepath.Join(root, "a.txt")); string(data) != "one\ntwo\n" {
		t.Error("Unstage changed the file's contents")
	}

	hash, err := Commit(ctx, root, "-second: starts with a dash")
	if err != nil || len(hash) < 7 {
		t.Fatalf("Commit = %q, %v", hash, err)
	}
	subject, _ := run(ctx, root, "log", "-1", "--format=%s")
	if strings.TrimSpace(subject) != "-second: starts with a dash" {
		t.Errorf("commit subject = %q", subject)
	}
	st, _ = GetStatus(ctx, root)
	files = byPath(st)
	if _, still := files["new file.txt"]; still || files["a.txt"].Worktree != "M" || len(st.Files) != 2 {
		t.Errorf("after commit: %+v", st.Files)
	}
}

func TestCommitRefusals(t *testing.T) {
	root, ctx := repo(t)
	if _, err := Commit(ctx, root, "  \n"); err == nil {
		t.Error("an empty message was accepted")
	}
	// Nothing staged: git refuses, and that must surface as an error.
	if _, err := Commit(ctx, root, "nothing"); err == nil {
		t.Error("a commit with nothing staged succeeded")
	}
	count, _ := run(ctx, root, "rev-list", "--count", "HEAD")
	if strings.TrimSpace(count) != "1" {
		t.Errorf("commits = %s, want 1", count)
	}
}

func TestDiff(t *testing.T) {
	root, ctx := repo(t)
	put(t, root, "a.txt", "one\ntwo\n")
	put(t, root, "fresh.txt", "brand new\n")

	d, err := Diff(ctx, root, "a.txt", false)
	if err != nil || !strings.Contains(d, "+two") || !strings.Contains(d, "@@") {
		t.Errorf("unstaged diff = %q, %v", d, err)
	}
	if d, _ := Diff(ctx, root, "a.txt", true); d != "" {
		t.Errorf("staged diff of an unstaged change = %q", d)
	}
	Stage(ctx, root, "a.txt")
	if d, _ := Diff(ctx, root, filepath.Join(root, "a.txt"), true); !strings.Contains(d, "+two") {
		t.Errorf("staged diff = %q", d)
	}
	if d, _ := Diff(ctx, root, "fresh.txt", false); !strings.Contains(d, "+brand new") {
		t.Errorf("diff of an untracked file = %q", d)
	}
	// A clean tracked file has no diff, and must not be shown as new.
	if d, _ := Diff(ctx, root, "dir/b.txt", false); d != "" {
		t.Errorf("diff of a clean file = %q", d)
	}
}

func TestPathsCannotEscapeOrBecomeOptions(t *testing.T) {
	root, ctx := repo(t)
	outside := filepath.Join(filepath.Dir(root), "outside.txt")
	os.WriteFile(outside, []byte("x"), 0o644)
	t.Cleanup(func() { os.Remove(outside) })
	put(t, root, "--all", "tricky name\n")
	put(t, root, "*.txt", "glob name\n")
	put(t, root, "a.txt", "changed\n")

	for _, p := range []string{"../outside.txt", outside, "", ".", "/etc/passwd"} {
		if err := Stage(ctx, root, p); !errors.Is(err, ErrBadPath) {
			t.Errorf("Stage(%q) = %v, want ErrBadPath", p, err)
		}
		if _, err := Diff(ctx, root, p, false); !errors.Is(err, ErrBadPath) {
			t.Errorf("Diff(%q) = %v, want ErrBadPath", p, err)
		}
	}
	if err := Stage(ctx, root); !errors.Is(err, ErrBadPath) {
		t.Errorf("Stage with no paths = %v", err)
	}

	// A file named like an option or a glob is just that one file.
	if err := Stage(ctx, root, "--all"); err != nil {
		t.Fatal(err)
	}
	if err := Stage(ctx, root, "*.txt"); err != nil {
		t.Fatal(err)
	}
	st, _ := GetStatus(ctx, root)
	files := byPath(st)
	if !files["--all"].Staged() || !files["*.txt"].Staged() {
		t.Errorf("odd names were not staged: %+v", st.Files)
	}
	if files["a.txt"].Staged() {
		t.Error(`staging "--all" or "*.txt" also staged a.txt`)
	}
}

func TestNotARepository(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(dir))
	if _, err := GetStatus(context.Background(), dir); !errors.Is(err, ErrNotRepo) {
		t.Errorf("GetStatus outside a repository = %v", err)
	}
}

func TestUnstageBeforeFirstCommit(t *testing.T) {
	_, ctx := repo(t)
	fresh, _ := filepath.EvalSymlinks(t.TempDir())
	if _, err := run(ctx, fresh, "init", "-q", "-b", "main"); err != nil {
		t.Fatal(err)
	}
	put(t, fresh, "x.txt", "x\n")
	if err := Stage(ctx, fresh, "x.txt"); err != nil {
		t.Fatal(err)
	}
	if err := Unstage(ctx, fresh, "x.txt"); err != nil {
		t.Fatal(err)
	}
	st, _ := GetStatus(ctx, fresh)
	if f := byPath(st)["x.txt"]; !f.Untracked {
		t.Errorf("after unstaging in a new repository: %+v", st.Files)
	}
	if _, err := os.Stat(filepath.Join(fresh, "x.txt")); err != nil {
		t.Error("Unstage deleted the file")
	}
}

func TestParseStatusRenameConflictAndBranch(t *testing.T) {
	out := "# branch.oid abc\n# branch.head feature/x\n# branch.upstream origin/feature/x\n# branch.ab +2 -3\n" +
		"2 R. N... 100644 100644 100644 aaa bbb R100 new name.go\told name.go\n" +
		"u UU N... 100644 100644 100644 100644 a b c conflicted.go\n" +
		"1 .M N... 100644 100644 100644 aaa bbb \"tab\\there.go\"\n" +
		"? untracked.go\n"
	st := parseStatus(out)
	if st.Branch != "feature/x" || st.Upstream != "origin/feature/x" || st.Ahead != 2 || st.Behind != 3 {
		t.Errorf("branch info = %+v", st)
	}
	f := byPath(st)
	if r := f["new name.go"]; r.Orig != "old name.go" || r.Index != "R" || !r.Staged() {
		t.Errorf("rename = %+v", r)
	}
	if c := f["conflicted.go"]; !c.Conflict || c.Staged() || !c.Unstaged() {
		t.Errorf("conflict = %+v", c)
	}
	if _, ok := f["tab\there.go"]; !ok {
		t.Errorf("quoted path not decoded: %+v", st.Files)
	}
	if detached := parseStatus("# branch.head (detached)\n"); detached.Branch != "" {
		t.Errorf("detached HEAD branch = %q", detached.Branch)
	}
}
