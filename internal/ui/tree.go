package ui

import (
	"fmt"
	"os"
	"path/filepath"

	coreglib "github.com/diamondburned/gotk4/pkg/core/glib"
	"github.com/diamondburned/gotk4/pkg/gio/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"

	"goforge/internal/workspace"
)

// fileTree is the project sidebar: a virtualised list over a tree model whose
// directories are read from disk only when first expanded.
//
// Known limitation: the tree is not refreshed when files change on disk.
type fileTree struct {
	widget *gtk.ScrolledWindow
	model  *gtk.TreeListModel
	// isDir remembers which listed paths are directories, so the model can
	// tell expandable rows without a stat per row.
	isDir  map[string]bool
	onOpen func(path string)
}

func newFileTree(root string, onOpen func(path string)) *fileTree {
	t := &fileTree{isDir: map[string]bool{}, onOpen: onOpen}

	t.model = gtk.NewTreeListModel(t.list(root), false, false, func(item *coreglib.Object) *gio.ListModel {
		path := item.Cast().(*gtk.StringObject).String()
		if !t.isDir[path] {
			return nil
		}
		return &t.list(path).ListModel
	})

	factory := gtk.NewSignalListItemFactory()
	factory.ConnectSetup(func(obj *coreglib.Object) {
		row := gtk.NewBox(gtk.OrientationHorizontal, 6)
		row.Append(gtk.NewImage())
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
		icon := "text-x-generic-symbolic"
		if t.isDir[path] {
			icon = "folder-symbolic"
		}
		row.FirstChild().(*gtk.Image).SetFromIconName(icon)
		row.LastChild().(*gtk.Label).SetText(filepath.Base(path))
	})

	view := gtk.NewListView(gtk.NewSingleSelection(t.model), &factory.ListItemFactory)
	view.AddCSSClass("navigation-sidebar")
	view.ConnectActivate(t.activate)

	t.widget = gtk.NewScrolledWindow()
	t.widget.SetPolicy(gtk.PolicyNever, gtk.PolicyAutomatic)
	t.widget.SetChild(view)
	return t
}

// list reads one directory into a model of path strings.
func (t *fileTree) list(dir string) *gtk.StringList {
	entries, err := workspace.ReadDir(dir)
	if err != nil {
		// An unreadable directory shows as empty; say why on stderr.
		fmt.Fprintln(os.Stderr, "goforge:", err)
	}
	paths := make([]string, len(entries))
	for i, e := range entries {
		paths[i] = e.Path
		if e.IsDir {
			t.isDir[e.Path] = true
		}
	}
	return gtk.NewStringList(paths)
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
