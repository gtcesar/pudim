package ui

import (
	"fmt"
	"path/filepath"
	"strings"

	gtksource "github.com/diamondburned/gotk4-sourceview/pkg/gtksource/v5"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
	"github.com/diamondburned/gotk4/pkg/pango"

	"github.com/gtcesar/pudim/internal/apiclient"
	"github.com/gtcesar/pudim/internal/goroutes"
	"github.com/gtcesar/pudim/internal/product"
)

// apiRoutesDialog lists the HTTP routes found in the project's Go code.
type apiRoutesDialog struct {
	a       *apiPanel
	win     *gtk.Window
	summary *gtk.Label
	list    *gtk.ListBox
	add     *gtk.Button
	found   *goroutes.Result
}

// showRoutes reads the project's Go code for routes and lists them. A
// row opens the handler in the editor; the button turns the routes into
// requests.
func (a *apiPanel) showRoutes() *apiRoutesDialog {
	d := &apiRoutesDialog{a: a}
	d.win = gtk.NewWindow()
	d.win.SetTransientFor(&a.w.win.Window)
	d.win.SetTitle(product.Name + " — routes in the Go code")
	d.win.SetDefaultSize(820, 520)

	d.summary = gtk.NewLabel("Reading the Go files…")
	d.summary.SetXAlign(0)
	d.summary.SetWrap(true)
	d.summary.AddCSSClass("dim-label")
	d.list = gtk.NewListBox()
	d.list.AddCSSClass("pudim-list")
	d.list.SetSelectionMode(gtk.SelectionNone)
	d.list.SetActivateOnSingleClick(true)
	d.list.ConnectRowActivated(func(row *gtk.ListBoxRow) {
		if d.found != nil && row.Index() >= 0 && row.Index() < len(d.found.Routes) {
			a.openRoute(d.found.Routes[row.Index()])
		}
	})
	scroll := gtk.NewScrolledWindow()
	scroll.SetPolicy(gtk.PolicyNever, gtk.PolicyAutomatic)
	scroll.SetVExpand(true)
	scroll.SetChild(d.list)

	d.add = gtk.NewButtonWithLabel("Add to a collection…")
	d.add.AddCSSClass("suggested-action")
	d.add.SetTooltipText("Create a request for each route the collection has none for")
	d.add.SetSensitive(false)
	d.add.ConnectClicked(d.importAll)
	closeBtn := gtk.NewButtonWithLabel("Close")
	closeBtn.ConnectClicked(d.win.Close)
	hint := gtk.NewLabel("Click a route to open its handler.")
	hint.SetXAlign(0)
	hint.SetHExpand(true)
	hint.AddCSSClass("dim-label")
	buttons := gtk.NewBox(gtk.OrientationHorizontal, 8)
	buttons.Append(hint)
	buttons.Append(closeBtn)
	buttons.Append(d.add)

	body := gtk.NewBox(gtk.OrientationVertical, 10)
	body.SetMarginTop(14)
	body.SetMarginBottom(14)
	body.SetMarginStart(14)
	body.SetMarginEnd(14)
	body.Append(d.summary)
	body.Append(scroll)
	body.Append(buttons)
	d.win.SetChild(body)
	d.win.Present()

	// A large project has thousands of files to read.
	root := a.w.root
	go func() {
		found, err := goroutes.Discover(root)
		glib.IdleAdd(func() { d.show(found, err) })
	}()
	return d
}

func (d *apiRoutesDialog) show(found *goroutes.Result, err error) {
	if err != nil {
		d.summary.SetText("The Go files could not be read: " + err.Error())
		return
	}
	d.found = found
	text := fmt.Sprintf("%d route(s) in %d Go file(s).", len(found.Routes), found.Files)
	if len(found.Listen) > 0 {
		text += " The code listens on " + strings.Join(found.Listen, ", ") + "."
	}
	if len(found.Unparsed) > 0 {
		text += fmt.Sprintf(" %d file(s) with syntax errors were read in part.", len(found.Unparsed))
	}
	if len(found.Routes) == 0 {
		text += " Routes are recognised by how they are registered — HandleFunc, Get, POST and the like with the path written out — in net/http, chi, gin, echo, fiber, gorilla/mux and routers in their manner."
	}
	d.summary.SetText(text)
	d.add.SetSensitive(len(found.Routes) > 0)
	for _, r := range found.Routes {
		row := gtk.NewBox(gtk.OrientationHorizontal, 10)
		row.SetMarginTop(3)
		row.SetMarginBottom(3)
		row.SetMarginStart(8)
		row.SetMarginEnd(8)
		method := gtk.NewLabel(shortMethod(r.Method))
		method.AddCSSClass("pudim-method")
		method.AddCSSClass("pudim-method-" + strings.ToLower(r.Method))
		method.SetWidthChars(4)
		method.SetXAlign(0)
		path := gtk.NewLabel(r.Path)
		path.SetXAlign(0)
		path.SetHExpand(true)
		path.SetEllipsize(pango.EllipsizeMiddle)
		path.AddCSSClass("pudim-value")
		handler := gtk.NewLabel(r.Handler)
		handler.SetXAlign(1)
		handler.SetEllipsize(pango.EllipsizeEnd)
		handler.SetMaxWidthChars(34)
		handler.AddCSSClass("dim-label")
		file, line := routePlace(r)
		handler.SetTooltipText(fmt.Sprintf("%s:%d", file, line))
		row.Append(method)
		row.Append(path)
		row.Append(handler)
		d.list.Append(row)
	}
}

