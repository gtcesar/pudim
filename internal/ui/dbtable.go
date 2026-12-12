package ui

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	gtksource "github.com/diamondburned/gotk4-sourceview/pkg/gtksource/v5"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
	"github.com/diamondburned/gotk4/pkg/pango"

	"github.com/gtcesar/pudim/internal/database"
)

// dbPageRows is how many rows a page of a table shows.
const dbPageRows = 200

// dbTab is one open table or view: its rows a page at a time, what it is
// made of, and the SQL that makes it. What it does to rows is in
// dbedit.go.
type dbTab struct {
	p    *dbPanel
	conn string
	ref  database.Ref
	se   *database.Session

	page *gtk.Box
	tab  *gtk.Box

	data                                            *dataGrid
	structure, indexes, keys, constraints, triggers *dataGrid
	sections                                        *gtk.Notebook
	sql                                             *gtksource.Buffer
	gosrc                                           *gtksource.Buffer
	prev, next                                      *gtk.Button
	where                                           *gtk.Label
	spinner                                         *gtk.Spinner

	// The filter being written, the filters in force, the pending
	// changes' bar and a line for short messages.
	filterCol, filterOp *gtk.DropDown
	filterVal           *gtk.Entry
	chips, pending      *gtk.Box
	pendingText, note   *gtk.Label
	addRow, delRows     *gtk.Button
	// addTyped adds the filter being written.
	addTyped func()

	table  *database.Table
	offset int
	more   bool
	// filters and order are what the rows are asked with.
	filters []database.Filter
	order   []database.Order
	// rows is the page on screen as the server gave it.
	rows *database.Page
	// edits (by row of the page, then column), gone and added are the
	// changes not applied yet.
	edits map[int]map[string]database.Value
	gone  map[int]bool
	added []map[string]database.Value
	// counted is the last count, until the filters change; applied is
	// what the last apply did, said once the page is read again.
	counted, applied string
	// stop cancels what is being read.
	stop context.CancelFunc
}

func (t *dbTab) key() string { return t.conn + "\x00" + t.ref.String() }

// openTable shows a table in the centre, in its tab if it has one.
func (p *dbPanel) openTable(n *dbNode) {
	se, err := p.session(n.conn)
	if err != nil {
		p.status.SetText(err.Error())
		return
	}
	ref := database.Ref{Database: n.database, Schema: n.schema, Name: n.name}
	for _, t := range p.tabs {
		if t.conn == n.conn && t.ref == ref {
			p.notebook.SetCurrentPage(p.notebook.PageNum(t.page))
			return
		}
	}
	t := newDBTab(p, se, n.conn, ref, n.view)
	p.tabs = append(p.tabs, t)
	i := p.notebook.AppendPage(t.page, t.tab)
	p.notebook.SetTabReorderable(t.page, true)
	p.notebook.SetCurrentPage(i)
	p.notebook.SetVisible(true)
	p.pages.SetVisibleChildName("tabs")
	t.load()
}

