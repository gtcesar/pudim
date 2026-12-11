// Package permissions decides what an MCP client may do in a workspace and
// records what it did.
//
// The policy lives in the user's configuration directory, never in the
// project: a repository must not be able to grant itself permissions by
// shipping a file.
package permissions

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"

	"github.com/gtcesar/pudim/internal/product"
)

// Class groups operations by what they can do to the user's machine.
type Class string

const (
	// Read inspects the project without changing or running anything.
	Read Class = "read"
	// Build compiles project code. It runs the Go toolchain, not the
	// program, but can download modules and toolchains.
	Build Class = "build"
	// Execute runs code from the project.
	Execute Class = "execute"
	// Edit rewrites source files of the project: a rename, a fix the
	// language server offers, a replacement across files. What it
	// writes stays inside the workspace.
	Edit Class = "edit"
	// Git changes the local repository: what is staged, commits,
	// branches, merges. Nothing in it reaches a remote.
	Git Class = "git"
	// Dependencies changes go.mod and go.sum and downloads third-party code.
	Dependencies Class = "dependencies"
	// Network sends HTTP requests from the user's machine through the
	// API client, and changes the requests and environments it keeps.
	// The two go together: a saved request does nothing until it is
	// sent, and what it can reach is what the machine can reach,
	// including services that only listen locally.
	Network Class = "network"
	// Database reads through the database connections the user saved:
	// what a server holds, and rows of it. It is apart from Read
	// because what comes back is not the project: it may be customers.
	// The session it uses is read-only on the server, where the server
	// can be told.
	Database Class = "database"
	// DatabaseWrite runs statements that change a database. It starts
	// denied: only the user turns it on.
	DatabaseWrite Class = "database-write"
)

// Classes lists every class, least dangerous first.
var Classes = []Class{Read, Build, Execute, Edit, Git, Dependencies, Network, Database, DatabaseWrite}

// Describe says in plain words what a class permits.
func Describe(c Class) string {
	switch c {
	case Read:
		return "inspect the project (modules, toolchain, dependencies)"
	case Build:
		return "compile project code"
	case Execute:
		return "run project code"
	case Edit:
		return "rewrite source files: rename a symbol, apply a fix, replace text across files"
	case Git:
		return "stage, commit, switch branches and merge in the local repository (never push)"
	case Dependencies:
		return "add, update or remove dependencies, and install Go tools"
	case Network:
		return "send HTTP requests with the API client and change its saved requests"
	case Database:
		return "read the structure and the rows of the saved database connections, read-only"
	case DatabaseWrite:
		return "run SQL that changes a database through a saved connection"
	}
	return string(c)
}

// Decision is what the policy says about a class.
type Decision string

const (
	// Allow permits the operation without asking.
	Allow Decision = "allow"
	// Ask requires the user to confirm each operation.
	Ask Decision = "ask"
	// Deny refuses the operation.
	Deny Decision = "deny"
)

// Policy maps each class to a decision.
type Policy map[Class]Decision

// Default is the policy of a workspace the user has said nothing about:
// reading the project is allowed, changing a database is refused, and
// everything else needs confirmation.
func Default() Policy {
	return Policy{Read: Allow, Build: Ask, Execute: Ask, Edit: Ask, Git: Ask, Dependencies: Ask, Network: Ask, Database: Ask, DatabaseWrite: Deny}
}

// For returns the decision for a class. A class missing from the policy, or
// carrying a value that is not a decision, is denied: an unreadable rule
// must never widen access.
func (p Policy) For(c Class) Decision {
	switch d := p[c]; d {
	case Allow, Ask, Deny:
		return d
	}
	return Deny
}

// ParseClass and ParseDecision validate user input.
func ParseClass(s string) (Class, error) {
	for _, c := range Classes {
		if string(c) == s {
			return c, nil
		}
	}
	return "", fmt.Errorf("permissions: unknown class %q (want read, build, execute, dependencies, network, database or database-write)", s)
}

func ParseDecision(s string) (Decision, error) {
	switch d := Decision(s); d {
	case Allow, Ask, Deny:
		return d, nil
	}
	return "", fmt.Errorf("permissions: unknown decision %q (want allow, ask or deny)", s)
}

// Store keeps the policies of all workspaces in one JSON file.
type Store struct {
	path string
}

// NewStore returns a store backed by the file at path.
func NewStore(path string) *Store { return &Store{path: path} }

// DefaultDir is where Pudim keeps per-user MCP state.
func DefaultDir() (string, error) {
	return product.UserConfigDir()
}

type storeFile struct {
	Workspaces map[string]Policy `json:"workspaces"`
}

func (s *Store) read() (storeFile, error) {
	var f storeFile
	data, err := os.ReadFile(s.path)
	if errors.Is(err, fs.ErrNotExist) {
		return f, nil
	}
	if err != nil {
		return f, err
	}
	if err := json.Unmarshal(data, &f); err != nil {
		return f, fmt.Errorf("permissions: %s is not valid: %w", s.path, err)
	}
	return f, nil
}

// Load returns the policy for the workspace rooted at root: the defaults,
// overridden by whatever the user has set. A store that cannot be read is an
// error, and callers must treat that as "refuse", not as "use defaults".
func (s *Store) Load(root string) (Policy, error) {
	f, err := s.read()
	if err != nil {
		return nil, err
	}
	p := Default()
	for c, d := range f.Workspaces[root] {
		p[c] = d
	}
	return p, nil
}

// Set records the user's decision for one class in one workspace.
func (s *Store) Set(root string, c Class, d Decision) error {
	if _, err := ParseClass(string(c)); err != nil {
		return err
	}
	if _, err := ParseDecision(string(d)); err != nil {
		return err
	}
	f, err := s.read()
	if err != nil {
		return err
	}
	if f.Workspaces == nil {
		f.Workspaces = map[string]Policy{}
	}
	if f.Workspaces[root] == nil {
		f.Workspaces[root] = Policy{}
	}
	f.Workspaces[root][c] = d

	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	// Write-then-rename, so a crash cannot leave a truncated policy that
	// would lock every workspace out.
	tmp, err := os.CreateTemp(filepath.Dir(s.path), ".permissions-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), s.path)
}

// Workspaces lists the roots that have explicit settings, sorted.
func (s *Store) Workspaces() ([]string, error) {
	f, err := s.read()
	if err != nil {
		return nil, err
	}
	roots := make([]string, 0, len(f.Workspaces))
	for r := range f.Workspaces {
		roots = append(roots, r)
	}
	sort.Strings(roots)
	return roots, nil
}

// WorkspaceKey is the name a workspace goes by in the store and the log: its
// absolute path with symlinks resolved. Every front end must use it, so that
// what the user sets is what the server looks up.
func WorkspaceKey(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(abs)
}

// Open returns the per-user policy store and audit log.
func Open() (*Store, *Log, error) {
	dir, err := DefaultDir()
	if err != nil {
		return nil, nil, err
	}
	return NewStore(filepath.Join(dir, "permissions.json")), NewLog(filepath.Join(dir, "mcp-audit.jsonl")), nil
}
