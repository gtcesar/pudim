package debug

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/gtcesar/pudim/internal/runner"
)

const loops = `package main

import (
	"fmt"
	"sync"
)

func square(n int) int {
	out := n * n
	return out
}

func main() {
	var wg sync.WaitGroup
	hold := make(chan struct{})
	for w := 0; w < 3; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-hold
		}()
	}
	total := 0
	for i := 0; i < 20; i++ {
		total += square(i)
	}
	close(hold)
	wg.Wait()
	fmt.Println(total)
}
`

const loopsTest = `package main

import "testing"

func TestSquare(t *testing.T) {
	got := square(4)
	if got != 16 {
		t.Fatal(got)
	}
}

func TestOther(t *testing.T) {
	got := square(5)
	_ = got
}
`

func local(snap Snapshot, name string) string {
	for _, v := range snap.Locals {
		if v.Name == name {
			return v.Value
		}
	}
	return ""
}

func TestAConditionChoosesTheStop(t *testing.T) {
	dir := project(t, loops)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	main := filepath.Join(dir, "main.go")

	// Line 10 runs twenty times; the condition picks the thirteenth.
	snap, err := RunTo(ctx, Request{Config: runner.Config{Dir: dir},
		Breaks: map[string][]Spot{main: {{Line: 10, Condition: "n == 12"}}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !snap.Stopped || snap.Stack[0].Line != 10 || local(snap, "n") != "12" || local(snap, "out") != "144" {
		t.Fatalf("stopped at %+v with %+v", snap.Stack, snap.Locals)
	}
	// The goroutines waiting on the channel are there, and one is current.
	current, waiting := 0, 0
	for _, g := range snap.Goroutines {
		if g.Current {
			current++
		}
		if strings.Contains(g.Name, "main.main.func1") {
			waiting++
		}
	}
	if current != 1 || waiting != 3 {
		t.Errorf("goroutines: %+v", snap.Goroutines)
	}

	// A condition that is never true: the program runs to its end.
	var out strings.Builder
	snap, err = RunTo(ctx, Request{Config: runner.Config{Dir: dir},
		Breaks: map[string][]Spot{main: {{Line: 10, Condition: "n == 99"}}}}, func(s string, _ bool) { out.WriteString(s) })
	if err != nil || snap.Stopped || !strings.Contains(out.String(), "2470") {
		t.Errorf("never true: %v %+v %q", err, snap, out.String())
	}

	// A condition that is not Go is said so, and does not stop anything.
	snap, err = RunTo(ctx, Request{Config: runner.Config{Dir: dir},
		Breaks: map[string][]Spot{main: {{Line: 10, Condition: "n ==== 3"}}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if bp := snap.Breakpoints[main]; len(bp) != 1 || bp[0].Verified || bp[0].Message == "" || bp[0].Line != 10 {
		t.Errorf("a condition that does not parse: %+v", snap.Breakpoints)
	}
}

func TestDebuggingOneTest(t *testing.T) {
	dir := project(t, loops)
	if err := os.WriteFile(filepath.Join(dir, "main_test.go"), []byte(loopsTest), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	main := filepath.Join(dir, "main.go")
	snap, err := RunTo(ctx, Request{Config: runner.Config{Dir: dir, Args: []string{"-test.run", "^TestOther$"}}, Test: true,
		Breaks: map[string][]Spot{main: {{Line: 10}}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	// TestOther squares 5; TestSquare, which squares 4, did not run.
	if !snap.Stopped || local(snap, "n") != "5" {
		t.Fatalf("stopped=%v locals=%+v", snap.Stopped, snap.Locals)
	}
	inTest := false
	for _, f := range snap.Stack {
		inTest = inTest || strings.HasSuffix(f.Function, "TestOther")
	}
	if !inTest {
		t.Errorf("the stack is not the test's: %+v", snap.Stack)
	}

	// With no breakpoint the tests run and what they print comes out.
	var out strings.Builder
	snap, err = RunTo(ctx, Request{Config: runner.Config{Dir: dir, Args: []string{"-test.v"}}, Test: true}, func(s string, _ bool) { out.WriteString(s) })
	if err != nil || snap.Stopped || snap.ExitCode != 0 || !strings.Contains(out.String(), "PASS") {
		t.Errorf("all tests: %v %+v %q", err, snap, out.String())
	}
}

func TestSelectingAGoroutine(t *testing.T) {
	dir := project(t, loops)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	rec := newRecorder()
	s, err := Start(ctx, runner.Config{Dir: dir}, rec.on)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	if _, err := s.SetSpots(ctx, filepath.Join(dir, "main.go"), []Spot{{Line: 10, Condition: "n == 3"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.Run(ctx); err != nil {
		t.Fatal(err)
	}
	rec.wait(t, Stopped, 1)
	gs, err := s.Goroutines(ctx)
	if err != nil {
		t.Fatal(err)
	}
	other := 0
	for _, g := range gs {
		if strings.Contains(g.Name, "main.main.func1") {
			other = g.ID
		}
	}
	if other == 0 {
		t.Fatalf("no waiting goroutine among %+v", gs)
	}
	s.Select(other)
	stack, err := s.Stack(ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range stack {
		found = found || f.Function == "main.main.func1"
	}
	if !found {
		t.Errorf("the selected goroutine's stack: %+v", stack)
	}
}

func TestConditionsAreKeptWithTheirBreakpoints(t *testing.T) {
	root := t.TempDir()
	breaks := map[string][]int{"a.go": {3, 9}}
	conds := map[string]map[int]string{"a.go": {3: "i > 2", 20: "gone"}, "b.go": {1: "x"}, "../out.go": {1: "x"}}
	if err := SaveConditions(root, breaks, conds); err != nil {
		t.Fatal(err)
	}
	// Only the condition of a line that has a breakpoint is written.
	if got, want := LoadConditions(root), (map[string]map[int]string{"a.go": {3: "i > 2"}}); !reflect.DeepEqual(got, want) {
		t.Errorf("loaded %v", got)
	}
	if got := Spots([]int{3, 9}, LoadConditions(root)["a.go"]); !reflect.DeepEqual(got, []Spot{{Line: 3, Condition: "i > 2"}, {Line: 9}}) {
		t.Errorf("spots %v", got)
	}
	if err := SaveConditions(root, breaks, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(conditionsPath(root)); !os.IsNotExist(err) {
		t.Errorf("with no condition left the file stays: %v", err)
	}
}

// A dlv that ends before it listens is reported at once, with what it
// said, not after a quarter of a minute of waiting.
func TestStartReportsADelveThatDiesAtOnce(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in is a shell script")
	}
	bin := t.TempDir()
	script := "#!/bin/sh\necho 'could not listen: the port is taken'\nexit 1\n"
	if err := os.WriteFile(filepath.Join(bin, "dlv"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	began := time.Now()
	s, err := Start(context.Background(), runner.Config{Dir: t.TempDir()}, func(Event) {})
	if err == nil {
		s.Stop()
		t.Fatal("Start succeeded with a dlv that exits")
	}
	if !strings.Contains(err.Error(), "the port is taken") {
		t.Errorf("err = %v, want what dlv said", err)
	}
	if took := time.Since(began); took > 5*time.Second {
		t.Errorf("it took %v to notice", took)
	}
}
