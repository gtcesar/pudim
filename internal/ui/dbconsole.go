package ui

import (
	"context"
	"fmt"
	"strings"
	"time"

	gtksource "github.com/diamondburned/gotk4-sourceview/pkg/gtksource/v5"
	coreglib "github.com/diamondburned/gotk4/pkg/core/glib"
	"github.com/diamondburned/gotk4/pkg/gdk/v4"
	"github.com/diamondburned/gotk4/pkg/gio/v2"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
	"github.com/diamondburned/gotk4/pkg/pango"

	"github.com/gtcesar/pudim/internal/database"
)

// dbConsoleRows is how many rows of an answer the console shows. The
// rest stays on the server: a console is for looking, and a table is
// opened in its own tab to page through.
const dbConsoleRows = 1000

// dbConsole is a tab to type SQL in: an editor, what the last statement
// answered, and a line for every statement that ran. It keeps one
// connection of its own (database.Console), so that a transaction, the
// database in use or a variable set by one statement is there for the
// next.
type dbConsole struct {
	p    *dbPanel
	conn string
	se   *database.Session
	// console is opened by the first statement, and again after the
	// database is changed.
	console  *database.Console
	database string

	page *gtk.Box
	tab  *gtk.Box
	mark *gtk.Label // a dot on the tab while a transaction is open

	buf      *gtksource.Buffer
	view     *gtksource.View
	grid     *dataGrid
	messages *gtk.TextBuffer
	results  *gtk.Notebook
	status   *gtk.Label
	spinner  *gtk.Spinner

	runBtn, allBtn, stopBtn, commitBtn, rollbackBtn *gtk.Button
	exportBtn                                       *gtk.Button
	// lastRows is the last statement that answered with rows and that
	// reads only: what Export runs again.
	lastRows string
	auto     *gtk.CheckButton
	dbPick   *gtk.DropDown
	dbNames  []string

	// stop ends what is running; nil when nothing is.
	stop context.CancelFunc
	inTx bool
	// last is what the last run answered, one per statement.
	last []dbAnswer
	// picking is set while the list of databases is filled, which is
	// not somebody choosing one.
	picking bool
}

// dbAnswer is a statement and what came of it.
type dbAnswer struct {
	sql string
	res *database.Result
	err error
}

// withSession calls then with a connection's session, connecting first
// if it is not connected.
func (p *dbPanel) withSession(n *dbNode, then func(*database.Session)) {
	if se := p.sessions[n.conn]; se != nil {
		then(se)
		return
	}
	p.status.SetText(n.label + ": connecting…")
	go func() {
		se, err := p.store.Connect(context.Background(), n.conn)
		glib.IdleAdd(func() {
			if err != nil {
				p.status.SetText(n.label + ": " + err.Error())
				return
			}
			if old := p.sessions[n.conn]; old != nil {
				// Somebody else connected meanwhile: theirs stays.
				go se.Close()
				se = old
			} else {
				p.sessions[n.conn] = se
				n.tint = envTint(se.Conn.Environment)
				p.relabel(n)
				p.status.SetText(n.label + ": connected" + readOnlyNote(se))
			}
			then(se)
		})
	}()
}

// openConsole opens a SQL console on the selected connection, in the
// database the selected row is in.
func (p *dbPanel) openConsole() {
	sel := p.selected()
	n := connectionOf(sel)
	if n == nil {
		p.status.SetText("Select a connection to open a console on.")
		return
	}
	db := sel.database
	p.withSession(n, func(se *database.Session) { p.newConsole(se, n.conn, db, "") })
}

func (p *dbPanel) newConsole(se *database.Session, conn, db, text string) *dbConsole {
	c := &dbConsole{p: p, conn: conn, se: se, database: db}
	c.build()
	c.buf.SetText(text)
	p.consoles = append(p.consoles, c)
	i := p.notebook.AppendPage(c.page, c.tab)
	p.notebook.SetTabReorderable(c.page, true)
	p.notebook.SetCurrentPage(i)
	p.notebook.SetVisible(true)
	p.pages.SetVisibleChildName("tabs")
	c.view.GrabFocus()
	c.readDatabases()
	return c
}

