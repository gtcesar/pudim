package mcp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/gtcesar/pudim/internal/database"
	"github.com/gtcesar/pudim/internal/permissions"
)

// harness is a server under test with a real MCP client session talking to
// it over an in-memory transport, so the tests exercise the protocol
// contract rather than calling handlers directly. Its policy store and audit
// log live in a temporary directory, never in the user's configuration.
type harness struct {
	*sdk.ClientSession
	root    string
	storeAt string // path of the policy file
	store   *permissions.Store
	log     *permissions.Log
	prompts []string // messages of the confirmation prompts shown
}

var testSecrets = &database.MemorySecrets{}

// answer is how the fake client responds to confirmation prompts. The empty
// answer means the client does not support prompts at all.
type answer string

const (
	noPrompts answer = ""
	accept    answer = "accept"
	decline   answer = "decline"
)

func connect(t *testing.T, root string) *harness { return connectAs(t, root, noPrompts) }

func connectAs(t *testing.T, root string, ans answer) *harness {
	return connectWith(t, root, ans, nil, nil)
}

// connectWith also lets a test change how the client speaks the protocol.
func connectWith(t *testing.T, root string, ans answer, tweak func(*sdk.ClientOptions), session *sdk.ClientSessionOptions) *harness {
	t.Helper()
	state := t.TempDir()
	h := &harness{storeAt: filepath.Join(state, "permissions.json")}
	h.store = permissions.NewStore(h.storeAt)
	h.log = permissions.NewLog(filepath.Join(state, "audit.jsonl"))
	// Database passwords are kept in memory: a test never reaches the
	// machine's credential store.
	srv, err := NewServer(root, "test", Options{Store: h.store, Log: h.log, Secrets: testSecrets})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	h.root = srv.Root()
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	t.Cleanup(cancel)

	serverT, clientT := sdk.NewInMemoryTransports()
	if _, err := srv.sdk.Connect(ctx, serverT, nil); err != nil {
		t.Fatal(err)
	}
	opts := &sdk.ClientOptions{}
	if ans != noPrompts {
		opts.ElicitationHandler = func(_ context.Context, req *sdk.ElicitRequest) (*sdk.ElicitResult, error) {
			h.prompts = append(h.prompts, req.Params.Message)
			return &sdk.ElicitResult{Action: string(ans)}, nil
		}
	}
	if tweak != nil {
		tweak(opts)
	}
	client := sdk.NewClient(&sdk.Implementation{Name: "test-client", Version: "0"}, opts)
	h.ClientSession, err = client.Connect(ctx, clientT, session)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.ClientSession.Close() })
	return h
}

// call invokes a tool and decodes its structured result into out, if given.
func (h *harness) call(t *testing.T, tool string, args map[string]any, out any) *sdk.CallToolResult {
	t.Helper()
	res, err := h.CallTool(context.Background(), &sdk.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatalf("%s: protocol error: %v", tool, err)
	}
	if out != nil && !res.IsError {
		raw, err := json.Marshal(res.StructuredContent)
		if err == nil {
			err = json.Unmarshal(raw, out)
		}
		if err != nil {
			t.Fatalf("%s: decoding result: %v", tool, err)
		}
	}
	return res
}

// lastEntry is the most recent audit record.
func (h *harness) lastEntry(t *testing.T) permissions.Entry {
	t.Helper()
	entries, err := h.log.Tail(1, "")
	if err != nil || len(entries) != 1 {
		t.Fatalf("audit log: %d entries, %v", len(entries), err)
	}
	return entries[0]
}

