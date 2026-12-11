package ui

import (
	"fmt"
	"strings"

	gtksource "github.com/diamondburned/gotk4-sourceview/pkg/gtksource/v5"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
	"github.com/diamondburned/gotk4/pkg/pango"

	"github.com/gtcesar/pudim/internal/apiclient"
	"github.com/gtcesar/pudim/internal/goroutes"
)

// apiPanel is the API client in the window: a sidebar page with the
// collections and, in the centre, the requests that are open. It shows
// and triggers; internal/apiclient does the work.
//
// Nothing of it is built until the page is first shown, so a project
// that never uses it pays for two empty boxes.
type apiPanel struct {
	w      *window
	store  *apiclient.Store
	widget *gtk.Box // the sidebar page
	centre *gtk.Box // what the middle of the window shows
	built  bool

	list   *gtk.ListBox
	status *gtk.Label
	// rows are the tree's visible nodes in list order, with their depth.
	rows      []apiRow
	collapsed map[string]bool

	// The centre: the environment in use and one tab per open request.
	envDrop   *gtk.DropDown
	envNames  []string // what the drop-down lists after "No environment"
	envSilent bool     // set while the list is rebuilt
	env       string
	// runtime holds the variables responses set in this window. They
	// are never written anywhere.
	runtime map[string]string
	tabs    []*apiTab
	run     *apiRunPage // nil until a collection is run
	// lastRoute is the route the last "go to handler" found.
	lastRoute *goroutes.Route
	notebook  *gtk.Notebook
	pages     *gtk.Stack // "empty" or "tabs"
}

type apiRow struct {
	node  *apiclient.Node
	depth int
}

func newAPIPanel(w *window) *apiPanel {
	a := &apiPanel{w: w, store: apiclient.Open(w.root), collapsed: map[string]bool{}, runtime: map[string]string{}}
	a.widget = gtk.NewBox(gtk.OrientationVertical, 6)
	a.centre = gtk.NewBox(gtk.OrientationVertical, 0)
	return a
}

// shown is called when the sidebar page becomes visible.
func (a *apiPanel) shown() {
	if !a.built {
		a.build()
	}
	a.reload()
}

func (a *apiPanel) build() {
	a.built = true

	// Flat and close together, like the Project page's: seven framed
	// buttons would set the sidebar's minimum width for every page.
	create := gtk.NewBox(gtk.OrientationHorizontal, 0)
	tool := func(icon, tip string, run func()) {
		b := iconButton(icon, tip, run)
		b.SetHasFrame(false)
		create.Append(b)
	}
	tool("plus", "New collection", a.newCollection)
	tool("folder-plus", "New folder in the selected collection or folder", a.newFolder)
	tool("file-plus", "New request in the selected collection or folder", a.newRequest)
	tool("pencil", "Rename", a.rename)
	tool("copy", "Duplicate the selected request", a.duplicate)
	tool("trash-2", "Delete", a.remove)
	tool("refresh-cw", "Read the collections from disk again", a.reload)
	tool("play", "Run every request of the selected collection or folder, in order", a.runSelected)

	a.list = gtk.NewListBox()
	a.list.AddCSSClass("pudim-list")
	a.list.SetSelectionMode(gtk.SelectionSingle)
	a.list.SetActivateOnSingleClick(true)
	a.list.ConnectRowActivated(func(row *gtk.ListBoxRow) { a.activate(row.Index()) })
	scroll := gtk.NewScrolledWindow()
	scroll.SetPolicy(gtk.PolicyNever, gtk.PolicyAutomatic)
	scroll.SetVExpand(true)
	scroll.SetChild(a.list)

	a.status = gtk.NewLabel("")
	a.status.SetXAlign(0)
	a.status.SetWrap(true)
	a.status.AddCSSClass("dim-label")
	a.status.AddCSSClass("caption")

	a.widget.SetMarginTop(2)
	a.widget.SetMarginStart(12)
	a.widget.SetMarginEnd(8)
	a.widget.SetMarginBottom(6)
	a.widget.Append(create)
	a.widget.Append(scroll)
	a.widget.Append(a.status)

	// The centre.
	a.envDrop = gtk.NewDropDownFromStrings([]string{"No environment"})
	a.envDrop.SetTooltipText("The environment whose variables the requests use")
	a.envDrop.NotifyProperty("selected", func() {
		if a.envSilent {
			return
		}
		was := a.env
		a.env = ""
		if i := int(a.envDrop.Selected()); i >= 1 && i <= len(a.envNames) {
			a.env = a.envNames[i-1]
		}
		if a.env != was {
			// A token one environment handed out is not for another.
			a.runtime = map[string]string{}
		}
		// Remembering the choice is a convenience; failing is no news.
		_ = a.store.SaveState(apiclient.State{Environment: a.env})
	})
	bar := gtk.NewBox(gtk.OrientationHorizontal, 8)
	bar.AddCSSClass("pudim-api-bar")
	title := gtk.NewLabel("API client")
	title.AddCSSClass("pudim-brand")
	bar.Append(newIcon("api", 16, "blue"))
	bar.Append(title)
	space := gtk.NewBox(gtk.OrientationHorizontal, 0)
	space.SetHExpand(true)
	bar.Append(space)
	bar.Append(textButton("file-code", "", "Go routes", "Find the HTTP routes in the project's Go code and turn them into requests",
		func() { a.showRoutes() }))
	bar.Append(iconButton("download", "Import a collection from Postman, OpenAPI, Insomnia, Bruno or curl, or export one", func() { a.showExchange() }))
	envLabel := gtk.NewLabel("Environment")
	envLabel.AddCSSClass("dim-label")
	bar.Append(envLabel)
	bar.Append(a.envDrop)
	bar.Append(iconButton("sliders-horizontal", "Environments, variables and secrets", a.manageEnvironments))

	a.notebook = gtk.NewNotebook()
	a.notebook.SetScrollable(true)
	a.notebook.SetShowBorder(false)
	a.notebook.SetVExpand(true)
	a.notebook.SetVisible(false)

	hint := gtk.NewLabel("Requests are kept with the project, in .pudim/api.\n" +
		"Create a collection in the sidebar, add a request to it and press Send.")
	hint.SetJustify(gtk.JustifyCenter)
	hint.AddCSSClass("dim-label")
	empty := gtk.NewBox(gtk.OrientationVertical, 10)
	empty.SetVAlign(gtk.AlignCenter)
	empty.SetVExpand(true)
	empty.Append(newIcon("api", 40, "dim"))
	empty.Append(hint)

	a.pages = gtk.NewStack()
	a.pages.AddNamed(empty, "empty")
	a.pages.AddNamed(a.notebook, "tabs")
	a.centre.Append(bar)
	a.centre.Append(gtk.NewSeparator(gtk.OrientationHorizontal))
	// The request and response bars are wide. Scrolling sideways when
	// there is no room keeps them from setting the window's minimum
	// width and pushing the panel on the right off its edge.
	fit := gtk.NewScrolledWindow()
	fit.SetPolicy(gtk.PolicyAutomatic, gtk.PolicyNever)
	fit.SetVExpand(true)
	fit.SetChild(a.pages)
	a.centre.Append(fit)

	a.env = a.store.State().Environment
}