func (c *dbConsole) build() {
	p, se := c.p, c.se
	c.buf = gtksource.NewBuffer(nil)
	c.buf.SetLanguage(gtksource.LanguageManagerGetDefault().Language("sql"))
	if scheme := gtksource.StyleSchemeManagerGetDefault().Scheme(p.w.theme); scheme != nil {
		c.buf.SetStyleScheme(scheme)
	}
	c.view = gtksource.NewViewWithBuffer(c.buf)
	c.view.SetMonospace(true)
	c.view.SetShowLineNumbers(true)
	c.view.SetAutoIndent(true)
	c.view.SetTabWidth(4)
	c.view.SetLeftMargin(6)
	c.view.SetTopMargin(4)
	c.view.Completion().AddProvider(newSQLProvider(c).iface())
	keys := gtk.NewEventControllerKey()
	keys.SetPropagationPhase(gtk.PhaseCapture)
	keys.ConnectKeyPressed(func(keyval, _ uint, state gdk.ModifierType) bool {
		if (keyval == gdk.KEY_Return || keyval == gdk.KEY_KP_Enter) && state&(gdk.ControlMask|gdk.MetaMask) != 0 {
			c.run(state&gdk.ShiftMask != 0)
			return true
		}
		return false
	})
	c.view.AddController(keys)
	editor := gtk.NewScrolledWindow()
	editor.SetChild(c.view)
	editor.SetVExpand(true)

	bar := gtk.NewBox(gtk.OrientationHorizontal, 6)
	bar.AddCSSClass("pudim-db-bar")
	bar.Append(newIcon("terminal", 16, "blue"))
	name := gtk.NewLabel(se.Conn.Label())
	name.AddCSSClass("heading")
	bar.Append(name)
	c.dbPick = gtk.NewDropDownFromStrings(nil)
	c.dbPick.SetTooltipText("The database names without one are looked for in")
	c.dbPick.SetVisible(false)
	c.dbPick.NotifyProperty("selected", func() {
		if i := int(c.dbPick.Selected()); !c.picking && i >= 0 && i < len(c.dbNames) {
			c.useDatabase(c.dbNames[i])
		}
	})
	bar.Append(c.dbPick)
	c.runBtn = textButton("play", "green", "Run", shortcut("Run the selection, or the statement the cursor is in (⌘↵)"), func() { c.run(false) })
	c.allBtn = textButton("skip-forward", "", "Run all", shortcut("Run every statement, in order, stopping at the first that fails (⇧⌘↵)"), func() { c.run(true) })
	c.stopBtn = textButton("square", "red", "Stop", "Stop what is running", func() {
		if c.stop != nil {
			c.stop()
		}
	})
	c.stopBtn.SetSensitive(false)
	bar.Append(c.runBtn)
	bar.Append(c.allBtn)
	bar.Append(c.stopBtn)
	bar.Append(gtk.NewSeparator(gtk.OrientationVertical))
	c.auto = gtk.NewCheckButtonWithLabel("Auto-commit")
	c.auto.SetActive(true)
	c.auto.SetTooltipText("On: every statement is kept as it runs. Off: statements run in a transaction that stays open until Commit or Rollback.")
	c.auto.ConnectToggled(func() {
		if c.auto.Active() && c.inTx {
			c.say("A transaction is open: commit it or roll it back first")
			c.auto.SetActive(false)
		}
	})
	c.commitBtn = gtk.NewButtonWithLabel("Commit")
	c.commitBtn.ConnectClicked(func() { c.endTx(true) })
	c.rollbackBtn = gtk.NewButtonWithLabel("Rollback")
	c.rollbackBtn.ConnectClicked(func() { c.endTx(false) })
	bar.Append(c.auto)
	bar.Append(c.commitBtn)
	bar.Append(c.rollbackBtn)
	spacer := gtk.NewBox(gtk.OrientationHorizontal, 0)
	spacer.SetHExpand(true)
	bar.Append(spacer)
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
	c.spinner = gtk.NewSpinner()
	bar.Append(c.spinner)
	c.exportBtn = iconButton("download", "Export what the last query answers to a file, all of it: the query runs again, outside an open transaction. "+
		"The file's name chooses the format: .csv, .json, .jsonl or .sql", func() {
		p.saveAs("Export the result", "result.csv", c.exportFile)
	})
	c.exportBtn.SetHasFrame(false)
	c.exportBtn.SetSensitive(false)
	bar.Append(c.exportBtn)
	bar.Append(c.historyButton())

	copyText := func(s string) { p.w.win.Clipboard().SetText(s) }
	c.grid = newDataGrid(copyText)
	messages := gtk.NewTextView()
	messages.SetEditable(false)
	messages.SetMonospace(true)
	messages.SetLeftMargin(8)
	messages.SetTopMargin(4)
	messages.SetWrapMode(gtk.WrapWordChar)
	c.messages = messages.Buffer()
	scroll := gtk.NewScrolledWindow()
	scroll.SetChild(messages)
	c.results = gtk.NewNotebook()
	c.results.SetShowBorder(false)
	c.results.SetVExpand(true)
	c.results.AppendPage(c.grid.widget, gtk.NewLabel("Result"))
	c.results.AppendPage(scroll, gtk.NewLabel("Messages"))
	c.status = gtk.NewLabel(shortcut("⌘↵ runs the statement the cursor is in. Ctrl+Space completes."))
	c.status.AddCSSClass("dim-label")
	c.status.SetXAlign(0)
	c.status.SetEllipsize(pango.EllipsizeEnd)
	c.status.SetSelectable(true)
	foot := gtk.NewBox(gtk.OrientationHorizontal, 6)
	foot.AddCSSClass("pudim-db-pager")
	foot.Append(c.status)
	lower := gtk.NewBox(gtk.OrientationVertical, 0)
	lower.Append(c.results)
	lower.Append(gtk.NewSeparator(gtk.OrientationHorizontal))
	lower.Append(foot)

	split := gtk.NewPaned(gtk.OrientationVertical)
	split.SetStartChild(editor)
	split.SetEndChild(lower)
	split.SetResizeStartChild(true)
	split.SetResizeEndChild(true)
	split.SetPosition(190)
	split.SetVExpand(true)

	c.page = gtk.NewBox(gtk.OrientationVertical, 0)
	c.page.Append(bar)
	c.page.Append(gtk.NewSeparator(gtk.OrientationHorizontal))
	c.page.Append(split)

	title := gtk.NewLabel("SQL · " + se.Conn.Label())
	title.SetEllipsize(pango.EllipsizeMiddle)
	title.SetMaxWidthChars(24)
	title.SetWidthChars(min(len([]rune(title.Text())), 24))
	c.mark = gtk.NewLabel("")
	c.mark.SetTooltipText("A transaction is open")
	closeBtn := gtk.NewButton()
	closeBtn.SetChild(newIcon("x", 12, "dim"))
	closeBtn.SetHasFrame(false)
	closeBtn.SetTooltipText(shortcut("Close (⌘W)"))
	closeBtn.ConnectClicked(func() { p.closeConsole(c) })
	c.tab = gtk.NewBox(gtk.OrientationHorizontal, 6)
	c.tab.Append(newIcon("terminal", 14, envTint(se.Conn.Environment)))
	c.tab.Append(title)
	c.tab.Append(c.mark)
	c.tab.Append(closeBtn)
	c.showTx()
}

