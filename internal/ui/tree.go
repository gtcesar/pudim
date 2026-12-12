package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	coreglib "github.com/diamondburned/gotk4/pkg/core/glib"
	"github.com/diamondburned/gotk4/pkg/gio/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"

	"github.com/gtcesar/pudim/internal/product"
	"github.com/gtcesar/pudim/internal/workspace"
)

// fileTree is the project sidebar: a virtualised list over a tree model whose
// directories are read from disk only when first expanded.
//
// It is refreshed after the IDE's own file operations and when the window
// regains focus; it does not watch the disk continuously.
type fileTree struct {
	widget    *gtk.Box
	root      string
	model     *gtk.TreeListModel
	selection *gtk.SingleSelection
	// lists holds the model of every directory read so far, so a refresh
	// can update them in place and keep expanded rows expanded.
	lists map[string]*gtk.StringList
	// isDir remembers which listed paths are directories, so the model can
	// tell expandable rows without a stat per row.
	isDir  map[string]bool
	onOpen func(path string)
}

func newFileTree(w *window) *fileTree {
	t := &fileTree{root: w.root, isDir: map[string]bool{}, lists: map[string]*gtk.StringList{}, onOpen: w.openFile}

	t.model = gtk.NewTreeListModel(t.list(t.root), false, false, func(item *coreglib.Object) *gio.ListModel {
		path := item.Cast().(*gtk.StringObject).String()
		if !t.isDir[path] {
			return nil
		}
		return &t.list(path).ListModel
	})

	factory := gtk.NewSignalListItemFactory()
	factory.ConnectSetup(func(obj *coreglib.Object) {
		row := gtk.NewBox(gtk.OrientationHorizontal, 6)
		img := gtk.NewImage()
		img.SetPixelSize(16)
		row.Append(img)
		label := gtk.NewLabel("")
		label.SetXAlign(0)
		row.Append(label)
		expander := gtk.NewTreeExpander()
		expander.SetChild(row)
		obj.Cast().(*gtk.ListItem).SetChild(expander)
	})
	factory.ConnectBind(func(obj *coreglib.Object) {
		item := obj.Cast().(*gtk.ListItem)
		treeRow := item.Item().Cast().(*gtk.TreeListRow)
		path := treeRow.Item().Cast().(*gtk.StringObject).String()

		expander := item.Child().(*gtk.TreeExpander)
		expander.SetListRow(treeRow)
		row := expander.Child().(*gtk.Box)
		icon, tint := fileIcon(filepath.Base(path)), "dim"
		if t.isDir[path] {
			icon, tint = folderIcon(filepath.Base(path))
		}
		setIcon(row.FirstChild().(*gtk.Image), icon, tint)
		row.LastChild().(*gtk.Label).SetText(filepath.Base(path))
	})

	t.selection = gtk.NewSingleSelection(t.model)
	view := gtk.NewListView(t.selection, &factory.ListItemFactory)
	view.AddCSSClass("pudim-tree")
	view.ConnectActivate(t.activate)

	scroll := gtk.NewScrolledWindow()
	scroll.SetPolicy(gtk.PolicyNever, gtk.PolicyAutomatic)
	scroll.SetVExpand(true)
	scroll.SetChild(view)

	bar := gtk.NewBox(gtk.OrientationHorizontal, 2)
	bar.SetMarginStart(8)
	bar.SetMarginBottom(2)
	for _, b := range []*gtk.Button{
		iconButton("folder-open", shortcut("Open another project… (⌘⇧O)"), w.openProjectDialog),
		iconButton("file-plus", "New file", w.newFile),
		iconButton("folder-plus", "New folder", w.newFolder),
		iconButton("pencil", "Rename", w.renameSelected),
		iconButton("trash-2", "Move to trash", w.deleteSelected),
		iconButton("refresh-cw", "Reload from disk", t.refreshAll),
	} {
		b.SetHasFrame(false)
		bar.Append(b)
	}

	t.widget = gtk.NewBox(gtk.OrientationVertical, 0)
	t.widget.Append(bar)
	t.widget.Append(scroll)
	return t
}

