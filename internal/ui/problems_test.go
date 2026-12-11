package ui

import (
	"testing"

	"github.com/gtcesar/pudim/internal/lsp"
	"github.com/gtcesar/pudim/internal/runner"
)

func diag(line, sev int, msg string) lsp.Diagnostic {
	return lsp.Diagnostic{
		Range:    lsp.Range{Start: lsp.Position{Line: line, Character: 2}},
		Severity: sev, Message: msg,
	}
}

func messages(ps []problem) []string {
	var out []string
	for _, p := range ps {
		out = append(out, p.Message)
	}
	return out
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestProblemSetOrdersAndFilters(t *testing.T) {
	var s problemSet
	s.setLive("/p/b.go", []lsp.Diagnostic{
		diag(9, lsp.SeverityWarning, "b warning"),
		diag(4, lsp.SeverityError, "b error"),
		diag(1, lsp.SeverityHint, "a hint, not a problem"),
	})
	s.setLive("/p/a.go", []lsp.Diagnostic{diag(7, lsp.SeverityError, "a error")})

	got := messages(s.list())
	want := []string{"a error", "b error", "b warning"}
	if !equal(got, want) {
		t.Errorf("list = %q, want %q", got, want)
	}
	if p := s.list()[0]; p.Line != 8 || p.Column != 3 || !p.ColumnUTF16 {
		t.Errorf("first problem = %+v, want 1-based line 8, column 3, UTF-16", p)
	}
}

func TestProblemSetBuildProblemsDeferToLive(t *testing.T) {
	var s problemSet
	s.setLive("/p/a.go", []lsp.Diagnostic{diag(3, lsp.SeverityError, "live: undefined x")})
	s.setBuild([]runner.Problem{
		{File: "/p/a.go", Line: 4, Column: 2, Message: "build: undefined x"}, // same line as live
		{File: "/p/a.go", Line: 20, Column: 1, Message: "build: only the compiler saw this"},
		{File: "/p/c.go", Line: 1, Column: 1, Message: "build: other file"},
	})
	got := messages(s.list())
	want := []string{"live: undefined x", "build: only the compiler saw this", "build: other file"}
	if !equal(got, want) {
		t.Errorf("list = %q, want %q", got, want)
	}

	// The user fixes a.go: gopls publishes an empty set, and the stale
	// build problems for that file must go with it.
	s.setLive("/p/a.go", nil)
	got = messages(s.list())
	want = []string{"build: other file"}
	if !equal(got, want) {
		t.Errorf("after fix, list = %q, want %q", got, want)
	}

	// A new build replaces the old build's problems entirely.
	s.setBuild(nil)
	if got := s.list(); len(got) != 0 {
		t.Errorf("after a clean build, list = %+v", got)
	}
}