func (c *dbConsole) say(format string, a ...any) {
	text := fmt.Sprintf(format, a...)
	c.status.SetText(text)
	c.status.SetTooltipText(text)
}

// showTx shows whether a transaction is open.
func (c *dbConsole) showTx() {
	c.commitBtn.SetSensitive(c.inTx && c.stop == nil)
	c.rollbackBtn.SetSensitive(c.inTx && c.stop == nil)
	if c.inTx {
		c.mark.SetText("●")
	} else {
		c.mark.SetText("")
	}
}

// readDatabases fills the list of databases to work in.
func (c *dbConsole) readDatabases() {
	se := c.se
	go func() {
		names, err := se.Databases(context.Background())
		current, _, _ := se.Current(context.Background())
		glib.IdleAdd(func() {
			if err != nil || len(names) < 2 {
				return
			}
			if c.database == "" {
				c.database = current
			}
			c.picking = true
			c.dbNames = names
			c.dbPick.SetModel(gtk.NewStringList(names))
			for i, n := range names {
				if n == c.database {
					c.dbPick.SetSelected(uint(i))
				}
			}
			c.dbPick.SetVisible(true)
			c.picking = false
		})
	}()
}

// useDatabase moves the console to another database: its connection is
// given up and the next statement opens one there.
func (c *dbConsole) useDatabase(name string) {
	if name == c.database {
		return
	}
	if c.stop != nil || c.inTx {
		c.say("Not while a statement runs or a transaction is open")
		c.picking = true
		for i, n := range c.dbNames {
			if n == c.database {
				c.dbPick.SetSelected(uint(i))
			}
		}
		c.picking = false
		return
	}
	c.database = name
	if old := c.console; old != nil {
		c.console = nil
		go old.Close()
	}
	c.say("Now in %s", name)
}