func newDBTab(p *dbPanel, se *database.Session, conn string, ref database.Ref, view bool) *dbTab {
	t := &dbTab{p: p, conn: conn, ref: ref, se: se}
	t.forget()
	copyText := func(s string) { p.w.win.Clipboard().SetText(s) }

	icon := "table"
	if view {
		icon = "eye"
	}
	name := gtk.NewLabel(ref.Name)
	name.AddCSSClass("heading")
	from := ref.String()
	if label := se.Conn.Label(); label != "" {
		from = label + "  ·  " + from
	}
	origin := gtk.NewLabel(from)
	origin.AddCSSClass("dim-label")
	origin.SetEllipsize(pango.EllipsizeMiddle)
	origin.SetXAlign(0)
	origin.SetHExpand(true)
	bar := gtk.NewBox(gtk.OrientationHorizontal, 8)
	bar.AddCSSClass("pudim-db-bar")
	bar.Append(newIcon(icon, 16, "blue"))
	bar.Append(name)
	bar.Append(origin)
	// A connection to production says so wherever its data shows.
	if env := se.Conn.Environment; env != "" {
		badge := gtk.NewLabel(strings.ToUpper(env))
		badge.AddCSSClass("pudim-env")
		badge.AddCSSClass("pudim-env-" + env)
		bar.Append(badge)
	}
	if se.Conn.ReadOnly {
		badge := gtk.NewLabel("READ-ONLY")
		badge.AddCSSClass("pudim-env")
		bar.Append(badge)
	}
	t.spinner = gtk.NewSpinner()
	bar.Append(t.spinner)
	exportBtn, importBtn := t.transferButtons()
	bar.Append(exportBtn)
	bar.Append(importBtn)
	refresh := iconButton("refresh-cw", "Read the table again, stopping what is being read", func() {
		if !t.settled() {
			return
		}
		t.se.Refresh()
		t.load()
	})
	refresh.SetHasFrame(false)
	bar.Append(refresh)

	t.data = newDataGrid(copyText)
	t.data.onSort = t.sorted
	t.data.canEdit = t.canEdit
	t.data.onEdit = t.edited
	t.data.onRefuse = func(why string) { t.say("Not edited: %s", why) }
	t.data.onDelete = t.deleteRows
	t.prev = gtk.NewButtonWithLabel("Previous")
	t.prev.ConnectClicked(func() {
		if t.settled() {
			t.readPage(max(t.offset-dbPageRows, 0))
		}
	})
	t.next = gtk.NewButtonWithLabel("Next")
	t.next.ConnectClicked(func() {
		if t.settled() {
			t.readPage(t.offset + dbPageRows)
		}
	})
	t.where = gtk.NewLabel("")
	t.where.AddCSSClass("dim-label")
	t.where.SetXAlign(0)
	t.where.SetSelectable(true)
	t.note = gtk.NewLabel("")
	t.note.SetXAlign(0)
	t.note.SetHExpand(true)
	t.note.SetEllipsize(pango.EllipsizeEnd)
	pager := gtk.NewBox(gtk.OrientationHorizontal, 10)
	pager.AddCSSClass("pudim-db-pager")
	pager.Append(t.where)
	pager.Append(t.note)
	pager.Append(t.prev)
	pager.Append(t.next)
	dataPage := gtk.NewBox(gtk.OrientationVertical, 0)
	dataPage.Append(t.newFilterBar())
	dataPage.Append(t.chips)
	dataPage.Append(gtk.NewSeparator(gtk.OrientationHorizontal))
	dataPage.Append(t.data.widget)
	dataPage.Append(t.newPendingBar())
	dataPage.Append(gtk.NewSeparator(gtk.OrientationHorizontal))
	dataPage.Append(pager)

	t.structure, t.indexes, t.keys = newDataGrid(copyText), newDataGrid(copyText), newDataGrid(copyText)
	t.constraints, t.triggers = newDataGrid(copyText), newDataGrid(copyText)

	t.sql = gtksource.NewBuffer(nil)
	t.sql.SetLanguage(gtksource.LanguageManagerGetDefault().Language("sql"))
	if scheme := gtksource.StyleSchemeManagerGetDefault().Scheme(p.w.theme); scheme != nil {
		t.sql.SetStyleScheme(scheme)
	}
	sqlView := gtksource.NewViewWithBuffer(t.sql)
	sqlView.SetMonospace(true)
	sqlView.SetEditable(false)
	sqlView.SetShowLineNumbers(true)
	sqlView.SetLeftMargin(6)
	sqlScroll := gtk.NewScrolledWindow()
	sqlScroll.SetChild(sqlView)

	t.sections = gtk.NewNotebook()
	t.sections.SetShowBorder(false)
	t.sections.SetVExpand(true)
	t.sections.AppendPage(dataPage, gtk.NewLabel("Data"))
	t.sections.AppendPage(t.structure.widget, gtk.NewLabel("Structure"))
	t.sections.AppendPage(t.indexes.widget, gtk.NewLabel("Indexes"))
	t.sections.AppendPage(t.keys.widget, gtk.NewLabel("Foreign keys"))
	t.sections.AppendPage(t.constraints.widget, gtk.NewLabel("Constraints"))
	t.sections.AppendPage(t.triggers.widget, gtk.NewLabel("Triggers"))
	t.sections.AppendPage(sqlScroll, gtk.NewLabel("SQL"))
	var goScroll *gtk.ScrolledWindow
	t.gosrc, goScroll = p.goView()
	t.sections.AppendPage(goScroll, gtk.NewLabel("Go"))

	t.page = gtk.NewBox(gtk.OrientationVertical, 0)
	t.page.Append(bar)
	t.page.Append(t.sections)

	title := gtk.NewLabel(ref.Name)
	title.SetEllipsize(pango.EllipsizeMiddle)
	title.SetMaxWidthChars(24)
	// An ellipsized label asks for no width at all, and a notebook gives
	// its tabs only what they ask for: without this the name is "…".
	title.SetWidthChars(min(len([]rune(ref.Name)), 24))
	title.SetTooltipText(ref.Name)
	closeBtn := gtk.NewButton()
	closeBtn.SetChild(newIcon("x", 12, "dim"))
	closeBtn.SetHasFrame(false)
	closeBtn.SetTooltipText(shortcut("Close (⌘W)"))
	closeBtn.ConnectClicked(func() { p.closeTab(t) })
	t.tab = gtk.NewBox(gtk.OrientationHorizontal, 6)
	t.tab.Append(newIcon(icon, 14, envTint(se.Conn.Environment)))
	t.tab.Append(title)
	t.tab.Append(closeBtn)
	t.tab.SetTooltipText(from)
	return t
}

