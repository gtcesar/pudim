package ui

import (
	"context"
	"fmt"
	"strings"

	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
	"github.com/diamondburned/gotk4/pkg/pango"

	"github.com/gtcesar/pudim/internal/database"
)

// What a table's tab does to its rows besides showing them: which are
// asked for (filters, order), and the changes somebody made that the
// server has not been given yet.
//
// A change stays here, on the page it was made on, until it is applied
// or discarded; meanwhile the page is not left: reading other rows
// would lose track of which rows the changes are about. Applying sends
// all of them in one transaction, after showing what will run.

// opLabels is how a comparison reads in the menu and in a filter.
var opLabels = map[string]string{
	database.OpContains: "contains", database.OpStarts: "starts with", database.OpEnds: "ends with",
	database.OpNull: "is null", database.OpNotNull: "is not null",
}

func opLabel(op string) string {
	if l := opLabels[op]; l != "" {
		return l
	}
	return op
}

// newFilterBar is the row above the rows: a filter being written, the
// filters in force, and what is done to rows.
func (t *dbTab) newFilterBar() *gtk.Box {
	t.filterCol = gtk.NewDropDownFromStrings(nil)
	t.filterCol.SetTooltipText("The column to filter by")
	labels := make([]string, len(database.FilterOps))
	for i, op := range database.FilterOps {
		labels[i] = opLabel(op)
	}
	t.filterOp = gtk.NewDropDownFromStrings(labels)
	t.filterOp.SetSelected(6)
	t.filterVal = gtk.NewEntry()
	t.filterVal.SetPlaceholderText("value")
	t.filterVal.SetWidthChars(16)
	t.addTyped = func() {
		names := t.columnNames()
		i := int(t.filterCol.Selected())
		if i < 0 || i >= len(names) {
			return
		}
		f := database.Filter{Column: names[i], Op: database.FilterOps[t.filterOp.Selected()]}
		if database.NeedsValue(f.Op) {
			f.Value = t.filterVal.Text()
		}
		t.addFilter(f)
	}
	add := t.addTyped
	t.filterVal.ConnectActivate(add)
	t.filterOp.NotifyProperty("selected", func() {
		t.filterVal.SetSensitive(database.NeedsValue(database.FilterOps[t.filterOp.Selected()]))
	})
	addBtn := iconButton("plus", "Filter the rows by this (Enter)", add)
	addBtn.SetHasFrame(false)
	// The filters in force have a row of their own, there only while
	// there are some: beside the rest they would have no room.
	t.chips = gtk.NewBox(gtk.OrientationHorizontal, 4)
	t.chips.AddCSSClass("pudim-db-filter")
	t.chips.SetVisible(false)
	spacer := gtk.NewBox(gtk.OrientationHorizontal, 0)
	spacer.SetHExpand(true)

	byCell := iconButton("search", "Filter by the value of the current cell", t.filterByCell)
	byCell.SetHasFrame(false)
	t.addRow = textButton("plus", "", "Row", "Add a row after these; what is not typed in it is left to the server", t.insertRow)
	t.addRow.SetHasFrame(false)
	t.delRows = iconButton("trash-2", "Delete the selected rows (Delete)", func() { t.deleteRows(t.data.selected()) })
	t.delRows.SetHasFrame(false)
	count := gtk.NewButtonWithLabel("Count")
	count.SetHasFrame(false)
	count.SetTooltipText("Count the rows the filters keep. This reads the table: on a large one it takes a while, and the refresh button stops it.")
	count.ConnectClicked(t.count)

	bar := gtk.NewBox(gtk.OrientationHorizontal, 4)
	bar.AddCSSClass("pudim-db-filter")
	bar.Append(newIcon("sliders-horizontal", 14, "dim"))
	bar.Append(t.filterCol)
	bar.Append(t.filterOp)
	bar.Append(t.filterVal)
	bar.Append(addBtn)
	bar.Append(spacer)
	bar.Append(byCell)
	bar.Append(gtk.NewSeparator(gtk.OrientationVertical))
	bar.Append(t.addRow)
	bar.Append(t.delRows)
	bar.Append(t.data.columnsButton())
	bar.Append(count)
	return bar
}