// cursor is where the insertion point is, in bytes.
func (c *dbConsole) cursor() (text string, offset int) {
	start, end := c.buf.Bounds()
	at := c.buf.IterAtMark(c.buf.GetInsert())
	return c.buf.Text(start, end, false), len(c.buf.Text(start, at, false))
}

// chosen is the statements to run: those of the selection if there is
// one, every one of the script if all, and otherwise the one the
// cursor is in or right after.
func (c *dbConsole) chosen(all bool) []database.Statement {
	driver := c.se.Conn.Driver
	if start, end, ok := c.buf.SelectionBounds(); ok {
		return database.Split(c.buf.Text(start, end, false), driver)
	}
	text, at := c.cursor()
	stmts := database.Split(text, driver)
	if all || len(stmts) == 0 {
		return stmts
	}
	pick := stmts[0]
	for _, s := range stmts {
		if s.Start <= at {
			pick = s
		}
	}
	return []database.Statement{pick}
}

// run runs the chosen statements, after asking about those that
// deserve it. The questions are a courtesy to whoever is typing: what
// may run at all is the server's to say.
func (c *dbConsole) run(all bool) {
	if c.stop != nil {
		c.say("A statement is still running: stop it first")
		return
	}
	stmts := c.chosen(all)
	if len(stmts) == 0 {
		c.say("There is no statement to run")
		return
	}
	driver := c.se.Conn.Driver
	production := c.se.Conn.Environment == database.Production
	var reasons []string
	changes := false
	for _, s := range stmts {
		if why := database.Risky(s.Text, driver); why != "" {
			reasons = append(reasons, firstLine(s.Text)+"\n    "+why)
		}
		changes = changes || database.Changes(s.Text, driver)
	}
	win := &c.p.w.win.Window
	switch {
	case len(reasons) > 0 && production:
		choose(win, "Run this on PRODUCTION?", strings.Join(reasons, "\n"), []string{"Cancel", "Continue…"}, func(choice int) {
			if choice != 1 {
				return
			}
			prompt(win, "Type "+c.conn+" to run it on production", "", "Run", func(text string) {
				if text != c.conn {
					c.say("Nothing ran: that is not the connection's name")
					return
				}
				c.execute(stmts)
			})
		})
	case len(reasons) > 0:
		choose(win, "Run this?", strings.Join(reasons, "\n"), []string{"Cancel", "Run"}, func(choice int) {
			if choice == 1 {
				c.execute(stmts)
			}
		})
	case changes && production:
		choose(win, "Change PRODUCTION?", plural(len(stmts), "statement")+" on "+c.se.Conn.Label()+", and at least one changes something.",
			[]string{"Cancel", "Run"}, func(choice int) {
				if choice == 1 {
					c.execute(stmts)
				}
			})
	default:
		c.execute(stmts)
	}
}

