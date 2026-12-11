package ui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/diamondburned/gotk4/pkg/gio/v2"

	"github.com/gtcesar/pudim/internal/workspace"
)

// File operations started from the tree. The rules (stay inside the
// project, never overwrite) are internal/workspace's; this file asks the
// user and then keeps tabs, the tree and gopls in step with the disk.

// targetDir is where a new file goes: the selected directory, the
// directory of the selected file, or the project root.
func (w *window) targetDir() string {
	sel := w.tree.selected()
	switch {
	case sel == "":
		return w.root
	case w.tree.isDir[sel]:
		return sel
	}
	return filepath.Dir(sel)
}

func (w *window) relative(path string) string {
	if rel, err := filepath.Rel(w.root, path); err == nil && rel != "." {
		return rel
	}
	return filepath.Base(w.root)
}

func (w *window) newFile()   { w.promptCreate(false) }
func (w *window) newFolder() { w.promptCreate(true) }

func (w *window) promptCreate(folder bool) {
	dir, what := w.targetDir(), "file"
	if folder {
		what = "folder"
	}
	prompt(&w.win.Window, fmt.Sprintf("New %s in %s", what, w.relative(dir)), "", "Create", func(name string) {
		if _, err := w.createIn(dir, name, folder); err != nil {
			showError(&w.win.Window, "Could not create "+name, err)
		}
	})
}

// createIn creates a file or folder and shows it; a new file is opened.
func (w *window) createIn(dir, name string, folder bool) (string, error) {
	create := workspace.CreateFile
	if folder {
		create = workspace.CreateDir
	}
	path, err := create(w.root, dir, name)
	if err != nil {
		return "", err
	}
	w.tree.refreshAll()
	w.tree.reveal(path)
	if !folder {
		if w.client != nil {
			w.client.FilesChanged([]string{path}, nil, nil)
		}
		w.openFile(path)
	}
	return path, nil
}

func (w *window) renameSelected() {
	path := w.tree.selected()
	if path == "" {
		return
	}
	prompt(&w.win.Window, "Rename "+w.relative(path), filepath.Base(path), "Rename", func(name string) {
		if _, err := w.renamePath(path, name); err != nil {
			showError(&w.win.Window, "Could not rename "+filepath.Base(path), err)
		}
	})
}

// renamePath renames a file or folder. Open tabs follow it, keeping their
// unsaved edits. References in code are not updated: that is gopls's
// rename, which is not wired up yet.
func (w *window) renamePath(path, name string) (string, error) {
	dest, err := workspace.Rename(w.root, path, name)
	if err != nil {
		return "", err
	}
	var gone, came []string
	for _, d := range w.docsUnder(path) {
		old := d.path
		moved := dest + strings.TrimPrefix(old, path)
		if d.client != nil {
			d.client.DidClose(old)
		}
		d.path = moved
		d.name.SetTooltipText(moved)
		d.updateTitle()
		d.hover = hoverState{}
		if d.client != nil {
			d.version = 1
			d.client.DidOpen(moved, d.text())
		}
		gone, came = append(gone, old), append(came, moved)
	}
	if w.client != nil {
		if len(gone) == 0 {
			gone, came = []string{path}, []string{dest}
		}
		w.client.FilesChanged(came, nil, gone)
	}
	w.tree.refreshAll()
	w.tree.reveal(dest)
	return dest, nil
}

// docsUnder returns the open documents at path or inside it.
func (w *window) docsUnder(path string) []*document {
	var out []*document
	for _, d := range w.docs {
		if d.path == path || strings.HasPrefix(d.path, path+string(filepath.Separator)) {
			out = append(out, d)
		}
	}
	return out
}

func (w *window) deleteSelected() {
	path := w.tree.selected()
	if path == "" {
		return
	}
	detail := "It goes to the system trash, where it can be restored."
	if w.tree.isDir[path] {
		detail = "The folder and everything in it go to the system trash, where they can be restored."
	}
	unsaved := 0
	for _, d := range w.docsUnder(path) {
		if d.buf.Modified() {
			unsaved++
		}
	}
	if unsaved > 0 {
		detail += fmt.Sprintf(" %d open tab(s) with unsaved changes will be closed and those changes lost.", unsaved)
	}
	choose(&w.win.Window, "Delete "+w.relative(path)+"?", detail, []string{"Cancel", "Move to Trash"}, func(choice int) {
		if choice != 1 {
			return
		}
		err := w.deletePath(path, true)
		if err == nil {
			return
		}
		// No trash here (some Linux setups, network volumes): the only
		// deletion left is permanent, so ask again in those words.
		choose(&w.win.Window, "Delete "+w.relative(path)+" permanently?",
			"It could not be moved to the trash ("+err.Error()+"). Deleting it now cannot be undone.",
			[]string{"Cancel", "Delete Permanently"}, func(choice int) {
				if choice != 1 {
					return
				}
				if err := w.deletePath(path, false); err != nil {
					showError(&w.win.Window, "Could not delete "+filepath.Base(path), err)
				}
			})
	})
}

// deletePath removes a file or folder, to the system trash or for good,
// and closes its tabs. The caller has already confirmed with the user.
func (w *window) deletePath(path string, trash bool) error {
	if err := workspace.CheckRemovable(w.root, path); err != nil {
		return err
	}
	if _, err := os.Lstat(path); err != nil {
		return err
	}
	if trash {
		if err := gio.NewFileForPath(path).Trash(context.Background()); err != nil {
			return err
		}
	} else if err := workspace.Remove(w.root, path); err != nil {
		return err
	}
	var gone []string
	for _, d := range w.docsUnder(path) {
		gone = append(gone, d.path)
		w.removeDoc(d)
	}
	if w.client != nil {
		if len(gone) == 0 {
			gone = []string{path}
		}
		w.client.FilesChanged(nil, nil, gone)
	}
	w.tree.refreshAll()
	return nil
}

// syncWithDisk picks up what other programs changed: new and removed files
// in the tree, and new contents for tabs without unsaved edits.
func (w *window) syncWithDisk() {
	w.tree.refreshAll()
	if w.git.loaded {
		w.git.load()
	}
	for _, d := range w.docs {
		if !d.readOnly {
			w.reloadIfUnmodified(d.path)
		}
	}
}
