package format

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestGoIsFormattedAsGofmtDoes(t *testing.T) {
	out, err := Source(context.Background(), "", "a.go", []byte("package p\nfunc  f( ) {x:=1\n_ = x}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if want := "package p\n\nfunc f() {\n\tx := 1\n\t_ = x\n}\n"; string(out) != want {
		t.Errorf("got %q, want %q", out, want)
	}
}

func TestGoThatDoesNotParseIsLeftAlone(t *testing.T) {
	if out, err := Source(context.Background(), "", "a.go", []byte("package p\nfunc {")); err == nil || out != nil {
		t.Errorf("got %q, %v; want an error and nothing", out, err)
	}
}

func TestJSONKeepsOrderAndNumbers(t *testing.T) {
	out, err := Source(context.Background(), "", "a.json", []byte(`{"b":1.50,"a":[1,2,{"c":null}],"big":12345678901234567890}`))
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"b\": 1.50,\n  \"a\": [\n    1,\n    2,\n    {\n      \"c\": null\n    }\n  ],\n  \"big\": 12345678901234567890\n}\n"
	if string(out) != want {
		t.Errorf("got %q, want %q", out, want)
	}
	again, err := Source(context.Background(), "", "a.json", out)
	if err != nil || string(again) != want {
		t.Errorf("formatting twice changed it: %q, %v", again, err)
	}
}

func TestJSONThatDoesNotParseIsAnError(t *testing.T) {
	if _, err := Source(context.Background(), "", "a.json", []byte(`{"a": // no`)); err == nil {
		t.Error("want an error")
	}
}

func TestOtherFilesAreRefused(t *testing.T) {
	if _, err := Source(context.Background(), t.TempDir(), "a.sql", []byte("select 1")); !errors.Is(err, ErrUnsupported) {
		t.Errorf("sql: %v", err)
	}
	if _, err := Source(context.Background(), t.TempDir(), "a.css", []byte("a{}")); !errors.Is(err, ErrNoPrettier) {
		t.Errorf("css in a project without prettier: %v", err)
	}
}

// A stand-in for Prettier: what matters here is that the text goes in
// on standard input, the path is passed, and what comes out is returned.
func TestTheProjectsPrettierIsGivenTheText(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in is a shell script")
	}
	root := t.TempDir()
	bin := filepath.Join(root, "node_modules", ".bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\necho \"/* $1 $2 */\"\ntr a-z A-Z\n"
	if err := os.WriteFile(filepath.Join(bin, "prettier"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "site.css")
	out, err := Source(context.Background(), root, path, []byte("a { color: red }\n"))
	if err != nil {
		t.Fatal(err)
	}
	if want := "/* --stdin-filepath " + path + " */\nA { COLOR: RED }\n"; string(out) != want {
		t.Errorf("got %q, want %q", out, want)
	}
}