// firstLine is the beginning of a statement, for a list.
func firstLine(stmt string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(stmt), "\n")
	if r := []rune(line); len(r) > 70 {
		line = string(r[:70]) + "…"
	}
	return line
}

// execute runs statements one after another on the console's
// connection, stopping at the first that fails.
func (c *dbConsole) execute(stmts []database.Statement) {
	ctx, cancel := context.WithCancel(context.Background())
	c.stop = cancel
	c.spinner.Start()
	c.runBtn.SetSensitive(false)
	c.allBtn.SetSensitive(false)
	c.stopBtn.SetSensitive(true)
	c.showTx()
	c.say("Running…")
	se, console, db, auto := c.se, c.console, c.database, c.auto.Active()
	store := c.p.store
	go func() {
		var answers []dbAnswer
		var fatal error
		if console == nil {
			console, fatal = se.Console(ctx, db)
		}
		if fatal == nil && !auto && !console.InTx() {
			fatal = console.Begin(ctx)
		}
		for i := 0; fatal == nil && i < len(stmts); i++ {
			res, err := console.Run(ctx, stmts[i].Text, dbConsoleRows)
			answers = append(answers, dbAnswer{stmts[i].Text, res, err})
			entry := database.HistoryEntry{SQL: stmts[i].Text}
			if err != nil {
				entry.Error = err.Error()
			} else {
				entry.ElapsedMS = res.ElapsedMS
			}
			store.Remember(&se.Conn, entry)
			if err != nil {
				break
			}
		}
		inTx := console != nil && console.InTx()
		stopped := ctx.Err() != nil
		glib.IdleAdd(func() {
			cancel()
			c.stop = nil
			c.console, c.inTx = console, inTx
			c.spinner.Stop()
			c.runBtn.SetSensitive(true)
			c.allBtn.SetSensitive(true)
			c.stopBtn.SetSensitive(false)
			c.showTx()
			c.show(answers, len(stmts), fatal, stopped)
		})
	}()
}

