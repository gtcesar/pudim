package search

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gtcesar/pudim/internal/product"
)

func tree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, body := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func names(root string, r Result) []string {
	var out []string
	for _, m := range r.Matches {
		rel, _ := filepath.Rel(root, m.File)
		out = append(out, filepath.ToSlash(rel))
	}
	return out
}

func TestTextFindsMatchesWithPositions(t *testing.T) {
	root := tree(t, map[string]string{
		"main.go":      "package main\n\nfunc main() {\n\tprintln(\"Needle here\")\n}\n",
		"sub/other.go": "package sub\n// needle twice needle\n",
		"notes.txt":    "nothing to see\n",
	})
	r, err := Text(context.Background(), root, Query{Text: "needle"})
	if err != nil {
		t.Fatal(err)
	}
	if got := names(root, r); len(got) != 2 || got[0] != "main.go" || got[1] != "sub/other.go" {
		t.Fatalf("matches in %v, want main.go and sub/other.go", got)
	}
	m := r.Matches[0]
	// Column counts bytes from 1; the tab and the opening quote precede it.
	if m.Line != 4 || m.Column != 11 || m.Text != `println("Needle here")` || !filepath.IsAbs(m.File) {
		t.Errorf("match = %+v", m)
	}
	if r.Matches[1].Column != 4 {
		t.Errorf("second match column = %d, want the first occurrence on the line", r.Matches[1].Column)
	}
	if r.Files != 3 || r.Truncated {
		t.Errorf("files=%d truncated=%v", r.Files, r.Truncated)
	}

	r, _ = Text(context.Background(), root, Query{Text: "needle", CaseSensitive: true})
	if got := names(root, r); len(got) != 1 || got[0] != "sub/other.go" {
		t.Errorf("case-sensitive matches in %v", got)
	}
}

func TestRegexpAndUnicode(t *testing.T) {
	root := tree(t, map[string]string{"a.go": "x := 42\ny := açúcar\nfunc Foo() {}\nfunc bar() {}\n"})
	r, err := Text(context.Background(), root, Query{Text: `^func [A-Z]\w*\(`, Regexp: true, CaseSensitive: true})
	if err != nil || len(r.Matches) != 1 || r.Matches[0].Line != 3 {
		t.Errorf("regexp: %+v, %v", r.Matches, err)
	}
	r, _ = Text(context.Background(), root, Query{Text: "AÇÚCAR"})
	if len(r.Matches) != 1 || r.Matches[0].Line != 2 || r.Matches[0].Column != 6 {
		t.Errorf("case-insensitive non-ASCII: %+v", r.Matches)
	}
	// Text is literal unless Regexp is set.
	r, _ = Text(context.Background(), root, Query{Text: "x := .."})
	if len(r.Matches) != 0 {
		t.Errorf("a literal query was treated as a pattern: %+v", r.Matches)
	}
}

func TestSkipsWhatMustNotBeRead(t *testing.T) {
	root := tree(t, map[string]string{
		"ok.go":                         "secret-token\n",
		".env":                          "API_KEY=secret-token\n",
		".env.local":                    "secret-token\n",
		".git/config":                   "secret-token\n",
		product.ProjectDir + "/local/x": "secret-token\n",
		"vendor/dep/dep.go":             "secret-token\n",
		"node_modules/m/i.js":           "secret-token\n",
		"bin/tool":                      "\x00\x01secret-token\n",
		"internal/.hidden/f.go":         "secret-token\n",
	})
	// A big file, and a symlink that leads out of the project.
	os.WriteFile(filepath.Join(root, "huge.txt"), []byte(strings.Repeat("secret-token\n", maxFileSize/13+10)), 0o644)
	outside := tree(t, map[string]string{"private.txt": "secret-token\n"})
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Skip("cannot create symlinks here")
	}
	os.Symlink(filepath.Join(outside, "private.txt"), filepath.Join(root, "filelink.txt"))

	r, err := Text(context.Background(), root, Query{Text: "secret-token"})
	if err != nil {
		t.Fatal(err)
	}
	if got := names(root, r); len(got) != 1 || got[0] != "ok.go" {
		t.Errorf("matches in %v, want only ok.go", got)
	}
}

func TestLimitAndCancel(t *testing.T) {
	root := tree(t, map[string]string{"a.txt": strings.Repeat("hit\n", 50), "b.txt": strings.Repeat("hit\n", 50)})
	r, err := Text(context.Background(), root, Query{Text: "hit", MaxResults: 60})
	if err != nil || len(r.Matches) != 60 || !r.Truncated {
		t.Errorf("limit: %d matches, truncated=%v, err=%v", len(r.Matches), r.Truncated, err)
	}
	r, _ = Text(context.Background(), root, Query{Text: "hit", MaxResults: 100})
	if len(r.Matches) != 100 || r.Truncated {
		t.Errorf("exactly at the limit: %d matches, truncated=%v", len(r.Matches), r.Truncated)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Text(ctx, root, Query{Text: "hit"}); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled search returned %v", err)
	}
}

func TestBadQueries(t *testing.T) {
	root := tree(t, map[string]string{"a.txt": "x\n"})
	for _, q := range []Query{{Text: ""}, {Text: "a\nb"}, {Text: "(", Regexp: true}} {
		if _, err := Text(context.Background(), root, q); !errors.Is(err, ErrBadQuery) {
			t.Errorf("query %+v: err = %v, want ErrBadQuery", q, err)
		}
	}
	// An empty-matching pattern must not report every line.
	r, err := Text(context.Background(), root, Query{Text: "z*", Regexp: true})
	if err != nil || len(r.Matches) != 0 {
		t.Errorf("empty-match pattern: %+v, %v", r.Matches, err)
	}
}

func TestLongLineIsCutAroundTheMatch(t *testing.T) {
	line := strings.Repeat("é", 400) + "TARGET" + strings.Repeat("ü", 400)
	root := tree(t, map[string]string{"min.js": line + "\n"})
	r, _ := Text(context.Background(), root, Query{Text: "TARGET", CaseSensitive: true})
	if len(r.Matches) != 1 {
		t.Fatalf("matches: %+v", r.Matches)
	}
	text := r.Matches[0].Text
	if !strings.Contains(text, "TARGET") || len(text) > maxLineShow+20 || !strings.HasPrefix(text, "…") || !strings.HasSuffix(text, "…") {
		t.Errorf("excerpt (%d bytes) = %q", len(text), text)
	}
	if strings.ContainsRune(text, '�') {
		t.Error("excerpt was cut inside a character")
	}
}
