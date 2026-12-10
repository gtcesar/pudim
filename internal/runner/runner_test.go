package runner

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// project writes a Go module from a map of relative path to contents and
// returns its real path.
func project(t *testing.T, files map[string]string) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	files["go.mod"] = "module example.test/app\n\ngo 1.21\n"
	for name, body := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func collect(lines *[]string, stage Stage) func(Output) {
	return func(o Output) {
		if o.Stage == stage {
			*lines = append(*lines, o.Text)
		}
	}
}

func TestParseProblem(t *testing.T) {
	dir := filepath.FromSlash("/proj")
	cases := []struct {
		in   string
		want Problem
		ok   bool
	}{
		{"./main.go:9:2: undefined: foo", Problem{filepath.FromSlash("/proj/main.go"), 9, 2, "undefined: foo"}, true},
		{"cmd/app/main.go:12:15: cannot use x (variable of type int) as string value", Problem{filepath.FromSlash("/proj/cmd/app/main.go"), 12, 15, "cannot use x (variable of type int) as string value"}, true},
		{"/abs/pkg/a.go:3: syntax error", Problem{filepath.FromSlash("/abs/pkg/a.go"), 3, 0, "syntax error"}, true},
		{"main.go:4:1: expected ';', found ':'", Problem{filepath.FromSlash("/proj/main.go"), 4, 1, "expected ';', found ':'"}, true},
		{"# example.test/app", Problem{}, false},
		{"panic: something at 10:20", Problem{}, false},
		{"note.go: no line here", Problem{}, false},
		{"", Problem{}, false},
	}
	for _, c := range cases {
		got, ok := ParseProblem(dir, c.in)
		if ok != c.ok || got != c.want {
			t.Errorf("ParseProblem(%q) = %+v, %v; want %+v, %v", c.in, got, ok, c.want, c.ok)
		}
	}
}

