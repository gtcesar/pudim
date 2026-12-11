package mcp

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gtcesar/pudim/internal/debug"
	"github.com/gtcesar/pudim/internal/permissions"
	"github.com/gtcesar/pudim/internal/toolchain"
)

const debugProgram = `package main

import "fmt"

func add(a, b int) int {
	sum := a + b
	return sum
}

func main() {
	secret := "` + "s3cret" + `"
	fmt.Println(add(3, 4), len(secret))
}
`

func debugProject(t *testing.T) *harness {
	t.Helper()
	root := t.TempDir()
	goModule(t, root, "example.test/dbg")
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte(debugProgram), 0o644); err != nil {
		t.Fatal(err)
	}
	h := connectAs(t, root, decline) // would refuse if asked
	if err := h.store.Set(h.root, permissions.Execute, permissions.Allow); err != nil {
		t.Fatal(err)
	}
	return h
}

func TestDebugBreakpointsListSetAndRefuseOutside(t *testing.T) {
	h := debugProject(t)
	var out breakpointsOutput
	if res := h.call(t, "debug_breakpoints", nil, &out); res.IsError || len(out.Breakpoints) != 0 {
		t.Fatalf("empty list: %s %v", resultText(res), out.Breakpoints)
	}
	if res := h.call(t, "debug_breakpoints", map[string]any{"file": "main.go", "lines": []int{7, 6}}, &out); res.IsError {
		t.Fatal(resultText(res))
	}
	if got := out.Breakpoints["main.go"]; len(got) != 2 || got[0] != 6 || got[1] != 7 {
		t.Errorf("set: %v", out.Breakpoints)
	}
	// What the IDE reads is the same file.
	if got := debug.LoadBreakpoints(h.root)["main.go"]; len(got) != 2 {
		t.Errorf("not saved: %v", got)
	}
	outside := filepath.Join(t.TempDir(), "x.go")
	os.WriteFile(outside, []byte("package x\n"), 0o644)
	for _, args := range []map[string]any{
		{"file": outside, "lines": []int{1}},
		{"file": "../x.go", "lines": []int{1}},
		{"file": "go.mod", "lines": []int{1}},
		{"file": "main.go", "lines": []int{0}},
		{"lines": []int{1}},
	} {
		if res := h.call(t, "debug_breakpoints", args, nil); !res.IsError {
			t.Errorf("%v should be refused", args)
		}
	}
	out = breakpointsOutput{} // decoding into a filled map would merge
	if res := h.call(t, "debug_breakpoints", map[string]any{"file": "main.go"}, &out); res.IsError || len(out.Breakpoints) != 0 {
		t.Errorf("clear: %s %v", resultText(res), out.Breakpoints)
	}
}

func TestDebugToolsNeedExecute(t *testing.T) {
	h := debugProject(t)
	if err := h.store.Set(h.root, permissions.Execute, permissions.Deny); err != nil {
		t.Fatal(err)
	}
	for _, tool := range []string{"debug_breakpoints", "debug_run_to_breakpoint"} {
		if res := h.call(t, tool, nil, nil); !res.IsError {
			t.Errorf("%s ran although execute is denied", tool)
		}
		if e := h.lastEntry(t); e.Tool != tool || e.Class != permissions.Execute || e.Outcome != permissions.Denied {
			t.Errorf("audit entry: %+v", e)
		}
	}
}

func TestNoToolEvaluatesExpressions(t *testing.T) {
	h := debugProject(t)
	res, err := h.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range res.Tools {
		if strings.Contains(tool.Name, "eval") || strings.Contains(tool.Name, "expr") {
			t.Errorf("%s: expression evaluation runs code and must not be an MCP tool", tool.Name)
		}
	}
}

