package ui

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	gtksource "github.com/diamondburned/gotk4-sourceview/pkg/gtksource/v5"
	coreglib "github.com/diamondburned/gotk4/pkg/core/glib"
	"github.com/diamondburned/gotk4/pkg/gdk/v4"
	"github.com/diamondburned/gotk4/pkg/gio/v2"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
	"github.com/diamondburned/gotk4/pkg/pango"

	"github.com/gtcesar/pudim/internal/database"
)

// dbPanel is the database client in the window: a sidebar page with the
// connections and what their servers hold, and in the centre the tables
// that are open. It shows and triggers; internal/database does the work.
//
// Nothing is built until the page is first shown, and nothing is asked
// of a server until its row is opened: a connection connects when it is
// expanded, a database lists its tables when it is, a table reads its
// columns when it is. Every question runs off the main thread.
type dbPanel struct {
	w      *window
	store  *database.Store
	widget *gtk.Box // the sidebar page
	centre *gtk.Box // what the middle of the window shows
	built  bool

	// The tree. A row of the model is the id of a node; nodes are kept
	// here because the model's items carry text only.
	nodes     map[string]*dbNode
	nextID    int
	roots     *gtk.StringList
	model     *gtk.TreeListModel
	selection *gtk.SingleSelection
	view      *gtk.ListView
	// hooks are the handlers on the rows now bound, to take off again.
	hooks  map[uintptr]dbHook
	search *gtk.SearchEntry
	status *gtk.Label

	// sessions are the open connections, by connection id.
	sessions map[string]*database.Session

	tabs     []*dbTab
	consoles []*dbConsole
	notebook *gtk.Notebook
	pages    *gtk.Stack // "empty" or "tabs"
}

type dbHook struct {
	row    *gtk.TreeListRow
	handle coreglib.SignalHandle
}

// Kinds of node. A group is a heading: Tables, Columns, Indexes.
const (
	dbConnection = "connection"
	dbDatabase   = "database"
	dbSchema     = "schema"
	dbGroup      = "group"
	dbTable      = "table"
	dbLeaf       = "leaf"
	// dbNote is a line that says something: loading, nothing here, an
	// error.
	dbNote = "note"
)

// dbNode is one row of the tree.
type dbNode struct {
	id    string
	kind  string
	label string
	// detail is said after the label, quieter: a type, a count.
	detail     string
	icon, tint string

	conn             string // the connection's id
	database, schema string
	name             string // of a table, or what a group holds
	view             bool   // a table node that is a view

	parent   *dbNode
	children []*dbNode
	// list is the children as the model sees them; nil for a row that
	// never has any.
	list *gtk.StringList
	// load reads the children; nil when they were given with the node.
	load            func(ctx context.Context) ([]*dbNode, error)
	loaded, loading bool
}

func newDBPanel(w *window) *dbPanel {
	p := &dbPanel{w: w, nodes: map[string]*dbNode{}, hooks: map[uintptr]dbHook{}, sessions: map[string]*database.Session{}}
	p.widget = gtk.NewBox(gtk.OrientationVertical, 4)
	p.centre = gtk.NewBox(gtk.OrientationVertical, 0)
	return p
}

// shown is called when the sidebar page becomes visible.
func (p *dbPanel) shown() {
	if !p.built {
		p.build()
		p.reload()
	}
}

