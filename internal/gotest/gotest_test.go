package gotest

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gtcesar/pudim/internal/runner"
)

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func project(t *testing.T) string {
	t.Helper()
	t.Setenv("GOWORK", "off")
	t.Setenv("GOFLAGS", "")
	root := t.TempDir()
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}
	write(t, filepath.Join(root, "go.mod"), "module example.test/p\n\ngo 1.21\n")
	write(t, filepath.Join(root, "calc", "calc.go"), "package calc\n\nfunc Add(a, b int) int { return a + b }\n")
	write(t, filepath.Join(root, "calc", "calc_test.go"), `package calc

import "testing"

func TestAdd(t *testing.T) {
	if Add(1, 2) != 3 {
		t.Fatal("broken")
	}
}

func TestWrong(t *testing.T) {
	t.Log("about to fail")
	t.Errorf("got %d, want 5", Add(2, 2))
}

func TestSkipped(t *testing.T) { t.Skip("not today") }

func TestTable(t *testing.T) {
	t.Run("good", func(t *testing.T) {})
	t.Run("bad", func(t *testing.T) { t.Error("sub failed") })
}
`)
	write(t, filepath.Join(root, "other", "other.go"), "package other\n")
	write(t, filepath.Join(root, "other", "other_test.go"), "package other\n\nimport \"testing\"\n\nfunc TestFine(t *testing.T) {}\n")
	return root
}

func ctx(t *testing.T) context.Context {
	c, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	t.Cleanup(cancel)
	return c
}

func find(r Report, name string) (Test, bool) {
	for _, p := range r.Packages {
		for _, tt := range p.Tests {
			if tt.Name == name {
				return tt, true
			}
		}
	}
	return Test{}, false
}

func TestRunReportsEachTest(t *testing.T) {
	root := project(t)
	var live []string
	r, err := Run(ctx(t), Config{Dir: root}, func(tt Test) { live = append(live, tt.Name) })
	if err != nil {
		t.Fatal(err)
	}
	if r.OK() || r.BuildFailed || r.ExitCode == 0 {
		t.Errorf("report says ok=%v buildFailed=%v exit=%d for a run with failures", r.OK(), r.BuildFailed, r.ExitCode)
	}
	// TestAdd, TestTable/good, TestFine pass; TestWrong, TestTable and
	// TestTable/bad fail; TestSkipped is skipped.
	if r.Passed != 3 || r.Failed != 3 || r.Skipped != 1 {
		t.Errorf("passed=%d failed=%d skipped=%d, want 3, 3, 1", r.Passed, r.Failed, r.Skipped)
	}
	if len(r.Packages) != 2 || r.Packages[0].Path != "example.test/p/calc" || r.Packages[0].Status != Fail || r.Packages[1].Status != Pass {
		t.Errorf("packages = %+v", r.Packages)
	}
	if len(live) != 7 {
		t.Errorf("onTest saw %d tests, want 7: %v", len(live), live)
	}

	wrong, _ := find(r, "TestWrong")
	if wrong.Status != Fail || !strings.Contains(wrong.Output, "got 4, want 5") || !strings.Contains(wrong.Output, "about to fail") {
		t.Errorf("TestWrong = %+v", wrong)
	}
	// The location is the first logged line of the test, an absolute path.
	if wrong.File != filepath.Join(root, "calc", "calc_test.go") || wrong.Line != 12 {
		t.Errorf("TestWrong located at %s:%d, want calc_test.go:12", wrong.File, wrong.Line)
	}
	if sub, ok := find(r, "TestTable/bad"); !ok || sub.Status != Fail || sub.Line != 20 {
		t.Errorf("TestTable/bad = %+v", sub)
	}
	if skipped, _ := find(r, "TestSkipped"); skipped.Status != Skip {
		t.Errorf("TestSkipped = %+v", skipped)
	}
	if got := r.Summary(); got != "3 failed, 3 passed, 1 skipped" {
		t.Errorf("Summary = %q", got)
	}
	if n := len(r.Failures()); n != 3 {
		t.Errorf("Failures() has %d entries, want 3", n)
	}
}

func TestRunFilterAndPackage(t *testing.T) {
	root := project(t)
	r, err := Run(ctx(t), Config{Dir: root, Packages: []string{"./calc"}, Run: "^TestAdd$"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !r.OK() || r.Passed != 1 || r.Failed != 0 || len(r.Packages) != 1 {
		t.Errorf("report = %+v", r)
	}
	if r.Summary() != "1 passed" {
		t.Errorf("Summary = %q", r.Summary())
	}
}

func TestRunBuildFailure(t *testing.T) {
	root := project(t)
	write(t, filepath.Join(root, "other", "other_test.go"), "package other\n\nimport \"testing\"\n\nfunc TestFine(t *testing.T) { undefinedThing() }\n")
	r, err := Run(ctx(t), Config{Dir: root, Packages: []string{"./other"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !r.BuildFailed || r.OK() || !strings.Contains(r.BuildOutput, "undefinedThing") {
		t.Errorf("report = %+v", r)
	}
	if r.Summary() != "Tests did not compile" {
		t.Errorf("Summary = %q", r.Summary())
	}
}

func TestRunPanicIsAFailure(t *testing.T) {
	root := project(t)
	write(t, filepath.Join(root, "other", "other_test.go"), "package other\n\nimport \"testing\"\n\nfunc TestBoom(t *testing.T) { panic(\"kaboom\") }\n")
	r, err := Run(ctx(t), Config{Dir: root, Packages: []string{"./other"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	boom, ok := find(r, "TestBoom")
	if !ok || boom.Status != Fail || !strings.Contains(boom.Output, "kaboom") || r.Failed != 1 || r.OK() {
		t.Errorf("TestBoom = %+v (found=%v), report failed=%d", boom, ok, r.Failed)
	}
}

func TestRunRefusesBadArguments(t *testing.T) {
	root := project(t)
	for _, pkg := range []string{"../elsewhere", "-exec=sh", "/etc", "example.test/p/calc"} {
		if _, err := Run(ctx(t), Config{Dir: root, Packages: []string{pkg}}, nil); !errors.Is(err, runner.ErrBadPackage) {
			t.Errorf("package %q: err = %v, want ErrBadPackage", pkg, err)
		}
	}
	for _, run := range []string{"a\nb", strings.Repeat("x", 201)} {
		if _, err := Run(ctx(t), Config{Dir: root, Run: run}, nil); !errors.Is(err, ErrBadRun) {
			t.Errorf("run %q: err = %v, want ErrBadRun", run, err)
		}
	}
	// A filter that looks like a flag is only ever a filter.
	r, err := Run(ctx(t), Config{Dir: root, Packages: []string{"./other"}, Run: "-exec=touch pwned"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, statErr := os.Stat(filepath.Join(root, "other", "pwned")); statErr == nil || r.Passed != 0 {
		t.Errorf("a flag-like filter was not treated as a filter: %+v", r)
	}
}

func TestNoTests(t *testing.T) {
	root := project(t)
	os.Remove(filepath.Join(root, "other", "other_test.go"))
	r, err := Run(ctx(t), Config{Dir: root, Packages: []string{"./other"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !r.OK() || r.Summary() != "No tests found" {
		t.Errorf("report = %+v, summary %q", r, r.Summary())
	}
}
