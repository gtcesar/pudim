package ui

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
	"github.com/diamondburned/gotk4/pkg/pango"

	"github.com/gtcesar/pudim/internal/lsp"
	"github.com/gtcesar/pudim/internal/search"
)

// outlinePanel is the sidebar page listing the declarations of the file in
// front. gopls supplies them; the page asks only while it is visible.
type outlinePanel struct {
	w      *window
	widget *gtk.Box
	status *gtk.Label
	list   *gtk.ListBox
	path   string
	syms   []lsp.Symbol
	// run numbers requests so a late answer for another file is dropped;
	// tick debounces refreshes while typing.
	run, tick int
	busy      bool
}

func newOutlinePanel(w *window) *outlinePanel {
	o := &outlinePanel{w: w}
	o.status = gtk.NewLabel("")
	o.status.SetXAlign(0)
	o.status.SetEllipsize(pango.EllipsizeMiddle)
	o.status.AddCSSClass("dim-label")
	o.list = gtk.NewListBox()
	o.list.SetSelectionMode(gtk.SelectionSingle)
	o.list.ConnectRowActivated(func(row *gtk.ListBoxRow) {
		if i := row.Index(); i >= 0 && i < len(o.syms) {
			w.openFileAt(o.path, o.syms[i].Line, o.syms[i].Column, false)
		}
	})
	scroll := gtk.NewScrolledWindow()
	scroll.SetPolicy(gtk.PolicyNever, gtk.PolicyAutomatic)
	scroll.SetVExpand(true)
	scroll.SetChild(o.list)
	o.widget = gtk.NewBox(gtk.OrientationVertical, 6)
	o.widget.SetMarginTop(2)
	o.widget.SetMarginStart(12)
	o.widget.SetMarginEnd(8)
	o.widget.Append(o.status)
	o.widget.Append(scroll)
	return o
}

func (o *outlinePanel) visible() bool { return o.w.sidebar.VisibleChildName() == "outline" }

// schedule refreshes shortly after the last of a burst of calls, so typing
// does not ask gopls on every key.
func (o *outlinePanel) schedule() {
	if !o.visible() {
		return
	}
	o.tick++
	tick := o.tick
	glib.TimeoutAdd(500, func() bool {
		if tick == o.tick {
			o.refresh()
		}
		return false
	})
}

// refresh shows the outline of the document in front.
func (o *outlinePanel) refresh() {
	if !o.visible() {
		return
	}
	o.run++
	run := o.run
	d := o.w.current()
	switch {
	case d == nil:
		o.show("", nil, "No file open")
		return
	case !d.isGo():
		o.show(d.path, nil, "Outlines are available for Go files")
		return
	case d.client == nil:
		o.show(d.path, nil, "Waiting for gopls…")
		return
	}
	o.busy = true
	client, path, text := d.client, d.path, d.text()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		syms, err := client.DocumentSymbols(ctx, path, text)
		glib.IdleAdd(func() {
			if run != o.run {
				return
			}
			o.busy = false
			if err != nil {
				// Usually a file that does not parse right now: keep the
				// last good outline rather than blank the page mid-edit.
				if o.path != path {
					o.show(path, nil, "No outline: "+err.Error())
				}
				return
			}
			o.show(path, syms, "")
		})
	}()
}

func (o *outlinePanel) show(path string, syms []lsp.Symbol, note string) {
	o.path, o.syms = path, syms
	o.list.RemoveAll()
	for _, s := range syms {
		o.list.Append(symbolRow(s, ""))
	}
	switch {
	case note != "":
		o.status.SetText(note)
	case len(syms) == 0:
		o.status.SetText(filepath.Base(path) + ": no declarations")
	default:
		o.status.SetText(fmt.Sprintf("%s: %d declarations", filepath.Base(path), len(syms)))
	}
}

// kindMarks are the one-letter tags shown before a symbol's name.
var kindMarks = map[string]string{
	"function": "f", "method": "m", "struct": "S", "interface": "I", "class": "T",
	"field": "·", "variable": "v", "constant": "c", "package": "p", "file": "▫",
}

func symbolRow(s lsp.Symbol, where string) gtk.Widgetter {
	mark := kindMarks[s.Kind]
	if mark == "" {
		mark = "?"
	}
	tag := gtk.NewLabel(mark)
	tag.SetWidthChars(2)
	tag.AddCSSClass("monospace")
	tag.AddCSSClass("dim-label")
	tag.SetTooltipText(s.Kind)
	name := gtk.NewLabel(s.Name)
	name.SetXAlign(0)
	name.SetEllipsize(pango.EllipsizeEnd)
	row := gtk.NewBox(gtk.OrientationHorizontal, 4)
	row.SetMarginStart(14 * s.Depth)
	row.Append(tag)
	row.Append(name)
	detail := s.Detail
	if where != "" {
		detail = where
	}
	if detail != "" {
		// One line: signatures of func literals can span several.
		extra := gtk.NewLabel(strings.Join(strings.Fields(detail), " "))
		extra.SetXAlign(0)
		extra.SetHExpand(true)
		extra.SetEllipsize(pango.EllipsizeEnd)
		extra.AddCSSClass("dim-label")
		extra.AddCSSClass("caption")
		row.Append(extra)
	}
	if detail != "" || s.Doc != "" {
		row.SetHasTooltip(true)
		row.ConnectQueryTooltip(func(_, _ int, _ bool, tip *gtk.Tooltip) bool {
			tip.SetCustom(symbolTip(s, detail))
			return true
		})
	}
	return row
}