func (p *dbPanel) build() {
	p.built = true
	if p.store == nil {
		// Asking the credential store whether it is there runs a
		// program on macOS; it waits for the page to be wanted.
		p.store = database.Open(p.w.root, database.DefaultSecrets())
	}

	bar := gtk.NewBox(gtk.OrientationHorizontal, 0)
	tool := func(icon, tip string, run func()) {
		b := iconButton(icon, tip, run)
		b.SetHasFrame(false)
		bar.Append(b)
	}
	tool("plus", "New connection…", func() { p.edit(nil) })
	tool("pencil", "Edit the selected connection…", p.editSelected)
	tool("copy", "Duplicate the selected connection", p.duplicateSelected)
	tool("trash-2", "Delete the selected connection", p.deleteSelected)
	tool("plug", "Connect, or disconnect, the selected connection", p.toggleSelected)
	tool("terminal", "Open a SQL console on the selected connection", p.openConsole)
	tool("refresh-cw", "Read again what the selected row holds (F5)", p.refreshSelected)
	tool("download", "Connections the project's .env describes…", p.importEnv)

	p.search = gtk.NewSearchEntry()
	p.search.SetPlaceholderText("Find in what is open")
	p.search.SetTooltipText("Finds a table, a column or anything else by name among the rows already read. Enter goes to the next.")
	p.search.ConnectActivate(func() { p.find(p.search.Text(), true) })
	p.search.ConnectSearchChanged(func() { p.find(p.search.Text(), false) })

	p.roots = gtk.NewStringList(nil)
	p.model = gtk.NewTreeListModel(p.roots, false, false, func(item *coreglib.Object) *gio.ListModel {
		// This is asked of every row that comes on screen, to know
		// whether it opens, and its answer may be thrown away: it must
		// cost nothing. The reading happens when the row is expanded.
		n := p.nodes[item.Cast().(*gtk.StringObject).String()]
		if n == nil || n.list == nil {
			return nil
		}
		return &n.list.ListModel
	})

	factory := gtk.NewSignalListItemFactory()
	factory.ConnectSetup(func(obj *coreglib.Object) {
		row := gtk.NewBox(gtk.OrientationHorizontal, 6)
		img := gtk.NewImage()
		img.SetPixelSize(15)
		row.Append(img)
		label := gtk.NewLabel("")
		label.SetXAlign(0)
		row.Append(label)
		detail := gtk.NewLabel("")
		detail.SetXAlign(0)
		detail.SetEllipsize(pango.EllipsizeEnd)
		detail.AddCSSClass("dim-label")
		detail.AddCSSClass("caption")
		row.Append(detail)
		expander := gtk.NewTreeExpander()
		expander.SetChild(row)
		item := obj.Cast().(*gtk.ListItem)
		item.SetChild(expander)
		click := gtk.NewGestureClick()
		click.SetButton(gdk.BUTTON_SECONDARY)
		click.ConnectPressed(func(_ int, x, y float64) {
			p.selection.SetSelected(item.Position())
			p.menu(expander, x, y)
		})
		expander.AddController(click)
	})
	factory.ConnectBind(func(obj *coreglib.Object) {
		item := obj.Cast().(*gtk.ListItem)
		treeRow := item.Item().Cast().(*gtk.TreeListRow)
		n := p.nodes[treeRow.Item().Cast().(*gtk.StringObject).String()]
		expander := item.Child().(*gtk.TreeExpander)
		expander.SetListRow(treeRow)
		if n == nil {
			return
		}
		row := expander.Child().(*gtk.Box)
		setIcon(row.FirstChild().(*gtk.Image), n.icon, n.tint)
		label := row.FirstChild().(*gtk.Image).NextSibling().(*gtk.Label)
		label.SetText(n.label)
		if n.kind == dbNote {
			label.AddCSSClass("dim-label")
		} else {
			label.RemoveCSSClass("dim-label")
		}
		row.LastChild().(*gtk.Label).SetText(n.detail)
		// Opening the row is what reads its children.
		handle := treeRow.NotifyProperty("expanded", func() {
			if treeRow.Expanded() {
				p.expand(n)
			}
		})
		p.hooks[item.Native()] = dbHook{treeRow, handle}
		if treeRow.Expanded() {
			p.expand(n)
		}
	})
	factory.ConnectUnbind(func(obj *coreglib.Object) {
		id := obj.Cast().(*gtk.ListItem).Native()
		if h, ok := p.hooks[id]; ok {
			h.row.HandlerDisconnect(h.handle)
			delete(p.hooks, id)
		}
	})

	p.selection = gtk.NewSingleSelection(p.model)
	p.selection.SetAutoselect(false)
	p.selection.ConnectSelectionChanged(func(uint, uint) { p.describeSelected() })
	p.view = gtk.NewListView(p.selection, &factory.ListItemFactory)
	p.view.AddCSSClass("pudim-tree")
	p.view.ConnectActivate(func(pos uint) { p.activate(pos) })
	keys := gtk.NewEventControllerKey()
	keys.ConnectKeyPressed(func(keyval, _ uint, state gdk.ModifierType) bool {
		switch {
		case keyval == gdk.KEY_F5:
			p.refreshSelected()
		case keyval == gdk.KEY_F2:
			p.editSelected()
		case keyval == gdk.KEY_Delete || keyval == gdk.KEY_BackSpace && state&gdk.MetaMask != 0:
			p.deleteSelected()
		case (keyval == gdk.KEY_c || keyval == gdk.KEY_C) && state&(gdk.ControlMask|gdk.MetaMask) != 0:
			if n := p.selected(); n != nil && n.kind != dbNote {
				p.w.win.Clipboard().SetText(n.label)
			}
		default:
			return false
		}
		return true
	})
	p.view.AddController(keys)

	scroll := gtk.NewScrolledWindow()
	scroll.SetPolicy(gtk.PolicyAutomatic, gtk.PolicyAutomatic)
	scroll.SetVExpand(true)
	scroll.SetChild(p.view)

	p.status = gtk.NewLabel("")
	p.status.SetXAlign(0)
	p.status.SetWrap(true)
	p.status.SetSelectable(true)
	p.status.AddCSSClass("dim-label")
	p.status.AddCSSClass("caption")
	p.status.SetMarginStart(12)
	p.status.SetMarginEnd(8)
	p.status.SetMarginBottom(6)

	bar.SetMarginStart(8)
	p.search.SetMarginStart(10)
	p.search.SetMarginEnd(8)
	p.widget.SetMarginTop(2)
	p.widget.Append(bar)
	p.widget.Append(p.search)
	p.widget.Append(scroll)
	p.widget.Append(p.status)

	// The centre.
	p.notebook = gtk.NewNotebook()
	p.notebook.SetScrollable(true)
	p.notebook.SetShowBorder(false)
	p.notebook.SetVExpand(true)
	// An empty notebook measures its row of tabs as less than nothing,
	// and GTK says so on every layout: it is hidden until it has a tab.
	p.notebook.SetVisible(false)
	hint := gtk.NewLabel("Add a connection in the sidebar and open it.\nA double click on a table shows its rows and its structure here;\nthe terminal button opens a console to type SQL in.")
	hint.SetJustify(gtk.JustifyCenter)
	hint.AddCSSClass("dim-label")
	empty := gtk.NewBox(gtk.OrientationVertical, 10)
	empty.SetVAlign(gtk.AlignCenter)
	empty.SetVExpand(true)
	empty.Append(newIcon("database", 40, "dim"))
	empty.Append(hint)
	p.pages = gtk.NewStack()
	p.pages.SetVExpand(true)
	p.pages.AddNamed(empty, "empty")
	p.pages.AddNamed(p.notebook, "tabs")
	p.centre.Append(p.pages)
}