// show puts what ran on the page: the last answer with rows in the
// grid, and a line for every statement in the messages.
func (c *dbConsole) show(answers []dbAnswer, asked int, fatal error, stopped bool) {
	c.last = answers
	var lines []string
	var rows *database.Result
	var failed error
	structure, lost, renewed := false, false, false
	for _, a := range answers {
		head := firstLine(a.sql)
		if a.err != nil {
			failed = a.err
			lines = append(lines, "✗ "+head+"\n    "+a.err.Error())
			continue
		}
		what := ""
		switch {
		case a.res.Columns != nil:
			rows = a.res
			what = plural(len(a.res.Rows), "row")
			if a.res.More {
				what = fmt.Sprintf("the first %d rows", len(a.res.Rows))
			}
		case a.res.Affected >= 0:
			what = plural(int(a.res.Affected), "row") + " affected"
		default:
			what = "done"
		}
		lost = lost || a.res.Reconnected
		renewed = renewed || a.res.Renewed
		lines = append(lines, fmt.Sprintf("✓ %s\n    %s · %s", head, what, took(a.res.ElapsedMS)))
		if w := strings.ToUpper(strings.Fields(a.sql + " x")[0]); w == "CREATE" || w == "ALTER" || w == "DROP" || w == "RENAME" {
			structure = true
		}
	}
	if fatal != nil {
		failed = fatal
		lines = append(lines, "✗ "+fatal.Error())
	}
	if n := asked - len(answers); n > 0 && fatal == nil {
		lines = append(lines, fmt.Sprintf("%s not run", plural(n, "statement")))
	}
	if lost {
		lines = append(lines, "The connection had been lost and was opened again: a transaction that was open is gone.")
	}
	if renewed {
		lines = append(lines, "The rest of that answer was not waited for: the console is on a new connection, and what the session had set (variables, temporary tables) is gone. Add a LIMIT, or export the query to have all of it.")
	}
	if structure {
		// What the tree and the completion know may be old now.
		c.se.Refresh()
		lines = append(lines, "A structure changed: refresh the tree (F5) to see it.")
	}
	c.messages.SetText(strings.Join(lines, "\n"))

	if rows != nil {
		// Only a statement that reads is run a second time.
		c.lastRows = ""
		if !database.Changes(rows.SQL, c.se.Conn.Driver) {
			c.lastRows = rows.SQL
		}
		c.exportBtn.SetSensitive(c.lastRows != "")
		columns := make([]gridColumn, len(rows.Columns))
		for i, col := range rows.Columns {
			columns[i] = gridColumn{title: col.Name, right: numeric(col.Type)}
		}
		grid := make([][]gridCell, len(rows.Rows))
		for i, r := range rows.Rows {
			row := make([]gridCell, len(r))
			for j, cell := range r {
				row[j] = gridCell{text: cell.Text, null: cell.Null, dim: cell.Binary}
				if cell.Cut {
					row[j].text += "…"
				}
			}
			grid[i] = row
		}
		c.grid.set(columns, grid)
	}
	switch {
	case failed != nil && stopped:
		c.say("Stopped")
		c.results.SetCurrentPage(1)
	case failed != nil:
		c.say("%v", failed)
		c.results.SetCurrentPage(1)
	case rows != nil:
		text := plural(len(rows.Rows), "row")
		if rows.More {
			text = fmt.Sprintf("The first %d rows; there are more", len(rows.Rows))
		}
		c.say("%s · %s%s", text, took(rows.ElapsedMS), c.txNote())
		c.results.SetCurrentPage(0)
	default:
		c.say("%s ran%s", plural(len(answers), "statement"), c.txNote())
		c.results.SetCurrentPage(1)
	}
}

// took writes how long a statement took.
func took(ms int64) string {
	if ms < 1000 {
		return fmt.Sprintf("%d ms", ms)
	}
	return fmt.Sprintf("%.1f s", float64(ms)/1000)
}

func (c *dbConsole) txNote() string {
	if c.inTx {
		return " · in a transaction: Commit keeps it, Rollback undoes it"
	}
	return ""
}

// endTx commits or rolls back the open transaction.
func (c *dbConsole) endTx(commit bool) {
	console := c.console
	if console == nil || !c.inTx || c.stop != nil {
		return
	}
	go func() {
		var err error
		if commit {
			err = console.Commit()
		} else {
			err = console.Rollback()
		}
		glib.IdleAdd(func() {
			c.inTx = console.InTx()
			c.showTx()
			switch {
			case err != nil:
				c.say("%v", err)
			case commit:
				c.say("Committed")
			default:
				c.say("Rolled back")
			}
		})
	}()
}