// busy starts a reading, stopping the one before it.
func (t *dbTab) busy() context.Context {
	t.cancel()
	ctx, cancel := context.WithCancel(context.Background())
	t.stop = cancel
	t.spinner.Start()
	t.prev.SetSensitive(false)
	t.next.SetSensitive(false)
	return ctx
}

// idle is the end of a reading that left the page as it was.
func (t *dbTab) idle() {
	t.spinner.Stop()
	t.prev.SetSensitive(t.offset > 0)
	t.next.SetSensitive(t.more)
}

func (t *dbTab) cancel() {
	if t.stop != nil {
		t.stop()
		t.stop = nil
	}
}

// load reads the table's structure and its first rows.
func (t *dbTab) load() {
	ctx := t.busy()
	se, ref := t.se, t.ref
	go func() {
		table, err := se.Table(ctx, ref)
		ddl := ""
		if err == nil {
			// A table whose SQL cannot be shown is still worth opening.
			if ddl, err = se.DDL(ctx, ref); err != nil {
				ddl, err = "-- "+err.Error()+"\n", nil
			}
		}
		glib.IdleAdd(func() {
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				t.spinner.Stop()
				t.where.SetText(err.Error())
				return
			}
			t.table = table
			t.showStructure(table)
			t.sql.SetText(ddl)
			t.showGo(table)
			t.filterCol.SetModel(gtk.NewStringList(t.columnNames()))
			why := t.locked()
			t.addRow.SetSensitive(!se.Conn.ReadOnly && table.Kind == database.KindTable)
			t.delRows.SetSensitive(why == "")
			if why != "" {
				t.say("Rows are not edited: %s", why)
			}
			t.readPage(0)
		})
	}()
}

// readPage reads the rows from offset on.
func (t *dbTab) readPage(offset int) {
	ctx := t.busy()
	se, q := t.se, t.query(offset)
	t.where.SetText("Reading…")
	go func() {
		page, err := se.Select(ctx, q)
		glib.IdleAdd(func() {
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				t.idle()
				t.where.SetText("Not read")
				t.say("%v", err)
				return
			}
			t.spinner.Stop()
			t.offset, t.more = page.Offset, page.More
			t.forget()
			t.pending.SetVisible(false)
			t.showPage(page)
			if t.applied != "" {
				t.say("%s", t.applied)
				t.applied = ""
			}
		})
	}()
}

// numeric says a declared type holds numbers, to put them against the
// right edge.
func numeric(declared string) bool {
	d := strings.ToLower(declared)
	for _, word := range []string{"int", "serial", "numeric", "decimal", "float", "double", "real", "money"} {
		if strings.Contains(d, word) {
			return true
		}
	}
	return false
}

// gridColumns is the headings of the page on screen.
func (t *dbTab) gridColumns() []gridColumn {
	declared, foreign := map[string]database.Column{}, map[string]bool{}
	if t.table != nil {
		for _, c := range t.table.Columns {
			declared[c.Name] = c
		}
		for _, fk := range t.table.ForeignKeys {
			for _, c := range fk.Columns {
				foreign[c] = true
			}
		}
	}
	columns := make([]gridColumn, len(t.rows.Columns))
	for i, c := range t.rows.Columns {
		title := c.Name
		switch {
		case declared[c.Name].Primary > 0:
			title += "  PK"
		case foreign[c.Name]:
			title += "  FK"
		}
		columns[i] = gridColumn{title: title, right: numeric(declared[c.Name].Type)}
	}
	return columns
}

func (t *dbTab) showPage(page *database.Page) {
	t.rows = page
	columns, rows := t.gridColumns(), t.gridRows()
	t.data.set(columns, rows)
	t.prev.SetSensitive(page.Offset > 0)
	t.next.SetSensitive(page.More)
	switch {
	case len(rows) == 0 && page.Offset == 0:
		t.where.SetText("No rows")
	case len(rows) == 0:
		t.where.SetText("No rows from " + strconv.Itoa(page.Offset+1) + " on")
	default:
		text := fmt.Sprintf("Rows %d to %d", page.Offset+1, page.Offset+len(rows))
		if page.More {
			text += ", and more"
		} else {
			text += fmt.Sprintf(" of %d", page.Offset+len(rows))
		}
		if t.table != nil && t.table.PrimaryKey() == nil && len(t.order) == 0 {
			text += "  ·  no primary key: the order is the server's"
		}
		t.where.SetText(text)
	}
}

