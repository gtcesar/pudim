package toolchain

import (
	"archive/zip"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// fakeProxy lays out a module proxy on disk holding one tiny program, so
// Install can be exercised for real without the network.
func fakeProxy(t *testing.T, module string, versions ...string) string {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, filepath.FromSlash(module), "@v")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gomod := "module " + module + "\n\ngo 1.21\n"
	for _, v := range versions {
		write(v+".info", `{"Version":"`+v+`","Time":"2024-01-01T00:00:00Z"}`)
		write(v+".mod", gomod)
		f, err := os.Create(filepath.Join(dir, v+".zip"))
		if err != nil {
			t.Fatal(err)
		}
		zw := zip.NewWriter(f)
		for name, body := range map[string]string{
			"go.mod":  gomod,
			"main.go": "package main\n\nfunc main() { println(\"" + v + "\") }\n",
		} {
			w, _ := zw.Create(module + "@" + v + "/" + name)
			w.Write([]byte(body))
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		f.Close()
	}
	write("list", strings.Join(versions, "\n")+"\n")
	return "file://" + filepath.ToSlash(root)
}

func TestInstallFindAndInspect(t *testing.T) {
	const module = "example.test/faketool"
	bin := t.TempDir()
	t.Setenv("GOPROXY", fakeProxy(t, module, "v1.0.0", "v1.2.0"))
	t.Setenv("GOSUMDB", "off")
	t.Setenv("GOFLAGS", "")
	t.Setenv("GOBIN", bin)
	t.Setenv("GOMODCACHE", t.TempDir())
	t.Cleanup(func() { // the module cache is read-only by design
		filepath.Walk(os.Getenv("GOMODCACHE"), func(p string, _ os.FileInfo, _ error) error { os.Chmod(p, 0o755); return nil })
	})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	tool := Tool{Name: "faketool", Package: module}

	if _, err := Find(ctx, "faketool"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Find before installing: %v", err)
	}
	if st := inspect(ctx, tool); st.Installed || st.Path != "" {
		t.Errorf("inspect before installing = %+v", st)
	}

	var lines int
	st, err := Install(ctx, tool, "v1.0.0", func(string) { lines++ })
	if err != nil {
		t.Fatal(err)
	}
	name := "faketool"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	// GOBIN is not on PATH here: Find must still see it.
	if !st.Installed || st.Path != filepath.Join(bin, name) || st.Version != "v1.0.0" || !strings.HasPrefix(st.BuiltWith, "go") {
		t.Errorf("after installing v1.0.0: %+v", st)
	}

	// The default is the newest version, replacing the old binary.
	if st, err = Install(ctx, tool, "", nil); err != nil || st.Version != "v1.2.0" {
		t.Errorf("after installing latest: %+v, %v", st, err)
	}

	// A version that does not exist fails and leaves the tool as it was.
	st, err = Install(ctx, tool, "v9.9.9", nil)
	if err == nil || !strings.Contains(err.Error(), "go install faketool failed") || st.Version != "v1.2.0" {
		t.Errorf("installing a missing version: %+v, %v", st, err)
	}

	for _, bad := range []string{"-exec=sh", "latest -x", "../x", "v1;rm", "master", "@latest"} {
		if _, err := Install(ctx, tool, bad, nil); !errors.Is(err, ErrBadVersion) {
			t.Errorf("Install with version %q: %v, want ErrBadVersion", bad, err)
		}
	}
}

func TestEnvironment(t *testing.T) {
	bin := t.TempDir()
	t.Setenv("GOBIN", bin)
	env, err := Environment(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if env.Go == "" || !strings.HasPrefix(env.Version, "go") || env.GOROOT == "" || env.GOOS != runtime.GOOS || env.GOARCH != runtime.GOARCH {
		t.Errorf("Environment = %+v", env)
	}
	if env.BinDir != bin || env.BinDirOnPath {
		t.Errorf("BinDir = %q on PATH=%v, want %q off PATH", env.BinDir, env.BinDirOnPath, bin)
	}
	t.Setenv("PATH", os.Getenv("PATH")+string(os.PathListSeparator)+bin+string(os.PathSeparator))
	if env, _ := Environment(context.Background(), ""); !env.BinDirOnPath {
		t.Error("BinDirOnPath is false with the directory on PATH")
	}
}

func TestKnownTools(t *testing.T) {
	if len(Inspect(context.Background())) != len(Tools) {
		t.Error("Inspect does not cover every tool")
	}
	for _, name := range []string{"gopls", "dlv", "govulncheck"} {
		if tool, ok := Lookup(name); !ok || !strings.Contains(tool.Package, ".") {
			t.Errorf("Lookup(%q) = %+v, %v", name, tool, ok)
		}
	}
	if _, ok := Lookup("rm"); ok {
		t.Error("Lookup accepted an unknown tool")
	}
}