// reload reads the collections and the environments from disk.
func (a *apiPanel) reload() {
	if !a.built {
		return
	}
	a.reloadEnvironments()
	selected := ""
	if row := a.selected(); row != nil {
		selected = row.node.ID
	}
	tree, err := a.store.Tree()
	a.rows = a.rows[:0]
	a.list.RemoveAll()
	if err != nil {
		a.status.SetText("Cannot read the collections: " + err.Error())
		return
	}
	var walk func(nodes []*apiclient.Node, depth int)
	walk = func(nodes []*apiclient.Node, depth int) {
		for _, n := range nodes {
			a.rows = append(a.rows, apiRow{n, depth})
			a.list.Append(a.rowWidget(n, depth))
			if !a.collapsed[n.ID] {
				walk(n.Children, depth+1)
			}
		}
	}
	walk(tree, 0)
	for i, r := range a.rows {
		if r.node.ID == selected {
			a.list.SelectRow(a.list.RowAtIndex(i))
		}
	}
	if len(tree) == 0 {
		a.status.SetText("No collections yet. The + button creates one.")
	} else {
		a.status.SetText("")
	}
}

func (a *apiPanel) rowWidget(n *apiclient.Node, depth int) gtk.Widgetter {
	row := gtk.NewBox(gtk.OrientationHorizontal, 6)
	row.SetMarginStart(depth * 14)
	row.SetMarginTop(2)
	row.SetMarginBottom(2)
	name := gtk.NewLabel(n.Name)
	name.SetXAlign(0)
	name.SetEllipsize(pango.EllipsizeEnd)
	name.SetHExpand(true)
	if n.Kind == "request" {
		label, class := shortMethod(n.Method), strings.ToLower(n.Method)
		if u := strings.ToLower(n.URL); strings.HasPrefix(u, "ws://") || strings.HasPrefix(u, "wss://") {
			// A WebSocket has no method worth showing.
			label, class = "WS", "post"
		}
		method := gtk.NewLabel(label)
		method.AddCSSClass("pudim-method")
		method.AddCSSClass("pudim-method-" + class)
		method.SetWidthChars(4)
		method.SetXAlign(0)
		row.Append(method)
		row.Append(name)
		row.SetTooltipText(n.Method + " " + n.URL)
		return row
	}
	chevron := "chevron-down"
	if a.collapsed[n.ID] {
		chevron = "chevron-right"
	}
	icon := "folder"
	if n.Kind == "collection" {
		icon = "box"
		name.AddCSSClass("pudim-td-name")
	}
	row.Append(newIcon(chevron, 12, "dim"))
	row.Append(newIcon(icon, 15, "blue"))
	row.Append(name)
	return row
}

