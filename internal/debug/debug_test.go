package debug

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gtcesar/pudim/internal/runner"
	"github.com/gtcesar/pudim/internal/toolchain"
)

const program = `package main

import (
	"fmt"
	"os"
)

type point struct{ X, Y int }

func add(a, b int) int {
	sum := a + b
	return sum
}

func main() {
	p := point{3, 4}
	total := add(p.X, p.Y)
	fmt.Println("total", total, os.Getenv("FORGE_DEBUG"), len(os.Args))
}
`

// project writes a one-file module and returns its folder.
func project(t *testing.T, source string) string {
	t.Helper()
	if _, err := toolchain.Find(context.Background(), "dlv"); err != nil {
		t.Skip("dlv is not installed")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	write := func(name, text string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module example.test/dbg\n\ngo 1.21\n")
	write("main.go", source)
	return dir
}

// recorder collects events and lets a test wait for one kind.
type recorder struct {
	mu     sync.Mutex
	events []Event
	notify chan struct{}
}

func newRecorder() *recorder { return &recorder{notify: make(chan struct{}, 1024)} }

func (r *recorder) on(e Event) {
	r.mu.Lock()
	r.events = append(r.events, e)
	r.mu.Unlock()
	r.notify <- struct{}{}
}

// wait returns the n-th event of a kind (from 1), or fails.
func (r *recorder) wait(t *testing.T, kind EventKind, n int) Event {
	t.Helper()
	deadline := time.After(90 * time.Second)
	for {
		r.mu.Lock()
		seen := 0
		for _, e := range r.events {
			if e.Kind == kind {
				if seen++; seen == n {
					r.mu.Unlock()
					return e
				}
			}
		}
		r.mu.Unlock()
		select {
		case <-r.notify:
		case <-deadline:
			t.Fatalf("no event of kind %d number %d", kind, n)
		}
	}
}

func (r *recorder) output() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var b strings.Builder
	for _, e := range r.events {
		if e.Kind == Output {
			b.WriteString(e.Text)
		}
	}
	return b.String()
}

func TestBreakpointStackVariablesAndStepping(t *testing.T) {
	dir := project(t, program)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	rec := newRecorder()
	s, err := Start(ctx, runner.Config{Dir: dir, Args: []string{"one"}, Env: []string{"FORGE_DEBUG=yes"}}, rec.on)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()

	main := filepath.Join(dir, "main.go")
	bps, err := s.SetBreakpoints(ctx, main, []int{11, 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(bps) != 2 || !bps[0].Verified || bps[0].Line != 11 {
		t.Fatalf("breakpoint on a statement: %+v", bps)
	}
	if bps[1].Verified || bps[1].Line != 2 {
		t.Errorf("a line with no code must be reported unverified, at the line asked: %+v", bps[1])
	}
	if err := s.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if e := rec.wait(t, Stopped, 1); e.Reason != "breakpoint" {
		t.Fatalf("stopped for %q", e.Reason)
	}

	frames, err := s.Stack(ctx)
	if err != nil || len(frames) < 2 {
		t.Fatalf("stack: %v %+v", err, frames)
	}
	if frames[0].Function != "main.add" || frames[0].Line != 11 || frames[0].File != main || frames[1].Function != "main.main" {
		t.Errorf("stack: %+v", frames[:2])
	}
	locals, err := s.Locals(ctx, frames[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, v := range locals {
		got[v.Name] = v.Value
		if strings.HasPrefix(v.Name, "~") {
			t.Errorf("unnamed result listed: %q", v.Name)
		}
	}
	if got["a"] != "3" || got["b"] != "4" {
		t.Errorf("locals: %v", got)
	}

	// A struct in the caller has parts.
	callerVars, err := s.Locals(ctx, frames[1].ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range callerVars {
		if v.Name != "p" {
			continue
		}
		if v.Ref == 0 {
			t.Fatalf("a struct should have children: %+v", v)
		}
		fields, err := s.Children(ctx, v.Ref)
		if err != nil || len(fields) != 2 || fields[0].Name != "X" || fields[0].Value != "3" {
			t.Errorf("fields of p: %v %+v", err, fields)
		}
	}

	if v, err := s.Evaluate(ctx, frames[0].ID, "a*10+b"); err != nil || v.Value != "34" {
		t.Errorf("evaluate: %v %+v", err, v)
	}
	if _, err := s.Evaluate(ctx, frames[0].ID, "nothingHere"); err == nil {
		t.Error("an unknown name must be an error")
	}

	if err := s.Next(ctx); err != nil {
		t.Fatal(err)
	}
	if e := rec.wait(t, Stopped, 2); e.Reason != "step" {
		t.Errorf("after next: %q", e.Reason)
	}
	if frames, _ = s.Stack(ctx); len(frames) == 0 || frames[0].Line != 12 {
		t.Errorf("next should reach line 12: %+v", frames)
	}
	if err := s.StepOut(ctx); err != nil {
		t.Fatal(err)
	}
	rec.wait(t, Stopped, 3)
	if frames, _ = s.Stack(ctx); len(frames) == 0 || frames[0].Function != "main.main" {
		t.Errorf("step out should return to main: %+v", frames)
	}

	if err := s.Continue(ctx); err != nil {
		t.Fatal(err)
	}
	if e := rec.wait(t, Exited, 1); e.ExitCode != 0 {
		t.Errorf("exit code %d", e.ExitCode)
	}
	rec.wait(t, Terminated, 1)
	// Arguments and environment reached the program.
	if out := rec.output(); !strings.Contains(out, "total 7 yes 2") {
		t.Errorf("program output: %q", out)
	}
}

func TestBuildFailureIsAnError(t *testing.T) {
	dir := project(t, "package main\n\nfunc main() { undefinedThing() }\n")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	s, err := Start(ctx, runner.Config{Dir: dir}, nil)
	if err == nil {
		s.Stop()
		t.Fatal("a program that does not compile must not start")
	}
	if !strings.Contains(err.Error(), "undefinedThing") {
		t.Errorf("the error should carry the compiler's message: %v", err)
	}
}

func TestStopEndsARunningProgramAndLeavesNothingBehind(t *testing.T) {
	dir := project(t, "package main\n\nimport \"time\"\n\nfunc main() {\n\tfor {\n\t\ttime.Sleep(time.Second)\n\t}\n}\n")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	rec := newRecorder()
	s, err := Start(ctx, runner.Config{Dir: dir}, rec.on)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Run(ctx); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	if err := s.Pause(ctx); err != nil {
		t.Fatal(err)
	}
	if e := rec.wait(t, Stopped, 1); e.Reason != "pause" {
		t.Errorf("pause: %q", e.Reason)
	}
	pid := s.cmd.Process.Pid
	tmp := s.tmp
	s.Stop()
	s.Stop() // twice is fine
	select {
	case <-s.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("the session did not end")
	}
	rec.wait(t, Terminated, 1)
	if err := s.cmd.Process.Signal(os.Signal(nil)); err == nil {
		t.Errorf("dlv (pid %d) is still there", pid)
	}
	if _, err := os.Stat(tmp); !os.IsNotExist(err) {
		t.Errorf("the temporary folder was left: %v", err)
	}
	// Nothing was written in the project.
	entries, _ := os.ReadDir(dir)
	if len(entries) != 2 {
		t.Errorf("the project folder changed: %v", entries)
	}
	if err := s.Continue(ctx); err == nil {
		t.Error("a call on an ended session must fail")
	}
}

func TestRunToStopAtABreakpointAndAtAPanic(t *testing.T) {
	dir := project(t, program)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	main := filepath.Join(dir, "main.go")
	snap, err := RunToStop(ctx, runner.Config{Dir: dir}, map[string][]int{main: {12}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !snap.Stopped || snap.Reason != "breakpoint" || len(snap.Stack) == 0 || snap.Stack[0].Line != 12 {
		t.Fatalf("snapshot: %+v", snap)
	}
	var sum Variable
	for _, v := range snap.Locals {
		if v.Name == "sum" {
			sum = v
		}
	}
	if sum.Value != "7" || sum.Type != "int" {
		t.Errorf("sum: %+v", sum)
	}

	// No breakpoint: the program runs to its end.
	var out strings.Builder
	snap, err = RunToStop(ctx, runner.Config{Dir: dir}, nil, func(text string, _ bool) { out.WriteString(text) })
	if err != nil || snap.Stopped || snap.ExitCode != 0 || !strings.Contains(out.String(), "total 7") {
		t.Errorf("run to the end: %v %+v %q", err, snap, out.String())
	}

	// An unrecovered panic stops the program where it happened.
	dir = project(t, "package main\n\nfunc main() {\n\tvar m map[string]int\n\tm[\"x\"] = 1\n}\n")
	snap, err = RunToStop(ctx, runner.Config{Dir: dir}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !snap.Stopped || !strings.Contains(snap.Reason+snap.Detail, "nil map") && snap.Reason != "exception" {
		t.Errorf("panic: %+v", snap)
	}
}

func TestGoroutineName(t *testing.T) {
	for in, want := range map[string]string{
		"* [Go 1] main.main (Thread 5)": "main.main (Thread 5)",
		"[Go 17] runtime.gopark":        "runtime.gopark",
		"main.main":                     "main.main",
		"[Go":                           "[Go",
	} {
		if got := goroutineName(in); got != want {
			t.Errorf("goroutineName(%q) = %q, want %q", in, got, want)
		}
	}
}
