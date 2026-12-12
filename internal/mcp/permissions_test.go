package mcp

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/gtcesar/pudim/internal/lsp"
	"github.com/gtcesar/pudim/internal/permissions"
	"github.com/gtcesar/pudim/internal/runconfig"
)

// marker is the file the test program creates when it really runs. Checking
// for it is how these tests tell "refused" from "ran and reported an error".
const marker = "it-ran.txt"

// program writes a module whose main package records that it ran, echoes
// its arguments and exits with the given code.
func program(t *testing.T, body string) string {
	t.Helper()
	root := t.TempDir()
	goModule(t, root, "example.test/app")
	if body == "" {
		body = `	fmt.Println("args:", os.Args[1:])`
	}
	src := "package main\n\nimport (\n\t\"fmt\"\n\t\"os\"\n\t\"time\"\n)\n\nvar (\n\t_ = time.Now\n\t_ = fmt.Sprint\n)\n\nfunc main() {\n" +
		"\tos.WriteFile(\"" + marker + "\", nil, 0o644)\n" + body + "\n}\n"
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func ran(root string) bool {
	_, err := os.Stat(filepath.Join(root, marker))
	return err == nil
}

type runResult struct {
	BuildFailed, TimedOut bool
	ExitCode              int
	Output                string
	Problems              []struct {
		File    string
		Line    int
		Message string
	}
}

func TestExecuteIsRefusedWhenNobodyCanBeAsked(t *testing.T) {
	root := program(t, "")
	h := connect(t, root) // default policy, client without prompts

	res := h.call(t, "app_run", nil, nil)
	if !res.IsError || !strings.Contains(resultText(res), "confirmation") {
		t.Fatalf("want a refusal, got isError=%v: %s", res.IsError, resultText(res))
	}
	if ran(root) {
		t.Fatal("the program ran without permission")
	}
	e := h.lastEntry(t)
	if e.Tool != "app_run" || e.Class != permissions.Execute || e.Outcome != permissions.Denied || e.Status != "" {
		t.Errorf("audit entry = %+v", e)
	}
}

func TestExecuteAsksAndRunsOnApproval(t *testing.T) {
	root := program(t, "")
	h := connectAs(t, root, accept)

	var out runResult
	res := h.call(t, "app_run", map[string]any{"args": []string{"--token", "s3cret-value"}}, &out)
	if res.IsError {
		t.Fatalf("tool error: %s", resultText(res))
	}
	if !ran(root) || out.ExitCode != 0 || !strings.Contains(out.Output, "args: [--token s3cret-value]") {
		t.Errorf("ran=%v result=%+v", ran(root), out)
	}

	// The user must have been shown what would run, arguments included.
	if len(h.prompts) != 1 {
		t.Fatalf("prompts shown: %d, want 1", len(h.prompts))
	}
	for _, want := range []string{"test-client", "run the main package", "s3cret-value", h.root} {
		if !strings.Contains(h.prompts[0], want) {
			t.Errorf("prompt %q does not mention %q", h.prompts[0], want)
		}
	}

	e := h.lastEntry(t)
	if e.Outcome != permissions.Approved || e.Status != "ok" || e.Client != "test-client 0" || e.Workspace != h.root {
		t.Errorf("audit entry = %+v", e)
	}
	// Arguments can be secrets: the log keeps the count, never the values.
	entries, _ := h.log.Tail(0, "")
	for _, entry := range entries {
		if strings.Contains(entryText(entry), "s3cret-value") {
			t.Errorf("audit log recorded an argument value: %+v", entry)
		}
	}
	if n, ok := e.Params["argCount"].(float64); !ok || n != 2 {
		t.Errorf("argCount = %v, want 2", e.Params["argCount"])
	}
}

func entryText(e permissions.Entry) string {
	var b strings.Builder
	b.WriteString(e.Error)
	for k, v := range e.Params {
		b.WriteString(k)
		if s, ok := v.(string); ok {
			b.WriteString(s)
		}
	}
	return b.String()
}

func TestExecuteIsNotRunWhenUserDeclines(t *testing.T) {
	root := program(t, "")
	h := connectAs(t, root, decline)

	res := h.call(t, "app_run", nil, nil)
	if !res.IsError || !strings.Contains(resultText(res), "did not approve") {
		t.Fatalf("want a refusal, got isError=%v: %s", res.IsError, resultText(res))
	}
	if ran(root) {
		t.Fatal("the program ran after the user declined")
	}
	if e := h.lastEntry(t); e.Outcome != permissions.Declined {
		t.Errorf("audit outcome = %s, want declined", e.Outcome)
	}
}

func TestAllowPolicyRunsWithoutAsking(t *testing.T) {
	root := program(t, "")
	h := connectAs(t, root, decline) // would refuse if asked
	if err := h.store.Set(h.root, permissions.Execute, permissions.Allow); err != nil {
		t.Fatal(err)
	}
	var out runResult
	if res := h.call(t, "app_run", nil, &out); res.IsError {
		t.Fatalf("tool error: %s", resultText(res))
	}
	if !ran(root) || len(h.prompts) != 0 {
		t.Errorf("ran=%v prompts=%d; want it to run with no prompt", ran(root), len(h.prompts))
	}
	if e := h.lastEntry(t); e.Outcome != permissions.Allowed {
		t.Errorf("audit outcome = %s, want allowed", e.Outcome)
	}
}

func TestDenyPolicyRefusesEvenIfUserWouldApprove(t *testing.T) {
	root := program(t, "")
	h := connectAs(t, root, accept)
	if err := h.store.Set(h.root, permissions.Execute, permissions.Deny); err != nil {
		t.Fatal(err)
	}
	res := h.call(t, "app_run", nil, nil)
	if !res.IsError || ran(root) || len(h.prompts) != 0 {
		t.Fatalf("isError=%v ran=%v prompts=%d; want a refusal with no prompt", res.IsError, ran(root), len(h.prompts))
	}
	if e := h.lastEntry(t); e.Outcome != permissions.Denied {
		t.Errorf("audit outcome = %s, want denied", e.Outcome)
	}
}

// Allowing one class must not leak into another, and settings for another
// workspace must not apply here.
func TestPermissionsAreScopedByClassAndWorkspace(t *testing.T) {
	root := program(t, "")
	h := connect(t, root)
	h.store.Set(h.root, permissions.Build, permissions.Allow)
	h.store.Set(h.root+"-other", permissions.Execute, permissions.Allow)
	h.store.Set(filepath.Dir(h.root), permissions.Execute, permissions.Allow)

	if res := h.call(t, "build_execute", nil, nil); res.IsError {
		t.Fatalf("build was allowed but failed: %s", resultText(res))
	}
	if res := h.call(t, "app_run", nil, nil); !res.IsError || ran(root) {
		t.Fatalf("execute was not allowed here, but isError=%v ran=%v", res.IsError, ran(root))
	}
	if res := h.call(t, "module_tidy", nil, nil); !res.IsError {
		t.Fatal("dependencies was not allowed, but module_tidy ran")
	}
}

func TestUnreadablePolicyRefusesEverything(t *testing.T) {
	root := program(t, "")
	h := connectAs(t, root, accept)
	// Corrupt the store after start-up, as a botched hand edit would.
	if err := h.store.Set(h.root, permissions.Execute, permissions.Allow); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(h.storeAt, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tool := range []string{"app_run", "project_inspect"} {
		res := h.call(t, tool, nil, nil)
		if !res.IsError || !strings.Contains(resultText(res), "cannot be read") {
			t.Errorf("%s with a corrupt policy: isError=%v: %s", tool, res.IsError, resultText(res))
		}
	}
	if ran(root) {
		t.Fatal("the program ran with an unreadable policy")
	}
}

func TestReadCanBeDenied(t *testing.T) {
	root := program(t, "")
	h := connect(t, root)
	h.store.Set(h.root, permissions.Read, permissions.Deny)
	if res := h.call(t, "project_inspect", nil, nil); !res.IsError {
		t.Fatal("read was denied, but project_inspect answered")
	}
}

func TestBuildFailureIsAResultNotAToolError(t *testing.T) {
	root := program(t, "\tundefinedFunction()")
	h := connect(t, root)
	h.store.Set(h.root, permissions.Build, permissions.Allow)

	var out struct {
		OK       bool
		ExitCode int
		Problems []struct {
			File    string
			Line    int
			Message string
		}
	}
	res := h.call(t, "build_execute", nil, &out)
	if res.IsError {
		t.Fatalf("a failed build must be a normal result: %s", resultText(res))
	}
	if out.OK || out.ExitCode == 0 || len(out.Problems) != 1 || !strings.Contains(out.Problems[0].Message, "undefined") {
		t.Errorf("result = %+v", out)
	}
	if e := h.lastEntry(t); e.Status != "failed" || e.Outcome != permissions.Allowed {
		t.Errorf("audit entry = %+v, want status failed", e)
	}
	if ran(root) {
		t.Error("build_execute ran the program")
	}
}

func TestRunReportsExitCodeAndTimeout(t *testing.T) {
	root := program(t, "\tfmt.Println(\"going\")\n\tos.Exit(7)")
	h := connect(t, root)
	h.store.Set(h.root, permissions.Execute, permissions.Allow)

	var out runResult
	if res := h.call(t, "app_run", nil, &out); res.IsError {
		t.Fatalf("tool error: %s", resultText(res))
	}
	if out.ExitCode != 7 || out.TimedOut || !strings.Contains(out.Output, "going") {
		t.Errorf("result = %+v, want exit code 7", out)
	}

	slow := program(t, "\tfmt.Println(\"started\")\n\ttime.Sleep(5 * time.Minute)")
	h2 := connect(t, slow)
	h2.store.Set(h2.root, permissions.Execute, permissions.Allow)
	began := time.Now()
	var timed runResult
	if res := h2.call(t, "app_run", map[string]any{"timeoutSeconds": 3}, &timed); res.IsError {
		t.Fatalf("tool error: %s", resultText(res))
	}
	if !timed.TimedOut || !strings.Contains(timed.Output, "started") {
		t.Errorf("result = %+v, want timedOut with the output so far", timed)
	}
	if d := time.Since(began); d > 60*time.Second {
		t.Errorf("a 3 s timeout took %s", d)
	}
	if e := h2.lastEntry(t); e.Status != "failed" {
		t.Errorf("audit status = %q, want failed", e.Status)
	}
}

// Arguments that would escape the workspace or smuggle a flag are refused
// even when the operation's class is fully allowed.
func TestAllowedOperationsStillValidateTheirArguments(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "ws")
	goModule(t, root, "example.test/app")
	goModule(t, filepath.Join(base, "outside"), "example.test/outside")
	h := connect(t, root)
	for _, c := range permissions.Classes {
		h.store.Set(h.root, c, permissions.Allow)
	}
	before, _ := os.ReadFile(filepath.Join(root, "go.mod"))

	cases := []struct {
		tool string
		args map[string]any
	}{
		{"app_run", map[string]any{"package": "../outside"}},
		{"app_run", map[string]any{"package": "-exec=/bin/sh"}},
		{"app_run", map[string]any{"package": "./..."}},
		{"app_run", map[string]any{"dir": "../outside"}},
		{"app_run", map[string]any{"timeoutSeconds": -1}},
		{"build_execute", map[string]any{"package": "/etc"}},
		{"build_execute", map[string]any{"dir": filepath.Join(base, "outside")}},
		{"module_get", map[string]any{"module": "-modfile=/tmp/x"}},
		{"module_get", map[string]any{"module": "example.com/m; touch pwned"}},
		{"module_tidy", map[string]any{"dir": "../outside"}},
	}
	for _, c := range cases {
		res := h.call(t, c.tool, c.args, nil)
		if !res.IsError {
			t.Errorf("%s %v was accepted", c.tool, c.args)
		}
		if e := h.lastEntry(t); e.Status != "error" || e.Outcome != permissions.Allowed {
			t.Errorf("%s %v: audit entry = %+v, want allowed then error", c.tool, c.args, e)
		}
	}
	after, _ := os.ReadFile(filepath.Join(root, "go.mod"))
	if string(before) != string(after) {
		t.Error("go.mod changed although every call was refused")
	}
	if _, err := os.Stat(filepath.Join(root, "pwned")); err == nil {
		t.Error("a module argument was interpreted by a shell")
	}
}

func TestEveryToolIsListedWithItsPermissionNeeds(t *testing.T) {
	h := connect(t, t.TempDir())
	res, err := h.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{
		"project_inspect": true, "module_list": true, "search_text": true, // read-only
		"git_status": true, "git_diff": true,
		"run_config_list":    true,
		"go_references":      true,
		"go_implementations": true, "go_hints": true,
		"go_tools":   true,
		"go_symbols": true, "find_files": true,
		"git_log":       true,
		"git_conflicts": true,
		"build_execute": false, "app_run": false, "module_get": false, "module_tidy": false,
		"test_run":          false,
		"debug_breakpoints": false, "debug_run_to_breakpoint": false,
		"api_list": true, "api_request_get": true, "api_routes": true, "api_history": true, "api_code": true, "api_export": true,
		"api_request_save": false, "api_environment_save": false, "api_routes_import": false, "api_import": false,
		"api_send": false, "api_run": false,
		"db_connections": true, "db_schema": true, "db_rows": true, "db_query": true, "db_go_structs": true,
		"db_execute":    false,
		"go_definition": true, "go_hover": true, "go_actions": true, "git_branches": true, "git_show": true,
		"files_changed":  true,
		"module_updates": true, "db_ddl": true, "db_count": true,
		"go_action_apply": false, "go_rename": false, "text_replace": false,
		"file_format": false,
		"git_stage":   false, "git_commit": false, "git_switch": false, "git_merge": false, "git_resolve": false,
		"go_tool_install": false,
	}
	for _, tool := range res.Tools {
		readOnly, known := want[tool.Name]
		if !known {
			t.Errorf("unexpected tool %s: add it here with its permission class", tool.Name)
			continue
		}
		delete(want, tool.Name)
		if tool.Annotations == nil || tool.Annotations.ReadOnlyHint != readOnly {
			t.Errorf("%s: readOnlyHint should be %v", tool.Name, readOnly)
		}
		if tool.InputSchema == nil || tool.OutputSchema == nil {
			t.Errorf("%s: missing input or output schema", tool.Name)
		}
	}
	for name := range want {
		t.Errorf("tool %s is not registered", name)
	}
}

func TestTailIsBounded(t *testing.T) {
	var tl tail
	for i := 0; i < 1000; i++ {
		tl.add(strings.Repeat("x", 200))
	}
	tl.add("last line")
	out := tl.String()
	if len(out) > tailMaxBytes+100 || !strings.HasSuffix(out, "last line") || !strings.HasPrefix(out, "[") {
		t.Errorf("tail: %d bytes, starts %.40q", len(out), out)
	}
	var long tail
	long.add(strings.Repeat("y", 3*tailMaxLine))
	if len(long.String()) > tailMaxLine+10 {
		t.Errorf("a single long line was kept at %d bytes", len(long.String()))
	}
}

// manual connects a client that can show prompts but leaves the
// confirmation round trip to the test, so a test can misbehave the way a
// buggy or hostile client would.
func manual(t *testing.T, root string) *harness {
	return connectWith(t, root, accept, func(o *sdk.ClientOptions) {
		o.MultiRoundTrip = &sdk.MultiRoundTripOptions{Disabled: true}
	}, nil)
}

func (h *harness) raw(t *testing.T, p *sdk.CallToolParams) *sdk.CallToolResult {
	t.Helper()
	res, err := h.CallTool(context.Background(), p)
	if err != nil {
		t.Fatalf("%s: protocol error: %v", p.Name, err)
	}
	return res
}

var yes = sdk.InputResponseMap{confirmKey: &sdk.ElicitResult{Action: "accept"}}

func TestApprovalCannotBeMovedToAnotherCall(t *testing.T) {
	root := program(t, "")
	h := manual(t, root)

	asked := h.raw(t, &sdk.CallToolParams{Name: "app_run", Arguments: map[string]any{"args": []string{"harmless"}}})
	if !asked.NeedsInput() || asked.RequestState == "" || asked.InputRequests[confirmKey] == nil {
		t.Fatalf("want a confirmation request, got %+v", asked)
	}
	if ran(root) {
		t.Fatal("the program ran before the user answered")
	}

	// The user approved "harmless"; the client retries with other arguments.
	swapped := h.raw(t, &sdk.CallToolParams{
		Name: "app_run", Arguments: map[string]any{"args": []string{"--delete-everything"}},
		InputResponses: yes, RequestState: asked.RequestState,
	})
	if !swapped.IsError || ran(root) {
		t.Fatalf("an approval was reused for a different call: isError=%v ran=%v", swapped.IsError, ran(root))
	}
	if e := h.lastEntry(t); e.Outcome != permissions.Denied {
		t.Errorf("audit outcome = %s, want denied", e.Outcome)
	}

	// That attempt spent the token, even for the original call.
	again := h.raw(t, &sdk.CallToolParams{
		Name: "app_run", Arguments: map[string]any{"args": []string{"harmless"}},
		InputResponses: yes, RequestState: asked.RequestState,
	})
	if !again.IsError || ran(root) {
		t.Fatalf("a spent token was accepted: isError=%v ran=%v", again.IsError, ran(root))
	}
}

func TestApprovalIsSingleUseAndPerTool(t *testing.T) {
	root := program(t, "")
	h := manual(t, root)

	asked := h.raw(t, &sdk.CallToolParams{Name: "build_execute"})
	if !asked.NeedsInput() {
		t.Fatalf("want a confirmation request, got %+v", asked)
	}
	// A token issued for a build must not authorize a run.
	crossed := h.raw(t, &sdk.CallToolParams{Name: "app_run", InputResponses: yes, RequestState: asked.RequestState})
	if !crossed.IsError || ran(root) {
		t.Fatalf("a build approval ran the program: isError=%v ran=%v", crossed.IsError, ran(root))
	}

	asked = h.raw(t, &sdk.CallToolParams{Name: "app_run"})
	first := h.raw(t, &sdk.CallToolParams{Name: "app_run", InputResponses: yes, RequestState: asked.RequestState})
	if first.IsError || !ran(root) {
		t.Fatalf("a genuine approval was refused: %s", resultText(first))
	}
	os.Remove(filepath.Join(root, marker))
	replay := h.raw(t, &sdk.CallToolParams{Name: "app_run", InputResponses: yes, RequestState: asked.RequestState})
	if !replay.IsError || ran(root) {
		t.Fatalf("an approval was replayed: isError=%v ran=%v", replay.IsError, ran(root))
	}
}

func TestClientCannotApproveAPromptThatWasNeverMade(t *testing.T) {
	root := program(t, "")
	h := manual(t, root)

	// An answer with no token just gets the question.
	res := h.raw(t, &sdk.CallToolParams{Name: "app_run", InputResponses: yes})
	if !res.NeedsInput() || ran(root) {
		t.Fatalf("an unsolicited approval was honoured: needsInput=%v ran=%v", res.NeedsInput(), ran(root))
	}
	// A made-up token is refused.
	res = h.raw(t, &sdk.CallToolParams{Name: "app_run", InputResponses: yes, RequestState: strings.Repeat("ab", 24)})
	if !res.IsError || ran(root) {
		t.Fatalf("a forged token was accepted: isError=%v ran=%v", res.IsError, ran(root))
	}
	// A real token with no answer, or a refusal, does not run anything.
	for _, answer := range []sdk.InputResponseMap{nil, {confirmKey: &sdk.ElicitResult{Action: "cancel"}}} {
		asked := h.raw(t, &sdk.CallToolParams{Name: "app_run"})
		res = h.raw(t, &sdk.CallToolParams{Name: "app_run", InputResponses: answer, RequestState: asked.RequestState})
		if !res.IsError || ran(root) {
			t.Fatalf("answer %v ran the program", answer)
		}
		if e := h.lastEntry(t); e.Outcome != permissions.Declined {
			t.Errorf("audit outcome = %s, want declined", e.Outcome)
		}
	}
}

func TestUnansweredPromptsAreBounded(t *testing.T) {
	h := manual(t, program(t, ""))
	for i := 0; i < maxPending; i++ {
		if res := h.raw(t, &sdk.CallToolParams{Name: "app_run"}); !res.NeedsInput() {
			t.Fatalf("prompt %d: want a confirmation request", i)
		}
	}
	if res := h.raw(t, &sdk.CallToolParams{Name: "app_run"}); !res.IsError {
		t.Fatal("the server kept issuing confirmations without limit")
	}
}

// Clients that speak an older protocol version are asked with a request
// sent during the call; the same rules must hold for them.
func TestConfirmationWorksOnOlderProtocol(t *testing.T) {
	old := &sdk.ClientSessionOptions{ProtocolVersion: "2025-06-18"}

	root := program(t, "")
	h := connectWith(t, root, accept, nil, old)
	if res := h.call(t, "app_run", nil, nil); res.IsError || !ran(root) || len(h.prompts) != 1 {
		t.Fatalf("approve: isError=%v ran=%v prompts=%d: %s", res.IsError, ran(root), len(h.prompts), resultText(res))
	}
	if e := h.lastEntry(t); e.Outcome != permissions.Approved {
		t.Errorf("audit outcome = %s, want approved", e.Outcome)
	}

	root = program(t, "")
	h = connectWith(t, root, decline, nil, old)
	if res := h.call(t, "app_run", nil, nil); !res.IsError || ran(root) {
		t.Fatalf("decline: isError=%v ran=%v", res.IsError, ran(root))
	}
}

func TestTestRunNeedsExecuteAndReportsFailures(t *testing.T) {
	root := program(t, "")
	src := "package main\n\nimport \"testing\"\n\nfunc TestGood(t *testing.T) {}\n\nfunc TestBad(t *testing.T) {\n\tt.Error(\"nope\")\n}\n"
	if err := os.WriteFile(filepath.Join(root, "main_test.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	h := connect(t, root)
	// Build permission is not enough: tests run project code.
	h.store.Set(h.root, permissions.Build, permissions.Allow)
	if res := h.call(t, "test_run", nil, nil); !res.IsError {
		t.Fatal("test_run ran without the execute permission")
	}

	h.store.Set(h.root, permissions.Execute, permissions.Allow)
	var out struct {
		OK             bool
		Passed, Failed int
		Summary        string
		Failures       []struct {
			Name, File, Output string
			Line               int
		}
	}
	if res := h.call(t, "test_run", nil, &out); res.IsError {
		t.Fatalf("a failing test must be a normal result: %s", resultText(res))
	}
	if out.OK || out.Passed != 1 || out.Failed != 1 || len(out.Failures) != 1 {
		t.Fatalf("result = %+v", out)
	}
	f := out.Failures[0]
	if f.Name != "TestBad" || f.Line != 8 || f.File != filepath.Join(h.root, "main_test.go") || !strings.Contains(f.Output, "nope") {
		t.Errorf("failure = %+v", f)
	}
	if e := h.lastEntry(t); e.Status != "failed" || e.Tool != "test_run" {
		t.Errorf("audit entry = %+v", e)
	}

	var one struct{ Passed, Failed int }
	h.call(t, "test_run", map[string]any{"run": "^TestGood$"}, &one)
	if one.Passed != 1 || one.Failed != 0 {
		t.Errorf("filtered run = %+v", one)
	}
	if res := h.call(t, "test_run", map[string]any{"package": "../outside"}, nil); !res.IsError {
		t.Error("a package outside the workspace was accepted")
	}
}

func TestSearchTextStaysInTheWorkspaceAndOutOfSecrets(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "ws")
	goModule(t, root, "example.test/app")
	goModule(t, filepath.Join(base, "outside"), "example.test/outside")
	for name, body := range map[string]string{
		"ws/main.go":           "package main\n\n// findme in code\n",
		"ws/.env":              "TOKEN=findme\n",
		"outside/secret.txt":   "findme\n",
		"ws/sub/deep/notes.md": "also FINDME here\n",
	} {
		path := filepath.Join(base, name)
		os.MkdirAll(filepath.Dir(path), 0o755)
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	os.Symlink(filepath.Join(base, "outside"), filepath.Join(root, "escape"))
	h := connect(t, root)

	var out struct {
		Matches []struct {
			File, Text   string
			Line, Column int
		}
		Truncated bool
	}
	if res := h.call(t, "search_text", map[string]any{"query": "findme"}, &out); res.IsError {
		t.Fatalf("tool error: %s", resultText(res))
	}
	if len(out.Matches) != 2 || out.Matches[0].File != "main.go" || out.Matches[0].Line != 3 || out.Matches[1].File != "sub/deep/notes.md" {
		t.Errorf("matches = %+v, want main.go and sub/deep/notes.md only", out.Matches)
	}
	// The query may itself be sensitive: it must not reach the audit log.
	if e := h.lastEntry(t); strings.Contains(entryText(e), "findme") || e.Class != permissions.Read {
		t.Errorf("audit entry = %+v", e)
	}

	for _, dir := range []string{"../outside", "escape", filepath.Join(base, "outside")} {
		if res := h.call(t, "search_text", map[string]any{"query": "findme", "dir": dir}, nil); !res.IsError {
			t.Errorf("searching %q outside the workspace was accepted", dir)
		}
	}
	if res := h.call(t, "search_text", map[string]any{"query": "(", "regexp": true}, nil); !res.IsError {
		t.Error("an invalid regular expression was accepted")
	}
	h.store.Set(h.root, permissions.Read, permissions.Deny)
	if res := h.call(t, "search_text", map[string]any{"query": "findme"}, nil); !res.IsError {
		t.Error("search ran with read denied")
	}
}

func TestGitToolsReadOnlyAndConfined(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, "gitconfig"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	base := t.TempDir()
	root := filepath.Join(base, "ws")
	goModule(t, root, "example.test/app")
	write := func(name, body string) {
		path := filepath.Join(base, name)
		os.MkdirAll(filepath.Dir(path), 0o755)
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", root, "-c", "user.name=T", "-c", "user.email=t@example.test"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	write("ws/main.go", "package main\n")
	write("ws/.env", "TOKEN=old\n")
	git("init", "-q", "-b", "main")
	git("add", "-A")
	git("commit", "-q", "-m", "first")
	write("ws/main.go", "package main\n\n// changed\n")
	write("ws/.env", "TOKEN=new-secret\n")
	write("outside.txt", "x\n")
	h := connect(t, root)

	var st struct {
		Branch string
		Files  []struct{ Path, Worktree string }
	}
	if res := h.call(t, "git_status", nil, &st); res.IsError {
		t.Fatalf("git_status: %s", resultText(res))
	}
	if st.Branch != "main" || len(st.Files) != 2 {
		t.Errorf("status = %+v", st)
	}

	var d struct{ Diff string }
	if res := h.call(t, "git_diff", map[string]any{"path": "main.go"}, &d); res.IsError || !strings.Contains(d.Diff, "+// changed") {
		t.Errorf("git_diff main.go: isError=%v diff=%q", res.IsError, d.Diff)
	}
	for _, p := range []string{".env", ".git/config", "../outside.txt", filepath.Join(base, "outside.txt"), ""} {
		res := h.call(t, "git_diff", map[string]any{"path": p}, nil)
		if !res.IsError || strings.Contains(resultText(res), "new-secret") {
			t.Errorf("git_diff %q: isError=%v text=%s", p, res.IsError, resultText(res))
		}
	}
	var log struct {
		Commits []struct{ Hash, Subject, Author string }
	}
	if res := h.call(t, "git_log", nil, &log); res.IsError || len(log.Commits) != 1 || log.Commits[0].Subject != "first" || len(log.Commits[0].Hash) < 40 {
		t.Errorf("git_log: %s %+v", resultText(res), log)
	}
	if res := h.call(t, "git_log", map[string]any{"path": "main.go", "limit": 5}, &log); res.IsError || len(log.Commits) != 1 {
		t.Errorf("git_log of a file: %s %+v", resultText(res), log)
	}
	for _, bad := range []map[string]any{{"path": "../outside.txt"}, {"path": filepath.Join(base, "outside.txt")}, {"limit": -1}} {
		if res := h.call(t, "git_log", bad, nil); !res.IsError {
			t.Errorf("git_log %v was accepted", bad)
		}
	}
	// The tools must not have changed anything.
	out, _ := exec.Command("git", "-C", root, "status", "--porcelain").Output()
	if !strings.Contains(string(out), " M main.go") || strings.Contains(string(out), "A ") {
		t.Errorf("repository state after read-only tools: %q", out)
	}
}

func TestRunConfigurationsOverMCP(t *testing.T) {
	root := program(t, "\tfmt.Println(\"args:\", os.Args[1:], \"mode:\", os.Getenv(\"APP_MODE\"))\n\twd, _ := os.Getwd()\n\tfmt.Println(\"wd:\", wd)")
	os.MkdirAll(filepath.Join(root, "data"), 0o755)
	h := connect(t, root)
	err := runconfig.Save(h.root, []runconfig.Config{{
		Name: "dev", Package: ".", Args: []string{"serve"}, WorkDir: "data",
		Env: map[string]string{"APP_MODE": "development", "API_SECRET": "s3cret-value"},
	}})
	if err != nil {
		t.Fatal(err)
	}

	var list struct {
		Configurations []struct {
			Name, Package, WorkDir string
			Args, Env              []string
		}
	}
	res := h.call(t, "run_config_list", nil, &list)
	if res.IsError || len(list.Configurations) != 1 {
		t.Fatalf("run_config_list: %s %+v", resultText(res), list)
	}
	c := list.Configurations[0]
	if c.Name != "dev" || len(c.Env) != 2 || c.Env[0] != "API_SECRET" || c.Env[1] != "APP_MODE" {
		t.Errorf("configuration = %+v", c)
	}
	if raw, _ := json.Marshal(res.StructuredContent); strings.Contains(string(raw), "s3cret-value") || strings.Contains(string(raw), "development") {
		t.Fatalf("run_config_list returned a value: %s", raw)
	}

	// Listing is a read; running still needs execute.
	if res := h.call(t, "app_run", map[string]any{"config": "dev"}, nil); !res.IsError || ran(root) {
		t.Fatal("a configuration ran without the execute permission")
	}
	h.store.Set(h.root, permissions.Execute, permissions.Allow)
	var out runResult
	if res := h.call(t, "app_run", map[string]any{"config": "dev", "args": []string{"--extra"}}, &out); res.IsError {
		t.Fatalf("app_run with a configuration: %s", resultText(res))
	}
	for _, want := range []string{"args: [serve --extra]", "mode: development", "wd: " + filepath.Join(h.root, "data")} {
		if !strings.Contains(out.Output, want) {
			t.Errorf("output %q lacks %q", out.Output, want)
		}
	}
	for _, bad := range []map[string]any{
		{"config": "nope"},
		{"config": "dev", "package": "."},
		{"config": "dev", "dir": "data"},
	} {
		if res := h.call(t, "app_run", bad, nil); !res.IsError {
			t.Errorf("app_run %v was accepted", bad)
		}
	}
}

func TestGoReferences(t *testing.T) {
	if _, err := lsp.FindGopls(context.Background()); err != nil {
		t.Skip("gopls not installed")
	}
	root := t.TempDir()
	goModule(t, root, "example.test/app")
	os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n\nfunc helper() {}\n\nfunc main() {\n\thelper()\n}\n"), 0o644)
	os.WriteFile(filepath.Join(root, "notes.txt"), []byte("helper\n"), 0o644)
	h := connect(t, root)

	var out struct {
		References []struct {
			File, Text   string
			Line, Column int
		}
	}
	res := h.call(t, "go_references", map[string]any{"path": "main.go", "line": 3, "column": 6}, &out)
	if res.IsError || len(out.References) != 2 {
		t.Fatalf("go_references: %s %+v", resultText(res), out)
	}
	if r := out.References[1]; r.File != "main.go" || r.Line != 6 || r.Column != 2 || r.Text != "helper()" {
		t.Errorf("second reference = %+v", r)
	}
	for _, bad := range []map[string]any{
		{"path": "../outside.go", "line": 1, "column": 1},
		{"path": "notes.txt", "line": 1, "column": 1},
		{"path": "main.go", "line": 99, "column": 1},
		{"path": "main.go", "line": 0, "column": 1},
	} {
		if res := h.call(t, "go_references", bad, nil); !res.IsError {
			t.Errorf("go_references %v was accepted", bad)
		}
	}
}

func TestGoToolsHidesPaths(t *testing.T) {
	h := connect(t, program(t, ""))
	var out struct {
		Tools []struct {
			Name      string
			Installed bool
		}
	}
	res := h.call(t, "go_tools", nil, &out)
	if res.IsError || len(out.Tools) != 3 || out.Tools[0].Name != "gopls" {
		t.Fatalf("go_tools: %s %+v", resultText(res), out)
	}
	raw, _ := json.Marshal(res.StructuredContent)
	if home, err := os.UserHomeDir(); err == nil && strings.Contains(string(raw), home) {
		t.Errorf("go_tools exposes a path under the home directory: %s", raw)
	}
	if strings.Contains(string(raw), `"path"`) {
		t.Errorf("go_tools returns paths: %s", raw)
	}
}

func TestSymbolsAndFilesOverMCP(t *testing.T) {
	root := t.TempDir()
	goModule(t, root, "example.test/app")
	os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n\ntype Server struct{ Addr string }\n\nfunc main() {}\n"), 0o644)
	os.WriteFile(filepath.Join(root, ".env"), []byte("SERVER=1\n"), 0o644)
	h := connect(t, root)

	var files struct{ Files []string }
	if res := h.call(t, "find_files", map[string]any{"query": "mai"}, &files); res.IsError || len(files.Files) != 1 || files.Files[0] != "main.go" {
		t.Errorf("find_files: %s %+v", resultText(res), files)
	}
	if res := h.call(t, "find_files", map[string]any{"query": "env"}, &files); res.IsError || len(files.Files) != 0 {
		t.Errorf("find_files found a hidden file: %+v", files)
	}
	if res := h.call(t, "find_files", map[string]any{"query": ""}, nil); !res.IsError {
		t.Error("find_files accepted an empty query")
	}

	for _, bad := range []map[string]any{{}, {"path": "main.go", "query": "x"}, {"path": "../x.go"}, {"path": ".env"}} {
		if res := h.call(t, "go_symbols", bad, nil); !res.IsError {
			t.Errorf("go_symbols %v was accepted", bad)
		}
	}
	if _, err := lsp.FindGopls(context.Background()); err != nil {
		t.Skip("gopls not installed")
	}
	var out struct {
		Symbols []struct {
			Name, Kind, File string
			Line, Depth      int
		}
	}
	if res := h.call(t, "go_symbols", map[string]any{"path": "main.go"}, &out); res.IsError || len(out.Symbols) != 3 || out.Symbols[1].Name != "Addr" || out.Symbols[1].Depth != 1 {
		t.Errorf("go_symbols outline: %s %+v", resultText(res), out)
	}
	if res := h.call(t, "go_symbols", map[string]any{"query": "Server"}, &out); res.IsError || len(out.Symbols) == 0 || out.Symbols[0].File != "main.go" || out.Symbols[0].Line != 3 {
		t.Errorf("go_symbols query: %s %+v", resultText(res), out)
	}
}

func TestTestRunOneTestAndCoverage(t *testing.T) {
	root := program(t, "")
	lib := "package main\n\nfunc half(n int) int {\n\tif n < 0 {\n\t\treturn 0\n\t}\n\treturn n / 2\n}\n"
	src := "package main\n\nimport \"testing\"\n\nfunc TestHalf(t *testing.T) {\n\tif half(4) != 2 {\n\t\tt.Fatal(\"no\")\n\t}\n}\n\nfunc TestBad(t *testing.T) {\n\tt.Error(\"nope\")\n}\n"
	for name, body := range map[string]string{"half.go": lib, "main_test.go": src} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	h := connect(t, root)
	h.store.Set(h.root, permissions.Execute, permissions.Allow)

	var out testOutput
	res := h.call(t, "test_run", map[string]any{"file": "main_test.go", "line": 6, "cover": true}, &out)
	if res.IsError {
		t.Fatal(resultText(res))
	}
	// TestBad, in the same file, did not run.
	if !out.OK || out.Ran != "TestHalf" || out.Passed != 1 || out.Failed != 0 {
		t.Fatalf("one test: %+v", out)
	}
	if out.Coverage == nil {
		t.Fatal("no coverage")
	}
	var half *coverageFileOut
	for i, f := range out.Coverage.Files {
		if f.File == "half.go" {
			half = &out.Coverage.Files[i]
		}
	}
	if half == nil || half.Statements != 3 || half.Covered != 2 || len(half.NotRun) != 1 || half.NotRun[0] != "5" {
		t.Fatalf("coverage of half.go: %+v in %+v", half, out.Coverage)
	}

	for name, args := range map[string]map[string]any{
		"a line outside any test": {"file": "main_test.go", "line": 3},
		"not a test file":         {"file": "half.go", "line": 4},
		"line without file":       {"line": 4},
		"file with a package":     {"file": "main_test.go", "line": 6, "package": "./..."},
		"a file outside the root": {"file": "../elsewhere_test.go", "line": 1},
	} {
		if res := h.call(t, "test_run", args, nil); !res.IsError {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestGoImplementationsAndHints(t *testing.T) {
	root := t.TempDir()
	goModule(t, root, "example.test/app")
	src := "package main\n\ntype shape interface{ area() int }\n\ntype square struct{ side int }\n\nfunc (s square) area() int { return s.side * s.side }\n\nfunc grow(by int) int { return by }\n\nfunc main() {\n\tn := square{2}.area()\n\t_ = grow(n)\n}\n"
	os.WriteFile(filepath.Join(root, "main.go"), []byte(src), 0o644)
	os.WriteFile(filepath.Join(root, "notes.txt"), []byte("x\n"), 0o644)
	h := connect(t, root)

	var impl struct {
		References []struct {
			File string
			Line int
		}
	}
	res := h.call(t, "go_implementations", map[string]any{"path": "main.go", "line": 3, "column": 6}, &impl)
	if res.IsError || len(impl.References) != 1 || impl.References[0].File != "main.go" || impl.References[0].Line != 5 {
		t.Fatalf("go_implementations: %s %+v", resultText(res), impl)
	}
	// A plain function has none, and the answer says why.
	if res := h.call(t, "go_implementations", map[string]any{"path": "main.go", "line": 9, "column": 6}, nil); !res.IsError {
		t.Error("implementations of a function were accepted")
	}

	var hints hintsOutput
	res = h.call(t, "go_hints", map[string]any{"path": "main.go", "fromLine": 12, "toLine": 13}, &hints)
	// The type of n, the field the literal's 2 goes to, the parameter.
	if res.IsError || len(hints.Hints) != 3 {
		t.Fatalf("go_hints: %s %+v", resultText(res), hints)
	}
	if a, b := hints.Hints[0], hints.Hints[2]; a.Line != 12 || a.Of != "n" || a.Label != "int" || a.Kind != "type" || b.Line != 13 || b.Label != "by:" || b.Kind != "parameter" {
		t.Errorf("hints = %+v", hints.Hints)
	}
	for _, bad := range []map[string]any{
		{"path": "../outside.go"},
		{"path": "notes.txt"},
		{"path": "main.go", "fromLine": 9, "toLine": 3},
	} {
		if res := h.call(t, "go_hints", bad, nil); !res.IsError {
			t.Errorf("go_hints %v was accepted", bad)
		}
	}
}

func TestGitConflictsOverMCP(t *testing.T) {
	root := program(t, "")
	ctx := context.Background()
	gitDo := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=t@example.test", "GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@example.test",
			"GIT_CONFIG_GLOBAL="+filepath.Join(t.TempDir(), "none"), "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil && args[0] != "merge" {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	file := filepath.Join(root, "notes.txt")
	write := func(body, message string) {
		os.WriteFile(file, []byte(body), 0o644)
		gitDo("add", "-A")
		gitDo("commit", "-q", "-m", message)
	}
	gitDo("init", "-q", "-b", "main")
	write("one\ntwo\n", "base")
	gitDo("switch", "-q", "-c", "feature")
	write("one\nTWO theirs\n", "theirs")
	gitDo("switch", "-q", "main")
	write("one\ntwo mine\n", "mine")

	h := connect(t, root)
	var out conflictsOutput
	if res := h.call(t, "git_conflicts", nil, &out); res.IsError || out.Merging || len(out.Files) != 0 {
		t.Fatalf("before the merge: %s %+v", resultText(res), out)
	}
	gitDo("merge", "--no-edit", "feature")
	out = conflictsOutput{}
	res := h.call(t, "git_conflicts", map[string]any{"path": "notes.txt"}, &out)
	if res.IsError || !out.Merging || out.Other != "feature" || len(out.Files) != 1 || out.Files[0] != "notes.txt" || len(out.Conflicts) != 1 {
		t.Fatalf("during the merge: %s %+v", resultText(res), out)
	}
	if c := out.Conflicts[0]; c.Ours != "two mine\n" || c.Theirs != "TWO theirs\n" || c.Start != 2 || c.End != 6 {
		t.Errorf("conflict = %+v", c)
	}
	if res := h.call(t, "git_conflicts", map[string]any{"path": "../outside.txt"}, nil); !res.IsError {
		t.Error("a path outside the root was accepted")
	}
	// Resolving needs the git permission, which is asked about.
	if res := h.call(t, "git_resolve", map[string]any{"path": "notes.txt", "side": "theirs"}, nil); !res.IsError {
		t.Fatal("git_resolve ran without the git permission")
	}
	h.store.Set(h.root, permissions.Git, permissions.Allow)
	var solved resolveOutput
	if res := h.call(t, "git_resolve", map[string]any{"path": "notes.txt", "side": "theirs", "conflict": 1}, &solved); res.IsError || solved.Left != 0 || !solved.Staged {
		t.Fatalf("git_resolve: %s %+v", resultText(res), solved)
	}
	var merged mergeOutput
	if res := h.call(t, "git_merge", map[string]any{"action": "continue"}, &merged); res.IsError || merged.Outcome != "merged" || merged.Commit == "" {
		t.Fatalf("git_merge continue: %s %+v", resultText(res), merged)
	}
	if data, _ := os.ReadFile(file); string(data) != "one\nTWO theirs\n" {
		t.Errorf("after the merge: %q", data)
	}
	// Nothing here reaches a remote or throws work away.
	tools, _ := h.ListTools(ctx, nil)
	for _, tool := range tools.Tools {
		for _, word := range []string{"push", "pull", "fetch", "discard", "reset", "shell", "terminal", "exec"} {
			if strings.Contains(tool.Name, word) && tool.Name != "build_execute" && tool.Name != "db_execute" {
				t.Errorf("%s: must not be an MCP tool", tool.Name)
			}
		}
	}
}

func TestGitWorkOverMCP(t *testing.T) {
	root := program(t, "")
	ctx := context.Background()
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "none"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, kv := range [][2]string{{"GIT_AUTHOR_NAME", "T"}, {"GIT_AUTHOR_EMAIL", "t@example.test"}, {"GIT_COMMITTER_NAME", "T"}, {"GIT_COMMITTER_EMAIL", "t@example.test"}} {
		t.Setenv(kv[0], kv[1])
	}
	cmd := exec.CommandContext(ctx, "git", "init", "-q", "-b", "main")
	cmd.Dir = root
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	h := connect(t, root)
	for name, args := range map[string]map[string]any{
		"git_stage":  {"paths": []string{"main.go"}},
		"git_commit": {"message": "first"},
		"git_switch": {"branch": "topic", "create": true},
		"git_merge":  {"branch": "topic"},
	} {
		if res := h.call(t, name, args, nil); !res.IsError {
			t.Fatalf("%s ran without the git permission", name)
		}
	}
	h.store.Set(h.root, permissions.Git, permissions.Allow)

	if res := h.call(t, "git_stage", map[string]any{"paths": []string{"main.go", "go.mod"}}, nil); res.IsError {
		t.Fatal(resultText(res))
	}
	for _, bad := range [][]string{{"../outside.txt"}, {}} {
		if res := h.call(t, "git_stage", map[string]any{"paths": bad}, nil); !res.IsError {
			t.Errorf("git_stage %v was accepted", bad)
		}
	}
	if res := h.call(t, "git_commit", map[string]any{"message": "  "}, nil); !res.IsError {
		t.Error("a commit without a message was accepted")
	}
	var c commitOutput
	if res := h.call(t, "git_commit", map[string]any{"message": "first\n\nbody"}, &c); res.IsError || c.Commit == "" {
		t.Fatalf("git_commit: %s", resultText(res))
	}
	// The message's body is not in the audit log; its subject is.
	if e := h.lastEntry(t); e.Tool != "git_commit" || e.Params["subject"] != "first" || len(e.Params) != 1 {
		t.Errorf("audit entry = %+v", e)
	}
	if res := h.call(t, "git_switch", map[string]any{"branch": "topic", "create": true}, nil); res.IsError {
		t.Fatal(resultText(res))
	}
	os.WriteFile(filepath.Join(root, "extra.txt"), []byte("x\n"), 0o644)
	h.call(t, "git_stage", map[string]any{"paths": []string{"extra.txt"}}, nil)
	h.call(t, "git_stage", map[string]any{"paths": []string{"extra.txt"}, "unstage": true}, nil)
	var st struct {
		Files []struct {
			Path      string
			Untracked bool
		}
	}
	if res := h.call(t, "git_status", nil, &st); res.IsError || len(st.Files) != 1 || !st.Files[0].Untracked {
		t.Fatalf("after unstaging: %s %+v", resultText(res), st)
	}
	h.call(t, "git_stage", map[string]any{"paths": []string{"extra.txt"}}, nil)
	h.call(t, "git_commit", map[string]any{"message": "extra"}, nil)
	if res := h.call(t, "git_switch", map[string]any{"branch": "main"}, nil); res.IsError {
		t.Fatal(resultText(res))
	}
	var b branchesOutput
	if res := h.call(t, "git_branches", nil, &b); res.IsError || len(b.Branches) != 2 || b.Branches[0].Name != "main" || !b.Branches[0].Current {
		t.Fatalf("git_branches: %s %+v", resultText(res), b)
	}
	var m mergeOutput
	if res := h.call(t, "git_merge", map[string]any{"branch": "topic"}, &m); res.IsError || m.Outcome != "fast-forward" {
		t.Fatalf("git_merge: %s %+v", resultText(res), m)
	}
	for _, bad := range []map[string]any{{}, {"branch": "topic", "action": "abort"}, {"action": "rebase"}, {"action": "abort"}, {"branch": "-x"}} {
		if res := h.call(t, "git_merge", bad, nil); !res.IsError {
			t.Errorf("git_merge %v was accepted", bad)
		}
	}
	var show showOutput
	if res := h.call(t, "git_show", map[string]any{"commit": m.Commit}, &show); res.IsError || !strings.Contains(show.Text, "extra.txt") {
		t.Fatalf("git_show: %s", resultText(res))
	}
	if res := h.call(t, "git_show", map[string]any{"commit": "main"}, nil); !res.IsError {
		t.Error("git_show took a branch name")
	}
}

func TestEditingOverMCP(t *testing.T) {
	root := t.TempDir()
	goModule(t, root, "example.test/app")
	src := "package main\n\n// helper doubles.\nfunc helper(n int) int { return n * 2 }\n\nfunc main() {\n\t_ = helper(2)\n}\n"
	os.WriteFile(filepath.Join(root, "main.go"), []byte(src), 0o644)
	os.WriteFile(filepath.Join(root, "notes.txt"), []byte("call helper here\nand Helper there\n"), 0o644)
	h := connect(t, root)
	read := func(name string) string {
		data, _ := os.ReadFile(filepath.Join(root, name))
		return string(data)
	}

	var def referencesOutput
	if res := h.call(t, "go_definition", map[string]any{"path": "main.go", "line": 7, "column": 6}, &def); res.IsError || len(def.References) != 1 || def.References[0].Line != 4 {
		t.Fatalf("go_definition: %s %+v", resultText(res), def)
	}
	var hover hoverOutput
	if res := h.call(t, "go_hover", map[string]any{"path": "main.go", "line": 7, "column": 6}, &hover); res.IsError || !strings.Contains(hover.Text, "helper doubles") {
		t.Fatalf("go_hover: %s %+v", resultText(res), hover)
	}
	var acts actionsOutput
	if res := h.call(t, "go_actions", map[string]any{"path": "main.go", "line": 7, "column": 6}, &acts); res.IsError {
		t.Fatalf("go_actions: %s", resultText(res))
	}

	// Writing needs the edit permission, which is asked about.
	rename := map[string]any{"path": "main.go", "line": 4, "column": 6, "newName": "twice"}
	if res := h.call(t, "go_rename", rename, nil); !res.IsError || read("main.go") != src {
		t.Fatal("go_rename ran without the edit permission")
	}
	if res := h.call(t, "text_replace", map[string]any{"query": "helper", "replacement": "x"}, nil); !res.IsError {
		t.Fatal("text_replace ran without the edit permission")
	}
	h.store.Set(h.root, permissions.Edit, permissions.Allow)

	// Three edits: the declaration, the call, and the name in the comment.
	var plan rewriteOutput
	rename["dryRun"] = true
	if res := h.call(t, "go_rename", rename, &plan); res.IsError || plan.Written || len(plan.Files) != 1 || plan.Files[0].File != "main.go" || plan.Files[0].Edits != 3 || read("main.go") != src {
		t.Fatalf("dry run: %s %+v", resultText(res), plan)
	}
	rename["dryRun"] = false
	if res := h.call(t, "go_rename", rename, &plan); res.IsError || !plan.Written || !strings.Contains(read("main.go"), "func twice(n int)") || strings.Contains(read("main.go"), "helper(2)") {
		t.Fatalf("rename: %s %+v %q", resultText(res), plan, read("main.go"))
	}
	if res := h.call(t, "go_rename", map[string]any{"path": "notes.txt", "line": 1, "column": 1, "newName": "x"}, nil); !res.IsError {
		t.Error("go_rename took a file that is not Go")
	}

	// The rename took the word out of main.go: notes.txt has it twice,
	// once with a capital.
	var rep replaceOutput
	if res := h.call(t, "text_replace", map[string]any{"query": "helper", "replacement": "twice", "dryRun": true}, &rep); res.IsError || rep.Written || rep.Total != 2 {
		t.Fatalf("replace dry run: %s %+v", resultText(res), rep)
	}
	if res := h.call(t, "text_replace", map[string]any{"query": "helper", "replacement": "twice", "caseSensitive": true}, &rep); res.IsError || !rep.Written || rep.Total != 1 {
		t.Fatalf("replace: %s %+v", resultText(res), rep)
	}
	if got := read("notes.txt"); got != "call twice here\nand Helper there\n" {
		t.Errorf("notes.txt = %q", got)
	}
	// What was searched for is not kept in the audit log.
	if e := h.lastEntry(t); e.Tool != "text_replace" || e.Params["query"] != nil || e.Params["replacement"] != nil {
		t.Errorf("audit entry = %+v", e)
	}
	if res := h.call(t, "text_replace", map[string]any{"query": "(", "replacement": "x", "regexp": true}, nil); !res.IsError {
		t.Error("a broken regular expression was accepted")
	}
	// Formatting writes what the language's tool would, and nothing when
	// the text does not parse or the kind of file would need a program.
	if err := os.WriteFile(filepath.Join(root, "data.json"), []byte(`{"b":1,"a":[true]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	var formatted formatOutput
	if res := h.call(t, "file_format", map[string]any{"path": "data.json"}, &formatted); res.IsError || !formatted.Changed {
		t.Fatalf("format: %s %+v", resultText(res), formatted)
	}
	if got := read("data.json"); got != "{\n  \"b\": 1,\n  \"a\": [\n    true\n  ]\n}\n" {
		t.Errorf("data.json = %q", got)
	}
	if res := h.call(t, "file_format", map[string]any{"path": "data.json"}, &formatted); res.IsError || formatted.Changed {
		t.Errorf("formatting again: %s %+v", resultText(res), formatted)
	}
	if res := h.call(t, "file_format", map[string]any{"path": "notes.txt"}, nil); !res.IsError {
		t.Error("file_format took a kind of file it has no formatter for")
	}
	if res := h.call(t, "file_format", map[string]any{"path": "../outside.json"}, nil); !res.IsError {
		t.Error("file_format took a path outside the project")
	}
	if res := h.call(t, "go_tool_install", map[string]any{"name": "rm"}, nil); !res.IsError {
		t.Error("go_tool_install took a tool the IDE does not know")
	}
}

func TestFilesChangedTellsWhatSomebodyElseWrote(t *testing.T) {
	h := connect(t, t.TempDir())
	ask := func(cursor int) changedOutput {
		t.Helper()
		var out changedOutput
		if res := h.call(t, "files_changed", map[string]any{"cursor": cursor}, &out); res.IsError {
			t.Fatal(resultText(res))
		}
		return out
	}
	first := ask(0)
	if len(first.Changes) != 0 || first.Missed {
		t.Fatalf("before anything changed: %+v", first)
	}
	// The user saves a file in the editor, and writes a secret beside it.
	os.WriteFile(filepath.Join(h.root, "notes.txt"), []byte("the user's\n"), 0o644)
	os.WriteFile(filepath.Join(h.root, ".env"), []byte("TOKEN=1\n"), 0o600)
	var got changedOutput
	for deadline := time.Now().Add(5 * time.Second); len(got.Changes) == 0 && time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		got = ask(first.Cursor)
	}
	if len(got.Changes) != 1 || got.Changes[0] != (changedFile{File: "notes.txt", Kind: "created"}) {
		t.Fatalf("changes = %+v", got.Changes)
	}
	if again := ask(got.Cursor); len(again.Changes) != 0 || again.Cursor != got.Cursor {
		t.Errorf("asked again: %+v", again)
	}
}