// node makes a node and gives it an id.
func (p *dbPanel) node(n dbNode) *dbNode {
	p.nextID++
	n.id = strconv.Itoa(p.nextID)
	p.nodes[n.id] = &n
	return &n
}

// opens makes a node one that opens: its children are read by load the
// first time, and until then there is a line saying so.
func (p *dbPanel) opens(n *dbNode, load func(ctx context.Context) ([]*dbNode, error)) *dbNode {
	n.load = load
	n.list = gtk.NewStringList(nil)
	p.setChildren(n, []*dbNode{p.node(dbNode{kind: dbNote, label: "Loading…"})})
	return n
}

// holds makes a node one that opens on children it was given.
func (p *dbPanel) holds(n *dbNode, children []*dbNode) *dbNode {
	n.list = gtk.NewStringList(nil)
	n.loaded = true
	p.setChildren(n, children)
	return n
}

// setChildren replaces a node's children, forgetting the old ones and
// everything under them.
func (p *dbPanel) setChildren(n *dbNode, children []*dbNode) {
	for _, old := range n.children {
		p.forget(old)
	}
	ids := make([]string, len(children))
	for i, c := range children {
		c.parent = n
		ids[i] = c.id
	}
	n.children = children
	n.list.Splice(0, n.list.NItems(), ids)
}

func (p *dbPanel) forget(n *dbNode) {
	for _, c := range n.children {
		p.forget(c)
	}
	delete(p.nodes, n.id)
}

// envTint is the colour a connection's environment gives it.
func envTint(env string) string {
	switch env {
	case database.Production:
		return "red"
	case database.Staging:
		return "amber"
	case database.Development:
		return "green"
	}
	return "blue"
}

// reload reads the connections again. Open connections stay open; the
// tree starts closed.
func (p *dbPanel) reload() {
	if !p.built {
		return
	}
	list, err := p.store.List()
	if err != nil {
		p.status.SetText("Cannot read the connections: " + err.Error())
		return
	}
	for id, n := range p.nodes {
		if n.parent == nil {
			p.forget(n)
		}
		_ = id
	}
	// A connection that is gone is closed.
	known := map[string]bool{}
	for _, c := range list {
		known[c.ID] = true
	}
	for id, se := range p.sessions {
		if !known[id] {
			se.Close()
			delete(p.sessions, id)
		}
	}
	ids := make([]string, 0, len(list))
	for _, c := range list {
		n := p.node(dbNode{kind: dbConnection, conn: c.ID, label: c.Label()})
		p.dress(n, &c)
		p.opens(n, func(ctx context.Context) ([]*dbNode, error) { return p.loadConnection(ctx, n) })
		ids = append(ids, n.id)
	}
	p.roots.Splice(0, p.roots.NItems(), ids)
	if len(list) == 0 {
		p.status.SetText("No connection yet. The + above adds one.")
	} else {
		p.status.SetText("")
	}
}