// newPendingBar is the row that shows while there are changes to apply.
func (t *dbTab) newPendingBar() *gtk.Box {
	t.pendingText = gtk.NewLabel("")
	t.pendingText.SetXAlign(0)
	t.pendingText.SetHExpand(true)
	discard := gtk.NewButtonWithLabel("Discard")
	discard.ConnectClicked(t.discard)
	apply := gtk.NewButtonWithLabel("Apply…")
	apply.AddCSSClass("suggested-action")
	apply.ConnectClicked(t.apply)
	t.pending = gtk.NewBox(gtk.OrientationHorizontal, 6)
	t.pending.AddCSSClass("pudim-db-pending")
	t.pending.AddCSSClass("pudim-db-pager")
	t.pending.Append(newIcon("pencil", 14, ""))
	t.pending.Append(t.pendingText)
	t.pending.Append(discard)
	t.pending.Append(apply)
	t.pending.SetVisible(false)
	return t.pending
}

func (t *dbTab) columnNames() []string {
	if t.table == nil {
		return nil
	}
	names := make([]string, len(t.table.Columns))
	for i, c := range t.table.Columns {
		names[i] = c.Name
	}
	return names
}

// say shows a short message beside the page's range.
func (t *dbTab) say(format string, a ...any) {
	text := fmt.Sprintf(format, a...)
	t.note.SetText(text)
	t.note.SetTooltipText(text)
}

// locked says why no row of this table is changed from here, or "".
func (t *dbTab) locked() string {
	switch {
	case t.table == nil:
		return "the table is not read yet"
	case t.se.Conn.ReadOnly:
		return "the connection is read-only"
	case t.table.Kind != database.KindTable:
		return "this is a " + t.table.Kind + ": its rows are changed in the tables it reads"
	case len(t.table.Identity()) == 0:
		return "the table has no primary key and no unique index over required columns: one row cannot be told from another, so none is changed here"
	}
	return ""
}

// nPending counts the changes not applied yet.
func (t *dbTab) nPending() int {
	n := len(t.added) + len(t.gone)
	for row := range t.edits {
		if !t.gone[row] {
			n++
		}
	}
	return n
}

// settled says there is nothing pending; when there is, it says so and
// answers false: the page is not left with changes on it.
func (t *dbTab) settled() bool {
	if n := t.nPending(); n > 0 {
		t.say("Apply or discard the %s first", plural(n, "change"))
		return false
	}
	return true
}

func plural(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}

func (t *dbTab) forget() {
	t.edits, t.gone, t.added = map[int]map[string]database.Value{}, map[int]bool{}, nil
}

// query is what the tab asks for now.
func (t *dbTab) query(offset int) database.Query {
	return database.Query{Ref: t.ref, Filters: t.filters, Order: t.order, Limit: dbPageRows, Offset: offset}
}

func (t *dbTab) addFilter(f database.Filter) {
	if !t.settled() {
		return
	}
	t.filters = append(t.filters, f)
	t.showFilters()
	t.readPage(0)
}

func (t *dbTab) removeFilter(i int) {
	if !t.settled() || i < 0 || i >= len(t.filters) {
		return
	}
	t.filters = append(t.filters[:i:i], t.filters[i+1:]...)
	t.showFilters()
	t.readPage(0)
}

func (t *dbTab) showFilters() {
	for c := t.chips.FirstChild(); c != nil; c = t.chips.FirstChild() {
		t.chips.Remove(c)
	}
	for i, f := range t.filters {
		text := f.Column + " " + opLabel(f.Op)
		if database.NeedsValue(f.Op) {
			text += " " + f.Value
		}
		label := gtk.NewLabel(text)
		label.SetEllipsize(pango.EllipsizeEnd)
		label.SetMaxWidthChars(28)
		// An ellipsized label asks for no width of its own.
		label.SetWidthChars(min(len([]rune(text)), 28))
		label.SetTooltipText(text)
		x := gtk.NewButton()
		x.SetChild(newIcon("x", 11, "dim"))
		x.SetHasFrame(false)
		x.SetTooltipText("Remove this filter")
		x.ConnectClicked(func() { t.removeFilter(i) })
		chip := gtk.NewBox(gtk.OrientationHorizontal, 2)
		chip.AddCSSClass("pudim-db-chip")
		chip.Append(label)
		chip.Append(x)
		t.chips.Append(chip)
	}
	t.chips.SetVisible(len(t.filters) > 0)
	t.counted = ""
}

