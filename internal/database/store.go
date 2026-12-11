package database

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/gtcesar/pudim/internal/product"
)

// Store is the saved connections: the project's and the user's own.
type Store struct {
	root    string // "" with no project open
	global  string // the user's file; "" when there is no place for it
	secrets Secrets
}

// Open returns the connections seen from a project. root may be empty:
// then there are only the user's own.
func Open(root string, secrets Secrets) *Store {
	s := &Store{root: root, secrets: secrets}
	if dir, err := product.UserConfigDir(); err == nil {
		s.global = filepath.Join(dir, "db", "connections.json")
	}
	return s
}

// file is what is written: a version, so that the format can change.
type file struct {
	Version     int          `json:"version"`
	Connections []Connection `json:"connections"`
}

func (s *Store) path(scope string) (string, error) {
	switch scope {
	case ScopeProject:
		if s.root == "" {
			return "", errors.New("database: a project's connection needs a project open")
		}
		return product.ProjectPath(s.root, "db", "connections.json"), nil
	case ScopeGlobal:
		if s.global == "" {
			return "", errors.New("database: this machine has no user configuration directory")
		}
		return s.global, nil
	}
	return "", fmt.Errorf("database: a connection is kept in %q or %q, not %q", ScopeProject, ScopeGlobal, scope)
}

func (s *Store) load(scope string) ([]Connection, error) {
	path, err := s.path(scope)
	if err != nil {
		return nil, nil // nowhere to read from is no connections
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var f file
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("database: %s: %w", path, err)
	}
	for i := range f.Connections {
		f.Connections[i].Scope = scope
	}
	return f.Connections, nil
}

func (s *Store) write(scope string, list []Connection) error {
	path, err := s.path(scope)
	if err != nil {
		return err
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	data, err := json.MarshalIndent(file{Version: 1, Connections: list}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// List returns every connection, the project's first, each by id.
func (s *Store) List() ([]Connection, error) {
	var all []Connection
	for _, scope := range []string{ScopeProject, ScopeGlobal} {
		list, err := s.load(scope)
		if err != nil {
			return nil, err
		}
		all = append(all, list...)
	}
	return all, nil
}

// Get returns one connection. An id is one connection: Save keeps the
// project's and the user's from sharing one.
func (s *Store) Get(id string) (*Connection, error) {
	all, err := s.List()
	if err != nil {
		return nil, err
	}
	for i := range all {
		if all[i].ID == id {
			return &all[i], nil
		}
	}
	return nil, fmt.Errorf("%w: %s", ErrNotFound, id)
}

// Save writes a connection where c.Scope says, new or changed. A
// connection does not move between the project and the user by being
// saved: that is a Delete and a Save, and its secrets do not follow.
func (s *Store) Save(c Connection) error {
	if err := c.Validate(); err != nil {
		return err
	}
	if old, err := s.Get(c.ID); err == nil && old.Scope != c.Scope {
		return fmt.Errorf("database: there is already a connection %q, kept with the %s", c.ID, scopeOwner(old.Scope))
	}
	list, err := s.load(c.Scope)
	if err != nil {
		return err
	}
	for i := range list {
		if list[i].ID == c.ID {
			list[i] = c
			return s.write(c.Scope, list)
		}
	}
	return s.write(c.Scope, append(list, c))
}

func scopeOwner(scope string) string {
	if scope == ScopeProject {
		return "project"
	}
	return "user's own"
}

// Delete removes a connection and its secrets.
func (s *Store) Delete(id string) error {
	c, err := s.Get(id)
	if err != nil {
		return err
	}
	list, err := s.load(c.Scope)
	if err != nil {
		return err
	}
	kept := list[:0]
	for _, o := range list {
		if o.ID != id {
			kept = append(kept, o)
		}
	}
	if err := s.write(c.Scope, kept); err != nil {
		return err
	}
	for _, kind := range []string{SecretPassword, SecretSSH} {
		if err := s.secrets.Delete(s.secretKey(c, kind)); err != nil {
			return err
		}
	}
	// What was typed against it goes with it.
	return s.ForgetHistory(c)
}

// Duplicate saves a copy under another id, in the same place, with the
// same secrets.
func (s *Store) Duplicate(id, newID string) error {
	c, err := s.Get(id)
	if err != nil {
		return err
	}
	if _, err := s.Get(newID); err == nil {
		return fmt.Errorf("database: there is already a connection %q", newID)
	}
	dup := *c
	dup.ID = newID
	if dup.Name != "" {
		dup.Name += " (copy)"
	}
	if err := s.Save(dup); err != nil {
		return err
	}
	for _, kind := range []string{SecretPassword, SecretSSH} {
		v, err := s.secrets.Get(s.secretKey(c, kind))
		if err != nil {
			return err
		}
		if v != "" {
			if err := s.secrets.Set(s.secretKey(&dup, kind), v); err != nil {
				return err
			}
		}
	}
	return nil
}

// secretKey names a connection's secret in the credential store. A
// project's connection is told from another project's of the same id by
// the project's path, so moving the project folder loses its passwords,
// which is the safe way round.
func (s *Store) secretKey(c *Connection, kind string) string {
	owner := "global"
	if c.Scope == ScopeProject {
		owner = "project:" + s.root
	}
	return "db/" + owner + "/" + c.ID + "/" + kind
}

// Secret returns one of a connection's secrets, "" when it has none.
func (s *Store) Secret(c *Connection, kind string) (string, error) {
	return s.secrets.Get(s.secretKey(c, kind))
}

// SetSecret keeps one of a connection's secrets; "" forgets it.
func (s *Store) SetSecret(c *Connection, kind, value string) error {
	if kind != SecretPassword && kind != SecretSSH {
		return fmt.Errorf("database: a connection has no secret called %q", kind)
	}
	if value == "" {
		return s.secrets.Delete(s.secretKey(c, kind))
	}
	return s.secrets.Set(s.secretKey(c, kind), value)
}

// SecretsLast says whether a secret set now is still there the next time
// the program runs.
func (s *Store) SecretsLast() bool { return s.secrets.Lasting() }

// resolve is a path of a connection as the operating system wants it.
func (s *Store) resolve(c *Connection, path string) string {
	if path == "" || filepath.IsAbs(path) || c.Scope != ScopeProject {
		return path
	}
	return filepath.Join(s.root, path)
}