// dress gives a connection's row its icon and what is said after its
// name.
func (p *dbPanel) dress(n *dbNode, c *database.Connection) {
	n.icon, n.tint = "database", "dim"
	n.detail = c.Driver
	if c.Scope == database.ScopeGlobal {
		n.detail += " · yours"
	}
	if c.Environment != "" {
		n.detail += " · " + c.Environment
	}
	if c.ReadOnly {
		n.detail += " · read-only"
	}
	if p.sessions[c.ID] != nil {
		n.tint = envTint(c.Environment)
	}
}

// redraw makes a row show what its node now says.
func (p *dbPanel) redraw(n *dbNode) {
	list := p.roots
	if n.parent != nil {
		list = n.parent.list
	}
	for i := uint(0); i < list.NItems(); i++ {
		if list.String(i) == n.id {
			// The same id put back: the row is bound again.
			list.Splice(i, 1, []string{n.id})
			return
		}
	}
}

// expand reads a node's children if they were not read yet.
func (p *dbPanel) expand(n *dbNode) {
	if n.load == nil || n.loaded || n.loading {
		return
	}
	n.loading = true
	load := n.load
	go func() {
		children, err := load(context.Background())
		glib.IdleAdd(func() {
			n.loading = false
			if p.nodes[n.id] != n {
				return // the tree was rebuilt meanwhile
			}
			switch {
			case err != nil:
				// Not marked as read: closing and opening tries again.
				children = []*dbNode{p.node(dbNode{kind: dbNote, label: err.Error(), icon: "triangle-alert", tint: "red"})}
				p.status.SetText(err.Error())
			case len(children) == 0:
				n.loaded = true
				children = []*dbNode{p.node(dbNode{kind: dbNote, label: "(nothing)"})}
			default:
				n.loaded = true
			}
			p.setChildren(n, children)
			if n.kind == dbGroup && err == nil {
				n.detail = strconv.Itoa(len(n.children))
				if n.children[0].kind == dbNote {
					n.detail = "0"
				}
				p.relabel(n)
			}
		})
	}()
}

// relabel shows a node's new label or detail without touching its
// children: the visible row for it is found and written.
func (p *dbPanel) relabel(n *dbNode) {
	if row := p.rowOf(n); row != nil {
		pos := row.Position()
		p.model.ItemsChanged(pos, 1, 1)
	}
}

// session is the open connection of a node, or an error saying it is
// not open.
func (p *dbPanel) session(conn string) (*database.Session, error) {
	if se := p.sessions[conn]; se != nil {
		return se, nil
	}
	return nil, fmt.Errorf("%s is not connected", conn)
}

// loadConnection connects, if it is not, and lists what is right under
// the connection.
func (p *dbPanel) loadConnection(ctx context.Context, n *dbNode) ([]*dbNode, error) {
	type opened struct {
		se  *database.Session
		err error
	}
	// Sessions are the main thread's: it is asked, and told.
	ask := make(chan opened, 1)
	glib.IdleAdd(func() { ask <- opened{se: p.sessions[n.conn]} })
	se := (<-ask).se
	if se == nil {
		var err error
		if se, err = p.store.Connect(ctx, n.conn); err != nil {
			return nil, err
		}
		version, _ := se.Version(ctx)
		glib.IdleAdd(func() {
			if old := p.sessions[n.conn]; old != nil {
				old.Close()
			}
			p.sessions[n.conn] = se
			n.tint = envTint(se.Conn.Environment)
			p.relabel(n)
			p.status.SetText(n.label + ": " + version + readOnlyNote(se))
		})
	}
	databases, err := se.Databases(ctx)
	if err != nil {
		return nil, err
	}
	current, _, err := se.Current(ctx)
	if err != nil {
		return nil, err
	}
	// A server with one database and no schemas (a SQLite file) has
	// nothing to choose: its tables come right under the connection.
	if len(databases) == 1 && !se.HasSchemas() {
		return p.groups(se, n.conn, databases[0], ""), nil
	}
	var out []*dbNode
	for _, name := range databases {
		d := p.node(dbNode{kind: dbDatabase, conn: n.conn, database: name, label: name, icon: "database", tint: "dim"})
		if name == current {
			d.tint, d.detail = "blue", "current"
		}
		p.opens(d, func(ctx context.Context) ([]*dbNode, error) {
			if !se.HasSchemas() {
				return p.groups(se, n.conn, name, ""), nil
			}
			schemas, err := se.Schemas(ctx, name)
			if err != nil {
				return nil, err
			}
			var out []*dbNode
			for _, schema := range schemas {
				s := p.node(dbNode{kind: dbSchema, conn: n.conn, database: name, schema: schema, label: schema, icon: "layers", tint: "dim"})
				p.opens(s, func(context.Context) ([]*dbNode, error) { return p.groups(se, n.conn, name, schema), nil })
				out = append(out, s)
			}
			return out, nil
		})
		// The connection's own database goes first: it is the one
		// wanted nine times in ten.
		if name == current {
			out = append([]*dbNode{d}, out...)
		} else {
			out = append(out, d)
		}
	}
	return out, nil
}