func TestMainPackages(t *testing.T) {
	dir := project(t, map[string]string{
		"main.go":            "package main\n\nfunc main() {}\n",
		"cmd/worker/main.go": "package main\n\nfunc main() {}\n",
		"cmd/api/main.go":    "package main\n\nfunc main() {}\n",
		"internal/lib/l.go":  "package lib\n",
	})
	got, err := MainPackages(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{".", "./cmd/api", "./cmd/worker"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("MainPackages = %v, want %v", got, want)
	}
}

func TestRunPassesArgsEnvAndExitCode(t *testing.T) {
	dir := project(t, map[string]string{"main.go": `package main

import (
	"fmt"
	"os"
)

func main() {
	wd, _ := os.Getwd()
	fmt.Println("args:", os.Args[1:], "env:", os.Getenv("GOFORGE_T"), "wd:", wd)
	fmt.Fprintln(os.Stderr, "to stderr")
	os.Exit(3)
}
`})
	var build, run []string
	starts := 0
	res, err := Run(context.Background(), Config{Dir: dir, Args: []string{"a", "b c"}, Env: []string{"GOFORGE_T=on"}},
		func(o Output) { collect(&build, StageBuild)(o); collect(&run, StageRun)(o) }, func() { starts++ })
	if err != nil {
		t.Fatal(err)
	}
	if res.BuildFailed || res.ExitCode != 3 {
		t.Errorf("result = %+v, want a clean build and exit code 3", res)
	}
	if len(build) != 0 {
		t.Errorf("unexpected build output: %q", build)
	}
	if starts != 1 {
		t.Errorf("onStart called %d times, want 1", starts)
	}
	out := strings.Join(run, "\n")
	if !strings.Contains(out, "args: [a b c] env: on wd: "+dir) || !strings.Contains(out, "to stderr") {
		t.Errorf("program output = %q", out)
	}
}

func TestRunStopsAtBuildFailureWithProblems(t *testing.T) {
	dir := project(t, map[string]string{"main.go": "package main\n\nfunc main() {\n\tundefinedThing()\n}\n"})
	ran := false
	res, err := Run(context.Background(), Config{Dir: dir}, func(o Output) {
		if o.Stage == StageRun {
			ran = true
		}
	}, func() { ran = true })
	if err != nil {
		t.Fatal(err)
	}
	if !res.BuildFailed || res.ExitCode == 0 || ran {
		t.Fatalf("result = %+v, ran = %v; want a failed build and no run", res, ran)
	}
	if len(res.Problems) != 1 {
		t.Fatalf("Problems = %+v, want exactly one", res.Problems)
	}
	p := res.Problems[0]
	if p.File != filepath.Join(dir, "main.go") || p.Line != 4 || p.Column != 2 || !strings.Contains(p.Message, "undefined") {
		t.Errorf("problem = %+v", p)
	}
}

func TestBuildWritesBinaryOnlyWhenAsked(t *testing.T) {
	dir := project(t, map[string]string{"main.go": "package main\n\nfunc main() {}\n"})

	if res, err := Build(context.Background(), Config{Dir: dir}, "", nil); err != nil || res.BuildFailed {
		t.Fatalf("check build: %+v, %v", res, err)
	}
	if des, _ := os.ReadDir(dir); len(des) != 2 {
		t.Errorf("a check build left files in the project: %d entries", len(des))
	}

	out := filepath.Join(t.TempDir(), "app")
	if res, err := Build(context.Background(), Config{Dir: dir}, out, nil); err != nil || res.BuildFailed {
		t.Fatalf("build: %+v, %v", res, err)
	}
	if info, err := os.Stat(out); err != nil || info.Mode()&0o111 == 0 {
		t.Errorf("no executable at %s: %v", out, err)
	}
}

func TestRunCancelStopsProgram(t *testing.T) {
	dir := project(t, map[string]string{"main.go": `package main

import (
	"fmt"
	"time"
)

func main() {
	fmt.Println("started")
	time.Sleep(5 * time.Minute)
}
`})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := make(chan struct{}, 1)
	done := make(chan error, 1)
	go func() {
		_, err := Run(ctx, Config{Dir: dir}, func(o Output) {
			if o.Stage == StageRun && o.Text == "started" {
				started <- struct{}{}
			}
		}, nil)
		done <- err
	}()

	select {
	case <-started:
	case err := <-done:
		t.Fatalf("Run ended before the program started: %v", err)
	case <-time.After(2 * time.Minute):
		t.Fatal("program never started")
	}
	began := time.Now()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("err = %v, want context.Canceled", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
	if d := time.Since(began); d > 2*time.Second {
		t.Errorf("stopping took %s", d)
	}
}

func TestRunUsesStableBinaryOutsideProject(t *testing.T) {
	dir := project(t, map[string]string{"main.go": "package main\n\nfunc main() {}\n"})
	a, err := binaryPath(Config{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := binaryPath(Config{Dir: dir, Package: "."})
	c, _ := binaryPath(Config{Dir: dir, Package: "./cmd/x"})
	if a != b {
		t.Errorf("empty and \".\" package map to different binaries: %s vs %s", a, b)
	}
	if a == c {
		t.Error("different packages share a binary path")
	}
	if strings.HasPrefix(a, dir) {
		t.Errorf("binary %s is inside the project", a)
	}
	if filepath.Base(c) != "x" {
		t.Errorf("binary name = %s, want x", filepath.Base(c))
	}
}

func TestCheckPackage(t *testing.T) {
	for _, ok := range []string{"", ".", "./cmd/api", "./internal/my-pkg_v2", "./a.b/c"} {
		if err := CheckPackage(ok, false); err != nil {
			t.Errorf("CheckPackage(%q) = %v, want nil", ok, err)
		}
	}
	if err := CheckPackage("./...", true); err != nil {
		t.Errorf("wildcard allowed: %v", err)
	}
	if err := CheckPackage("./cmd/...", true); err != nil {
		t.Errorf("wildcard allowed: %v", err)
	}
	for _, bad := range []string{
		"./...",                                       // wildcard not allowed here
		"..", "../other", "./../other", "./a/../../b", // climbing out
		"-o=/tmp/x", "-exec=sh", // flags
		"/abs/path", "cmd/api", "example.com/other/pkg", // not relative to the project
		"./a b", "./a;b", "./$(x)", "./a\nb", ".//a", "./a/", "./.../x",
	} {
		if err := CheckPackage(bad, false); !errors.Is(err, ErrBadPackage) {
			t.Errorf("CheckPackage(%q) = %v, want ErrBadPackage", bad, err)
		}
	}
	for _, bad := range []string{"./.../x", "./a...", "../..."} {
		if err := CheckPackage(bad, true); !errors.Is(err, ErrBadPackage) {
			t.Errorf("CheckPackage(%q, wildcard) = %v, want ErrBadPackage", bad, err)
		}
	}
}