// filterByCell keeps the rows that have, in the current cell's column,
// the current cell's value.
func (t *dbTab) filterByCell() {
	row, col := t.data.curRow, t.data.curCol
	if t.rows == nil || row < 0 || row >= len(t.rows.Rows) || col >= len(t.rows.Columns) {
		t.say("Click a cell first")
		return
	}
	c := t.rows.Rows[row][col]
	switch {
	case c.Null:
		t.addFilter(database.Filter{Column: t.rows.Columns[col].Name, Op: database.OpNull})
	case c.Cut || c.Binary:
		t.say("That value is not all here to compare with")
	default:
		t.addFilter(database.Filter{Column: t.rows.Columns[col].Name, Op: database.OpEqual, Value: c.Text})
	}
}

// sorted is called with the order the headings show.
func (t *dbTab) sorted(order []gridOrder) {
	if t.rows == nil {
		return
	}
	if !t.settled() {
		return
	}
	t.order = t.order[:0]
	for _, o := range order {
		if o.col < len(t.rows.Columns) {
			t.order = append(t.order, database.Order{Column: t.rows.Columns[o.col].Name, Desc: o.desc})
		}
	}
	t.readPage(0)
}

// count asks how many rows the filters keep. Only a click asks.
func (t *dbTab) count() {
	ctx := t.busy()
	se, ref, filters := t.se, t.ref, t.filters
	t.say("Counting…")
	go func() {
		n, err := se.Count(ctx, ref, filters)
		glib.IdleAdd(func() {
			if ctx.Err() != nil {
				return
			}
			t.idle()
			if err != nil {
				t.say("%v", err)
				return
			}
			t.counted = plural(int(n), "row")
			if len(filters) > 0 {
				t.counted += " with these filters"
			}
			t.say("%s", t.counted)
		})
	}()
}

// gridRows is the page as the grid shows it: what the server gave,
// what was typed over it, and the rows added after it.
func (t *dbTab) gridRows() [][]gridCell {
	if t.rows == nil {
		return nil
	}
	rows := make([][]gridCell, 0, len(t.rows.Rows)+len(t.added))
	for i, r := range t.rows.Rows {
		row := make([]gridCell, len(r))
		for j, c := range r {
			row[j] = gridCell{text: c.Text, null: c.Null, dim: c.Binary}
			if c.Cut {
				row[j].text += "…"
			}
			if v, ok := t.edits[i][t.rows.Columns[j].Name]; ok {
				row[j] = gridCell{text: v.Text, null: v.Null, mark: gridChanged}
			}
			if t.gone[i] {
				row[j].mark = gridGone
			}
		}
		rows = append(rows, row)
	}
	for _, values := range t.added {
		rows = append(rows, t.addedRow(values))
	}
	return rows
}

func (t *dbTab) addedRow(values map[string]database.Value) []gridCell {
	row := make([]gridCell, len(t.rows.Columns))
	for j, c := range t.rows.Columns {
		if v, ok := values[c.Name]; ok {
			row[j] = gridCell{text: v.Text, null: v.Null, mark: gridNew}
		} else {
			// Not given: the server decides (a default, a number, NULL).
			row[j] = gridCell{text: "default", dim: true, mark: gridNew}
		}
	}
	return row
}

// redraw shows the pending changes again, in place.
func (t *dbTab) redraw() {
	rows := t.gridRows()
	if len(rows) == len(t.data.rows) {
		t.data.rows = rows
		t.data.refresh()
	} else {
		cur, col := t.data.curRow, t.data.curCol
		t.data.set(t.gridColumns(), rows)
		if cur < len(rows) {
			t.data.curRow, t.data.curCol = cur, col
		}
	}
	n := t.nPending()
	t.pending.SetVisible(n > 0)
	if n > 0 {
		t.pendingText.SetText(plural(n, "change") + " not applied: " + t.summary())
	}
}