// readOnlyNote says, for the status line, how a read-only connection is
// kept so.
func readOnlyNote(se *database.Session) string {
	if !se.Conn.ReadOnly {
		return ""
	}
	if enforced, how := se.ReadOnly(); enforced {
		return "\nRead-only: " + how + "."
	}
	return "\nRead-only is asked for, and this server cannot be told: only the login's permissions stand in the way."
}

// groups are the headings under a database or a schema.
func (p *dbPanel) groups(se *database.Session, conn, db, schema string) []*dbNode {
	group := func(label, icon string, load func(ctx context.Context) ([]*dbNode, error)) *dbNode {
		g := p.node(dbNode{kind: dbGroup, conn: conn, database: db, schema: schema, label: label, name: label, icon: icon, tint: "dim"})
		return p.opens(g, load)
	}
	objects := func(views bool) func(ctx context.Context) ([]*dbNode, error) {
		return func(ctx context.Context) ([]*dbNode, error) {
			list, err := se.Objects(ctx, db, schema)
			if err != nil {
				return nil, err
			}
			var out []*dbNode
			for _, o := range list {
				if (o.Kind != database.KindTable) != views {
					continue
				}
				t := p.node(dbNode{kind: dbTable, conn: conn, database: db, schema: schema, name: o.Name, label: o.Name,
					view: views, icon: "table", tint: "blue"})
				if views {
					t.icon, t.tint = "eye", "dim"
				}
				if o.Rows >= 0 {
					t.detail = "~" + compactCount(o.Rows)
				}
				p.opens(t, func(ctx context.Context) ([]*dbNode, error) {
					return p.loadTable(ctx, se, t)
				})
				out = append(out, t)
			}
			return out, nil
		}
	}
	routines := func(kind string) func(ctx context.Context) ([]*dbNode, error) {
		return func(ctx context.Context) ([]*dbNode, error) {
			list, err := se.Routines(ctx, db, schema)
			if err != nil {
				return nil, err
			}
			var out []*dbNode
			for _, r := range list {
				if r.Kind != kind {
					continue
				}
				detail := "(" + r.Arguments + ")"
				if r.Returns != "" {
					detail += " → " + r.Returns
				}
				out = append(out, p.node(dbNode{kind: dbLeaf, conn: conn, label: r.Name, detail: detail, icon: "square-function", tint: "dim"}))
			}
			return out, nil
		}
	}
	out := []*dbNode{group("Tables", "table", objects(false)), group("Views", "eye", objects(true))}
	if se.HasRoutines() {
		out = append(out, group("Procedures", "square-function", routines(database.KindProcedure)),
			group("Functions", "square-function", routines(database.KindFunction)))
	}
	if se.HasSequences() {
		out = append(out, group("Sequences", "hash", func(ctx context.Context) ([]*dbNode, error) {
			list, err := se.Sequences(ctx, db, schema)
			if err != nil {
				return nil, err
			}
			var out []*dbNode
			for _, name := range list {
				out = append(out, p.node(dbNode{kind: dbLeaf, conn: conn, label: name, icon: "hash", tint: "dim"}))
			}
			return out, nil
		}))
	}
	return out
}

// compactCount writes a row estimate short: 1234 as 1.2k.
func compactCount(n int64) string {
	switch {
	case n >= 1_000_000_000:
		return fmt.Sprintf("%.1fB", float64(n)/1e9)
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 10_000:
		return fmt.Sprintf("%.0fk", float64(n)/1e3)
	case n >= 1000:
		return fmt.Sprintf("%.1fk", float64(n)/1e3)
	}
	return strconv.FormatInt(n, 10)
}

