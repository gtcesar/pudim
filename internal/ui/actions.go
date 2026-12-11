package ui

import (
	"context"
	"fmt"
	"time"

	"github.com/diamondburned/gotk4/pkg/gdk/v4"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"

	"github.com/gtcesar/pudim/internal/lsp"
)

// actionRange is where code actions are asked for: the selection, or the
// cursor as an empty range.
func (d *document) actionRange() lsp.Range {
	if start, end, ok := d.buf.SelectionBounds(); ok {
		return lsp.Range{Start: d.lspPosition(start), End: d.lspPosition(end)}
	}
	pos := d.lspPosition(d.buf.IterAtMark(d.buf.GetInsert()))
	return lsp.Range{Start: pos, End: pos}
}

// codeActions asks gopls what can be done at the cursor of the document
// in front. then runs on the main thread; d is nil when there is nothing
// to ask about.
func (w *window) codeActions(then func(d *document, actions []lsp.CodeAction, err error)) {
	d := w.current()
	if d == nil || d.client == nil || d.readOnly {
		then(nil, nil, nil)
		return
	}
	client, path, rng := d.client, d.path, d.actionRange()
	diags := lsp.Overlapping(w.diags[path], rng)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		actions, err := client.CodeActions(ctx, path, rng, diags)
		glib.IdleAdd(func() { then(d, actions, err) })
	}()
}

// planAction works out what an action would change, without changing it.
func (w *window) planAction(d *document, a lsp.CodeAction, then func([]lsp.Rewrite, error)) {
	client, root, overlay := d.client, w.root, w.overlay()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		edits, err := client.Edits(ctx, a)
		var plan []lsp.Rewrite
		if err == nil {
			plan, err = lsp.PlanRewrites(root, edits, overlay)
		}
		glib.IdleAdd(func() { then(plan, err) })
	}()
}

// runAction applies an action chosen from the menu. Like a rename, it
// asks first if files that are not open would be rewritten on disk.
func (w *window) runAction(d *document, a lsp.CodeAction) {
	w.planAction(d, a, func(plan []lsp.Rewrite, err error) {
		if err != nil {
			showError(&w.win.Window, "Cannot apply “"+a.Title+"”", err)
			return
		}
		closed := 0
		for _, r := range plan {
			if w.find(r.Path) == nil {
				closed++
			}
		}
		apply := func() {
			if _, err := w.applyRewrites(plan); err != nil {
				showError(&w.win.Window, "“"+a.Title+"” stopped part way", err)
			}
			d.view.GrabFocus()
		}
		if closed == 0 {
			apply()
			return
		}
		detail := fmt.Sprintf("%d of the %d files affected are not open. They will be rewritten on disk now, "+
			"which Undo in the editor cannot take back.", closed, len(plan))
		choose(&w.win.Window, a.Title+"?", detail, []string{"Cancel", "Apply"}, func(choice int) {
			if choice == 1 {
				apply()
			}
		})
	})
}

// showActions is Alt+Enter: a small menu at the cursor with what gopls
// offers there.
func (w *window) showActions() {
	w.codeActions(func(d *document, actions []lsp.CodeAction, err error) {
		if d == nil || d != w.current() {
			return
		}
		if w.actionMenu != nil {
			w.actionMenu.Popdown()
		}
		pop := gtk.NewPopover()
		w.actionMenu, w.actionCount = pop, len(actions)
		pop.SetParent(d.view)
		pop.SetPosition(gtk.PosBottom)
		pop.SetHasArrow(false)
		// A popover must be detached from its parent once done with.
		pop.ConnectClosed(func() {
			if w.actionMenu == pop {
				w.actionMenu = nil
			}
			glib.IdleAdd(pop.Unparent)
		})

		cursor := d.view.IterLocation(d.buf.IterAtMark(d.buf.GetInsert()))
		x, y := d.view.BufferToWindowCoords(gtk.TextWindowWidget, cursor.X(), cursor.Y())
		rect := gdk.NewRectangle(x, y, max(cursor.Width(), 1), cursor.Height())
		pop.SetPointingTo(&rect)

		switch {
		case err != nil:
			pop.SetChild(popLabel("Could not ask gopls: " + err.Error()))
		case len(actions) == 0:
			pop.SetChild(popLabel("Nothing to fix or rewrite here"))
		default:
			list := gtk.NewListBox()
			list.SetSelectionMode(gtk.SelectionBrowse)
			for _, a := range actions {
				label := gtk.NewLabel(a.Title)
				label.SetXAlign(0)
				label.SetMarginStart(6)
				label.SetMarginEnd(6)
				label.SetMarginTop(3)
				label.SetMarginBottom(3)
				list.Append(label)
			}
			list.ConnectRowActivated(func(row *gtk.ListBoxRow) {
				i := row.Index()
				pop.Popdown()
				if i >= 0 && i < len(actions) {
					w.runAction(d, actions[i])
				}
			})
			pop.SetChild(list)
		}
		pop.Popup()
	})
}

func popLabel(text string) *gtk.Label {
	l := gtk.NewLabel(text)
	l.SetMarginStart(8)
	l.SetMarginEnd(8)
	l.SetMarginTop(6)
	l.SetMarginBottom(6)
	l.AddCSSClass("dim-label")
	return l
}