func goModule(t *testing.T, dir, path string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module "+path+"\n\ngo 1.21\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func resultText(r *sdk.CallToolResult) string {
	var b strings.Builder
	for _, c := range r.Content {
		if tc, ok := c.(*sdk.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

func TestToolsAreDiscoverableWithSchemas(t *testing.T) {
	session := connect(t, t.TempDir())
	res, err := session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var found *sdk.Tool
	for _, tool := range res.Tools {
		if tool.Name == "project_inspect" {
			found = tool
		}
	}
	if found == nil {
		t.Fatalf("project_inspect not listed among %d tools", len(res.Tools))
	}
	if found.InputSchema == nil || found.OutputSchema == nil {
		t.Error("project_inspect must publish input and output schemas")
	}
	if found.Annotations == nil || !found.Annotations.ReadOnlyHint {
		t.Error("project_inspect must be annotated read-only")
	}
}

func TestProjectInspect(t *testing.T) {
	root := t.TempDir()
	goModule(t, root, "example.test/app")
	session := connect(t, root)

	res, err := session.CallTool(context.Background(), &sdk.CallToolParams{Name: "project_inspect"})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("tool error: %s", resultText(res))
	}
	raw, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Modules   []struct{ Path, GoVersion string }
		Toolchain string
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Modules) != 1 || got.Modules[0].Path != "example.test/app" || got.Modules[0].GoVersion != "1.21" {
		t.Errorf("modules = %+v", got.Modules)
	}
	if !strings.HasPrefix(got.Toolchain, "go") {
		t.Errorf("toolchain = %q", got.Toolchain)
	}
}

// The workspace boundary is a security control, so each way around it gets
// its own case.
func TestProjectInspectRefusesPathsOutsideWorkspace(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "workspace")
	outside := filepath.Join(base, "outside")
	goModule(t, root, "example.test/inside")
	goModule(t, outside, "example.test/secret")
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	// A sibling whose name merely starts with the root's name.
	goModule(t, root+"-evil", "example.test/evil")

	session := connect(t, root)
	for name, dir := range map[string]string{
		"absolute":       outside,
		"dot-dot":        "../outside",
		"symlink":        "link",
		"sibling prefix": root + "-evil",
	} {
		t.Run(name, func(t *testing.T) {
			res, err := session.CallTool(context.Background(), &sdk.CallToolParams{
				Name: "project_inspect", Arguments: map[string]any{"dir": dir},
			})
			if err != nil {
				t.Fatal(err)
			}
			text := resultText(res)
			if !res.IsError || !strings.Contains(text, "outside the authorized workspace") {
				t.Fatalf("want a refusal, got isError=%v: %s", res.IsError, text)
			}
			if strings.Contains(text, "example.test/secret") || strings.Contains(text, "example.test/evil") {
				t.Fatalf("refusal leaked project data: %s", text)
			}
		})
	}
}

func TestProjectInspectSubdirectoryIsAllowed(t *testing.T) {
	root := t.TempDir()
	goModule(t, filepath.Join(root, "svc"), "example.test/svc")
	session := connect(t, root)

	res, err := session.CallTool(context.Background(), &sdk.CallToolParams{
		Name: "project_inspect", Arguments: map[string]any{"dir": "svc"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError || !strings.Contains(resultText(res), "example.test/svc") {
		t.Fatalf("isError=%v: %s", res.IsError, resultText(res))
	}
}

func TestProjectInspectReportsNonGoDirectoryAsToolError(t *testing.T) {
	session := connect(t, t.TempDir())
	res, err := session.CallTool(context.Background(), &sdk.CallToolParams{Name: "project_inspect"})
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || !strings.Contains(resultText(res), "not a Go module") {
		t.Fatalf("isError=%v: %s", res.IsError, resultText(res))
	}
}

func TestModuleList(t *testing.T) {
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOWORK", "off")
	base := t.TempDir()
	root := filepath.Join(base, "app")
	goModule(t, filepath.Join(base, "lib"), "example.test/lib")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	gomod := "module example.test/app\n\ngo 1.21\n\nrequire example.test/lib v0.0.0\n\nreplace example.test/lib => ../lib\n"
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte(gomod), 0o644); err != nil {
		t.Fatal(err)
	}
	session := connect(t, root)

	res, err := session.CallTool(context.Background(), &sdk.CallToolParams{Name: "module_list"})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("tool error: %s", resultText(res))
	}
	raw, _ := json.Marshal(res.StructuredContent)
	var got struct {
		Modules []struct {
			Path, Version, Replace string
			Main                   bool
		}
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Modules) != 2 || !got.Modules[0].Main || got.Modules[0].Path != "example.test/app" {
		t.Fatalf("modules = %+v, want the main module first of two", got.Modules)
	}
	if lib := got.Modules[1]; lib.Path != "example.test/lib" || lib.Version != "v0.0.0" || lib.Replace != "../lib" {
		t.Errorf("dependency = %+v", lib)
	}

	// The replace target lies outside the workspace; listing it is fine,
	// but asking to inspect that directory must still be refused.
	res, err = session.CallTool(context.Background(), &sdk.CallToolParams{
		Name: "module_list", Arguments: map[string]any{"dir": "../lib"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || !strings.Contains(resultText(res), "outside the authorized workspace") {
		t.Fatalf("want a refusal, got isError=%v: %s", res.IsError, resultText(res))
	}
}
