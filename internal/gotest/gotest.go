// Package gotest runs a project's tests with "go test -json" and turns the
// event stream into a report the front ends can show.
package gotest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/gtcesar/pudim/internal/product"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/gtcesar/pudim/internal/process"
	"github.com/gtcesar/pudim/internal/runner"
)

// Status is how a test or a package ended.
type Status string

const (
	Pass Status = "pass"
	Fail Status = "fail"
	Skip Status = "skip"
)

// Test is the result of one test or subtest.
type Test struct {
	Package string  `json:"package"`
	Name    string  `json:"name"`
	Status  Status  `json:"status"`
	Seconds float64 `json:"seconds"`
	// Output is what the test printed, truncated when long.
	Output string `json:"output,omitempty"`
	// File and Line point at the first failure message the test logged,
	// when it has the usual "file_test.go:12: message" form.
	File string `json:"file,omitempty"`
	Line int    `json:"line,omitempty"`
}

// Package is the result of one package.
type Package struct {
	Path    string  `json:"path"`
	Status  Status  `json:"status"`
	Seconds float64 `json:"seconds"`
	Tests   []Test  `json:"tests"`
	// Output is what the package printed outside any test.
	Output string `json:"output,omitempty"`
}

// Report is the outcome of a run.
type Report struct {
	Packages []Package `json:"packages"`
	Passed   int       `json:"passed"`
	Failed   int       `json:"failed"`
	Skipped  int       `json:"skipped"`
	// BuildFailed means some package or its tests did not compile;
	// BuildOutput holds the compiler's messages.
	BuildFailed bool   `json:"buildFailed"`
	BuildOutput string `json:"buildOutput,omitempty"`
	ExitCode    int    `json:"exitCode"`
	// Coverage is there when the run was asked to measure it and the
	// tests compiled.
	Coverage *Coverage `json:"coverage,omitempty"`
}

// OK reports whether everything compiled and no test failed.
func (r Report) OK() bool { return r.ExitCode == 0 && !r.BuildFailed && r.Failed == 0 }

// Failures returns the failed tests, in package and name order.
func (r Report) Failures() []Test {
	var out []Test
	for _, p := range r.Packages {
		for _, t := range p.Tests {
			if t.Status == Fail {
				out = append(out, t)
			}
		}
	}
	return out
}

// Config says what to test.
type Config struct {
	Dir string
	// Packages are patterns relative to Dir; none means "./...".
	Packages []string
	// Run, if set, selects tests by name as "go test -run" does.
	Run  string
	Race bool
	// Cover measures which statements the tests execute.
	Cover bool
}

// ErrBadRun means the test name filter cannot be passed to go test.
var ErrBadRun = errors.New("gotest: invalid test name filter")

// maxOutput bounds what is kept per test and per package.
const maxOutput = 16 * 1024

// event is one line of "go test -json" output.
type event struct {
	Action      string
	Package     string
	ImportPath  string
	Test        string
	Elapsed     float64
	Output      string
	FailedBuild string
}

// Run executes the tests. onTest, if not nil, is called as each test ends,
// from the goroutine reading the output. A failing test is a Report, not
// an error; the error is for when go test could not be run at all.
func Run(ctx context.Context, cfg Config, onTest func(Test)) (Report, error) {
	patterns := cfg.Packages
	if len(patterns) == 0 {
		patterns = []string{"./..."}
	}
	for _, p := range patterns {
		if err := runner.CheckPackage(p, true); err != nil {
			return Report{}, err
		}
	}
	args := []string{"test", "-json"}
	if cfg.Race {
		args = append(args, "-race")
	}
	if cfg.Run != "" {
		if len(cfg.Run) > 200 || strings.ContainsAny(cfg.Run, "\x00\r\n") {
			return Report{}, ErrBadRun
		}
		// One argument in -flag=value form: the value cannot be read as
		// another flag whatever it contains.
		args = append(args, "-run="+cfg.Run)
	}
	profile := ""
	if cfg.Cover {
		tmp, err := os.MkdirTemp("", product.Command+"-cover-")
		if err != nil {
			return Report{}, err
		}
		defer os.RemoveAll(tmp)
		profile = filepath.Join(tmp, "cover.out")
		args = append(args, "-coverprofile="+profile)
	}
	args = append(args, patterns...)

	c := newCollector(onTest)
	res, err := process.Run(ctx, process.Spec{Name: "go", Args: args, Dir: cfg.Dir}, c.line)
	if err != nil {
		return Report{}, err
	}
	report := c.report()
	report.ExitCode = res.ExitCode
	var dirs map[string]string
	if len(report.Failures()) > 0 {
		dirs = packageDirs(ctx, cfg.Dir, patterns)
		locate(dirs, &report)
	}
	if profile != "" {
		if data, err := os.ReadFile(profile); err == nil {
			if dirs == nil {
				dirs = packageDirs(ctx, cfg.Dir, patterns)
			}
			report.Coverage = parseProfile(data, dirs)
		}
	}
	return report, nil
}

type collector struct {
	// mu: stdout and stderr lines may arrive from different goroutines.
	mu       sync.Mutex
	onTest   func(Test)
	packages map[string]*Package
	open     map[string]*strings.Builder // output of tests still running
	build    strings.Builder
	failed   bool
}