func TestDebugRunToBreakpoint(t *testing.T) {
	if _, err := toolchain.Find(context.Background(), "dlv"); err != nil {
		t.Skip("dlv is not installed")
	}
	h := debugProject(t)
	var out debugRunOutput
	res := h.call(t, "debug_run_to_breakpoint", map[string]any{
		"breakpoints": []map[string]any{{"file": "main.go", "line": 7}, {"file": "main.go", "line": 2}},
		"args":        []string{"--token", "s3cret-arg"},
	}, &out)
	if res.IsError {
		t.Fatal(resultText(res))
	}
	if !out.Stopped || out.Reason != "breakpoint" || len(out.Stack) < 2 || out.Stack[0].Function != "main.add" || out.Stack[0].Line != 7 {
		t.Fatalf("stop: %+v", out)
	}
	vars := map[string]string{}
	for _, v := range out.Locals {
		vars[v.Name] = v.Value
		if v.Ref != 0 {
			t.Errorf("%s carries a reference nothing can use", v.Name)
		}
	}
	if vars["a"] != "3" || vars["b"] != "4" || vars["sum"] != "7" {
		t.Errorf("locals: %v", vars)
	}
	bps := out.Breakpoints["main.go"]
	if len(bps) != 2 || !bps[1].Verified || bps[0].Verified {
		t.Errorf("breakpoints: %+v", out.Breakpoints)
	}
	// The log has the call but neither arguments nor values.
	e := h.lastEntry(t)
	if e.Tool != "debug_run_to_breakpoint" || e.Status != "ok" {
		t.Errorf("entry: %+v", e)
	}
	if strings.Contains(fmt.Sprintf("%+v", e), "s3cret") {
		t.Error("the audit log holds an argument or a variable's value")
	}
	// Breakpoints given to the call are not saved.
	if got := debug.LoadBreakpoints(h.root); len(got) != 0 {
		t.Errorf("saved: %v", got)
	}

	// The saved ones are used; with none it runs to the end.
	out = debugRunOutput{}
	if res := h.call(t, "debug_run_to_breakpoint", nil, &out); res.IsError || out.Stopped || !strings.Contains(out.Output, "7 6") {
		t.Errorf("run to the end: %s %+v", resultText(res), out)
	}
	h.call(t, "debug_breakpoints", map[string]any{"file": "main.go", "lines": []int{6}}, nil)
	out = debugRunOutput{}
	if res := h.call(t, "debug_run_to_breakpoint", nil, &out); res.IsError || !out.Stopped || out.Stack[0].Line != 6 {
		t.Errorf("saved breakpoint: %s %+v", resultText(res), out)
	}

	outside := filepath.Join(t.TempDir(), "x.go")
	os.WriteFile(outside, []byte("package x\n"), 0o644)
	if res := h.call(t, "debug_run_to_breakpoint", map[string]any{
		"breakpoints": []map[string]any{{"file": outside, "line": 1}}}, nil); !res.IsError {
		t.Error("a breakpoint outside the workspace must be refused")
	}
}

func TestDebugRunReportsBuildFailure(t *testing.T) {
	if _, err := toolchain.Find(context.Background(), "dlv"); err != nil {
		t.Skip("dlv is not installed")
	}
	h := debugProject(t)
	os.WriteFile(filepath.Join(h.root, "main.go"), []byte("package main\n\nfunc main() { missingThing() }\n"), 0o644)
	var out debugRunOutput
	if res := h.call(t, "debug_run_to_breakpoint", nil, &out); res.IsError {
		t.Fatal(resultText(res))
	}
	if !out.BuildFailed || !strings.Contains(out.Output, "missingThing") {
		t.Errorf("build failure: %+v", out)
	}
	if e := h.lastEntry(t); e.Status != "failed" {
		t.Errorf("status %q", e.Status)
	}
}

const debugLoop = `package main

import "fmt"

func square(n int) int {
	out := n * n
	return out
}

func main() {
	total := 0
	for i := 0; i < 10; i++ {
		total += square(i)
	}
	fmt.Println(total)
}
`

