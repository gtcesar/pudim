// Package mcp exposes Pudim's internal services as a Model Context
// Protocol server. Tools here are thin adapters: the work is done by the
// same packages the GUI and the CLI call.
package mcp

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/gtcesar/pudim/internal/apiclient"
	"github.com/gtcesar/pudim/internal/database"
	"github.com/gtcesar/pudim/internal/permissions"
	"github.com/gtcesar/pudim/internal/product"
	"github.com/gtcesar/pudim/internal/watch"
)

// Server is an MCP server confined to one workspace root.
//
// Two controls apply to every tool call, both enforced here in the backend
// where no client or UI setting can bypass them: paths a client supplies
// are resolved and checked against the root, and the operation's class is
// checked against the user's policy for this workspace. Every call, allowed
// or not, is written to the audit log.
type Server struct {
	root  string
	sdk   *sdk.Server
	store *permissions.Store
	log   *permissions.Log

	// pending holds the confirmations asked for and not yet answered,
	// keyed by the single-use token sent to the client.
	mu      sync.Mutex
	pending map[string]pendingCall

	// api is the project's API client. kept holds, per environment, the
	// values responses filled in for later requests; they stay in this
	// process and are never sent to the client.
	api  *apiclient.Store
	kept map[string]map[string]string

	// db is the saved database connections, opened when a tool first
	// wants them; dbSessions the connections open, by id and by whether
	// they are the read-only kind.
	dbMu       sync.Mutex
	db         *database.Store
	dbSecrets  database.Secrets
	dbSessions map[string]*database.Session

	// watcher follows the project's files from the moment the server
	// starts, and changes is what it saw, for files_changed. watcher is
	// nil if it could not start.
	watcher *watch.Watcher
	changes watch.Journal
}

// pendingCall ties a confirmation to the exact call the user was shown.
type pendingCall struct {
	call    [sha256.Size]byte // tool name and raw arguments
	expires time.Time
}

const (
	confirmKey = "confirm"
	// confirmTTL is how long the user has to answer a prompt.
	confirmTTL = 10 * time.Minute
	// maxPending bounds memory if a client asks and never answers.
	maxPending = 64
)

// Options configures a Server. Zero values select the per-user files in
// permissions.DefaultDir.
type Options struct {
	Store *permissions.Store
	Log   *permissions.Log
	// Secrets is where database passwords are read from; the system's
	// credential store when nil.
	Secrets database.Secrets
}

// NewServer returns a server that may only operate inside root.
func NewServer(root, version string, opts Options) (*Server, error) {
	// Resolve symlinks once so later containment checks compare real paths.
	root, err := permissions.WorkspaceKey(root)
	if err != nil {
		return nil, fmt.Errorf("mcp: workspace root: %w", err)
	}
	if info, err := os.Stat(root); err != nil || !info.IsDir() {
		return nil, fmt.Errorf("mcp: workspace root %s is not a directory", root)
	}
	if opts.Store == nil || opts.Log == nil {
		store, log, err := permissions.Open()
		if err != nil {
			return nil, fmt.Errorf("mcp: %w", err)
		}
		if opts.Store == nil {
			opts.Store = store
		}
		if opts.Log == nil {
			opts.Log = log
		}
	}

	s := &Server{
		root:    root,
		sdk:     sdk.NewServer(&sdk.Implementation{Name: product.MCPServer, Version: version}, nil),
		store:   opts.Store,
		log:     opts.Log,
		pending: map[string]pendingCall{},
		api:     apiclient.OpenGuarded(root),
		kept:    map[string]map[string]string{},

		dbSecrets:  opts.Secrets,
		dbSessions: map[string]*database.Session{},
	}
	// Without a watcher everything else works; files_changed says so.
	if w, err := watch.Start(root, s.changes.Add); err == nil {
		s.watcher = w
	}
	s.registerTools()
	return s, nil
}

// Root is the real path of the workspace the server is confined to.
func (s *Server) Root() string { return s.root }

// Run serves over stdio until the client disconnects or ctx is cancelled.
func (s *Server) Run(ctx context.Context) error {
	defer s.Close()
	return s.sdk.Run(ctx, &sdk.StdioTransport{})
}