// historyButton is a button whose menu lists what was run on this
// connection; choosing one writes it at the cursor.
func (c *dbConsole) historyButton() *gtk.MenuButton {
	pop := gtk.NewPopover()
	pop.ConnectShow(func() {
		list := gtk.NewListBox()
		list.SetSelectionMode(gtk.SelectionNone)
		entries := c.p.store.History(&c.se.Conn)
		for _, e := range entries {
			line := gtk.NewLabel(firstLine(e.SQL))
			line.SetXAlign(0)
			line.SetEllipsize(pango.EllipsizeEnd)
			line.SetMaxWidthChars(60)
			line.AddCSSClass("monospace")
			when := e.At.Local().Format("2 Jan 15:04")
			if e.Error != "" {
				when += " · failed"
			}
			detail := gtk.NewLabel(when)
			detail.SetXAlign(0)
			detail.AddCSSClass("dim-label")
			detail.AddCSSClass("caption")
			row := gtk.NewBox(gtk.OrientationVertical, 0)
			row.SetTooltipText(e.SQL)
			row.Append(line)
			row.Append(detail)
			list.Append(row)
		}
		list.ConnectRowActivated(func(row *gtk.ListBoxRow) {
			if i := row.Index(); i >= 0 && i < len(entries) {
				c.insert(entries[i].SQL)
			}
			pop.Popdown()
		})
		if len(entries) == 0 {
			empty := gtk.NewLabel("Nothing was run on this connection yet.")
			empty.AddCSSClass("dim-label")
			pop.SetChild(empty)
			return
		}
		clear := gtk.NewButtonWithLabel("Forget all of it")
		clear.SetHasFrame(false)
		clear.ConnectClicked(func() {
			c.p.store.ForgetHistory(&c.se.Conn)
			pop.Popdown()
		})
		scroll := gtk.NewScrolledWindow()
		scroll.SetPolicy(gtk.PolicyNever, gtk.PolicyAutomatic)
		scroll.SetPropagateNaturalHeight(true)
		scroll.SetMaxContentHeight(380)
		scroll.SetChild(list)
		box := gtk.NewBox(gtk.OrientationVertical, 4)
		box.Append(scroll)
		box.Append(clear)
		pop.SetChild(box)
	})
	b := gtk.NewMenuButton()
	b.SetChild(newIcon("history", 16, ""))
	b.SetTooltipText("What was run on this connection")
	b.SetHasFrame(false)
	b.SetPopover(pop)
	return b
}

// insert writes a statement at the cursor, on a line of its own.
func (c *dbConsole) insert(sql string) {
	at := c.buf.IterAtMark(c.buf.GetInsert())
	if !at.StartsLine() {
		sql = "\n" + sql
	}
	c.buf.BeginUserAction()
	c.buf.Insert(at, sql+"\n")
	c.buf.EndUserAction()
	c.view.GrabFocus()
}

// closeConsole closes a console's tab. A transaction left open is
// undone, after asking.
func (p *dbPanel) closeConsole(c *dbConsole) {
	if c.inTx && !c.closing() {
		return
	}
	if c.stop != nil {
		c.stop()
	}
	if old := c.console; old != nil {
		c.console = nil
		go old.Close()
	}
	if n := p.notebook.PageNum(c.page); n >= 0 {
		p.notebook.RemovePage(n)
	}
	for i, other := range p.consoles {
		if other == c {
			p.consoles = append(p.consoles[:i], p.consoles[i+1:]...)
			break
		}
	}
	p.emptied()
}

// closing asks before a console with a transaction open is closed, and
// answers whether to close now. The question closes it itself when the
// answer is yes.
func (c *dbConsole) closing() bool {
	choose(&c.p.w.win.Window, "Close with a transaction open?", "What it did and was not committed is undone.",
		[]string{"Cancel", "Roll back and close"}, func(choice int) {
			if choice == 1 {
				c.inTx = false
				c.p.closeConsole(c)
			}
		})
	return false
}

// emptied shows the hint again when the last tab is gone.
func (p *dbPanel) emptied() {
	if len(p.tabs)+len(p.consoles) == 0 {
		p.notebook.SetVisible(false)
		p.pages.SetVisibleChildName("empty")
	}
}

// currentConsole is the console in front, or nil.
func (p *dbPanel) currentConsole() *dbConsole {
	if !p.built {
		return nil
	}
	n := p.notebook.CurrentPage()
	for _, c := range p.consoles {
		if n >= 0 && p.notebook.PageNum(c.page) == n {
			return c
		}
	}
	return nil
}