const debugLoopTest = `package main

import "testing"

func TestNine(t *testing.T) {
	if square(9) != 81 {
		t.Fail()
	}
}

func TestTwo(t *testing.T) {
	if square(2) != 4 {
		t.Fail()
	}
}
`

func TestDebugConditionsTestsAndGoroutines(t *testing.T) {
	if _, err := toolchain.Find(context.Background(), "dlv"); err != nil {
		t.Skip("dlv is not installed")
	}
	h := debugProject(t)
	os.WriteFile(filepath.Join(h.root, "main.go"), []byte(debugLoop), 0o644)
	os.WriteFile(filepath.Join(h.root, "main_test.go"), []byte(debugLoopTest), 0o644)
	local := func(out debugRunOutput, name string) string {
		for _, v := range out.Locals {
			if v.Name == name {
				return v.Value
			}
		}
		return ""
	}

	// A condition for this run only.
	var out debugRunOutput
	res := h.call(t, "debug_run_to_breakpoint", map[string]any{
		"breakpoints": []map[string]any{{"file": "main.go", "line": 7, "condition": "n == 6"}}}, &out)
	if res.IsError || !out.Stopped || local(out, "n") != "6" {
		t.Fatalf("a condition: %s %+v", resultText(res), out)
	}
	current := 0
	for _, g := range out.Goroutines {
		if g.Current {
			current++
		}
	}
	if len(out.Goroutines) == 0 || current != 1 {
		t.Errorf("goroutines: %+v", out.Goroutines)
	}
	if got := debug.LoadConditions(h.root); len(got) != 0 {
		t.Errorf("a condition of one run was saved: %v", got)
	}

	// Saved conditions: set, listed, used, and gone with their line.
	var listed breakpointsOutput
	res = h.call(t, "debug_breakpoints", map[string]any{"file": "main.go", "lines": []int{7},
		"conditions": []map[string]any{{"line": 7, "condition": "n == 3"}}}, &listed)
	if res.IsError || len(listed.Conditions) != 1 || listed.Conditions[0] != (breakpointAt{File: "main.go", Line: 7, Condition: "n == 3"}) {
		t.Fatalf("saving a condition: %s %+v", resultText(res), listed)
	}
	out = debugRunOutput{}
	if res := h.call(t, "debug_run_to_breakpoint", nil, &out); res.IsError || local(out, "n") != "3" {
		t.Errorf("the saved condition: %s %+v", resultText(res), out.Locals)
	}
	if res := h.call(t, "debug_breakpoints", map[string]any{"file": "main.go", "lines": []int{7},
		"conditions": []map[string]any{{"line": 8, "condition": "true"}}}, nil); !res.IsError {
		t.Error("a condition for a line with no breakpoint was accepted")
	}

	// A test instead of the program: TestNine squares 9, and the saved
	// condition (n == 3) is replaced for this run.
	out = debugRunOutput{}
	res = h.call(t, "debug_run_to_breakpoint", map[string]any{"test": "^TestNine$",
		"breakpoints": []map[string]any{{"file": "main.go", "line": 7, "condition": ""}}}, &out)
	if res.IsError || !out.Stopped || local(out, "n") != "9" {
		t.Fatalf("debugging a test: %s %+v", resultText(res), out)
	}
	if res := h.call(t, "debug_run_to_breakpoint", map[string]any{"test": "("}, nil); !res.IsError {
		t.Error("a test pattern that is not a regular expression was accepted")
	}
	// A condition cannot call the program's functions.
	out = debugRunOutput{}
	res = h.call(t, "debug_run_to_breakpoint", map[string]any{
		"breakpoints": []map[string]any{{"file": "main.go", "line": 7, "condition": "square(2) == 4"}}}, &out)
	if res.IsError || out.Reason == "breakpoint" || !strings.Contains(out.Detail, "function calls not allowed") {
		t.Errorf("a call in a condition: %s reason=%q detail=%q", resultText(res), out.Reason, out.Detail)
	}
}
