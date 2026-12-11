// Package lsp is a minimal Language Server Protocol client for gopls.
//
// It speaks JSON-RPC 2.0 over the server's stdio and has no GUI dependency,
// so the editor, the CLI and the MCP server can all share it.
package lsp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Client is a running gopls process and the connection to it.
type Client struct {
	cmd   *exec.Cmd
	stdin io.WriteCloser

	writeMu sync.Mutex

	mu      sync.Mutex
	nextID  int64
	pending map[int64]chan response
	closed  bool
	readErr error

	done chan struct{}

	onDiagnostics func(path string, diags []Diagnostic)
}

// Options configures a Client.
type Options struct {
	// OnDiagnostics, if not nil, receives the complete, current set of
	// diagnostics for a file each time the server publishes it. It is
	// called on the client's reader goroutine and must not block.
	OnDiagnostics func(path string, diags []Diagnostic)
}

type response struct {
	Result json.RawMessage
	Err    *rpcError
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string { return fmt.Sprintf("lsp: %s (code %d)", e.Message, e.Code) }

type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// Start launches gopls for the workspace rooted at dir and completes the
// initialize handshake. The process lives until Close is called.
func Start(ctx context.Context, dir string, opts Options) (*Client, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	gopls, err := FindGopls(ctx)
	if err != nil {
		return nil, err
	}

	// Not CommandContext: ctx bounds the handshake, not the server lifetime.
	cmd := exec.Command(gopls, "serve")
	cmd.Dir = dir
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}

	c := &Client{
		cmd:           cmd,
		stdin:         stdin,
		pending:       make(map[int64]chan response),
		done:          make(chan struct{}),
		onDiagnostics: opts.OnDiagnostics,
	}
	go c.readLoop(stdout)

	params := map[string]any{
		"processId": nil,
		"rootUri":   FileURI(dir),
		"capabilities": map[string]any{
			"textDocument": map[string]any{
				"completion": map[string]any{
					"completionItem": map[string]any{"snippetSupport": false},
				},
				// Without literal support the server answers code action
				// requests with commands instead of edits.
				"codeAction": map[string]any{
					"codeActionLiteralSupport": map[string]any{
						"codeActionKind": map[string]any{
							"valueSet": []string{"source.organizeImports"},
						},
					},
				},
				// Plain text: the editor shows hovers without a markdown
				// renderer.
				"hover": map[string]any{"contentFormat": []string{"plaintext"}},
				// Whole lines only: the editor hides lines, not spans.
				"foldingRange":       map[string]any{"lineFoldingOnly": true},
				"rename":             map[string]any{"prepareSupport": true},
				"publishDiagnostics": map[string]any{},
			},
			"workspace": map[string]any{
				"workspaceEdit": map[string]any{"documentChanges": true},
			},
		},
		"workspaceFolders": []map[string]any{{"uri": FileURI(dir), "name": filepath.Base(dir)}},
	}
	if err := c.Call(ctx, "initialize", params, nil); err != nil {
		c.Close()
		return nil, err
	}
	if err := c.Notify("initialized", struct{}{}); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

// Close asks the server to shut down and waits briefly before killing it.
func (c *Client) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	c.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = c.Call(ctx, "shutdown", nil, nil)
	_ = c.Notify("exit", nil)
	c.stdin.Close()

	waited := make(chan error, 1)
	go func() { waited <- c.cmd.Wait() }()
	select {
	case <-waited:
	case <-time.After(2 * time.Second):
		_ = c.cmd.Process.Kill()
		<-waited
	}
	return nil
}

// Call sends a request and decodes its result into result (which may be nil).
// Cancelling ctx sends $/cancelRequest and returns ctx.Err().
func (c *Client) Call(ctx context.Context, method string, params, result any) error {
	c.mu.Lock()
	if c.readErr != nil {
		err := c.readErr
		c.mu.Unlock()
		return err
	}
	c.nextID++
	id := c.nextID
	ch := make(chan response, 1)
	c.pending[id] = ch
	c.mu.Unlock()

	if err := c.send(message{ID: json.RawMessage(strconv.FormatInt(id, 10)), Method: method}, params); err != nil {
		c.forget(id)
		return err
	}

	select {
	case resp := <-ch:
		if resp.Err != nil {
			return resp.Err
		}
		if result == nil || len(resp.Result) == 0 {
			return nil
		}
		return json.Unmarshal(resp.Result, result)
	case <-ctx.Done():
		c.forget(id)
		_ = c.Notify("$/cancelRequest", map[string]any{"id": id})
		return ctx.Err()
	case <-c.done:
		c.forget(id)
		return c.connErr()
	}
}

// Notify sends a notification, which has no response.
func (c *Client) Notify(method string, params any) error {
	return c.send(message{Method: method}, params)
}

