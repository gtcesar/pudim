package ui

import (
	"strings"
	"unicode/utf8"

	coreglib "github.com/diamondburned/gotk4/pkg/core/glib"
	"github.com/diamondburned/gotk4/pkg/gdk/v4"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
	"github.com/diamondburned/gotk4/pkg/pango"
)

// dataGrid is a table of text: columns somebody names and rows of cells.
// It knows nothing about where they come from, so that rows of a
// database, a query's result or anything else tabular use the same one.
//
// It is a GtkColumnView, whose rows are widgets only while they are on
// screen: ten thousand rows cost ten thousand small Go structs and some
// thirty labels. The model holds no data, only as many items as there
// are rows; a cell reads g.rows at its position.
//
// What it does now: columns that resize and reorder, a header that
// stays, rows selected one or many, copying them as tab-separated text,
// and missing values told from empty ones. It does not edit, and it
// selects rows, not cells.
type dataGrid struct {
	widget *gtk.ScrolledWindow
	view   *gtk.ColumnView
	list   *gtk.StringList
	sel    *gtk.MultiSelection
	cols   []*gtk.ColumnViewColumn
	rows   [][]gridCell
	// onActivate is called with the row that was double-clicked.
	onActivate func(row int)
	// copyText puts text on the clipboard.
	copyText func(string)
}

// gridColumn is a column's heading.
type gridColumn struct {
	title string
	// right puts the values against the right edge, as numbers are read.
	right bool
	// wide lets the column take the room the others leave.
	wide bool
}

// gridCell is one value.
type gridCell struct {
	text string
	// null shows the value as missing, which an empty text is not.
	null bool
	// dim shows it as less than a value: a note, a placeholder.
	dim bool
}

// Column widths, in pixels: guessed from the first rows, between these.
const (
	gridMinWidth  = 56
	gridMaxWidth  = 340
	gridCharWidth = 7.4
	// gridSample is how many rows the guess reads.
	gridSample = 80
	// gridTooltip is how much of a long value its tooltip shows.
	gridTooltip = 800
)

func newDataGrid(copyText func(string)) *dataGrid {
	g := &dataGrid{copyText: copyText}
	g.list = gtk.NewStringList(nil)
	g.sel = gtk.NewMultiSelection(g.list)
	g.view = gtk.NewColumnView(g.sel)
	g.view.AddCSSClass("pudim-grid")
	g.view.SetReorderable(true)
	g.view.SetShowColumnSeparators(true)
	g.view.SetEnableRubberband(true)
	g.view.ConnectActivate(func(pos uint) {
		if g.onActivate != nil && int(pos) < len(g.rows) {
			g.onActivate(int(pos))
		}
	})
	keys := gtk.NewEventControllerKey()
	keys.ConnectKeyPressed(func(keyval, _ uint, state gdk.ModifierType) bool {
		if (keyval == gdk.KEY_c || keyval == gdk.KEY_C) && state&(gdk.ControlMask|gdk.MetaMask) != 0 {
			g.copySelection()
			return true
		}
		return false
	})
	g.view.AddController(keys)
	g.widget = gtk.NewScrolledWindow()
	g.widget.SetVExpand(true)
	g.widget.SetHExpand(true)
	g.widget.SetChild(g.view)
	return g
}

// set replaces everything the grid shows.
func (g *dataGrid) set(columns []gridColumn, rows [][]gridCell) {
	for _, c := range g.cols {
		g.view.RemoveColumn(c)
	}
	g.cols = g.cols[:0]
	g.rows = rows
	for i, c := range columns {
		g.addColumn(i, c)
	}
	// The items carry nothing; there only have to be as many as rows.
	g.list.Splice(0, g.list.NItems(), make([]string, len(rows)))
}

func (g *dataGrid) addColumn(index int, c gridColumn) {
	factory := gtk.NewSignalListItemFactory()
	factory.ConnectSetup(func(obj *coreglib.Object) {
		label := gtk.NewLabel("")
		label.SetXAlign(0)
		if c.right {
			label.SetXAlign(1)
		}
		label.SetEllipsize(pango.EllipsizeEnd)
		label.SetSingleLineMode(true)
		obj.Cast().(*gtk.ColumnViewCell).SetChild(label)
	})
	factory.ConnectBind(func(obj *coreglib.Object) {
		item := obj.Cast().(*gtk.ColumnViewCell)
		label := item.Child().(*gtk.Label)
		var cell gridCell
		if row := int(item.Position()); row < len(g.rows) && index < len(g.rows[row]) {
			cell = g.rows[row][index]
		}
		// A row is reused for another as the grid scrolls: everything a
		// cell may have set is set again.
		text, tip := cell.text, ""
		if cell.null {
			text = "NULL"
		}
		if i := strings.IndexAny(text, "\r\n"); i >= 0 || len(text) > 60 {
			tip = text
			if len(tip) > gridTooltip {
				cut := gridTooltip
				for cut > 0 && !utf8.RuneStart(tip[cut]) {
					cut--
				}
				tip = tip[:cut] + "…"
			}
			if i >= 0 {
				text = text[:i] + " ↵"
			}
		}
		label.SetText(text)
		label.SetTooltipText(tip)
		if cell.null || cell.dim {
			label.AddCSSClass("pudim-grid-null")
		} else {
			label.RemoveCSSClass("pudim-grid-null")
		}
	})
	column := gtk.NewColumnViewColumn(c.title, &factory.ListItemFactory)
	column.SetResizable(true)
	if c.wide {
		column.SetExpand(true)
	} else {
		column.SetFixedWidth(g.guessWidth(index, c.title))
	}
	g.view.AppendColumn(column)
	g.cols = append(g.cols, column)
}

// guessWidth is a width that shows most of the column's first values.
func (g *dataGrid) guessWidth(index int, title string) int {
	longest := utf8.RuneCountInString(title) + 1
	for i := 0; i < len(g.rows) && i < gridSample; i++ {
		if index >= len(g.rows[i]) {
			continue
		}
		text := g.rows[i][index].text
		if n := strings.IndexAny(text, "\r\n"); n >= 0 {
			text = text[:n]
		}
		if n := utf8.RuneCountInString(text); n > longest {
			longest = n
		}
	}
	return min(max(int(float64(longest)*gridCharWidth)+22, gridMinWidth), gridMaxWidth)
}

// selected lists the selected rows, in order.
func (g *dataGrid) selected() []int {
	var out []int
	for i := range g.rows {
		if g.sel.IsSelected(uint(i)) {
			out = append(out, i)
		}
	}
	return out
}

// copySelection puts the selected rows on the clipboard, one a line, the
// values apart by tabs: what a spreadsheet takes. A missing value is
// empty, and a tab or a line break inside a value becomes a space, since
// either would move the values that follow to the wrong cell.
func (g *dataGrid) copySelection() {
	var b strings.Builder
	flat := strings.NewReplacer("\t", " ", "\r\n", " ", "\n", " ", "\r", " ")
	for _, row := range g.selected() {
		for i, cell := range g.rows[row] {
			if i > 0 {
				b.WriteByte('\t')
			}
			if !cell.null {
				b.WriteString(flat.Replace(cell.text))
			}
		}
		b.WriteByte('\n')
	}
	if b.Len() > 0 && g.copyText != nil {
		g.copyText(b.String())
	}
}