// Close closes the database connections tools opened and stops watching
// the project's files.
func (s *Server) Close() {
	if s.watcher != nil {
		s.watcher.Close()
	}
	s.dbMu.Lock()
	defer s.dbMu.Unlock()
	for key, se := range s.dbSessions {
		se.Close()
		delete(s.dbSessions, key)
	}
}

// resolve maps a client-supplied path to a real path inside the workspace
// root. An empty path means the root itself. Relative paths are taken from
// the root. Anything that lands outside the root, including through a
// symlink, is refused.
func (s *Server) resolve(path string) (string, error) {
	if path == "" {
		return s.root, nil
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(s.root, path)
	}
	real, err := filepath.EvalSymlinks(filepath.Clean(path))
	if err != nil {
		return "", fmt.Errorf("path %q: %w", path, err)
	}
	rel, err := filepath.Rel(s.root, real)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path %q is outside the authorized workspace %s", path, s.root)
	}
	return real, nil
}

// request describes one call for the permission prompt and the audit log.
type request struct {
	// Summary completes the sentence "<client> wants to ...", for the user.
	Summary string
	// Params are the arguments to record in the audit log. Leave out
	// anything that might be a secret.
	Params map[string]any
	// Confirm, when not empty, makes this call need the user's
	// confirmation even where the policy allows its class, and says
	// why. A policy that denies the class still denies it.
	Confirm string
}

// outcome is what a tool reports back to the gate.
type outcome[Out any] struct {
	Result Out
	// Failed means the tool ran but what it did failed (a build error, a
	// non-zero exit). That is a result for the client, not a tool error.
	Failed bool
}

// register adds a tool behind the permission gate. describe turns the input
// into the prompt and audit record; run does the work and is only called
// once the call is permitted.
func register[In, Out any](s *Server, tool *sdk.Tool, class permissions.Class,
	describe func(In) request, run func(context.Context, In) (outcome[Out], error)) {

	sdk.AddTool(s.sdk, tool, func(ctx context.Context, req *sdk.CallToolRequest, in In) (*sdk.CallToolResult, Out, error) {
		start := time.Now()
		r := describe(in)
		entry := permissions.Entry{
			Time: start, Workspace: s.root, Client: clientName(req),
			Tool: tool.Name, Class: class, Params: r.Params,
		}
		finish := func(err error) {
			entry.DurationMS = time.Since(start).Milliseconds()
			if err != nil {
				entry.Error = err.Error()
			}
			// A full disk must not turn into a failed tool call, but it
			// must not pass silently either.
			if logErr := s.log.Append(entry); logErr != nil {
				fmt.Fprintln(os.Stderr, product.Command+": audit log:", logErr)
			}
		}

		var zero Out
		verdict, ask, err := s.authorize(req, tool.Name, class, r)
		if ask != nil {
			// The confirmation round is not a call that happened; the
			// log gets its entry when the answer comes back.
			return ask, zero, nil
		}
		entry.Outcome = verdict
		if err != nil {
			finish(err)
			return nil, zero, err
		}

		out, err := run(ctx, in)
		switch {
		case err != nil:
			entry.Status = "error"
		case out.Failed:
			entry.Status = "failed"
		default:
			entry.Status = "ok"
		}
		finish(err)
		if err != nil {
			return nil, zero, err
		}
		return nil, out.Result, nil
	})
}

