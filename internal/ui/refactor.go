package ui

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
	"github.com/diamondburned/gotk4/pkg/pango"

	"github.com/gtcesar/pudim/internal/lsp"
	"github.com/gtcesar/pudim/internal/workspace"
)

// refsPage is the position of the References tab in the bottom notebook.
const refsPage = 5

// refsPanel lists where a symbol is used. gopls finds the places;
// internal/lsp turns them into lines to show.
type refsPanel struct {
	w      *window
	widget *gtk.Box
	status *gtk.Label
	list   *gtk.ListBox
	refs   []lsp.Ref
	// busy while a request made here is waiting for gopls.
	busy bool
}

func newRefsPanel(w *window) *refsPanel {
	r := &refsPanel{w: w}
	r.status = gtk.NewLabel("Put the cursor on a name and press Shift+F12 to see where it is used")
	r.status.SetXAlign(0)
	r.status.SetMarginStart(8)
	r.status.SetMarginTop(4)
	r.status.SetEllipsize(pango.EllipsizeEnd)
	r.status.AddCSSClass("dim-label")
	r.list = gtk.NewListBox()
	r.list.SetSelectionMode(gtk.SelectionSingle)
	r.list.ConnectRowActivated(func(row *gtk.ListBoxRow) {
		if i := row.Index(); i >= 0 && i < len(r.refs) {
			ref := r.refs[i]
			w.openFileAt(ref.File, ref.Line, ref.Column, false)
		}
	})
	scroll := gtk.NewScrolledWindow()
	scroll.SetVExpand(true)
	scroll.SetChild(r.list)
	r.widget = gtk.NewBox(gtk.OrientationVertical, 4)
	r.widget.Append(r.status)
	r.widget.Append(scroll)
	return r
}

func (r *refsPanel) show(refs []lsp.Ref) { r.showAs(refs, "references") }

// showAs lists places under a name for what they are: references,
// implementations.
func (r *refsPanel) showAs(refs []lsp.Ref, what string) {
	r.refs = refs
	r.list.RemoveAll()
	files := map[string]bool{}
	for _, ref := range refs {
		files[ref.File] = true
		rel, err := filepath.Rel(r.w.root, ref.File)
		if err != nil {
			rel = ref.File
		}
		where := gtk.NewLabel(fmt.Sprintf("%s:%d", rel, ref.Line))
		where.SetXAlign(0)
		where.SetWidthChars(28)
		where.SetMaxWidthChars(28)
		where.SetEllipsize(pango.EllipsizeStart)
		where.AddCSSClass("dim-label")
		text := gtk.NewLabel(ref.Text)
		text.SetXAlign(0)
		text.SetEllipsize(pango.EllipsizeEnd)
		text.AddCSSClass("monospace")
		row := gtk.NewBox(gtk.OrientationHorizontal, 10)
		row.SetMarginStart(8)
		row.Append(where)
		row.Append(text)
		r.list.Append(row)
	}
	if len(refs) == 0 {
		r.status.SetText("No " + what + " found")
	} else {
		r.status.SetText(fmt.Sprintf("%d %s in %d files", len(refs), what, len(files)))
	}
}

// overlay snapshots the text of every open document, so what gopls says
// about unsaved buffers is read against those buffers and not the disk.
// Main thread only; the result may be used anywhere.
func (w *window) overlay() lsp.Overlay {
	texts := make(map[string]string, len(w.docs))
	for _, d := range w.docs {
		texts[d.path] = d.text()
	}
	return func(path string) (string, bool) {
		text, ok := texts[path]
		return text, ok
	}
}

// cursor is the document in front and the position of its cursor, when
// gopls knows the document.
func (w *window) cursor() (*document, lsp.Position, bool) {
	d := w.current()
	if d == nil || d.client == nil {
		return nil, lsp.Position{}, false
	}
	return d, d.lspPosition(d.buf.IterAtMark(d.buf.GetInsert())), true
}

// findReferences lists the uses of the symbol under the cursor.
func (w *window) findReferences() {
	d, pos, ok := w.cursor()
	r := w.refs
	if !ok || r.busy {
		return
	}
	r.busy = true
	r.status.SetText("Looking for references…")
	w.run.bottom.SetCurrentPage(refsPage)
	client, path, overlay := d.client, d.path, w.overlay()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		locs, err := client.References(ctx, path, pos)
		refs := lsp.Refs(locs, overlay)
		glib.IdleAdd(func() {
			r.busy = false
			if err != nil {
				r.show(nil)
				r.status.SetText("Could not find references: " + err.Error())
				return
			}
			r.show(refs)
		})
	}()
}