// loadTable reads a table and lays what it has under headings.
func (p *dbPanel) loadTable(ctx context.Context, se *database.Session, n *dbNode) ([]*dbNode, error) {
	t, err := se.Table(ctx, database.Ref{Database: n.database, Schema: n.schema, Name: n.name})
	if err != nil {
		return nil, err
	}
	leaf := func(label, detail, icon, tint string) *dbNode {
		return p.node(dbNode{kind: dbLeaf, conn: n.conn, label: label, detail: detail, icon: icon, tint: tint})
	}
	heading := func(label, icon string, children []*dbNode) *dbNode {
		g := p.node(dbNode{kind: dbGroup, conn: n.conn, label: label, detail: strconv.Itoa(len(children)), icon: icon, tint: "dim"})
		return p.holds(g, children)
	}
	foreign := map[string]bool{}
	for _, fk := range t.ForeignKeys {
		for _, c := range fk.Columns {
			foreign[c] = true
		}
	}
	var columns, indexes, keys, constraints, triggers []*dbNode
	for _, c := range t.Columns {
		detail := c.Type
		if !c.Nullable {
			detail += " not null"
		}
		icon, tint := "columns-3", "dim"
		switch {
		case c.Primary > 0:
			icon, tint = "key-round", "amber"
		case foreign[c.Name]:
			icon, tint = "link", "blue"
		}
		columns = append(columns, leaf(c.Name, detail, icon, tint))
	}
	for _, ix := range t.Indexes {
		detail := "(" + strings.Join(ix.Columns, ", ") + ")"
		if ix.Unique {
			detail += " unique"
		}
		indexes = append(indexes, leaf(ix.Name, detail, "list-tree", "dim"))
	}
	for _, fk := range t.ForeignKeys {
		name := fk.Name
		if name == "" {
			name = strings.Join(fk.Columns, ", ")
		}
		keys = append(keys, leaf(name, "→ "+fk.RefTable+" ("+strings.Join(fk.RefColumns, ", ")+")", "link", "blue"))
	}
	for _, c := range t.Constraints {
		name := c.Name
		if name == "" {
			name = strings.Join(c.Columns, ", ")
		}
		constraints = append(constraints, leaf(name, c.Kind, "shield-check", "dim"))
	}
	for _, g := range t.Triggers {
		triggers = append(triggers, leaf(g.Name, strings.TrimSpace(g.Timing+" "+g.Event), "zap", "dim"))
	}
	out := []*dbNode{heading("Columns", "columns-3", columns)}
	for _, h := range []struct {
		label, icon string
		children    []*dbNode
	}{{"Indexes", "list-tree", indexes}, {"Foreign keys", "link", keys}, {"Constraints", "shield-check", constraints}, {"Triggers", "zap", triggers}} {
		if len(h.children) > 0 {
			out = append(out, heading(h.label, h.icon, h.children))
		}
	}
	return out, nil
}

// selected is the node of the selected row, or nil.
func (p *dbPanel) selected() *dbNode {
	if !p.built {
		return nil
	}
	item := p.selection.SelectedItem()
	if item == nil {
		return nil
	}
	return p.nodes[item.Cast().(*gtk.TreeListRow).Item().Cast().(*gtk.StringObject).String()]
}

// connectionOf is the connection row a node is under.
func connectionOf(n *dbNode) *dbNode {
	for n != nil && n.kind != dbConnection {
		n = n.parent
	}
	return n
}

// describeSelected says in the status line what the selected connection
// is.
func (p *dbPanel) describeSelected() {
	n := connectionOf(p.selected())
	if n == nil {
		return
	}
	c, err := p.store.Get(n.conn)
	if err != nil {
		return
	}
	text := c.Label() + ": " + c.Driver + " at " + c.Address()
	if se := p.sessions[n.conn]; se != nil {
		text += ", connected" + readOnlyNote(se)
	}
	p.status.SetText(text)
}

// rowOf is the model's row for a node, when every row above it is open;
// nil otherwise.
func (p *dbPanel) rowOf(n *dbNode) *gtk.TreeListRow {
	var chain []*dbNode
	for at := n; at != nil; at = at.parent {
		chain = append([]*dbNode{at}, chain...)
	}
	index := func(list *gtk.StringList, id string) (uint, bool) {
		for i := uint(0); i < list.NItems(); i++ {
			if list.String(i) == id {
				return i, true
			}
		}
		return 0, false
	}
	i, ok := index(p.roots, chain[0].id)
	if !ok {
		return nil
	}
	row := p.model.ChildRow(i)
	for _, next := range chain[1:] {
		if row == nil {
			return nil
		}
		i, ok := index(next.parent.list, next.id)
		if !ok {
			return nil
		}
		row = row.ChildRow(i)
	}
	return row
}

// reveal opens every row above a node and selects it.
func (p *dbPanel) reveal(n *dbNode) {
	var chain []*dbNode
	for at := n.parent; at != nil; at = at.parent {
		chain = append([]*dbNode{at}, chain...)
	}
	for _, above := range chain {
		if row := p.rowOf(above); row != nil {
			row.SetExpanded(true)
		}
	}
	if row := p.rowOf(n); row != nil {
		p.selection.SetSelected(row.Position())
		p.view.ScrollTo(row.Position(), gtk.ListScrollNone, nil)
	}
}

