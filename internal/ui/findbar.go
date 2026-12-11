package ui

import (
	"fmt"
	"strings"

	gtksource "github.com/diamondburned/gotk4-sourceview/pkg/gtksource/v5"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
)

// findBar is the find-in-file strip above the editor. Matching and
// highlighting are GtkSourceView's; one settings object is shared by every
// document, so the query follows the user from tab to tab.
type findBar struct {
	w        *window
	widget   *gtk.Box
	entry    *gtk.SearchEntry
	replace  *gtk.Entry
	count    *gtk.Label
	settings *gtksource.SearchSettings
}

func newFindBar(w *window) *findBar {
	f := &findBar{w: w, settings: gtksource.NewSearchSettings()}
	f.settings.SetWrapAround(true)

	f.entry = gtk.NewSearchEntry()
	f.entry.SetPlaceholderText("Find in file")
	f.entry.SetHExpand(true)
	f.entry.ConnectSearchChanged(f.changed)
	f.entry.ConnectActivate(func() { f.step(true) })
	f.entry.ConnectNextMatch(func() { f.step(true) })
	f.entry.ConnectPreviousMatch(func() { f.step(false) })
	f.entry.ConnectStopSearch(f.hide)

	f.count = gtk.NewLabel("")
	f.count.AddCSSClass("dim-label")

	f.widget = gtk.NewBox(gtk.OrientationHorizontal, 4)
	f.widget.SetMarginTop(4)
	f.widget.SetMarginBottom(4)
	f.widget.SetMarginStart(8)
	f.widget.SetMarginEnd(8)
	f.widget.Append(f.entry)
	f.widget.Append(f.count)
	f.widget.Append(iconButton("go-up-symbolic", "Previous match (Shift+Enter)", func() { f.step(false) }))
	f.widget.Append(iconButton("go-down-symbolic", "Next match (Enter)", func() { f.step(true) }))
	f.replace = gtk.NewEntry()
	f.replace.SetPlaceholderText("Replace with")
	f.replace.SetHExpand(true)
	f.replace.ConnectActivate(f.replaceOne)
	one := gtk.NewButtonWithLabel("Replace")
	one.SetTooltipText("Replace this match and go to the next (Enter in the field)")
	one.ConnectClicked(f.replaceOne)
	all := gtk.NewButtonWithLabel("All")
	all.SetTooltipText("Replace every match in this file; one Undo takes it back")
	all.ConnectClicked(func() { f.replaceAll() })
	f.widget.Append(f.replace)
	f.widget.Append(one)
	f.widget.Append(all)
	f.widget.Append(iconButton("window-close-symbolic", "Close (Esc)", f.hide))
	f.widget.SetVisible(false)
	return f
}

// context returns the document's search context, created on first use.
func (f *findBar) context(d *document) *gtksource.SearchContext {
	if d.search == nil {
		d.search = gtksource.NewSearchContext(d.buf, f.settings)
	}
	d.search.SetHighlight(true)
	return d.search
}

// show opens the bar. A selection within one line becomes the query, which
// is what a user who selected a word and pressed Ctrl+F means.
func (f *findBar) show() {
	f.widget.SetVisible(true)
	if d := f.w.current(); d != nil {
		if start, end, ok := d.buf.SelectionBounds(); ok {
			if text := d.buf.Text(start, end, false); text != "" && !strings.Contains(text, "\n") {
				f.entry.SetText(text)
			}
		}
	}
	f.entry.GrabFocus()
	f.changed()
}

func (f *findBar) hide() {
	f.widget.SetVisible(false)
	// An empty query removes the highlights from every document.
	f.settings.SetSearchText("")
	if d := f.w.current(); d != nil {
		d.view.GrabFocus()
	}
}

// changed applies the entry's text and goes to the first match at or after
// the cursor, so typing narrows down without jumping ahead.
func (f *findBar) changed() {
	text := f.entry.Text()
	f.settings.SetSearchText(text)
	d := f.w.current()
	if d == nil || text == "" {
		f.count.SetText("")
		return
	}
	from := d.buf.IterAtMark(d.buf.GetInsert())
	if start, _, ok := d.buf.SelectionBounds(); ok {
		from = start
	}
	f.jump(d, from, true)
}

// step moves to the next or previous match from the selection.
func (f *findBar) step(forward bool) {
	d := f.w.current()
	if d == nil || f.entry.Text() == "" {
		return
	}
	start, end, ok := d.buf.SelectionBounds()
	if !ok {
		start = d.buf.IterAtMark(d.buf.GetInsert())
		end = start
	}
	if forward {
		f.jump(d, end, true)
	} else {
		f.jump(d, start, false)
	}
}

func (f *findBar) jump(d *document, from *gtk.TextIter, forward bool) {
	ctx := f.context(d)
	var start, end *gtk.TextIter
	var ok bool
	if forward {
		start, end, _, ok = ctx.Forward(from)
	} else {
		start, end, _, ok = ctx.Backward(from)
	}
	if ok {
		// A match inside a collapsed block has to be seen to be useful.
		d.reveal(start)
		d.buf.SelectRange(start, end)
		d.view.ScrollToMark(d.buf.GetInsert(), 0.2, false, 0, 0)
	}
	f.updateCount(d, ok)
}

// updateCount shows "3 of 12". GtkSourceView counts in the background, so
// right after a change the total is not known yet; ask again shortly.
func (f *findBar) updateCount(d *document, found bool) {
	if !found {
		f.count.SetText("No matches")
		return
	}
	text := f.entry.Text()
	show := func() bool {
		if d.search == nil || f.entry.Text() != text {
			return true
		}
		total := d.search.OccurrencesCount()
		if total < 0 {
			return false
		}
		start, end, ok := d.buf.SelectionBounds()
		if pos := -1; ok {
			if pos = d.search.OccurrencePosition(start, end); pos > 0 {
				f.count.SetText(fmt.Sprintf("%d of %d", pos, total))
				return true
			}
		}
		f.count.SetText(fmt.Sprintf("%d matches", total))
		return true
	}
	if show() {
		return
	}
	tries := 0
	glib.TimeoutAdd(100, func() bool {
		tries++
		return !show() && tries < 30
	})
}

// replaceOne replaces the selected match and moves to the next one. When
// the selection is not a match it only moves, so the first press shows
// what the second will change.
func (f *findBar) replaceOne() {
	d := f.w.current()
	if d == nil || d.readOnly || f.entry.Text() == "" {
		return
	}
	ctx := f.context(d)
	start, end, ok := d.buf.SelectionBounds()
	if ok && ctx.OccurrencePosition(start, end) > 0 {
		if err := ctx.Replace(start, end, f.replace.Text(), -1); err != nil {
			f.count.SetText(err.Error())
			return
		}
	}
	f.step(true)
}

// replaceAll replaces every match in the file in front, as one undoable
// action, and reports how many there were.
func (f *findBar) replaceAll() int {
	d := f.w.current()
	if d == nil || d.readOnly || f.entry.Text() == "" {
		return 0
	}
	n, err := f.context(d).ReplaceAll(f.replace.Text(), -1)
	if err != nil {
		f.count.SetText(err.Error())
		return 0
	}
	f.count.SetText(fmt.Sprintf("Replaced %d", n))
	return int(n)
}