// sqlProposal is one suggestion in the completion list.
type sqlProposal struct {
	coreglib.Object
	text string
}

var sqlProposalType = coreglib.RegisterSubclass[*sqlProposal](
	coreglib.WithOverrides(func(p *sqlProposal) gtksource.CompletionProposalOverrides {
		return gtksource.CompletionProposalOverrides{
			TypedText: func() string { return p.text },
		}
	}),
)

// sqlProvider completes names and SQL's words in a console, from what
// the session knows of the catalogue.
//
// Known limitation, shared with the Go editor's: the binding offers
// only the synchronous call, so the first completion in a schema waits
// for the server, for at most sqlCompleteWait. After that the answer
// comes from what was read.
type sqlProvider struct {
	coreglib.Object
	c     *dbConsole
	items map[uintptr]database.Suggestion
}

const sqlCompleteWait = 600 * time.Millisecond

var sqlProviderType = coreglib.RegisterSubclass[*sqlProvider](
	coreglib.WithOverrides(func(p *sqlProvider) gtksource.CompletionProviderOverrides {
		return gtksource.CompletionProviderOverrides{
			Title:     func() string { return "SQL" },
			Priority:  func(*gtksource.CompletionContext) int { return 100 },
			IsTrigger: func(_ *gtk.TextIter, ch uint32) bool { return ch == '.' },
			Populate:  p.populate,
			Refilter: func(ctx *gtksource.CompletionContext, _ gio.ListModeller) {
				if model, err := p.populate(ctx); err == nil {
					ctx.SetProposalsForProvider(p.iface(), model)
				}
			},
			Display:  p.display,
			Activate: p.activate,
		}
	}),
)

func (p *sqlProvider) iface() *gtksource.CompletionProvider {
	return &gtksource.CompletionProvider{Object: &p.Object}
}

func newSQLProvider(c *dbConsole) *sqlProvider {
	p := sqlProviderType.New()
	p.c = c
	return p
}

// suggest is what completes the script at the cursor.
func (c *dbConsole) suggest() (int, []database.Suggestion) {
	text, at := c.cursor()
	ctx, cancel := context.WithTimeout(context.Background(), sqlCompleteWait)
	defer cancel()
	return c.se.Suggest(ctx, c.database, "", text, at)
}

func (p *sqlProvider) populate(*gtksource.CompletionContext) (*gio.ListModel, error) {
	store := gio.NewListStore(sqlProposalType.Type())
	_, list := p.c.suggest()
	p.items = make(map[uintptr]database.Suggestion, len(list))
	for _, s := range list {
		prop := sqlProposalType.New()
		prop.text = s.Text
		p.items[prop.Native()] = s
		store.Append(&prop.Object)
	}
	return &store.ListModel, nil
}

func (p *sqlProvider) display(_ *gtksource.CompletionContext, cp gtksource.CompletionProposaller, cell *gtksource.CompletionCell) {
	item, ok := p.items[coreglib.BaseObject(cp).Native()]
	if !ok {
		return
	}
	switch cell.Column() {
	case gtksource.SourceCompletionColumnTypedText:
		cell.SetText(item.Text)
	case gtksource.SourceCompletionColumnComment:
		detail := item.Kind
		if item.Detail != "" {
			detail += " · " + item.Detail
		}
		cell.SetText(detail)
	}
}

func (p *sqlProvider) activate(sctx *gtksource.CompletionContext, cp gtksource.CompletionProposaller) {
	item, ok := p.items[coreglib.BaseObject(cp).Native()]
	if !ok {
		return
	}
	buf := sctx.Buffer()
	buf.BeginUserAction()
	if begin, end, ok := sctx.Bounds(); ok {
		buf.Delete(begin, end)
		buf.Insert(begin, item.Text)
	} else {
		buf.InsertAtCursor(item.Text)
	}
	buf.EndUserAction()
}