func newCollector(onTest func(Test)) *collector {
	return &collector{onTest: onTest, packages: map[string]*Package{}, open: map[string]*strings.Builder{}}
}

func (c *collector) pkg(path string) *Package {
	p := c.packages[path]
	if p == nil {
		p = &Package{Path: path}
		c.packages[path] = p
	}
	return p
}

func appendBounded(b *strings.Builder, s string) {
	if room := maxOutput - b.Len(); room > 0 {
		if len(s) > room {
			s = s[:room] + "\n… output truncated\n"
		}
		b.WriteString(s)
	}
}

func (c *collector) line(l process.Line) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var ev event
	if l.Stream != process.Stdout || json.Unmarshal([]byte(l.Text), &ev) != nil || ev.Action == "" {
		// Not an event: the go command complaining on stderr, typically
		// about patterns that match nothing or a broken go.mod.
		appendBounded(&c.build, l.Text+"\n")
		return
	}
	key := ev.Package + "\x00" + ev.Test
	switch ev.Action {
	case "build-output":
		appendBounded(&c.build, ev.Output)
	case "build-fail":
		c.failed = true
	case "output":
		if ev.Test == "" {
			p := c.pkg(ev.Package)
			var b strings.Builder
			b.WriteString(p.Output)
			appendBounded(&b, ev.Output)
			p.Output = b.String()
			return
		}
		b := c.open[key]
		if b == nil {
			b = &strings.Builder{}
			c.open[key] = b
		}
		appendBounded(b, ev.Output)
	case "pass", "fail", "skip":
		if ev.Test == "" {
			p := c.pkg(ev.Package)
			p.Status, p.Seconds = Status(ev.Action), ev.Elapsed
			if ev.FailedBuild != "" {
				c.failed = true
			}
			return
		}
		t := Test{Package: ev.Package, Name: ev.Test, Status: Status(ev.Action), Seconds: ev.Elapsed}
		if b := c.open[key]; b != nil {
			t.Output = b.String()
			delete(c.open, key)
		}
		p := c.pkg(ev.Package)
		p.Tests = append(p.Tests, t)
		if c.onTest != nil {
			c.onTest(t)
		}
	}
}

func (c *collector) report() Report {
	r := Report{BuildFailed: c.failed, BuildOutput: c.build.String()}
	for _, p := range c.packages {
		// A test still open when its package ended was cut short, by a
		// panic, os.Exit or a timeout. That is a failure worth showing.
		for key, b := range c.open {
			pkg, name, _ := strings.Cut(key, "\x00")
			if pkg == p.Path {
				p.Tests = append(p.Tests, Test{Package: pkg, Name: name, Status: Fail, Output: b.String()})
			}
		}
		sort.SliceStable(p.Tests, func(i, j int) bool { return p.Tests[i].Name < p.Tests[j].Name })
		for _, t := range p.Tests {
			switch t.Status {
			case Pass:
				r.Passed++
			case Fail:
				r.Failed++
			case Skip:
				r.Skipped++
			}
		}
		r.Packages = append(r.Packages, *p)
	}
	sort.Slice(r.Packages, func(i, j int) bool { return r.Packages[i].Path < r.Packages[j].Path })
	return r
}

// packageDirs asks the go command where each package of the patterns
// is: import path to folder.
func packageDirs(ctx context.Context, dir string, patterns []string) map[string]string {
	dirs := map[string]string{}
	args := append([]string{"list", "-e", "-f", "{{.ImportPath}}\t{{.Dir}}"}, patterns...)
	out, err := process.Output(ctx, process.Spec{Name: "go", Args: args, Dir: dir})
	if err != nil {
		return dirs
	}
	for _, line := range strings.Split(string(out), "\n") {
		if path, d, ok := strings.Cut(line, "\t"); ok {
			dirs[path] = d
		}
	}
	return dirs
}

// failureLine matches what t.Error and friends print: indented
// "name_test.go:12: message".
var failureLine = regexp.MustCompile(`(?m)^\s+([^\s:]+\.go):(\d+): `)

// locate fills in File and Line for failed tests. Test output names files
// relative to their package, so the package directories are asked of the
// go command.
func locate(dirs map[string]string, r *Report) {
	for i := range r.Packages {
		for j := range r.Packages[i].Tests {
			t := &r.Packages[i].Tests[j]
			m := failureLine.FindStringSubmatch(t.Output)
			if t.Status != Fail || m == nil || dirs[t.Package] == "" {
				continue
			}
			t.File = filepath.Join(dirs[t.Package], m[1])
			t.Line, _ = strconv.Atoi(m[2])
		}
	}
}

// Summary is a one-line description of the report.
func (r Report) Summary() string {
	ran := r.Passed+r.Failed+r.Skipped > 0
	switch {
	case r.BuildFailed && !ran:
		return "Tests did not compile"
	case !ran:
		return "No tests found"
	}
	s := fmt.Sprintf("%d passed", r.Passed)
	if r.Failed > 0 {
		s = fmt.Sprintf("%d failed, %s", r.Failed, s)
	}
	if r.Skipped > 0 {
		s += fmt.Sprintf(", %d skipped", r.Skipped)
	}
	if r.BuildFailed {
		s = "Some packages did not compile; " + s
	}
	return s
}
