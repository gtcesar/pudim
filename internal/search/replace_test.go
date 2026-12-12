package search

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/gtcesar/pudim/internal/workspace"
)

func TestPlanReplace(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"a.go":          "package a\n\nfunc Old() {}\n\nvar _ = Old // Old and old\n",
		"dir/b.txt":     "old\r\nOLD value\r\nno match here",
		".env":          "OLD_SECRET=1\n",
		".git/config":   "old\n",
		"vendor/v.go":   "Old\n",
		"bin.dat":       "old\x00old",
		"untouched.txt": "nothing\n",
	}
	for name, body := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		os.MkdirAll(filepath.Dir(path), 0o755)
		os.WriteFile(path, []byte(body), 0o644)
	}
	ctx := context.Background()
	plan := func(q Query, repl string) map[string]Change {
		t.Helper()
		changes, err := PlanReplace(ctx, root, q, repl, nil)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]Change{}
		for _, c := range changes {
			rel, _ := filepath.Rel(root, c.Path)
			out[filepath.ToSlash(rel)] = c
		}
		return out
	}

	// Case-insensitive literal: every occurrence, in the allowed files only.
	got := plan(Query{Text: "old"}, "new")
	if len(got) != 2 {
		t.Fatalf("changed files = %v", got)
	}
	if c := got["a.go"]; c.Count != 4 || c.Text != "package a\n\nfunc new() {}\n\nvar _ = new // new and new\n" {
		t.Errorf("a.go: %d %q", c.Count, c.Text)
	}
	// CRLF endings and a last line without a newline survive.
	if c := got["dir/b.txt"]; c.Count != 2 || c.Text != "new\r\nnew value\r\nno match here" {
		t.Errorf("b.txt: %d %q", c.Count, c.Text)
	}
	// Nothing was written.
	if data, _ := os.ReadFile(filepath.Join(root, "a.go")); string(data) != files["a.go"] {
		t.Error("planning changed a file")
	}

	if got := plan(Query{Text: "Old", CaseSensitive: true}, "$1 literally"); got["a.go"].Count != 3 || !strings.Contains(got["a.go"].Text, "func $1 literally()") {
		t.Errorf("case-sensitive literal with a $ in the replacement: %+v", got["a.go"])
	}
	// Regexp with groups, and metacharacters in a literal query.
	if got := plan(Query{Text: `func (\w+)\(\)`, Regexp: true, CaseSensitive: true}, "func ${1}2()"); got["a.go"].Count != 1 || !strings.Contains(got["a.go"].Text, "func Old2() {}") {
		t.Errorf("regexp groups: %+v", got["a.go"])
	}
	if got := plan(Query{Text: "() {}"}, "()"); got["a.go"].Count != 1 {
		t.Errorf("literal with metacharacters: %+v", got)
	}
	if got := plan(Query{Text: "x*", Regexp: true}, "y"); len(got) != 0 {
		t.Errorf("a pattern matching the empty string changed files: %v", got)
	}
	// Replacing with the same text changes only where the case differed,
	// and a file where nothing would change is not in the plan.
	if got := plan(Query{Text: "nothing"}, "nothing"); len(got) != 0 {
		t.Errorf("a replacement that changes nothing is planned: %v", got)
	}
	if got := plan(Query{Text: "old"}, "old"); len(got) != 2 {
		t.Errorf("replacing with the same text: %v", got)
	}

	// An unsaved buffer is what gets replaced.
	a := filepath.Join(root, "a.go")
	changes, err := PlanReplace(ctx, root, Query{Text: "Fresh", CaseSensitive: true}, "Done", func(p string) (string, bool) {
		return "package a // Fresh\n", p == a
	})
	if err != nil || len(changes) != 1 || changes[0].Text != "package a // Done\n" {
		t.Errorf("overlay: %+v, %v", changes, err)
	}

	for _, bad := range []struct{ q, r string }{{"", "x"}, {"a\nb", "x"}, {"a", "x\ny"}} {
		if _, err := PlanReplace(ctx, root, Query{Text: bad.q}, bad.r, nil); !errors.Is(err, ErrBadQuery) {
			t.Errorf("PlanReplace(%q, %q) = %v, want ErrBadQuery", bad.q, bad.r, err)
		}
	}
	if _, err := PlanReplace(ctx, root, Query{Text: "(", Regexp: true}, "x", nil); !errors.Is(err, ErrBadQuery) {
		t.Errorf("bad regexp: %v", err)
	}
}

func TestReplaceExpandsGroupsWhereTheMatchIs(t *testing.T) {
	re := func(expr string) *regexp.Regexp { return regexp.MustCompile(expr) }
	for _, c := range []struct{ line, expr, repl, want string }{
		// Taken out of its line, "bar" is no longer after a non-boundary:
		// the group used to be written as the text "$1".
		{"foobar bar", `\B(bar)`, "<$1>", "foo<bar> bar"},
		{"x = 1; x = 2", `^(x) = (\d)`, "$2 = $1", "1 = x; x = 2"},
		{"end. end.", `(end)\.$`, "$1!", "end. end!"},
		{"a1 b2", `([a-z])(\d)`, "$2$1", "1a 2b"},
		// An empty match is not an occurrence and changes nothing.
		{"abc", `x*`, "-", "abc"},
	} {
		got, n := replaceLines(c.line+"\r\n", re(c.expr), c.repl, true)
		if got != c.want+"\r\n" {
			t.Errorf("%q with %s -> %q: got %q (%d), want %q", c.line, c.expr, c.repl, got, n, c.want)
		}
	}
	// Without regular expressions a "$1" in the replacement is text.
	if got, _ := replaceLines("a b", re("b"), "$1", false); got != "a $1" {
		t.Errorf("literal replacement: %q", got)
	}
}

func TestWriteChangesRefusesAStalePlan(t *testing.T) {
	root := t.TempDir()
	a, b := filepath.Join(root, "a.txt"), filepath.Join(root, "b.txt")
	os.WriteFile(a, []byte("old one\n"), 0o644)
	os.WriteFile(b, []byte("old two\n"), 0o644)
	changes, err := PlanReplace(context.Background(), root, Query{Text: "old", CaseSensitive: true}, "new", nil)
	if err != nil || len(changes) != 2 {
		t.Fatalf("%+v %v", changes, err)
	}
	os.WriteFile(b, []byte("old two, edited by an agent\n"), 0o644)
	if err := WriteChanges(changes); !errors.Is(err, workspace.ErrChanged) {
		t.Fatalf("WriteChanges = %v, want ErrChanged", err)
	}
	if data, _ := os.ReadFile(a); string(data) != "old one\n" {
		t.Errorf("a was written: %q", data)
	}
	if data, _ := os.ReadFile(b); string(data) != "old two, edited by an agent\n" {
		t.Errorf("the agent's edit was lost: %q", data)
	}
}
