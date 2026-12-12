// Package session remembers how a project's window was left: which files
// were open, where the cursor was in each, and how the window was laid
// out. It is kept in .pudim/local/session.json, which is private to this
// machine and never committed.
//
// Only positions and names are stored. The text of unsaved files is not:
// a session is a convenience, not a backup.
package session

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/gtcesar/pudim/internal/product"
	"github.com/gtcesar/pudim/internal/workspace"
)

// File is an open file and its cursor.
type File struct {
	// Path is relative to the project root, with forward slashes.
	Path string `json:"path"`
	// Line is 1-based; Column is a 1-based byte offset in the line.
	Line   int `json:"line"`
	Column int `json:"column"`
}

// State is everything remembered about a project's window. Zero values
// mean "not recorded": the window keeps its default for them.
type State struct {
	Files []File `json:"files"`
	// Active is the Path of the file in front.
	Active string `json:"active,omitempty"`
	// Sidebar is the name of the sidebar page shown.
	Sidebar string `json:"sidebar,omitempty"`
	Width   int    `json:"width,omitempty"`
	Height  int    `json:"height,omitempty"`
	// SidebarWidth and EditorHeight are the positions of the two dividers.
	SidebarWidth int `json:"sidebarWidth,omitempty"`
	EditorHeight int `json:"editorHeight,omitempty"`
	// ToolsWidth is the width of the right-hand panel; ToolsHidden is
	// set when the user has closed it.
	ToolsWidth  int  `json:"toolsWidth,omitempty"`
	ToolsHidden bool `json:"toolsHidden,omitempty"`
	// SidebarHidden is whether the sidebar was put away.
	SidebarHidden bool `json:"sidebarHidden,omitempty"`
}

// MaxFiles bounds how many tabs are remembered.
const MaxFiles = 60

func path(root string) string {
	return product.ProjectPath(root, "local", "session.json")
}

// Load returns the remembered state for the project at root. A missing or
// damaged file gives an empty state: losing a session must never stop a
// project from opening. Entries that do not make sense are dropped.
func Load(root string) State {
	var st State
	data, err := os.ReadFile(path(root))
	if err != nil || json.Unmarshal(data, &st) != nil {
		return State{}
	}
	return st.clean()
}

// Save records the state for the project at root.
func Save(root string, st State) error {
	if _, err := workspace.LocalDir(root); err != nil {
		return err
	}
	data, err := json.MarshalIndent(st.clean(), "", "  ")
	if err != nil {
		return err
	}
	if err := workspace.WriteFile(path(root), append(data, '\n')); err != nil {
		return err
	}
	return os.Chmod(path(root), 0o600)
}

// clean drops what cannot be honoured: paths that are absolute or climb
// out of the project, duplicates, tabs beyond MaxFiles, and sizes no
// screen has. The file is hand-editable, so it is not trusted.
func (st State) clean() State {
	out := st
	out.Files = make([]File, 0, len(st.Files))
	seen := map[string]bool{}
	for _, f := range st.Files {
		p, ok := cleanPath(f.Path)
		if !ok || seen[p] || len(out.Files) == MaxFiles {
			continue
		}
		seen[p] = true
		out.Files = append(out.Files, File{Path: p, Line: max(f.Line, 1), Column: max(f.Column, 1)})
	}
	if p, ok := cleanPath(st.Active); ok && seen[p] {
		out.Active = p
	} else {
		out.Active = ""
	}
	size := func(v, lo, hi int) int {
		if v < lo || v > hi {
			return 0
		}
		return v
	}
	out.Width, out.Height = size(st.Width, 400, 20000), size(st.Height, 300, 20000)
	if out.Width == 0 || out.Height == 0 {
		out.Width, out.Height = 0, 0
	}
	out.SidebarWidth = size(st.SidebarWidth, 120, 4000)
	out.EditorHeight = size(st.EditorHeight, 100, 20000)
	if len(st.Sidebar) > 32 || strings.ContainsAny(st.Sidebar, "/\\\x00\n") {
		out.Sidebar = ""
	}
	return out
}

func cleanPath(p string) (string, bool) {
	if p == "" || strings.ContainsRune(p, 0) || filepath.IsAbs(p) || strings.HasPrefix(p, "/") {
		return "", false
	}
	p = filepath.ToSlash(filepath.Clean(filepath.FromSlash(p)))
	if p == "." || p == ".." || strings.HasPrefix(p, "../") {
		return "", false
	}
	return p, true
}

// Rel converts an absolute path of an open file to the form stored in a
// session, reporting false for files outside the project.
func Rel(root, abs string) (string, bool) {
	rel, err := filepath.Rel(root, abs)
	if err != nil {
		return "", false
	}
	return cleanPath(filepath.ToSlash(rel))
}
