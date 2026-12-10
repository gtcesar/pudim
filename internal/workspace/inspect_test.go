package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestInspectModule(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "go.mod"), "module example.test/app\n\ngo 1.21\n")

	p, err := Inspect(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Modules) != 1 {
		t.Fatalf("Modules = %+v, want exactly one", p.Modules)
	}
	m := p.Modules[0]
	if m.Path != "example.test/app" || m.GoVersion != "1.21" {
		t.Errorf("module = %+v, want example.test/app at go 1.21", m)
	}
	if p.Toolchain == "" || p.Toolchain != p.Env["GOVERSION"] {
		t.Errorf("Toolchain = %q, env GOVERSION = %q", p.Toolchain, p.Env["GOVERSION"])
	}
	if p.Env["GOOS"] != runtime.GOOS || p.Env["GOARCH"] != runtime.GOARCH {
		t.Errorf("env reports %s/%s, want %s/%s", p.Env["GOOS"], p.Env["GOARCH"], runtime.GOOS, runtime.GOARCH)
	}
	for _, secretProne := range []string{"GOPROXY", "GOPRIVATE", "GOFLAGS"} {
		if _, ok := p.Env[secretProne]; ok {
			t.Errorf("env exposes %s, which may carry credentials", secretProne)
		}
	}
}

func TestInspectWorkspaceListsEveryModule(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "a", "go.mod"), "module example.test/a\n\ngo 1.21\n")
	writeFile(t, filepath.Join(dir, "b", "go.mod"), "module example.test/b\n\ngo 1.21\n")
	writeFile(t, filepath.Join(dir, "go.work"), "go 1.21\n\nuse (\n\t./a\n\t./b\n)\n")

	p, err := Inspect(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, m := range p.Modules {
		got[m.Path] = true
	}
	if len(got) != 2 || !got["example.test/a"] || !got["example.test/b"] {
		t.Errorf("Modules = %+v, want a and b", p.Modules)
	}
}

func TestInspectOutsideModule(t *testing.T) {
	_, err := Inspect(context.Background(), t.TempDir())
	if !errors.Is(err, ErrNotGoProject) {
		t.Fatalf("err = %v, want ErrNotGoProject", err)
	}
}