// summary counts the pending changes by kind.
func (t *dbTab) summary() string {
	updates := 0
	for row := range t.edits {
		if !t.gone[row] {
			updates++
		}
	}
	var parts []string
	for _, c := range []struct {
		n    int
		what string
	}{{updates, "row changed"}, {len(t.added), "row added"}, {len(t.gone), "row deleted"}} {
		if c.n == 1 {
			parts = append(parts, "1 "+c.what)
		} else if c.n > 1 {
			parts = append(parts, fmt.Sprintf("%d rows%s", c.n, strings.TrimPrefix(c.what, "row")))
		}
	}
	return strings.Join(parts, ", ")
}

// canEdit says why a cell is not edited, or "".
func (t *dbTab) canEdit(row, col int) string {
	if t.rows == nil || col >= len(t.rows.Columns) {
		return "there is nothing to edit"
	}
	name := t.rows.Columns[col].Name
	for _, c := range t.table.Columns {
		if c.Name == name && c.Generated {
			return name + " is computed by the server"
		}
	}
	added := row >= len(t.rows.Rows)
	if added {
		// A new row names no existing one: it needs no key.
		if t.se.Conn.ReadOnly || t.table.Kind != database.KindTable {
			return t.locked()
		}
		return ""
	}
	if why := t.locked(); why != "" {
		return why
	}
	if t.gone[row] {
		return "this row is marked to be deleted"
	}
	if c := t.rows.Rows[row][col]; c.Binary {
		return "bytes are not edited here"
	} else if c.Cut {
		return "this value is longer than what is shown: it is not edited here"
	}
	return t.keyed(row)
}

// keyed says why a row cannot be named to the server, or "".
func (t *dbTab) keyed(row int) string {
	_, why := t.keyOf(row)
	return why
}

// keyOf is the values that name a row: those of the table's identity,
// as they were read.
func (t *dbTab) keyOf(row int) (map[string]database.Value, string) {
	key := map[string]database.Value{}
	for _, name := range t.table.Identity() {
		found := false
		for j, c := range t.rows.Columns {
			if c.Name != name {
				continue
			}
			found = true
			cell := t.rows.Rows[row][j]
			if cell.Null || cell.Cut || cell.Binary {
				return nil, "the row's key (" + name + ") is not a value that can be sent back to name it"
			}
			key[name] = database.Value{Text: cell.Text}
		}
		if !found {
			return nil, "the row's key (" + name + ") is not among the columns"
		}
	}
	return key, ""
}

// edited is a value typed in a cell.
func (t *dbTab) edited(row, col int, text string, null bool) {
	name := t.rows.Columns[col].Name
	v := database.Value{Text: text, Null: null}
	if null {
		v.Text = ""
	}
	if n := row - len(t.rows.Rows); n >= 0 {
		t.added[n][name] = v
	} else {
		was := t.rows.Rows[row][col]
		if was.Null == v.Null && was.Text == v.Text {
			// Back to what it was: no change.
			delete(t.edits[row], name)
			if len(t.edits[row]) == 0 {
				delete(t.edits, row)
			}
		} else {
			if t.edits[row] == nil {
				t.edits[row] = map[string]database.Value{}
			}
			t.edits[row][name] = v
		}
	}
	t.say("")
	t.redraw()
}

// insertRow adds a row after the page's. What is not typed in it is
// left to the server.
func (t *dbTab) insertRow() {
	if t.rows == nil {
		return
	}
	if t.se.Conn.ReadOnly || t.table.Kind != database.KindTable {
		t.say("No row is added: %s", t.locked())
		return
	}
	values := map[string]database.Value{}
	t.added = append(t.added, values)
	t.data.grow([][]gridCell{t.addedRow(values)})
	t.say("")
	t.redraw()
}

// deleteRows marks rows to be deleted, or takes the mark off those that
// have it; a row that was added and not applied is simply dropped.
func (t *dbTab) deleteRows(rows []int) {
	if t.rows == nil || len(rows) == 0 {
		return
	}
	var keep []map[string]database.Value
	drop := map[int]bool{}
	for _, row := range rows {
		if n := row - len(t.rows.Rows); n >= 0 {
			drop[n] = true
			continue
		}
		if t.gone[row] {
			delete(t.gone, row)
			continue
		}
		if why := t.locked(); why != "" {
			t.say("No row is deleted: %s", why)
			return
		}
		if why := t.keyed(row); why != "" {
			t.say("%s", why)
			return
		}
		t.gone[row] = true
	}
	for n, values := range t.added {
		if !drop[n] {
			keep = append(keep, values)
		}
	}
	t.added = keep
	t.say("")
	t.redraw()
}

