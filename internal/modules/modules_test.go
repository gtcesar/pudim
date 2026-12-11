package modules

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gtcesar/pudim/internal/process"
)

// These tests must not touch the network. Dependencies are local modules
// wired in with replace directives, and GOPROXY=off turns any accidental
// download into a failure instead of a slow or flaky pass.

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// workspace lays out an app with two local libraries: used is imported by
// the app, deep only by used. It returns the app directory.
func workspace(t *testing.T, appGoMod string) string {
	t.Helper()
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOSUMDB", "off")
	t.Setenv("GOFLAGS", "-mod=mod")
	t.Setenv("GOWORK", "off")

	base := t.TempDir()
	write(t, filepath.Join(base, "deep", "go.mod"), "module example.test/deep\n\ngo 1.21\n")
	write(t, filepath.Join(base, "deep", "deep.go"), "package deep\n\nfunc N() int { return 1 }\n")
	write(t, filepath.Join(base, "used", "go.mod"),
		"module example.test/used\n\ngo 1.21\n\nrequire example.test/deep v0.0.0\n\nreplace example.test/deep => ../deep\n")
	write(t, filepath.Join(base, "used", "used.go"),
		"package used\n\nimport \"example.test/deep\"\n\nfunc N() int { return deep.N() }\n")

	app := filepath.Join(base, "app")
	write(t, filepath.Join(app, "go.mod"), appGoMod)
	write(t, filepath.Join(app, "main.go"),
		"package main\n\nimport \"example.test/used\"\n\nfunc main() { _ = used.N() }\n")
	return app
}

const replaces = "\nreplace example.test/used => ../used\n\nreplace example.test/deep => ../deep\n"

func find(mods []Module, path string) *Module {
	for i := range mods {
		if mods[i].Path == path {
			return &mods[i]
		}
	}
	return nil
}

func TestListClassifiesAndOrders(t *testing.T) {
	app := workspace(t, "module example.test/app\n\ngo 1.21\n\n"+
		"require example.test/used v0.0.0\n\nrequire example.test/deep v0.0.0 // indirect\n"+replaces)

	mods, err := List(context.Background(), app)
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, m := range mods {
		order = append(order, m.Path)
	}
	if got, want := strings.Join(order, " "), "example.test/app example.test/used example.test/deep"; got != want {
		t.Fatalf("order = %q, want main, direct, indirect: %q", got, want)
	}

	if m := find(mods, "example.test/app"); !m.Main || m.Indirect {
		t.Errorf("app = %+v, want main", m)
	}
	if m := find(mods, "example.test/used"); m.Main || m.Indirect || m.Version != "v0.0.0" || m.Replace != "../used" {
		t.Errorf("used = %+v, want a direct dependency at v0.0.0 replaced by ../used", m)
	}
	if m := find(mods, "example.test/deep"); !m.Indirect {
		t.Errorf("deep = %+v, want indirect", m)
	}
}

func TestListOutsideModuleFails(t *testing.T) {
	t.Setenv("GOWORK", "off")
	if _, err := List(context.Background(), t.TempDir()); err == nil {
		t.Fatal("want an error outside a module")
	}
}

func TestTidyAddsMissingRequirements(t *testing.T) {
	// go.mod has the replaces but no require lines; main.go imports used.
	app := workspace(t, "module example.test/app\n\ngo 1.21\n"+replaces)

	var out []string
	res, err := Tidy(context.Background(), app, func(l process.Line) { out = append(out, l.Text) })
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 0 {
		t.Fatalf("go mod tidy exited %d: %s", res.ExitCode, strings.Join(out, "\n"))
	}
	mods, err := List(context.Background(), app)
	if err != nil {
		t.Fatal(err)
	}
	if m := find(mods, "example.test/used"); m == nil || m.Indirect {
		t.Errorf("after tidy, used = %+v, want a direct requirement", m)
	}
	if m := find(mods, "example.test/deep"); m == nil || !m.Indirect {
		t.Errorf("after tidy, deep = %+v, want an indirect requirement", m)
	}
}

func TestGetAndRemove(t *testing.T) {
	app := workspace(t, "module example.test/app\n\ngo 1.21\n"+replaces)
	// Without the import, nothing needs the module yet.
	write(t, filepath.Join(app, "main.go"), "package main\n\nfunc main() {}\n")

	res, err := Get(context.Background(), app, "example.test/used", nil)
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("go get: %+v, %v", res, err)
	}
	mods, _ := List(context.Background(), app)
	if find(mods, "example.test/used") == nil {
		t.Fatal("go get did not add the module")
	}

	res, err = Get(context.Background(), app, "example.test/used@none", nil)
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("go get @none: %+v, %v", res, err)
	}
	mods, _ = List(context.Background(), app)
	if find(mods, "example.test/used") != nil {
		t.Error("go get @none did not remove the module")
	}
}

func TestGetReportsFailureAsExitCode(t *testing.T) {
	app := workspace(t, "module example.test/app\n\ngo 1.21\n")
	var out []string
	res, err := Get(context.Background(), app, "example.test/does-not-exist", func(l process.Line) { out = append(out, l.Text) })
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode == 0 || len(out) == 0 {
		t.Errorf("ExitCode = %d with %d output lines; want a failure with an explanation", res.ExitCode, len(out))
	}
}

func TestCheckSpec(t *testing.T) {
	for _, ok := range []string{
		"github.com/google/uuid", "github.com/google/uuid@v1.6.0", "golang.org/x/tools/gopls@latest",
		"example.test/used@none", "gopkg.in/yaml.v3@v3.0.1", "example.com/m@v0.0.0-20240101000000-abcdef123456",
		"example.com/m/v2@v2.0.0+incompatible",
	} {
		if err := CheckSpec(ok); err != nil {
			t.Errorf("CheckSpec(%q) = %v, want nil", ok, err)
		}
	}
	for _, bad := range []string{
		"", "@v1.0.0", "example.com/m@", "-u", "--modfile=/etc/passwd", "-insecure",
		"example.com/m; rm -rf /", "example.com/m v1.0.0", "example.com/$(whoami)", "example.com/m\n-u",
	} {
		if err := CheckSpec(bad); !errors.Is(err, ErrBadSpec) {
			t.Errorf("CheckSpec(%q) = %v, want ErrBadSpec", bad, err)
		}
	}
}

func TestGetRefusesBadSpecWithoutRunning(t *testing.T) {
	app := workspace(t, "module example.test/app\n\ngo 1.21\n")
	before, _ := os.ReadFile(filepath.Join(app, "go.mod"))
	if _, err := Get(context.Background(), app, "-modfile=other.mod", nil); !errors.Is(err, ErrBadSpec) {
		t.Fatalf("err = %v, want ErrBadSpec", err)
	}
	after, _ := os.ReadFile(filepath.Join(app, "go.mod"))
	if string(before) != string(after) {
		t.Error("go.mod changed despite the refusal")
	}
}
