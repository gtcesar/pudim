package lsp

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

// These tests talk to a real gopls; they are skipped when it is not installed.

const source = `package main

import "strings"

func main() {
	_ = strings.
}
`

func startInTempModule(t *testing.T) (*Client, string) {
	t.Helper()
	if _, err := FindGopls(context.Background()); err != nil {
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
	c, err := Start(ctx, dir, Options{})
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
			// A function comes as a snippet that leaves the cursor
			// between its brackets.
			if !it.IsSnippet() || it.Text() != "Contains(${1:})" || it.Plain() != "Contains()" {
				t.Errorf("Text() = %q, Plain() = %q", it.Text(), it.Plain())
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

// startWith opens a module containing main.go with the given source and
// returns the client, the file path and a channel of published diagnostics.
func startWith(t *testing.T, src string) (*Client, string, <-chan []Diagnostic) {
	t.Helper()
	if _, err := FindGopls(context.Background()); err != nil {
		t.Skip("gopls not installed")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "main.go")
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.test/poc\n\ngo 1.21\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}

	diags := make(chan []Diagnostic, 16)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c, err := Start(ctx, dir, Options{OnDiagnostics: func(p string, d []Diagnostic) {
		if p == path {
			select {
			case diags <- d:
			default:
			}
		}
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	if err := c.DidOpen(path, src); err != nil {
		t.Fatal(err)
	}
	return c, path, diags
}

// awaitDiagnostics waits for a publication that satisfies ok.
func awaitDiagnostics(t *testing.T, diags <-chan []Diagnostic, what string, ok func([]Diagnostic) bool) []Diagnostic {
	t.Helper()
	timeout := time.After(60 * time.Second)
	for {
		select {
		case d := <-diags:
			if ok(d) {
				return d
			}
		case <-timeout:
			t.Fatalf("timed out waiting for diagnostics: %s", what)
		}
	}
}

func TestDiagnosticsArePublishedAndCleared(t *testing.T) {
	const broken = "package main\n\nfunc main() {\n\tvar n int = \"text\"\n\t_ = n\n}\n"
	c, path, diags := startWith(t, broken)

	got := awaitDiagnostics(t, diags, "a type error", func(d []Diagnostic) bool { return len(d) > 0 })
	d := got[0]
	if d.Severity != SeverityError || d.Range.Start.Line != 3 || d.Message == "" {
		t.Errorf("diagnostic = %+v, want an error on line 3", d)
	}

	// Fixing the code must publish an empty set, or the UI would keep
	// showing a stale error.
	if err := c.DidChange(path, 2, "package main\n\nfunc main() {\n\tvar n int = 1\n\t_ = n\n}\n"); err != nil {
		t.Fatal(err)
	}
	awaitDiagnostics(t, diags, "an empty set after the fix", func(d []Diagnostic) bool { return len(d) == 0 })
}

func TestFormattingAndOrganizeImports(t *testing.T) {
	// Unformatted, missing "fmt", and importing "os" without using it.
	const src = "package main\n\nimport \"os\"\n\nfunc main() {\nfmt.Println(  \"hi\"  )\n}\n"
	c, path, _ := startWith(t, src)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	edits, err := c.OrganizeImports(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	text, err := ApplyEdits(src, edits)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, `"fmt"`) || strings.Contains(text, `"os"`) {
		t.Fatalf("after organize imports:\n%s", text)
	}

	if err := c.DidChange(path, 2, text); err != nil {
		t.Fatal(err)
	}
	edits, err = c.Formatting(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	text, err = ApplyEdits(text, edits)
	if err != nil {
		t.Fatal(err)
	}
	const want = "package main\n\nimport \"fmt\"\n\nfunc main() {\n\tfmt.Println(\"hi\")\n}\n"
	if text != want {
		t.Errorf("formatted =\n%q\nwant\n%q", text, want)
	}
}

func TestFormattingFailsOnSyntaxError(t *testing.T) {
	c, path, _ := startWith(t, "package main\n\nfunc main() {\n")
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if edits, err := c.Formatting(ctx, path); err == nil {
		t.Errorf("want an error formatting unparsable code, got %d edits", len(edits))
	}
}

func TestDefinition(t *testing.T) {
	const src = "package main\n\nfunc helper() {}\n\nfunc main() {\n\thelper()\n}\n"
	c, path, _ := startWith(t, src)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	// On the call "helper()" at line 5.
	locs, err := c.Definition(ctx, path, Position{Line: 5, Character: 3})
	if err != nil {
		t.Fatal(err)
	}
	if len(locs) != 1 || locs[0].Path() != path || locs[0].Range.Start != (Position{Line: 2, Character: 5}) {
		t.Errorf("Definition = %+v, want %s at 2:5", locs, path)
	}

	// On whitespace there is nothing to jump to, and that is not an error.
	locs, err = c.Definition(ctx, path, Position{Line: 1, Character: 0})
	if err != nil || len(locs) != 0 {
		t.Errorf("Definition on a blank line = %+v, %v; want none", locs, err)
	}
}

func TestHover(t *testing.T) {
	const src = "package main\n\n// helper does the heavy lifting.\nfunc helper(n int) string { return \"\" }\n\nfunc main() {\n\thelper(1)\n}\n"
	c, path, _ := startWith(t, src)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	text, err := c.Hover(ctx, path, Position{Line: 6, Character: 3})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"func helper(n int) string", "helper does the heavy lifting."} {
		if !strings.Contains(text, want) {
			t.Errorf("hover = %q, missing %q", text, want)
		}
	}
	if strings.Contains(text, "```") {
		t.Errorf("hover came back as markdown: %q", text)
	}

	// Nothing under the pointer is an empty answer, not an error.
	if text, err := c.Hover(ctx, path, Position{Line: 1, Character: 0}); err != nil || text != "" {
		t.Errorf("hover on a blank line = %q, %v", text, err)
	}
}

func TestSignatureHelp(t *testing.T) {
	const src = "package main\n\n// join puts things together.\nfunc join(left string, n int, right string) string { return left }\n\nfunc main() {\n\ts := \"\"\n\tjoin(s, 1, s)\n}\n"
	c, path, _ := startWith(t, src)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	// Line 7 is `\tjoin(s, 1, s)`: on each argument in turn. (Inside a
	// string literal gopls offers no signature.)
	for col, want := range map[int]string{6: "left string", 9: "n int", 12: "right string"} {
		sig, err := c.SignatureHelp(ctx, path, Position{Line: 7, Character: col})
		if err != nil || sig == nil {
			t.Fatalf("column %d: %v %v", col, sig, err)
		}
		if !strings.HasPrefix(sig.Label, "join(left string, n int, right string)") {
			t.Errorf("label %q", sig.Label)
		}
		if got := sig.Label[sig.ParamStart:sig.ParamEnd]; got != want {
			t.Errorf("column %d: active parameter %q, want %q", col, got, want)
		}
		if !strings.Contains(sig.Doc, "join puts things together") {
			t.Errorf("doc %q", sig.Doc)
		}
	}
	// Outside a call there is none, and that is not an error.
	if sig, err := c.SignatureHelp(ctx, path, Position{Line: 5, Character: 3}); err != nil || sig != nil {
		t.Errorf("outside a call: %+v %v", sig, err)
	}
}

func TestFoldingRanges(t *testing.T) {
	const src = "package main\n\nimport (\n\t\"fmt\"\n\t\"os\"\n)\n\nfunc main() {\n\tif len(os.Args) > 1 {\n\t\tfmt.Println(1)\n\t}\n}\n"
	c, path, _ := startWith(t, src)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	ranges, err := c.FoldingRanges(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	// The closing line of each block must stay outside its range, so a
	// folded block still shows its brace.
	want := map[FoldingRange]bool{
		{StartLine: 2, EndLine: 4, Kind: "imports"}: false,
		{StartLine: 7, EndLine: 10}:                 false, // func main
		{StartLine: 8, EndLine: 9}:                  false, // if
	}
	for _, r := range ranges {
		if _, ok := want[r]; ok {
			want[r] = true
		}
	}
	for r, found := range want {
		if !found {
			t.Errorf("no folding range %+v in %+v", r, ranges)
		}
	}
}

// A shell or desktop session without GOPATH/bin on PATH is the common case,
// not the odd one: gopls must still be found where "go install" put it.
func TestFindGoplsWithoutItOnPath(t *testing.T) {
	want, err := FindGopls(context.Background())
	if err != nil {
		t.Skip("gopls not installed")
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go not on PATH")
	}
	if filepath.Dir(goBin) == filepath.Dir(want) {
		t.Skip("gopls sits next to go; cannot take it off PATH separately")
	}

	t.Setenv("PATH", filepath.Dir(goBin))
	if _, err := exec.LookPath("gopls"); err == nil {
		t.Fatal("test setup: gopls is still on PATH")
	}
	got, err := FindGopls(context.Background())
	if err != nil {
		t.Fatalf("FindGopls without PATH help: %v", err)
	}
	if info, err := os.Stat(got); err != nil || info.IsDir() {
		t.Errorf("FindGopls returned %q, which is not a file", got)
	}

	// And the client must actually start from there.
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.test/p\n\ngo 1.21\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c, err := Start(ctx, dir, Options{})
	if err != nil {
		t.Fatalf("Start without gopls on PATH: %v", err)
	}
	c.Close()
}
