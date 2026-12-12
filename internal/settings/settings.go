// Package settings stores the user's preferences for Pudim itself. They
// are per user, not per project, and never hold secrets.
package settings

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/gtcesar/pudim/internal/product"
	"github.com/gtcesar/pudim/internal/workspace"
)

// Settings are the preferences that survive between sessions.
type Settings struct {
	// EditorTheme is a GtkSourceView style scheme id.
	EditorTheme string `json:"editorTheme,omitempty"`
	// NoHints turns off the types and parameter names the editor writes
	// beside lines of Go.
	NoHints bool `json:"noHints,omitempty"`
	// LastProject is the folder of the project opened last, which is
	// the one opened when the IDE is started without being told which.
	LastProject string `json:"lastProject,omitempty"`
	// Minimap shows a small picture of the whole file beside the editor.
	Minimap bool `json:"minimap,omitempty"`
	// Whitespace draws the tabs and the spaces of the files.
	Whitespace bool `json:"whitespace,omitempty"`
	// NoLineNumbers hides the line numbers beside the text.
	NoLineNumbers bool `json:"noLineNumbers,omitempty"`
}

// DefaultTheme is used until the user picks one.
const DefaultTheme = "Adwaita-dark"

// Path is where the settings file lives.
func Path() (string, error) {
	dir, err := product.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "settings.json"), nil
}

// Load reads the settings at path. A missing or damaged file yields the
// defaults: preferences are not worth refusing to start over.
func Load(path string) Settings {
	s, _ := Stored(path)
	return s
}

// Stored is Load that also says whether the user has chosen a theme, so
// a first run can follow the system's light or dark appearance instead.
func Stored(path string) (s Settings, chosen bool) {
	s = Settings{EditorTheme: DefaultTheme}
	data, err := os.ReadFile(path)
	if err != nil {
		return s, false
	}
	var read Settings
	if json.Unmarshal(data, &read) != nil {
		return s, false
	}
	// The other preferences stand even when no theme was chosen.
	chosen = read.EditorTheme != ""
	if !chosen {
		read.EditorTheme = DefaultTheme
	}
	return read, chosen
}

// Save writes the settings to path, replacing the file in one step.
func Save(path string, s Settings) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return workspace.WriteFileMode(path, append(data, '\n'), 0o600)
}