// gotoImplementation goes from an interface or one of its methods to
// what implements it, and from a type or a method to the interfaces it
// satisfies: straight there when there is one, a list when several.
func (w *window) gotoImplementation() {
	d, pos, ok := w.cursor()
	r := w.refs
	if !ok || r.busy {
		return
	}
	r.busy = true
	client, path, overlay := d.client, d.path, w.overlay()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		locs, err := client.Implementation(ctx, path, pos)
		refs := lsp.Refs(locs, overlay)
		glib.IdleAdd(func() {
			r.busy = false
			switch {
			case err != nil:
				// The server says why: "x is a function, not a method".
				r.show(nil)
				r.status.SetText("No implementations: " + lsp.Message(err))
				w.run.bottom.SetCurrentPage(refsPage)
			case len(refs) == 1:
				w.openFileAt(refs[0].File, refs[0].Line, refs[0].Column, false)
			default:
				r.showAs(refs, "implementations")
				w.run.bottom.SetCurrentPage(refsPage)
			}
		})
	}()
}

// renameSymbol asks for a new name for the symbol under the cursor and
// renames it everywhere.
func (w *window) renameSymbol() {
	d, pos, ok := w.cursor()
	if !ok || d.readOnly {
		return
	}
	client, path := d.client, d.path
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		name, ok, err := client.PrepareRename(ctx, path, pos)
		glib.IdleAdd(func() {
			if err != nil || !ok {
				w.refs.status.SetText("Nothing to rename at the cursor")
				w.run.bottom.SetCurrentPage(refsPage)
				return
			}
			prompt(&w.win.Window, "Rename "+name+" to", name, "Rename", func(newName string) {
				if newName == name {
					return
				}
				w.planRename(d, pos, newName, func(plan []lsp.Rewrite, err error) {
					if err != nil {
						showError(&w.win.Window, "Cannot rename "+name, err)
						return
					}
					w.confirmRename(name, newName, plan)
				})
			})
		})
	}()
}

// planRename works out what renaming the symbol at pos would change,
// without changing it.
func (w *window) planRename(d *document, pos lsp.Position, newName string, then func([]lsp.Rewrite, error)) {
	client, path, root, overlay := d.client, d.path, w.root, w.overlay()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		edits, err := client.Rename(ctx, path, pos, newName)
		var plan []lsp.Rewrite
		if err == nil {
			plan, err = lsp.PlanRewrites(root, edits, overlay)
		}
		glib.IdleAdd(func() { then(plan, err) })
	}()
}

// confirmRename applies the plan, asking first when it would rewrite files
// that are not open: those change on disk at once and cannot be undone
// from the editor, unlike the open ones.
func (w *window) confirmRename(oldName, newName string, plan []lsp.Rewrite) {
	closed := 0
	for _, r := range plan {
		if w.find(r.Path) == nil {
			closed++
		}
	}
	apply := func() {
		summary, err := w.applyRewrites(plan)
		if err != nil {
			showError(&w.win.Window, "The rename stopped part way", err)
		}
		w.refs.status.SetText(fmt.Sprintf("Renamed %s to %s: %s", oldName, newName, summary))
		w.run.bottom.SetCurrentPage(refsPage)
	}
	if closed == 0 {
		apply()
		return
	}
	detail := fmt.Sprintf("%d of the %d files affected are not open. They will be rewritten on disk now, "+
		"which Undo in the editor cannot take back. Open files are changed in their tabs and left unsaved.",
		closed, len(plan))
	choose(&w.win.Window, fmt.Sprintf("Rename %s to %s?", oldName, newName), detail,
		[]string{"Cancel", "Rename"}, func(choice int) {
			if choice == 1 {
				apply()
			}
		})
}

// applyRewrites puts the plan into effect: open documents are edited in
// their buffers, as one undoable step each and left unsaved; the rest are
// written to disk. It is all of the plan or none of it: a tab or a file
// that is no longer what the plan was made from stops it before anything
// is touched, and files are written before tabs are edited, because only
// writing can fail.
func (w *window) applyRewrites(plan []lsp.Rewrite) (string, error) {
	edits, inTabs := 0, 0
	var written []string
	report := func() string {
		return fmt.Sprintf("%d edits in %d files (%d in open tabs, %d written to disk)",
			edits, inTabs+len(written), inTabs, len(written))
	}
	var onDisk []lsp.Rewrite
	for _, r := range plan {
		d := w.find(r.Path)
		switch {
		case d == nil:
			onDisk = append(onDisk, r)
		case d.readOnly:
			return report(), fmt.Errorf("%s is read-only; nothing was changed", r.Path)
		case d.text() != r.Old:
			return report(), fmt.Errorf("%w: %s was edited meanwhile; nothing was changed", workspace.ErrChanged, r.Path)
		}
	}
	if err := lsp.WriteRewrites(onDisk); err != nil {
		return report(), err
	}
	for _, r := range plan {
		if d := w.find(r.Path); d != nil {
			d.replaceText(r.Text)
			inTabs++
		} else {
			written = append(written, r.Path)
		}
		edits += r.Edits
	}
	if w.client != nil && len(written) > 0 {
		w.client.FilesChanged(nil, written, nil)
	}
	return report(), nil
}