// authorize applies the workspace policy to one call. When the user must
// confirm, it returns a result that asks the client to show the prompt and
// call again with the answer.
//
// The prompt is shown by the client, so "ask" relies on the client being
// honest about it: it stops a model from acting without the user noticing,
// not a client program built to approve itself. Use "deny" for that.
func (s *Server) authorize(req *sdk.CallToolRequest, tool string, class permissions.Class, r request) (permissions.Outcome, *sdk.CallToolResult, error) {
	summary := r.Summary
	policy, err := s.store.Load(s.root)
	if err != nil {
		// Unreadable policy means refuse, never fall back to defaults.
		return permissions.Denied, nil, fmt.Errorf("permission denied: the permission settings cannot be read (%v)", err)
	}
	howTo := fmt.Sprintf("Only the user can change this, by running: pudim mcp permissions set %s allow", class)

	decision := policy.For(class)
	if decision == permissions.Allow && r.Confirm != "" {
		decision = permissions.Ask
	}
	switch decision {
	case permissions.Allow:
		return permissions.Allowed, nil, nil

	case permissions.Ask:
		if !canAsk(req) {
			if r.Confirm != "" {
				return permissions.Denied, nil, fmt.Errorf(
					"permission denied: %s, so the user has to confirm it, and this MCP client cannot show a confirmation prompt. The user can do it in the IDE",
					r.Confirm)
			}
			return permissions.Denied, nil, fmt.Errorf(
				"permission denied: %q operations need the user's confirmation, and this MCP client cannot show a confirmation prompt. %s",
				class, howTo)
		}
		call := sha256.Sum256(append([]byte(tool+"\x00"), req.Params.Arguments...))

		if token := req.Params.RequestState; token != "" {
			// The answer to a prompt. The token is single use and only
			// valid for the call the user was shown: approving one run
			// must not approve another with different arguments.
			if !s.takePending(token, call) {
				return permissions.Denied, nil, errors.New("permission denied: this confirmation is unknown, expired or was given for a different call")
			}
			if res, ok := req.Params.InputResponses[confirmKey].(*sdk.ElicitResult); ok && res != nil && res.Action == "accept" {
				return permissions.Approved, nil, nil
			}
			return permissions.Declined, nil, errors.New("permission denied: the user did not approve this operation")
		}

		// Answers that arrive without a token the server issued are
		// ignored: the client cannot approve a prompt that was never made.
		token, err := s.addPending(call)
		if err != nil {
			return permissions.Denied, nil, fmt.Errorf("permission denied: %w", err)
		}
		return "", &sdk.CallToolResult{
			InputRequests: sdk.InputRequestMap{confirmKey: &sdk.ElicitParams{
				Message: fmt.Sprintf(product.Name+": %s wants to %s in %s. Allow this once?", clientName(req), summary, s.root),
				// No fields to fill in: accepting the prompt is the answer.
				RequestedSchema: map[string]any{"type": "object", "properties": map[string]any{}},
			}},
			RequestState: token,
		}, nil
	}
	return permissions.Denied, nil, fmt.Errorf("permission denied: %q operations are not allowed in this workspace. %s", class, howTo)
}

func (s *Server) addPending(call [sha256.Size]byte) (string, error) {
	raw := make([]byte, 24)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	token := hex.EncodeToString(raw)
	now := time.Now()

	s.mu.Lock()
	defer s.mu.Unlock()
	for t, p := range s.pending {
		if now.After(p.expires) {
			delete(s.pending, t)
		}
	}
	if len(s.pending) >= maxPending {
		return "", errors.New("too many confirmations are waiting for an answer")
	}
	s.pending[token] = pendingCall{call: call, expires: now.Add(confirmTTL)}
	return token, nil
}

// takePending consumes a token and reports whether it was issued for call
// and is still valid. A token is gone after one attempt, right or wrong.
func (s *Server) takePending(token string, call [sha256.Size]byte) bool {
	s.mu.Lock()
	p, ok := s.pending[token]
	delete(s.pending, token)
	s.mu.Unlock()
	return ok && p.call == call && time.Now().Before(p.expires)
}

// canAsk reports whether the client declared it can show the user a prompt.
func canAsk(req *sdk.CallToolRequest) bool {
	if req == nil || req.Session == nil {
		return false
	}
	init := req.Session.InitializeParams()
	return init != nil && init.Capabilities != nil && init.Capabilities.Elicitation != nil
}

// clientName is what the client calls itself. It is unauthenticated, so it
// labels prompts and log entries and decides nothing.
func clientName(req *sdk.CallToolRequest) string {
	if req == nil || req.Session == nil {
		return "an MCP client"
	}
	if init := req.Session.InitializeParams(); init != nil && init.ClientInfo != nil && init.ClientInfo.Name != "" {
		// Bound and flatten it: the name is shown to the user in a prompt.
		name := strings.Join(strings.Fields(init.ClientInfo.Name), " ")
		if len(name) > 60 {
			name = name[:60]
		}
		if v := init.ClientInfo.Version; v != "" && len(v) <= 30 && !strings.ContainsAny(v, " \t\r\n") {
			name += " " + v
		}
		return name
	}
	return "an MCP client"
}