// routePlace is where to look for a route: its handler when that was
// found, else where it is registered.
func routePlace(r goroutes.Route) (string, int) {
	if r.HandlerFile != "" {
		return r.HandlerFile, r.HandlerLine
	}
	return r.File, r.Line
}

func (a *apiPanel) openRoute(r goroutes.Route) {
	file, line := routePlace(r)
	a.w.openFileAt(filepath.Join(a.w.root, filepath.FromSlash(file)), line, 0, false)
}

// importAll asks for the collection, offering the one selected in the
// tree, and adds the routes it has no request for.
func (d *apiRoutesDialog) importAll() {
	initial := filepath.Base(d.a.w.root)
	if row := d.a.selected(); row != nil {
		initial, _, _ = strings.Cut(row.node.ID, "/")
	}
	prompt(d.win, "Add the routes to which collection?", initial, "Add", func(name string) {
		d.importInto(name)
	})
}

func (d *apiRoutesDialog) importInto(collection string) {
	done, err := goroutes.Import(d.a.store, collection, d.found.Routes, d.found.Listen)
	d.a.reload()
	if err != nil {
		showError(d.win, "The routes could not be added", err)
		return
	}
	d.a.collapsed[collection] = false
	d.a.reload()
	d.a.selectID(collection)
	d.summary.SetText(fmt.Sprintf("%d request(s) created in %s; %d route(s) already had one.", len(done.Created), collection, done.Existing))
}

// goToHandler opens the Go function that answers the tab's request.
func (t *apiTab) goToHandler() {
	a := t.a
	req := t.collect()
	root := a.w.root
	go func() {
		found, err := goroutes.Discover(root)
		glib.IdleAdd(func() {
			if err != nil {
				showError(&a.w.win.Window, "The Go files could not be read", err)
				return
			}
			route, ok := goroutes.Find(found.Routes, req.Method, req.URL)
			if !ok {
				showError(&a.w.win.Window, "No handler found", fmt.Errorf(
					"no route in the project's Go code answers %s %s.\nRoutes are found by how they are registered; one whose path is built while the program runs is not seen",
					strings.ToUpper(req.Method), req.URL))
				return
			}
			a.lastRoute = &route
			a.openRoute(route)
		})
	}()
}

// The names the code dialog offers, in the order of apiclient.Langs,
// and the language each is highlighted as.
var (
	apiLangLabels = []string{"Go (net/http)", "Go test", "curl"}
	apiLangSyntax = []string{"go", "go", "sh"}
)

type apiCodeDialog struct {
	win  *gtk.Window
	lang *gtk.DropDown
	buf  *gtksource.Buffer
	note *gtk.Label
}

// showCode shows the tab's request as code. It is written from the
// request's file, so the dialog says when the tab has changes that are
// not in it yet.
func (t *apiTab) showCode() *apiCodeDialog {
	a := t.a
	d := &apiCodeDialog{}
	d.win = gtk.NewWindow()
	d.win.SetTransientFor(&a.w.win.Window)
	d.win.SetTitle(product.Name + " — " + t.id + " as code")
	d.win.SetDefaultSize(780, 560)

	d.lang = gtk.NewDropDownFromStrings(apiLangLabels)
	d.buf = gtksource.NewBuffer(nil)
	if scheme := gtksource.StyleSchemeManagerGetDefault().Scheme(a.w.theme); scheme != nil {
		d.buf.SetStyleScheme(scheme)
	}
	view := gtksource.NewViewWithBuffer(d.buf)
	view.SetMonospace(true)
	view.SetEditable(false)
	view.SetShowLineNumbers(true)
	scroll := gtk.NewScrolledWindow()
	scroll.SetVExpand(true)
	scroll.SetChild(view)
	d.note = gtk.NewLabel("")
	d.note.SetXAlign(0)
	d.note.SetHExpand(true)
	d.note.SetWrap(true)
	d.note.AddCSSClass("dim-label")
	d.note.AddCSSClass("caption")

	fill := func() {
		i := min(int(d.lang.Selected()), len(apiclient.Langs)-1)
		code, err := a.store.Code(apiclient.Langs[i], t.id, a.env)
		if err != nil {
			code = "// " + strings.ReplaceAll(err.Error(), "\n", "\n// ") + "\n"
		}
		d.buf.SetLanguage(gtksource.LanguageManagerGetDefault().Language(apiLangSyntax[i]))
		d.buf.SetText(code)
		note := "Secrets are not written in: the code reads them from the environment."
		if t.dirty() {
			note = "Written from the saved request: the changes in the tab are not in it. " + note
		}
		d.note.SetText(note)
	}
	d.lang.NotifyProperty("selected", fill)
	fill()

	top := gtk.NewBox(gtk.OrientationHorizontal, 8)
	top.Append(d.lang)
	top.Append(d.note)
	top.Append(textButton("copy", "", "Copy", "Copy the code", func() {
		start, end := d.buf.Bounds()
		a.w.win.Clipboard().SetText(d.buf.Text(start, end, false))
	}))
	body := gtk.NewBox(gtk.OrientationVertical, 10)
	body.SetMarginTop(14)
	body.SetMarginBottom(14)
	body.SetMarginStart(14)
	body.SetMarginEnd(14)
	body.Append(top)
	body.Append(scroll)
	d.win.SetChild(body)
	d.win.Present()
	return d
}