// shortMethod fits a method in the tree's narrow column.
func shortMethod(m string) string {
	switch m {
	case "DELETE":
		return "DEL"
	case "PATCH":
		return "PAT"
	case "OPTIONS":
		return "OPT"
	}
	return m
}

func (a *apiPanel) selected() *apiRow {
	if a.list == nil {
		return nil
	}
	row := a.list.SelectedRow()
	if row == nil || row.Index() < 0 || row.Index() >= len(a.rows) {
		return nil
	}
	return &a.rows[row.Index()]
}

// activate opens a request, or folds and unfolds what holds requests.
func (a *apiPanel) activate(i int) {
	if i < 0 || i >= len(a.rows) {
		return
	}
	n := a.rows[i].node
	if n.Kind == "request" {
		a.open(n.ID)
		return
	}
	a.collapsed[n.ID] = !a.collapsed[n.ID]
	a.reload()
}

// container is where a new folder or request goes: the selected
// collection or folder, or the one holding the selected request.
func (a *apiPanel) container() (string, bool) {
	row := a.selected()
	if row == nil {
		showError(&a.w.win.Window, "Nothing is selected", fmt.Errorf("select a collection or a folder first"))
		return "", false
	}
	id := row.node.ID
	if row.node.Kind == "request" {
		id = id[:strings.LastIndex(id, "/")]
	}
	return id, true
}

func (a *apiPanel) fail(what string, err error) bool {
	if err != nil {
		showError(&a.w.win.Window, what, err)
		return true
	}
	return false
}

func (a *apiPanel) newCollection() {
	prompt(&a.w.win.Window, "New collection", "", "Create", func(name string) {
		if a.fail("Cannot create the collection", a.store.CreateCollection(apiclient.Collection{Name: name})) {
			return
		}
		a.reload()
		a.selectID(name)
	})
}

func (a *apiPanel) newFolder() {
	parent, ok := a.container()
	if !ok {
		return
	}
	prompt(&a.w.win.Window, "New folder in "+parent, "", "Create", func(name string) {
		if a.fail("Cannot create the folder", a.store.CreateFolder(parent+"/"+name)) {
			return
		}
		delete(a.collapsed, parent)
		a.reload()
		a.selectID(parent + "/" + name)
	})
}

func (a *apiPanel) newRequest() {
	parent, ok := a.container()
	if !ok {
		return
	}
	prompt(&a.w.win.Window, "New request in "+parent, "", "Create", func(name string) {
		id := parent + "/" + name
		if _, err := a.store.Request(id); err == nil {
			a.fail("Cannot create the request", fmt.Errorf("%s already exists", id))
			return
		}
		if a.fail("Cannot create the request", a.store.SaveRequest(id, &apiclient.Request{Method: "GET"})) {
			return
		}
		delete(a.collapsed, parent)
		a.reload()
		a.selectID(id)
		a.open(id)
	})
}

func (a *apiPanel) selectID(id string) {
	for i, r := range a.rows {
		if r.node.ID == id {
			a.list.SelectRow(a.list.RowAtIndex(i))
		}
	}
}

func (a *apiPanel) rename() {
	row := a.selected()
	if row == nil {
		return
	}
	old := row.node.ID
	parent := ""
	if i := strings.LastIndex(old, "/"); i >= 0 {
		parent = old[:i+1]
	}
	prompt(&a.w.win.Window, "Rename "+row.node.Name, old[len(parent):], "Rename", func(name string) {
		renamed := parent + name
		if renamed == old {
			return
		}
		// Save what is open first: the files are about to move.
		for _, t := range a.tabs {
			if (t.id == old || strings.HasPrefix(t.id, old+"/")) && t.dirty() && !t.save() {
				return
			}
		}
		if a.fail("Cannot rename", a.store.Move(old, renamed)) {
			return
		}
		for _, t := range a.tabs {
			if t.id == old {
				t.setID(renamed)
			} else if strings.HasPrefix(t.id, old+"/") {
				t.setID(renamed + t.id[len(old):])
			}
		}
		if a.collapsed[old] {
			delete(a.collapsed, old)
			a.collapsed[renamed] = true
		}
		a.reload()
		a.selectID(renamed)
	})
}

func (a *apiPanel) duplicate() {
	row := a.selected()
	if row == nil || row.node.Kind != "request" {
		return
	}
	id, err := a.store.Duplicate(row.node.ID)
	if a.fail("Cannot duplicate the request", err) {
		return
	}
	a.reload()
	a.selectID(id)
	a.open(id)
}