func (t *dbTab) discard() {
	t.forget()
	t.say("")
	t.redraw()
}

// changes writes what is pending as the core takes it: deletes first,
// so that a value freed by one can be taken by an update or an insert
// after it.
func (t *dbTab) changes() ([]database.Change, error) {
	var out []database.Change
	for row := 0; row < len(t.rows.Rows); row++ {
		if !t.gone[row] {
			continue
		}
		key, why := t.keyOf(row)
		if why != "" {
			return nil, fmt.Errorf("%s", why)
		}
		out = append(out, database.Change{Kind: database.ChangeDelete, Key: key})
	}
	for row := 0; row < len(t.rows.Rows); row++ {
		if t.gone[row] || len(t.edits[row]) == 0 {
			continue
		}
		key, why := t.keyOf(row)
		if why != "" {
			return nil, fmt.Errorf("%s", why)
		}
		out = append(out, database.Change{Kind: database.ChangeUpdate, Key: key, Set: t.edits[row]})
	}
	for _, values := range t.added {
		out = append(out, database.Change{Kind: database.ChangeInsert, Set: values})
	}
	return out, nil
}

// dbPreviewLines is how many statements the confirmation shows.
const dbPreviewLines = 12

// apply shows what will run and, once that is accepted, runs it. A
// connection to production asks for the table's name to be typed: a
// second Enter is not enough to change production.
func (t *dbTab) apply() {
	changes, err := t.changes()
	if err != nil {
		t.say("%v", err)
		return
	}
	if len(changes) == 0 {
		return
	}
	win := &t.p.w.win.Window
	ctx := t.busy()
	se, ref := t.se, t.ref
	go func() {
		sql, err := se.Preview(ctx, ref, changes)
		glib.IdleAdd(func() {
			if ctx.Err() != nil {
				return
			}
			t.idle()
			if err != nil {
				showError(win, "These changes cannot be applied", err)
				return
			}
			detail := strings.Join(sql[:min(len(sql), dbPreviewLines)], "\n")
			if more := len(sql) - dbPreviewLines; more > 0 {
				detail += fmt.Sprintf("\n… and %d more", more)
			}
			detail += "\n\nAll of it runs in one transaction: if one statement fails, nothing is changed."
			production := se.Conn.Environment == database.Production
			title, action := "Apply "+t.summary()+" to "+ref.Name+"?", "Apply"
			if production {
				title, action = "Change PRODUCTION: "+t.summary()+" in "+ref.Name+"?", "Continue…"
			}
			choose(win, title, detail, []string{"Cancel", action}, func(choice int) {
				switch {
				case choice != 1:
				case production:
					prompt(win, "Type "+ref.Name+" to change production", "", "Apply", func(text string) {
						if text != ref.Name {
							t.say("Nothing was changed: that is not the table's name")
							return
						}
						t.applyNow(changes)
					})
				default:
					t.applyNow(changes)
				}
			})
		})
	}()
}

// applyNow sends the changes and reads the page again.
func (t *dbTab) applyNow(changes []database.Change) {
	ctx := t.busy()
	se, ref := t.se, t.ref
	t.say("Applying…")
	go func() {
		// Not the tab's context: a change half sent because somebody
		// pressed refresh is the worst of both.
		done, err := se.Apply(context.Background(), ref, changes)
		glib.IdleAdd(func() {
			if ctx.Err() == nil {
				t.idle()
			}
			if err != nil {
				t.say("Nothing was changed")
				showError(&t.p.w.win.Window, "The changes were not applied", err)
				return
			}
			t.forget()
			t.pending.SetVisible(false)
			t.counted = ""
			t.applied = fmt.Sprintf("Applied: %d changed, %d added, %d deleted", done.Updated, done.Inserted, done.Deleted)
			t.readPage(t.offset)
		})
	}()
}