func (t *dbTab) showStructure(table *database.Table) {
	text := func(values ...string) []gridCell {
		row := make([]gridCell, len(values))
		for i, v := range values {
			row[i] = gridCell{text: v}
		}
		return row
	}
	references := map[string]string{}
	for _, fk := range table.ForeignKeys {
		for i, c := range fk.Columns {
			to := fk.RefTable
			if i < len(fk.RefColumns) {
				to += "." + fk.RefColumns[i]
			}
			references[c] = to
		}
	}
	var rows [][]gridCell
	for i, c := range table.Columns {
		null, key, extra := "yes", "", ""
		if !c.Nullable {
			null = "no"
		}
		if c.Primary > 0 {
			key = "PK"
			if len(table.PrimaryKey()) > 1 {
				key += " " + strconv.Itoa(c.Primary)
			}
		}
		if to := references[c.Name]; to != "" {
			key = strings.TrimSpace(key + " FK → " + to)
		}
		if c.Auto {
			extra = "auto"
		}
		if c.Generated {
			extra = "generated"
		}
		row := text(strconv.Itoa(i+1), c.Name, c.Type, null, "", key, extra, c.Comment)
		if c.Default != nil {
			row[4].text = *c.Default
		} else {
			row[4] = gridCell{text: "", dim: true}
		}
		rows = append(rows, row)
	}
	t.structure.set([]gridColumn{{title: "#", right: true}, {title: "Column"}, {title: "Type"}, {title: "Null"}, {title: "Default"},
		{title: "Key"}, {title: "Extra"}, {title: "Comment", wide: true}}, rows)

	rows = nil
	for _, ix := range table.Indexes {
		kind := ""
		switch {
		case ix.Primary:
			kind = "primary"
		case ix.Unique:
			kind = "unique"
		}
		rows = append(rows, text(ix.Name, strings.Join(ix.Columns, ", "), kind, ix.Method))
	}
	t.indexes.set([]gridColumn{{title: "Index"}, {title: "Columns"}, {title: "Kind"}, {title: "Method", wide: true}}, rows)

	rows = nil
	for _, fk := range table.ForeignKeys {
		to := fk.RefTable
		if fk.RefSchema != "" && fk.RefSchema != table.Schema {
			to = fk.RefSchema + "." + to
		}
		if fk.RefDatabase != "" {
			to = fk.RefDatabase + "." + to
		}
		rows = append(rows, text(fk.Name, strings.Join(fk.Columns, ", "), to, strings.Join(fk.RefColumns, ", "), fk.OnUpdate, fk.OnDelete))
	}
	t.keys.set([]gridColumn{{title: "Foreign key"}, {title: "Columns"}, {title: "References"}, {title: "Their columns"},
		{title: "On update"}, {title: "On delete", wide: true}}, rows)

	rows = nil
	for _, c := range table.Constraints {
		rows = append(rows, text(c.Name, c.Kind, strings.Join(c.Columns, ", "), c.Definition))
	}
	t.constraints.set([]gridColumn{{title: "Constraint"}, {title: "Kind"}, {title: "Columns"}, {title: "Definition", wide: true}}, rows)

	rows = nil
	for _, g := range table.Triggers {
		rows = append(rows, text(g.Name, g.Timing, g.Event, g.Definition))
	}
	t.triggers.set([]gridColumn{{title: "Trigger"}, {title: "Timing"}, {title: "Event"}, {title: "Definition", wide: true}}, rows)

	// The headings say how many there are, so that an empty page is
	// known without opening it.
	for i, n := range []int{len(table.Columns), len(table.Indexes), len(table.ForeignKeys), len(table.Constraints), len(table.Triggers)} {
		names := []string{"Structure", "Indexes", "Foreign keys", "Constraints", "Triggers"}
		label := names[i]
		if i > 0 {
			label += " " + strconv.Itoa(n)
		}
		t.sections.SetTabLabelText(t.sections.NthPage(i+1), label)
	}
}

// current is the table in front, or nil.
func (p *dbPanel) current() *dbTab {
	if !p.built {
		return nil
	}
	n := p.notebook.CurrentPage()
	for _, t := range p.tabs {
		if n >= 0 && p.notebook.PageNum(t.page) == n {
			return t
		}
	}
	return nil
}

func (p *dbPanel) closeCurrent() {
	if t := p.current(); t != nil {
		p.closeTab(t)
	} else if c := p.currentConsole(); c != nil {
		p.closeConsole(c)
	}
}

func (p *dbPanel) closeTab(t *dbTab) {
	t.cancel()
	if n := p.notebook.PageNum(t.page); n >= 0 {
		p.notebook.RemovePage(n)
	}
	for i, other := range p.tabs {
		if other == t {
			p.tabs = append(p.tabs[:i], p.tabs[i+1:]...)
			break
		}
	}
	p.emptied()
}
