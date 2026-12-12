package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/gtcesar/pudim/internal/product"
	"github.com/gtcesar/pudim/internal/session"
)

// sidebarPages are the page names a session may ask for.
var sidebarPages = map[string]bool{"files": true, "search": true, "git": true, "outline": true, "modules": true, "api": true, "db": true}

// sessionState describes the window as it is now, for internal/session.
func (w *window) sessionState() session.State {
	st := session.State{
		Sidebar:       w.sidebar.VisibleChildName(),
		Width:         w.win.Width(),
		Height:        w.win.Height(),
		SidebarWidth:  w.sidePane.Position(),
		EditorHeight:  w.split.Position(),
		ToolsHidden:   !w.tools.widget.Visible(),
		SidebarHidden: !w.sideToggle.Active(),
	}
	// While the API client has the bottom panel folded, what to
	// remember is where the user had it.
	if w.splitBeforeAPI > 0 {
		st.EditorHeight = w.splitBeforeAPI
	}
	if width := w.tools.widget.Width(); width > 0 {
		st.ToolsWidth = width
	}
	// Tabs can be dragged: record them in the order shown.
	docs := append([]*document{}, w.docs...)
	sort.SliceStable(docs, func(i, j int) bool {
		return w.notebook.PageNum(docs[i].page) < w.notebook.PageNum(docs[j].page)
	})
	current := w.current()
	for _, d := range docs {
		// Files outside the project, such as the standard library opened
		// by go-to-definition, are not part of the project's session.
		rel, ok := session.Rel(w.root, d.path)
		if !ok {
			continue
		}
		cursor := d.buf.IterAtMark(d.buf.GetInsert())
		st.Files = append(st.Files, session.File{Path: rel, Line: cursor.Line() + 1, Column: cursor.LineIndex() + 1})
		if d == current {
			st.Active = rel
		}
	}
	return st
}

// saveSession writes the window's state. It is best effort: a session
// that cannot be saved is reported on stderr and otherwise ignored.
func (w *window) saveSession() {
	if w.restoring {
		return
	}
	if err := session.Save(w.root, w.sessionState()); err != nil {
		fmt.Fprintln(os.Stderr, product.Command+": session not saved:", err)
	}
}

// restoreLayout applies the remembered window size, dividers and sidebar
// page. It must run before the window is shown for the size to count.
func (w *window) restoreLayout(st session.State) {
	// A size remembered from a larger screen, or the default on a small
	// one, must not put part of the window where it cannot be reached.
	screenW, screenH := screenSize()
	switch {
	case st.Width > 0 && st.Height > 0:
		// The screen's size counts its panels and dock too, so a window
		// as large as the screen is already larger than what is free.
		if screenW > 0 && (st.Width >= screenW || st.Height >= screenH) {
			st.Width, st.Height = min(st.Width, screenW), min(st.Height, screenH)
			w.win.Maximize()
		}
		w.win.SetDefaultSize(st.Width, st.Height)
	case screenW > 0 && (screenW <= smallScreenWidth || screenH <= smallScreenHeight) && !selfTesting:
		// No room to float in: a first window takes the whole screen.
		st.Width = screenW
		w.win.Maximize()
	}
	if st.Width > 0 {
		w.fitHeader(st.Width)
	}
	if st.SidebarWidth > 0 {
		w.sidePane.SetPosition(st.SidebarWidth)
	}
	if st.EditorHeight > 0 {
		w.split.SetPosition(st.EditorHeight)
	}
	width, tools := 1280, defaultToolsWidth
	if st.Width > 0 {
		width = st.Width
	}
	if st.ToolsWidth > 0 {
		tools = st.ToolsWidth
	}
	w.placeTools(width, tools)
	if st.ToolsHidden {
		w.toolsToggle.SetActive(false)
	}
	if st.SidebarHidden {
		w.sideToggle.SetActive(false)
	}
	if sidebarPages[st.Sidebar] {
		w.sidebar.SetVisibleChildName(st.Sidebar)
	}
}

// restoreFiles reopens the remembered tabs with their cursors and returns
// how many opened. Files that have since disappeared are skipped quietly:
// a deleted file is not an error worth a dialog at startup.
func (w *window) restoreFiles(st session.State) int {
	w.restoring = true
	defer func() { w.restoring = false }()
	opened := 0
	active := ""
	for _, f := range st.Files {
		path := filepath.Join(w.root, filepath.FromSlash(f.Path))
		if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
			continue
		}
		w.openFileAt(path, f.Line, f.Column, false)
		if w.find(path) == nil {
			continue
		}
		opened++
		if f.Path == st.Active {
			active = path
		}
	}
	if d := w.find(active); d != nil {
		w.notebook.SetCurrentPage(w.notebook.PageNum(d.page))
		d.view.GrabFocus()
	}
	return opened
}
