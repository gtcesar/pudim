package ui

import (
	"strings"
	"unicode/utf8"

	coreglib "github.com/diamondburned/gotk4/pkg/core/glib"
	"github.com/diamondburned/gotk4/pkg/gdk/v4"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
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
// What it does: columns that resize, reorder and hide, a header that
// stays, rows selected one or many and copied as tab-separated text,
// missing values told from empty ones, and one cell that is the current
// one. Ordering and editing are offered and not done: a click on a
// heading and a value typed in a cell are handed to whoever owns the
// rows (onSort, onEdit), since only they know where the rows come from
// and what a change means. Nothing here sorts, filters or keeps a
// change.
type dataGrid struct {
	widget *gtk.ScrolledWindow
	view   *gtk.ColumnView
	list   *gtk.StringList
	sel    *gtk.MultiSelection
	cols   []*gtk.ColumnViewColumn
	titles []string
	rows   [][]gridCell
	// onActivate is called with the row that was double-clicked.
	onActivate func(row int)
	// copyText puts text on the clipboard.
	copyText func(string)

	// onSort makes the headings clickable. It is called with the order
	// they then show, first column first; the rows stay as they are
	// until set is given others.
	onSort func(order []gridOrder)
	// canEdit says why a cell cannot be edited, or "" when it can. With
	// none, no cell can.
	canEdit func(row, col int) string
	// onEdit is called with what was typed in a cell.
	onEdit func(row, col int, text string, null bool)
	// onRefuse is told why an edit did not start.
	onRefuse func(why string)
	// onCurrent is called when another cell becomes the current one.
	onCurrent func(row, col int)
	// onDelete is called with the selected rows when Delete is pressed.
	onDelete func(rows []int)

	// cur is the current cell; curRow is -1 when there is none.
	curRow, curCol int
	// bound is the cells on screen, by their label.
	bound map[uintptr]gridBound
	// quiet is set while the grid changes its own headings, which is not
	// somebody asking for an order.
	quiet bool
	// editor is the open cell editor, if any.
	editor *gridEditor
}

// gridOrder is one column the headings say the rows are ordered by.
type gridOrder struct {
	col  int
	desc bool
}

type gridBound struct {
	label    *gtk.Label
	row, col int
}

// gridEditor is the small window a cell is edited in.
type gridEditor struct {
	pop      *gtk.Popover
	entry    *gtk.Entry
	text     *gtk.TextBuffer
	row, col int
	// keep closes the editor and gives the cell a value.
	keep func(text string, null bool)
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
	// mark shows the cell as something not yet settled: gridChanged,
	// gridNew or gridGone.
	mark string
}

// Marks of a cell.
const (
	gridChanged = "changed"
	gridNew     = "new"
	gridGone    = "gone"
)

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
	g := &dataGrid{copyText: copyText, curRow: -1, bound: map[uintptr]gridBound{}}
	g.list = gtk.NewStringList(nil)
	g.sel = gtk.NewMultiSelection(g.list)
	g.view = gtk.NewColumnView(g.sel)
	g.view.AddCSSClass("pudim-grid")
	g.view.SetReorderable(true)
	g.view.SetShowColumnSeparators(true)
	g.view.SetEnableRubberband(true)
	g.view.ConnectActivate(func(pos uint) {
		switch {
		case int(pos) >= len(g.rows):
		case g.onActivate != nil:
			g.onActivate(int(pos))
		case g.curRow == int(pos):
			// Enter on a row edits its current cell.
			g.edit(g.curRow, g.curCol)
		}
	})
	sorter := g.view.Sorter()
	sorter.ConnectChanged(func(gtk.SorterChange) {
		if g.quiet || g.onSort == nil {
			return
		}
		by, ok := sorter.Cast().(*gtk.ColumnViewSorter)
		if !ok {
			return
		}
		var order []gridOrder
		for i := uint(0); i < by.NSortColumns(); i++ {
			dir, column := by.NthSortColumn(i)
			for n, c := range g.cols {
				if column != nil && coreglib.BaseObject(c).Native() == coreglib.BaseObject(column).Native() {
					order = append(order, gridOrder{n, dir == gtk.SortDescending})
				}
			}
		}
		g.onSort(order)
	})
	keys := gtk.NewEventControllerKey()
	keys.ConnectKeyPressed(func(keyval, _ uint, state gdk.ModifierType) bool {
		switch {
		case (keyval == gdk.KEY_c || keyval == gdk.KEY_C) && state&(gdk.ControlMask|gdk.MetaMask) != 0:
			g.copySelection()
			return true
		case keyval == gdk.KEY_F2 && g.curRow >= 0:
			g.edit(g.curRow, g.curCol)
			return true
		case (keyval == gdk.KEY_Delete || keyval == gdk.KEY_BackSpace) && g.onDelete != nil:
			if rows := g.selected(); len(rows) > 0 {
				g.onDelete(rows)
				return true
			}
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

// set replaces everything the grid shows. Columns with the headings
// it already has are kept as they are, with the widths, the places and
// the order somebody gave them: only the rows change.
func (g *dataGrid) set(columns []gridColumn, rows [][]gridCell) {
	g.closeEditor()
	same := len(columns) == len(g.titles)
	for i := 0; same && i < len(columns); i++ {
		same = columns[i].title == g.titles[i]
	}
	g.rows = rows
	g.curRow = -1
	if !same {
		g.quiet = true
		for _, c := range g.cols {
			g.view.RemoveColumn(c)
		}
		g.cols, g.titles = g.cols[:0], g.titles[:0]
		for i, c := range columns {
			g.addColumn(i, c)
			g.titles = append(g.titles, c.title)
		}
		g.quiet = false
	}
	// The items carry nothing; there only have to be as many as rows.
	g.list.Splice(0, g.list.NItems(), make([]string, len(rows)))
}

// refresh draws again the cells on screen, after their values or marks
// changed in place.
func (g *dataGrid) refresh() {
	for _, b := range g.bound {
		g.render(b.label, b.row, b.col)
	}
}

// grow adds rows at the end and shows the first of them.
func (g *dataGrid) grow(rows [][]gridCell) {
	at := len(g.rows)
	g.rows = append(g.rows, rows...)
	g.list.Splice(uint(at), 0, make([]string, len(rows)))
	if len(g.cols) > 0 {
		g.view.ScrollTo(uint(at), nil, gtk.ListScrollNone, nil)
	}
}

// setCurrent makes a cell the current one.
func (g *dataGrid) setCurrent(row, col int) {
	if row == g.curRow && col == g.curCol {
		return
	}
	g.curRow, g.curCol = row, col
	g.refresh()
	if g.onCurrent != nil {
		g.onCurrent(row, col)
	}
}

func (g *dataGrid) cell(row, col int) gridCell {
	if row >= 0 && row < len(g.rows) && col >= 0 && col < len(g.rows[row]) {
		return g.rows[row][col]
	}
	return gridCell{}
}

// render writes a cell into its label. A label is reused for another
// cell as the grid scrolls: everything one may have set is set again.
func (g *dataGrid) render(label *gtk.Label, row, col int) {
	cell := g.cell(row, col)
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
	class := func(name string, on bool) {
		if on {
			label.AddCSSClass(name)
		} else {
			label.RemoveCSSClass(name)
		}
	}
	class("pudim-grid-null", cell.null || cell.dim)
	class("pudim-grid-current", row == g.curRow && col == g.curCol)
	for _, mark := range []string{gridChanged, gridNew, gridGone} {
		class("pudim-grid-"+mark, cell.mark == mark)
	}
}

func (g *dataGrid) addColumn(index int, c gridColumn) {
	factory := gtk.NewSignalListItemFactory()
	factory.ConnectSetup(func(obj *coreglib.Object) {
		item := obj.Cast().(*gtk.ColumnViewCell)
		label := gtk.NewLabel("")
		label.SetXAlign(0)
		if c.right {
			label.SetXAlign(1)
		}
		label.SetEllipsize(pango.EllipsizeEnd)
		label.SetSingleLineMode(true)
		item.SetChild(label)
		// The click is not claimed: the row under it is selected as
		// always, and the cell becomes the current one besides.
		click := gtk.NewGestureClick()
		click.ConnectPressed(func(n int, _, _ float64) {
			row := int(item.Position())
			if row >= len(g.rows) {
				return
			}
			g.setCurrent(row, index)
			if n == 2 && g.onActivate == nil {
				g.edit(row, index)
			}
		})
		label.AddController(click)
	})
	factory.ConnectBind(func(obj *coreglib.Object) {
		item := obj.Cast().(*gtk.ColumnViewCell)
		label := item.Child().(*gtk.Label)
		row := int(item.Position())
		g.bound[coreglib.BaseObject(label).Native()] = gridBound{label, row, index}
		g.render(label, row, index)
	})
	factory.ConnectUnbind(func(obj *coreglib.Object) {
		delete(g.bound, coreglib.BaseObject(obj.Cast().(*gtk.ColumnViewCell).Child().(*gtk.Label)).Native())
	})
	column := gtk.NewColumnViewColumn(c.title, &factory.ListItemFactory)
	column.SetResizable(true)
	if c.wide {
		column.SetExpand(true)
	} else {
		column.SetFixedWidth(g.guessWidth(index, c.title))
	}
	if g.onSort != nil {
		// A sorter that compares nothing: it is there for the heading
		// to be clickable and show an arrow. The order is the owner's.
		column.SetSorter(&gtk.NewCustomSorter(nil).Sorter)
	}
	g.view.AppendColumn(column)
	g.cols = append(g.cols, column)
}

// commit is a value given to a cell: checked, then handed to the owner.
// It answers why it was refused, or "".
func (g *dataGrid) commit(row, col int, text string, null bool) string {
	if g.canEdit == nil || g.onEdit == nil {
		return "these rows are not edited here"
	}
	if why := g.canEdit(row, col); why != "" {
		return why
	}
	g.onEdit(row, col, text, null)
	return ""
}

func (g *dataGrid) closeEditor() {
	if g.editor != nil {
		g.editor.pop.Popdown()
	}
}

// edit opens the editor of a cell: a line for a value of one line, a
// few lines for a longer one. Enter keeps a line; the button keeps
// either; Escape, or a click outside, keeps nothing.
func (g *dataGrid) edit(row, col int) {
	why := "these rows are not edited here"
	if g.canEdit != nil && g.onEdit != nil {
		why = g.canEdit(row, col)
	}
	if why != "" {
		if g.onRefuse != nil {
			g.onRefuse(why)
		}
		return
	}
	var anchor *gtk.Label
	for _, b := range g.bound {
		if b.row == row && b.col == col {
			anchor = b.label
		}
	}
	if anchor == nil {
		return
	}
	g.closeEditor()
	cell := g.cell(row, col)
	if cell.null || cell.dim {
		// What a missing value or a placeholder shows is not text to
		// start from.
		cell.text = ""
	}
	ed := &gridEditor{row: row, col: col}
	keep := func(text string, null bool) {
		ed.pop.Popdown()
		g.commit(row, col, text, null)
	}
	ed.keep = keep
	box := gtk.NewBox(gtk.OrientationVertical, 6)
	value := func() string {
		if ed.entry != nil {
			return ed.entry.Text()
		}
		start, end := ed.text.Bounds()
		return ed.text.Text(start, end, false)
	}
	if strings.ContainsAny(cell.text, "\r\n") || len(cell.text) > 120 {
		view := gtk.NewTextView()
		view.SetWrapMode(gtk.WrapWordChar)
		view.SetMonospace(true)
		ed.text = view.Buffer()
		ed.text.SetText(cell.text)
		scroll := gtk.NewScrolledWindow()
		scroll.SetSizeRequest(420, 160)
		scroll.SetChild(view)
		box.Append(scroll)
	} else {
		ed.entry = gtk.NewEntry()
		ed.entry.SetText(cell.text)
		ed.entry.SetWidthChars(36)
		ed.entry.ConnectActivate(func() { keep(ed.entry.Text(), false) })
		box.Append(ed.entry)
	}
	buttons := gtk.NewBox(gtk.OrientationHorizontal, 6)
	null := gtk.NewButtonWithLabel("Set NULL")
	null.SetTooltipText("No value at all, which an empty text is not")
	null.ConnectClicked(func() { keep("", true) })
	ok := gtk.NewButtonWithLabel("Keep")
	ok.AddCSSClass("suggested-action")
	ok.SetHExpand(true)
	ok.SetHAlign(gtk.AlignEnd)
	ok.ConnectClicked(func() { keep(value(), false) })
	buttons.Append(null)
	buttons.Append(ok)
	box.Append(buttons)

	ed.pop = gtk.NewPopover()
	ed.pop.AddCSSClass("pudim-grid-editor")
	ed.pop.SetChild(box)
	ed.pop.SetParent(anchor)
	ed.pop.ConnectClosed(func() {
		if g.editor == ed {
			g.editor = nil
		}
		// Not while it is still closing: GTK is in the middle of it.
		glib.IdleAdd(func() { ed.pop.Unparent() })
	})
	g.editor = ed
	ed.pop.Popup()
	if ed.entry != nil {
		ed.entry.GrabFocus()
	}
}

// columnsButton is a button whose menu shows and hides columns.
func (g *dataGrid) columnsButton() *gtk.MenuButton {
	pop := gtk.NewPopover()
	pop.ConnectShow(func() {
		box := gtk.NewBox(gtk.OrientationVertical, 2)
		for i, c := range g.cols {
			check := gtk.NewCheckButtonWithLabel(g.titles[i])
			check.SetActive(c.Visible())
			check.ConnectToggled(func() { c.SetVisible(check.Active()) })
			box.Append(check)
		}
		scroll := gtk.NewScrolledWindow()
		scroll.SetPolicy(gtk.PolicyNever, gtk.PolicyAutomatic)
		scroll.SetPropagateNaturalHeight(true)
		scroll.SetMaxContentHeight(360)
		scroll.SetChild(box)
		pop.SetChild(scroll)
	})
	b := gtk.NewMenuButton()
	b.SetChild(newIcon("columns-3", 16, ""))
	b.SetTooltipText("Show and hide columns")
	b.SetHasFrame(false)
	b.SetPopover(pop)
	return b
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