// selected returns the path of the selected row, or "".
func (t *fileTree) selected() string {
	item := t.selection.SelectedItem()
	if item == nil {
		return ""
	}
	return item.Cast().(*gtk.TreeListRow).Item().Cast().(*gtk.StringObject).String()
}

// rowOf finds the visible row showing path.
func (t *fileTree) rowOf(path string) (uint, *gtk.TreeListRow) {
	for i := uint(0); i < t.model.NItems(); i++ {
		row := t.model.Row(i)
		if row != nil && row.Item().Cast().(*gtk.StringObject).String() == path {
			return i, row
		}
	}
	return 0, nil
}

// reveal expands the directories leading to path and selects it.
func (t *fileTree) reveal(path string) {
	rel, err := filepath.Rel(t.root, path)
	if err != nil {
		return
	}
	dir := t.root
	parts := strings.Split(rel, string(filepath.Separator))
	for _, part := range parts[:len(parts)-1] {
		dir = filepath.Join(dir, part)
		if _, row := t.rowOf(dir); row != nil {
			row.SetExpanded(true)
		}
	}
	if pos, row := t.rowOf(path); row != nil {
		t.selection.SetSelected(pos)
	}
}

// refreshAll re-reads every directory that has been shown.
func (t *fileTree) refreshAll() {
	for dir := range t.lists {
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			// Gone; its row disappears when its parent is refreshed.
			delete(t.lists, dir)
			continue
		}
		t.refreshDir(dir)
	}
}

// refreshDir brings one directory's rows in line with the disk, touching
// only the rows that differ so that expanded subdirectories stay expanded.
func (t *fileTree) refreshDir(dir string) {
	list := t.lists[dir]
	if list == nil {
		return
	}
	entries, err := workspace.ReadDir(dir)
	if err != nil {
		return
	}
	want := make([]string, len(entries))
	present := map[string]bool{}
	for i, e := range entries {
		want[i] = e.Path
		present[e.Path] = true
		if e.IsDir {
			t.isDir[e.Path] = true
		} else {
			delete(t.isDir, e.Path)
		}
	}
	// Both sequences are in the same order, so one pass lines them up.
	i := uint(0)
	for i < uint(len(want)) {
		switch {
		case i < list.NItems() && list.String(i) == want[i]:
			i++
		case i < list.NItems() && !present[list.String(i)]:
			gone := list.String(i)
			delete(t.isDir, gone)
			delete(t.lists, gone)
			list.Remove(i)
		default:
			list.Splice(i, 0, []string{want[i]})
			i++
		}
	}
	for list.NItems() > uint(len(want)) {
		gone := list.String(list.NItems() - 1)
		delete(t.isDir, gone)
		delete(t.lists, gone)
		list.Remove(list.NItems() - 1)
	}
}

// list reads one directory into a model of path strings.
func (t *fileTree) list(dir string) *gtk.StringList {
	entries, err := workspace.ReadDir(dir)
	if err != nil {
		// An unreadable directory shows as empty; say why on stderr.
		fmt.Fprintln(os.Stderr, product.Command+":", err)
	}
	paths := make([]string, len(entries))
	for i, e := range entries {
		paths[i] = e.Path
		if e.IsDir {
			t.isDir[e.Path] = true
		}
	}
	list := gtk.NewStringList(paths)
	t.lists[dir] = list
	return list
}

// activate handles Enter or a double click on a row: directories toggle,
// files open.
func (t *fileTree) activate(position uint) {
	row := t.model.Row(position)
	if row == nil {
		return
	}
	if row.IsExpandable() {
		row.SetExpanded(!row.Expanded())
		return
	}
	t.onOpen(row.Item().Cast().(*gtk.StringObject).String())
}