// activate is a double click, or Enter, on a row.
func (p *dbPanel) activate(pos uint) {
	row := p.model.Row(pos)
	if row == nil {
		return
	}
	n := p.nodes[row.Item().Cast().(*gtk.StringObject).String()]
	if n == nil {
		return
	}
	if n.kind == dbTable {
		p.openTable(n)
		return
	}
	if n.list != nil {
		row.SetExpanded(!row.Expanded())
	}
}

// find selects the next row whose name has text in it, among the rows
// already read; from the top when next is false.
func (p *dbPanel) find(text string, next bool) {
	text = strings.ToLower(strings.TrimSpace(text))
	if text == "" {
		return
	}
	var all []*dbNode
	var walk func(n *dbNode)
	walk = func(n *dbNode) {
		if n.kind != dbNote && n.kind != dbGroup {
			all = append(all, n)
		}
		for _, c := range n.children {
			walk(c)
		}
	}
	for i := uint(0); i < p.roots.NItems(); i++ {
		if n := p.nodes[p.roots.String(i)]; n != nil {
			walk(n)
		}
	}
	start := 0
	if sel := p.selected(); next && sel != nil {
		for i, n := range all {
			if n == sel {
				start = i + 1
			}
		}
	}
	for i := range all {
		n := all[(start+i)%len(all)]
		if strings.Contains(strings.ToLower(n.label), text) {
			p.reveal(n)
			return
		}
	}
	p.status.SetText("Nothing called \"" + text + "\" among what was read. Open the database it is in first.")
}

// refreshSelected reads again what the selected row holds: the nearest
// row above it that reads its children from the server.
func (p *dbPanel) refreshSelected() {
	n := p.selected()
	for n != nil && n.load == nil {
		n = n.parent
	}
	if n == nil {
		p.reload()
		return
	}
	if se := p.sessions[n.conn]; se != nil {
		se.Refresh()
	}
	p.reset(n)
	if row := p.rowOf(n); row != nil && row.Expanded() {
		p.expand(n)
	}
}

// reset makes a node unread again.
func (p *dbPanel) reset(n *dbNode) {
	n.loaded = false
	p.setChildren(n, []*dbNode{p.node(dbNode{kind: dbNote, label: "Loading…"})})
}

// toggleSelected connects the selected connection, or disconnects it.
func (p *dbPanel) toggleSelected() {
	n := connectionOf(p.selected())
	if n == nil {
		return
	}
	if p.sessions[n.conn] != nil {
		p.disconnect(n)
		return
	}
	if row := p.rowOf(n); row != nil {
		row.SetExpanded(true)
	}
}

// disconnect closes a connection and the tables open from it.
func (p *dbPanel) disconnect(n *dbNode) {
	for _, t := range append([]*dbTab(nil), p.tabs...) {
		if t.conn == n.conn {
			p.closeTab(t)
		}
	}
	for _, c := range append([]*dbConsole(nil), p.consoles...) {
		if c.conn == n.conn {
			// Disconnecting was asked for: what was open goes with it.
			c.inTx = false
			p.closeConsole(c)
		}
	}
	if se := p.sessions[n.conn]; se != nil {
		delete(p.sessions, n.conn)
		// Closing waits for what is running; not on this thread.
		go se.Close()
	}
	if row := p.rowOf(n); row != nil {
		row.SetExpanded(false)
	}
	p.reset(n)
	n.tint = "dim"
	p.relabel(n)
	p.status.SetText(n.label + ": disconnected")
}

func (p *dbPanel) editSelected() {
	if n := connectionOf(p.selected()); n != nil {
		if c, err := p.store.Get(n.conn); err == nil {
			p.edit(c)
		}
	}
}

func (p *dbPanel) duplicateSelected() {
	n := connectionOf(p.selected())
	if n == nil {
		return
	}
	prompt(&p.w.win.Window, "Id of the copy of "+n.conn, n.conn+"-copy", "Duplicate", func(id string) {
		if err := p.store.Duplicate(n.conn, id); err != nil {
			showError(&p.w.win.Window, "Cannot duplicate the connection", err)
			return
		}
		p.reload()
	})
}

func (p *dbPanel) deleteSelected() {
	n := connectionOf(p.selected())
	if n == nil {
		return
	}
	choose(&p.w.win.Window, "Delete the connection "+n.label+"?",
		"Its settings and its saved password are removed. Nothing in the database changes.",
		[]string{"Cancel", "Delete"}, func(choice int) {
			if choice != 1 {
				return
			}
			p.disconnect(n)
			if err := p.store.Delete(n.conn); err != nil {
				showError(&p.w.win.Window, "Cannot delete the connection", err)
			}
			p.reload()
		})
}