// symbolTip is what a declaration says about itself when the pointer
// rests on it: what its comment says, and under it the declaration as
// the server writes it.
func symbolTip(s lsp.Symbol, detail string) gtk.Widgetter {
	box := gtk.NewBox(gtk.OrientationVertical, 6)
	box.AddCSSClass("pudim-tip")
	if s.Doc != "" {
		doc := gtk.NewLabel(s.Doc)
		doc.SetXAlign(0)
		doc.SetWrap(true)
		doc.SetMaxWidthChars(64)
		box.Append(doc)
		box.Append(gtk.NewSeparator(gtk.OrientationHorizontal))
	}
	sig := gtk.NewLabel(strings.TrimSpace(s.Name + "  " + strings.Join(strings.Fields(detail), " ")))
	sig.SetXAlign(0)
	sig.SetWrap(true)
	sig.SetMaxWidthChars(64)
	sig.AddCSSClass("monospace")
	sig.AddCSSClass("pudim-tip-code")
	box.Append(sig)
	return box
}

// gotoDialog is the "go to anything" prompt: type part of a file name or
// of a declaration's name and open it.
type gotoDialog struct {
	w     *window
	win   *gtk.Window
	entry *gtk.SearchEntry
	list  *gtk.ListBox
	items []gotoItem
	run   int
	busy  bool
}

// gotoItem is one result: a file, or a declaration in one.
type gotoItem struct {
	file         string // absolute
	line, column int    // 0 for a file
	symbol       *lsp.Symbol
}

const gotoMax = 40

// showGoto opens the prompt, or focuses it if it is already open.
func (w *window) showGoto() {
	if w.goTo != nil {
		w.goTo.win.Present()
		return
	}
	g := &gotoDialog{w: w}
	w.goTo = g
	g.win = gtk.NewWindow()
	g.win.SetTransientFor(&w.win.Window)
	g.win.SetModal(true)
	g.win.SetTitle("Go to file or symbol")
	g.win.SetDefaultSize(620, 420)
	g.win.ConnectCloseRequest(func() bool {
		g.run++ // drop answers still on their way
		w.goTo = nil
		return false
	})

	g.entry = gtk.NewSearchEntry()
	g.entry.SetPlaceholderText("File name, or the name of a function or type")
	g.entry.ConnectSearchChanged(func() { g.query(g.entry.Text()) })
	g.entry.ConnectActivate(func() { g.open(0) })
	g.entry.ConnectStopSearch(g.win.Close)
	g.list = gtk.NewListBox()
	g.list.SetSelectionMode(gtk.SelectionSingle)
	g.list.ConnectRowActivated(func(row *gtk.ListBoxRow) { g.open(row.Index()) })
	scroll := gtk.NewScrolledWindow()
	scroll.SetVExpand(true)
	scroll.SetChild(g.list)
	box := gtk.NewBox(gtk.OrientationVertical, 8)
	box.SetMarginTop(10)
	box.SetMarginBottom(10)
	box.SetMarginStart(10)
	box.SetMarginEnd(10)
	box.Append(g.entry)
	box.Append(scroll)
	g.win.SetChild(box)
	g.win.Present()
	g.entry.GrabFocus()
}

// query looks for files and, when gopls is running, declarations matching
// text, replacing the list when both answers are in.
func (g *gotoDialog) query(text string) {
	g.run++
	run := g.run
	text = strings.TrimSpace(text)
	if text == "" {
		g.busy = false
		g.fill(nil)
		return
	}
	g.busy = true
	w := g.w
	client, root, overlay := w.client, w.root, w.overlay()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var items []gotoItem
		files, _, _ := search.Files(ctx, root, text, gotoMax/2)
		for _, f := range files {
			items = append(items, gotoItem{file: filepath.Join(root, filepath.FromSlash(f))})
		}
		// One letter matches half the project; wait for a second.
		if client != nil && len(text) >= 2 {
			syms, _ := client.WorkspaceSymbols(ctx, text, root, overlay)
			for i := range syms {
				if len(items) >= gotoMax {
					break
				}
				s := syms[i]
				items = append(items, gotoItem{file: s.File, line: s.Line, column: s.Column, symbol: &s})
			}
		}
		glib.IdleAdd(func() {
			if run != g.run {
				return
			}
			g.busy = false
			g.fill(items)
		})
	}()
}

func (g *gotoDialog) fill(items []gotoItem) {
	g.items = items
	g.list.RemoveAll()
	for _, it := range items {
		rel, err := filepath.Rel(g.w.root, it.file)
		if err != nil {
			rel = it.file
		}
		if it.symbol != nil {
			g.list.Append(symbolRow(*it.symbol, fmt.Sprintf("%s:%d", rel, it.line)))
			continue
		}
		g.list.Append(symbolRow(lsp.Symbol{Name: filepath.Base(rel), Kind: "file"}, filepath.ToSlash(filepath.Dir(rel))))
	}
	if row := g.list.RowAtIndex(0); row != nil {
		g.list.SelectRow(row)
	}
}

// open goes to result i and closes the prompt.
func (g *gotoDialog) open(i int) {
	if i < 0 || i >= len(g.items) {
		return
	}
	it := g.items[i]
	g.win.Close()
	if it.line > 0 {
		g.w.openFileAt(it.file, it.line, it.column, false)
	} else {
		g.w.openFile(it.file)
	}
}