// remove asks first: a collection or a folder goes with everything in it,
// and nothing here can be undone but by Git.
func (a *apiPanel) remove() {
	row := a.selected()
	if row == nil {
		return
	}
	id, detail := row.node.ID, "The request's file is deleted."
	if row.node.Kind != "request" {
		ids, _ := a.store.RequestIDs(id)
		detail = fmt.Sprintf("The %s is deleted with the %d request(s) in it.", row.node.Kind, len(ids))
	}
	choose(&a.w.win.Window, "Delete "+row.node.Name+"?", detail, []string{"Cancel", "Delete"}, func(choice int) {
		if choice != 1 || a.fail("Cannot delete", a.store.Delete(id)) {
			return
		}
		for i := len(a.tabs) - 1; i >= 0; i-- {
			if t := a.tabs[i]; t.id == id || strings.HasPrefix(t.id, id+"/") {
				a.closeTab(t)
			}
		}
		a.reload()
	})
}

// open shows the request at id in a tab, the one it already has if any.
func (a *apiPanel) open(id string) {
	for _, t := range a.tabs {
		if t.id == id {
			a.notebook.SetCurrentPage(a.notebook.PageNum(t.page))
			return
		}
	}
	req, err := a.store.Request(id)
	if a.fail("Cannot open the request", err) {
		return
	}
	t := newAPITab(a, id, req)
	a.tabs = append(a.tabs, t)
	n := a.notebook.AppendPage(t.page, t.tab)
	a.notebook.SetTabReorderable(t.page, true)
	a.notebook.SetCurrentPage(n)
	a.notebook.SetVisible(true)
	a.pages.SetVisibleChildName("tabs")
	t.url.GrabFocus()
}

// current is the tab in front, or nil.
func (a *apiPanel) current() *apiTab {
	if !a.built {
		return nil
	}
	n := a.notebook.CurrentPage()
	for _, t := range a.tabs {
		if n >= 0 && a.notebook.PageNum(t.page) == n {
			return t
		}
	}
	return nil
}

// close closes a tab, asking about changes that were not saved.
func (a *apiPanel) close(t *apiTab) {
	if !t.dirty() {
		a.closeTab(t)
		return
	}
	choose(&a.w.win.Window, "Save changes to "+t.name()+"?",
		"Your changes will be lost if you don't save them.",
		[]string{"Cancel", "Discard", "Save"},
		func(choice int) {
			if choice == 1 || choice == 2 && t.save() {
				a.closeTab(t)
			}
		})
}

func (a *apiPanel) closeTab(t *apiTab) {
	t.cancel()
	if n := a.notebook.PageNum(t.page); n >= 0 {
		a.notebook.RemovePage(n)
	}
	for i, other := range a.tabs {
		if other == t {
			a.tabs = append(a.tabs[:i], a.tabs[i+1:]...)
			break
		}
	}
	if len(a.tabs) == 0 && a.run == nil {
		a.pages.SetVisibleChildName("empty")
		// Out of the layout too: a notebook left with no pages reports
		// a negative height for its tab strip, which GTK warns about.
		a.notebook.SetVisible(false)
	}
}

// closeCurrent closes whatever tab is in front: a request, or the run.
func (a *apiPanel) closeCurrent() {
	if t := a.current(); t != nil {
		a.close(t)
	} else if a.run != nil && a.notebook.PageNum(a.run.widget) == a.notebook.CurrentPage() {
		a.closeRun()
	}
}

// unsaved lists the open requests with changes that were not saved.
func (a *apiPanel) unsaved() []*apiTab {
	var out []*apiTab
	for _, t := range a.tabs {
		if t.dirty() {
			out = append(out, t)
		}
	}
	return out
}

// retheme gives the request and response editors the window's scheme.
func (a *apiPanel) retheme(scheme *gtksource.StyleScheme) {
	for _, t := range a.tabs {
		t.body.buf.SetStyleScheme(scheme)
		t.res.buf.SetStyleScheme(scheme)
	}
}

// reloadEnvironments fills the drop-down, keeping the choice when the
// environment still exists.
func (a *apiPanel) reloadEnvironments() {
	envs, _ := a.store.Environments()
	names := []string{"No environment"}
	a.envNames = a.envNames[:0]
	selected := 0
	for i, e := range envs {
		label := e.Name
		if e.Protected {
			label += "  (protected)"
		}
		names = append(names, label)
		a.envNames = append(a.envNames, e.Name)
		if e.Name == a.env {
			selected = i + 1
		}
	}
	a.envSilent = true
	a.envDrop.SetModel(gtk.NewStringList(names))
	a.envDrop.SetSelected(uint(selected))
	a.envSilent = false
	if selected == 0 {
		a.env = ""
	}
}