// importEnv offers the connections the project's .env describes.
func (p *dbPanel) importEnv() {
	proposals, err := database.FromEnvFile(filepath.Join(p.w.root, ".env"))
	if err != nil || len(proposals) == 0 {
		p.status.SetText("The project has no .env that describes a database (DATABASE_URL, DB_*, POSTGRES_*, MYSQL_*).")
		return
	}
	var lines []string
	for _, pr := range proposals {
		c := pr.Connection
		line := c.ID + ": " + c.Driver + " at " + c.Address()
		if pr.Password != "" {
			line += ", with its password"
		}
		lines = append(lines, line)
	}
	where := "the system's credential store"
	if !p.store.SecretsLast() {
		where = "memory only, until the window closes: this machine has no credential store that answers"
	}
	choose(&p.w.win.Window, fmt.Sprintf("Save %d connection(s) from .env?", len(proposals)),
		strings.Join(lines, "\n")+"\n\nThe settings go to the project's connections; a password goes to "+where+".",
		[]string{"Cancel", "Save"}, func(choice int) {
			if choice != 1 {
				return
			}
			for _, pr := range proposals {
				if err := p.store.Save(pr.Connection); err != nil {
					showError(&p.w.win.Window, "Cannot save "+pr.Connection.ID, err)
					continue
				}
				if err := p.store.SetSecret(&pr.Connection, database.SecretPassword, pr.Password); err != nil {
					showError(&p.w.win.Window, "Cannot keep the password of "+pr.Connection.ID, err)
				}
			}
			p.reload()
		})
}

// menu shows what can be done with the selected row.
func (p *dbPanel) menu(parent gtk.Widgetter, x, y float64) {
	n := p.selected()
	if n == nil || n.kind == dbNote {
		return
	}
	pop := gtk.NewPopover()
	pop.SetParent(parent)
	pop.SetHasArrow(false)
	pop.SetPointingTo(&gdk.Rectangle{})
	rect := gdk.NewRectangle(int(x), int(y), 1, 1)
	pop.SetPointingTo(&rect)
	pop.ConnectClosed(func() { glib.IdleAdd(pop.Unparent) })
	box := gtk.NewBox(gtk.OrientationVertical, 0)
	item := func(label string, run func()) {
		b := gtk.NewButtonWithLabel(label)
		b.SetHasFrame(false)
		b.Child().(*gtk.Label).SetXAlign(0)
		b.ConnectClicked(func() {
			pop.Popdown()
			run()
		})
		box.Append(b)
	}
	if n.kind == dbTable {
		item("Open", func() { p.openTable(n) })
		item("Copy the SQL that creates it", func() { p.copyDDL(n) })
	}
	item("Copy the name", func() { p.w.win.Clipboard().SetText(n.label) })
	if n.load != nil {
		item("Refresh", p.refreshSelected)
	}
	if c := connectionOf(n); c != nil && n.kind == dbConnection {
		if p.sessions[c.conn] != nil {
			item("Disconnect", func() { p.disconnect(c) })
		} else {
			item("Connect", p.toggleSelected)
		}
		item("SQL console", p.openConsole)
		item("Edit…", p.editSelected)
		item("Duplicate…", p.duplicateSelected)
		item("Delete…", p.deleteSelected)
	}
	pop.SetChild(box)
	pop.Popup()
}

func (p *dbPanel) copyDDL(n *dbNode) {
	se, err := p.session(n.conn)
	if err != nil {
		return
	}
	ref := database.Ref{Database: n.database, Schema: n.schema, Name: n.name}
	go func() {
		ddl, err := se.DDL(context.Background(), ref)
		glib.IdleAdd(func() {
			if err != nil {
				p.status.SetText(err.Error())
				return
			}
			p.w.win.Clipboard().SetText(ddl)
			p.status.SetText("The SQL of " + n.label + " is on the clipboard.")
		})
	}()
}

// retheme gives the SQL pages the editor's colours.
func (p *dbPanel) retheme(scheme *gtksource.StyleScheme) {
	for _, t := range p.tabs {
		t.sql.SetStyleScheme(scheme)
		t.gosrc.SetStyleScheme(scheme)
	}
	for _, c := range p.consoles {
		c.buf.SetStyleScheme(scheme)
	}
}

// shutdown closes every connection.
func (p *dbPanel) shutdown() {
	for _, t := range p.tabs {
		t.cancel()
	}
	for _, c := range p.consoles {
		if c.stop != nil {
			c.stop()
		}
		if c.console != nil {
			// An open transaction is undone, not kept.
			c.console.Close()
			c.console = nil
		}
	}
	for id, se := range p.sessions {
		se.Close()
		delete(p.sessions, id)
	}
}