func (c *Client) send(msg message, params any) error {
	msg.JSONRPC = "2.0"
	if params != nil {
		raw, err := json.Marshal(params)
		if err != nil {
			return err
		}
		msg.Params = raw
	}
	body, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if _, err := fmt.Fprintf(c.stdin, "Content-Length: %d\r\n\r\n", len(body)); err != nil {
		return err
	}
	_, err = c.stdin.Write(body)
	return err
}

func (c *Client) forget(id int64) {
	c.mu.Lock()
	delete(c.pending, id)
	c.mu.Unlock()
}

func (c *Client) connErr() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.readErr != nil {
		return c.readErr
	}
	return errors.New("lsp: connection closed")
}

func (c *Client) readLoop(r io.Reader) {
	br := bufio.NewReader(r)
	var err error
	for {
		var msg message
		if msg, err = readMessage(br); err != nil {
			break
		}
		switch {
		case msg.Method != "" && len(msg.ID) > 0:
			// Server-to-client request (workspace/configuration,
			// client/registerCapability, ...). gopls waits for an answer,
			// so reply with a null result.
			body, _ := json.Marshal(message{JSONRPC: "2.0", ID: msg.ID, Result: json.RawMessage("null")})
			c.writeMu.Lock()
			fmt.Fprintf(c.stdin, "Content-Length: %d\r\n\r\n", len(body))
			c.stdin.Write(body)
			c.writeMu.Unlock()
		case msg.Method == "textDocument/publishDiagnostics":
			if c.onDiagnostics != nil {
				var p struct {
					URI         string       `json:"uri"`
					Diagnostics []Diagnostic `json:"diagnostics"`
				}
				if json.Unmarshal(msg.Params, &p) == nil {
					c.onDiagnostics(PathFromURI(p.URI), p.Diagnostics)
				}
			}
		case msg.Method != "":
			// Other notifications (progress, logs) are ignored.
		default:
			id, perr := strconv.ParseInt(string(msg.ID), 10, 64)
			if perr != nil {
				continue
			}
			c.mu.Lock()
			ch := c.pending[id]
			delete(c.pending, id)
			c.mu.Unlock()
			if ch != nil {
				ch <- response{Result: msg.Result, Err: msg.Error}
			}
		}
	}
	c.mu.Lock()
	c.readErr = fmt.Errorf("lsp: connection lost: %w", err)
	c.mu.Unlock()
	close(c.done)
}

func readMessage(br *bufio.Reader) (message, error) {
	var msg message
	length := -1
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return msg, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			break
		}
		if v, ok := strings.CutPrefix(line, "Content-Length:"); ok {
			if length, err = strconv.Atoi(strings.TrimSpace(v)); err != nil {
				return msg, fmt.Errorf("bad Content-Length %q", v)
			}
		}
	}
	if length < 0 {
		return msg, errors.New("missing Content-Length")
	}
	body := make([]byte, length)
	if _, err := io.ReadFull(br, body); err != nil {
		return msg, err
	}
	return msg, json.Unmarshal(body, &msg)
}

// FileURI converts an absolute file path to a file:// URI.
func FileURI(path string) string {
	return (&url.URL{Scheme: "file", Path: filepath.ToSlash(path)}).String()
}

// PathFromURI converts a file:// URI to a file path. Anything else is
// returned unchanged.
func PathFromURI(uri string) string {
	u, err := url.Parse(uri)
	if err != nil || u.Scheme != "file" {
		return uri
	}
	return filepath.FromSlash(u.Path)
}

// ErrNoGopls means gopls is not installed anywhere FindGopls looks.
var ErrNoGopls = errors.New("lsp: gopls not found; install it with: go install golang.org/x/tools/gopls@latest")

// FindGopls locates the gopls executable. PATH is tried first, then the
// places "go install" puts binaries: GOBIN and the bin directory of each
// GOPATH entry. The fallback matters because those directories are often
// missing from PATH, always so for an application launched from a desktop
// rather than a shell.
func FindGopls(ctx context.Context) (string, error) {
	if path, err := exec.LookPath("gopls"); err == nil {
		return path, nil
	}
	name := "gopls"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}

	var dirs []string
	out, err := exec.CommandContext(ctx, "go", "env", "GOBIN", "GOPATH").Output()
	if err == nil {
		lines := strings.Split(strings.TrimRight(string(out), "\r\n"), "\n")
		if len(lines) > 0 && strings.TrimSpace(lines[0]) != "" {
			dirs = append(dirs, strings.TrimSpace(lines[0]))
		}
		if len(lines) > 1 {
			for _, gopath := range filepath.SplitList(strings.TrimSpace(lines[1])) {
				dirs = append(dirs, filepath.Join(gopath, "bin"))
			}
		}
	}
	if home, err := os.UserHomeDir(); err == nil {
		// The default GOPATH, for when the go command itself is not on PATH.
		dirs = append(dirs, filepath.Join(home, "go", "bin"))
	}
	for _, dir := range dirs {
		candidate := filepath.Join(dir, name)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, nil
		}
	}
	return "", ErrNoGopls
}
