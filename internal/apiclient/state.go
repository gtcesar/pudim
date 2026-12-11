package apiclient

import (
	"errors"
	"path/filepath"

	"github.com/gtcesar/pudim/internal/workspace"
)

// State is what this machine remembers about the client between runs.
type State struct {
	// Environment is the one last chosen in the window.
	Environment string `json:"environment,omitempty"`
}

func (s *Store) statePath() string {
	return filepath.Join(filepath.Dir(s.base()), "local", "api-state.json")
}

// State reads what was remembered; a project with nothing remembered
// gets the zero value.
func (s *Store) State() State {
	var st State
	if err := readJSON(s.statePath(), &st); err != nil && !errors.Is(err, ErrNotFound) {
		return State{}
	}
	return st
}

// SaveState remembers st on this machine.
func (s *Store) SaveState(st State) error {
	if _, err := workspace.LocalDir(s.root); err != nil {
		return err
	}
	return writeJSON(s.statePath(), st)
}
