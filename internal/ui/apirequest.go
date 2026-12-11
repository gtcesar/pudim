package ui

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	gtksource "github.com/diamondburned/gotk4-sourceview/pkg/gtksource/v5"
	"github.com/diamondburned/gotk4/pkg/gio/v2"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
	"github.com/diamondburned/gotk4/pkg/pango"

	"github.com/gtcesar/pudim/internal/apiclient"
)

// The authentication and body kinds, in the order the drop-downs list
// them.
var (
	apiAuthTypes  = []string{apiclient.AuthInherit, apiclient.AuthNone, apiclient.AuthBasic, apiclient.AuthBearer, apiclient.AuthAPIKey}
	apiAuthLabels = []string{"Inherit from the folder or collection", "No authentication", "Basic", "Bearer token", "API key"}
	apiBodyTypes  = []string{apiclient.BodyNone, apiclient.BodyJSON, apiclient.BodyXML, apiclient.BodyText,
		apiclient.BodyForm, apiclient.BodyMultipart, apiclient.BodyFile}
	apiBodyLabels = []string{"No body", "JSON", "XML", "Text", "Form (URL encoded)", "Multipart form", "File"}
)

// apiTab is one open request: the editor above, its response below.
type apiTab struct {
	a  *apiPanel
	id string
	// saved is the request as it is on disk, to tell whether the tab has
	// changes and to keep the fields the tab does not edit.
	saved apiclient.Request

	page  *gtk.Paned
	tab   *gtk.Box
	title *gtk.Label

	method  *gtk.DropDown
	url     *gtk.Entry
	sendBtn *gtk.Button
	params  *pairsEditor
	headers *pairsEditor
	tests   *apiTestsEditor

	authType                    *gtk.DropDown
	authPages                   *gtk.Stack
	authInherited               *gtk.Label
	authUser, authPass, authTok *gtk.Entry
	authKey, authValue          *gtk.Entry
	authIn                      *gtk.DropDown
	body                        apiBodyEditor
	res                         *apiResponse
	// loading is set while the widgets are filled from a request.
	loading bool
	// stop cancels the request in flight; nil when none is.
	stop context.CancelFunc
}

type apiBodyEditor struct {
	kind  *gtk.DropDown
	pages *gtk.Stack
	buf   *gtksource.Buffer
	view  *gtksource.View
	form  *pairsEditor
	parts *pairsEditor
	file  *gtk.Entry
}

func newAPITab(a *apiPanel, id string, req *apiclient.Request) *apiTab {
	t := &apiTab{a: a, id: id}

	t.method = gtk.NewDropDownFromStrings(apiclient.Methods)
	t.method.NotifyProperty("selected", t.changed)
	t.url = gtk.NewEntry()
	t.url.SetHExpand(true)
	t.url.SetPlaceholderText("{{base}}/path   ·   http://localhost:8080/path")
	t.url.AddCSSClass("pudim-value")
	t.url.ConnectChanged(t.changed)
	t.url.ConnectActivate(t.send)
	t.sendBtn = gtk.NewButtonWithLabel("Send")
	t.sendBtn.AddCSSClass("suggested-action")
	t.sendBtn.SetTooltipText("Send the request (⌘Enter)")
	t.sendBtn.ConnectClicked(func() {
		if t.stop != nil {
			t.cancel()
			return
		}
		t.send()
	})
	saveBtn := gtk.NewButtonWithLabel("Save")
	saveBtn.SetTooltipText("Save the request to its file (⌘S)")
	saveBtn.ConnectClicked(func() { t.save() })
	bar := gtk.NewBox(gtk.OrientationHorizontal, 6)
	bar.AddCSSClass("pudim-api-bar")
	bar.Append(t.method)
	bar.Append(t.url)
	bar.Append(t.sendBtn)
	bar.Append(saveBtn)
	for _, b := range []*gtk.Button{
		iconButton("file-code", "Show the request as code: Go, a Go test or curl", func() { t.showCode() }),
		iconButton("link", "Go to the Go function that answers this request", t.goToHandler),
	} {
		b.SetHasFrame(false)
		bar.Append(b)
	}

	t.params = newPairsEditor("parameter", "value", t.changed)
	t.headers = newPairsEditor("Header", "value", t.changed)
	sections := gtk.NewNotebook()
	sections.SetShowBorder(false)
	sections.SetVExpand(true)
	sections.AppendPage(t.params.widget, gtk.NewLabel("Params"))
	sections.AppendPage(t.newAuthPage(), gtk.NewLabel("Authorization"))
	sections.AppendPage(t.headers.widget, gtk.NewLabel("Headers"))
	sections.AppendPage(t.newBodyPage(), gtk.NewLabel("Body"))
	t.tests = newAPITestsEditor(t.changed)
	sections.AppendPage(t.tests.widget, gtk.NewLabel("Tests"))

	top := gtk.NewBox(gtk.OrientationVertical, 0)
	top.Append(bar)
	top.Append(sections)

	t.res = newAPIResponse(a)
	t.page = gtk.NewPaned(gtk.OrientationVertical)
	t.page.SetWideHandle(true)
	t.page.SetStartChild(top)
	t.page.SetEndChild(t.res.widget)
	t.page.SetPosition(190)
	t.page.SetShrinkStartChild(false)
	t.page.SetShrinkEndChild(false)

	t.title = gtk.NewLabel("")
	t.title.SetEllipsize(pango.EllipsizeMiddle)
	closeBtn := gtk.NewButton()
	closeBtn.SetChild(newIcon("x", 12, "dim"))
	closeBtn.SetHasFrame(false)
	closeBtn.SetTooltipText("Close (⌘W)")
	closeBtn.ConnectClicked(func() { a.close(t) })
	t.tab = gtk.NewBox(gtk.OrientationHorizontal, 6)
	t.tab.Append(newIcon("api", 14, "blue"))
	t.tab.Append(t.title)
	t.tab.Append(closeBtn)

	t.load(req)
	return t
}

func (t *apiTab) newAuthPage() gtk.Widgetter {
	entry := func(placeholder string) *gtk.Entry {
		e := gtk.NewEntry()
		e.SetPlaceholderText(placeholder)
		e.SetHExpand(true)
		e.ConnectChanged(t.changed)
		return e
	}
	field := func(label string, w gtk.Widgetter) *gtk.Box {
		l := gtk.NewLabel(label)
		l.SetXAlign(0)
		l.SetWidthChars(10)
		row := gtk.NewBox(gtk.OrientationHorizontal, 8)
		row.Append(l)
		row.Append(w)
		return row
	}
	page := func(children ...gtk.Widgetter) *gtk.Box {
		b := gtk.NewBox(gtk.OrientationVertical, 6)
		for _, c := range children {
			b.Append(c)
		}
		return b
	}

	t.authType = gtk.NewDropDownFromStrings(apiAuthLabels)
	t.authInherited = gtk.NewLabel("")
	t.authInherited.SetXAlign(0)
	t.authInherited.AddCSSClass("dim-label")
	none := gtk.NewLabel("The request is sent without an Authorization header.")
	none.SetXAlign(0)
	none.AddCSSClass("dim-label")
	t.authUser, t.authPass = entry("user"), entry("{{password}}")
	t.authTok = entry("{{token}}")
	t.authKey, t.authValue = entry("X-API-Key"), entry("{{api_key}}")
	t.authIn = gtk.NewDropDownFromStrings([]string{"In a header", "In the query"})
	t.authIn.NotifyProperty("selected", t.changed)

	t.authPages = gtk.NewStack()
	t.authPages.AddNamed(page(t.authInherited), apiclient.AuthInherit)
	t.authPages.AddNamed(page(none), apiclient.AuthNone)
	t.authPages.AddNamed(page(field("User", t.authUser), field("Password", t.authPass)), apiclient.AuthBasic)
	t.authPages.AddNamed(page(field("Token", t.authTok)), apiclient.AuthBearer)
	t.authPages.AddNamed(page(field("Name", t.authKey), field("Value", t.authValue), field("Sent", t.authIn)), apiclient.AuthAPIKey)
	t.authType.NotifyProperty("selected", func() {
		t.showAuthPage()
		t.changed()
	})

	// What is typed here goes into a file meant to be committed.
	hint := gtk.NewLabel("This is saved in the request's file, which is shared. Keep passwords and tokens in a secret " +
		"of the environment and write {{its_name}} here.")
	hint.SetXAlign(0)
	hint.SetWrap(true)
	hint.AddCSSClass("dim-label")
	hint.AddCSSClass("caption")

	box := gtk.NewBox(gtk.OrientationVertical, 10)
	box.SetMarginTop(10)
	box.SetMarginStart(10)
	box.SetMarginEnd(10)
	box.Append(field("Type", t.authType))
	box.Append(t.authPages)
	box.Append(hint)
	return box
}

func (t *apiTab) showAuthPage() {
	kind := apiAuthTypes[min(int(t.authType.Selected()), len(apiAuthTypes)-1)]
	t.authPages.SetVisibleChildName(kind)
	if kind != apiclient.AuthInherit {
		return
	}
	text := "Nothing above this request sets an authentication: it is sent without one."
	if auth := t.a.store.InheritedAuth(t.id); auth != nil {
		for i, kind := range apiAuthTypes {
			if kind == auth.Type {
				text = "Uses what the folder or the collection sets: " + apiAuthLabels[i] + "."
			}
		}
	}
	t.authInherited.SetText(text)
}

func (t *apiTab) newBodyPage() gtk.Widgetter {
	b := &t.body
	b.kind = gtk.NewDropDownFromStrings(apiBodyLabels)
	b.buf = gtksource.NewBuffer(nil)
	if scheme := gtksource.StyleSchemeManagerGetDefault().Scheme(t.a.w.theme); scheme != nil {
		b.buf.SetStyleScheme(scheme)
	}
	b.buf.ConnectChanged(t.changed)
	b.view = gtksource.NewViewWithBuffer(b.buf)
	b.view.SetMonospace(true)
	b.view.SetAutoIndent(true)
	b.view.SetTabWidth(2)
	b.view.SetShowLineNumbers(true)
	text := gtk.NewScrolledWindow()
	text.SetChild(b.view)
	text.SetVExpand(true)

	b.form = newPairsEditor("field", "value", t.changed)
	b.parts = newPartsEditor(t.changed)
	b.file = gtk.NewEntry()
	b.file.SetHExpand(true)
	b.file.SetPlaceholderText("path/in/the/project")
	b.file.ConnectChanged(t.changed)
	fileRow := gtk.NewBox(gtk.OrientationHorizontal, 6)
	fileRow.SetMarginTop(10)
	fileRow.SetMarginStart(10)
	fileRow.SetMarginEnd(10)
	fileRow.SetVAlign(gtk.AlignStart)
	fileRow.Append(b.file)
	fileRow.Append(textButton("folder-open", "", "Choose…", "Pick a file inside the project", t.chooseBodyFile))

	none := gtk.NewLabel("The request is sent without a body.")
	none.AddCSSClass("dim-label")
	none.SetVAlign(gtk.AlignStart)
	none.SetMarginTop(14)

	b.pages = gtk.NewStack()
	b.pages.SetVExpand(true)
	b.pages.AddNamed(none, "none")
	b.pages.AddNamed(text, "text")
	b.pages.AddNamed(b.form.widget, "form")
	b.pages.AddNamed(b.parts.widget, "parts")
	b.pages.AddNamed(fileRow, "file")

	format := gtk.NewButtonWithLabel("Format")
	format.SetTooltipText("Lay the JSON or XML out for reading")
	format.ConnectClicked(t.formatBody)
	b.kind.NotifyProperty("selected", func() {
		t.showBodyPage()
		kind := t.bodyKind()
		format.SetVisible(kind == apiclient.BodyJSON || kind == apiclient.BodyXML)
		t.changed()
	})
	format.SetVisible(false)

	bar := gtk.NewBox(gtk.OrientationHorizontal, 8)
	bar.SetMarginTop(6)
	bar.SetMarginBottom(4)
	bar.SetMarginStart(10)
	bar.Append(b.kind)
	bar.Append(format)
	box := gtk.NewBox(gtk.OrientationVertical, 0)
	box.Append(bar)
	box.Append(b.pages)
	return box
}

func (t *apiTab) bodyKind() string {
	return apiBodyTypes[min(int(t.body.kind.Selected()), len(apiBodyTypes)-1)]
}

func (t *apiTab) showBodyPage() {
	kind, page := t.bodyKind(), "text"
	switch kind {
	case apiclient.BodyNone:
		page = "none"
	case apiclient.BodyForm:
		page = "form"
	case apiclient.BodyMultipart:
		page = "parts"
	case apiclient.BodyFile:
		page = "file"
	}
	t.body.pages.SetVisibleChildName(page)
	lang := map[string]string{apiclient.BodyJSON: "json", apiclient.BodyXML: "xml"}[kind]
	t.body.buf.SetLanguage(gtksource.LanguageManagerGetDefault().Language(lang))
}

func (t *apiTab) bodyText() string {
	start, end := t.body.buf.Bounds()
	return t.body.buf.Text(start, end, true)
}

func (t *apiTab) formatBody() {
	kind := map[string]string{apiclient.BodyJSON: apiclient.KindJSON, apiclient.BodyXML: apiclient.KindXML}[t.bodyKind()]
	pretty, ok := apiclient.Pretty(kind, []byte(t.bodyText()))
	if !ok {
		// A body with {{variables}} outside strings is not valid JSON
		// until they are filled in, and that is fine.
		t.a.w.run.status.SetText("The body does not parse as it is, so it was left alone")
		return
	}
	t.body.buf.SetText(strings.TrimRight(pretty, "\n"))
}

func (t *apiTab) chooseBodyFile() {
	dialog := gtk.NewFileDialog()
	dialog.SetTitle("File to send")
	t.a.w.dialog = dialog
	dialog.SetInitialFolder(gio.NewFileForPath(t.a.w.root))
	dialog.Open(context.Background(), &t.a.w.win.Window, func(res gio.AsyncResulter) {
		file, err := dialog.OpenFinish(res)
		if err != nil || file == nil {
			return
		}
		path := file.Path()
		if real, err := filepath.EvalSymlinks(path); err == nil {
			path = real
		}
		if !inside(t.a.w.root, path) {
			showError(&t.a.w.win.Window, "That file is outside the project",
				fmt.Errorf("a request can only send files from inside the project: the request's file is shared, and a path into your home would mean something else on another machine"))
			return
		}
		rel, _ := filepath.Rel(t.a.w.root, path)
		t.body.file.SetText(filepath.ToSlash(rel))
	})
}

// load fills the tab from a request and makes it the saved state.
func (t *apiTab) load(req *apiclient.Request) {
	t.loading = true
	t.saved = *req
	for i, m := range apiclient.Methods {
		if m == strings.ToUpper(req.Method) {
			t.method.SetSelected(uint(i))
		}
	}
	t.url.SetText(req.URL)
	t.params.set(req.Params)
	t.headers.set(req.Headers)

	auth := apiclient.Auth{Type: apiclient.AuthInherit}
	if req.Auth != nil && req.Auth.Type != "" {
		auth = *req.Auth
	}
	for i, kind := range apiAuthTypes {
		if kind == auth.Type {
			t.authType.SetSelected(uint(i))
		}
	}
	t.authUser.SetText(auth.Username)
	t.authPass.SetText(auth.Password)
	t.authTok.SetText(auth.Token)
	t.authKey.SetText(auth.Key)
	t.authValue.SetText(auth.Value)
	t.authIn.SetSelected(0)
	if auth.In == "query" {
		t.authIn.SetSelected(1)
	}
	t.showAuthPage()

	body := apiclient.Body{Type: apiclient.BodyNone}
	if req.Body != nil && req.Body.Type != "" {
		body = *req.Body
	}
	for i, kind := range apiBodyTypes {
		if kind == body.Type {
			t.body.kind.SetSelected(uint(i))
		}
	}
	t.body.buf.BeginIrreversibleAction()
	t.body.buf.SetText(body.Text)
	t.body.buf.EndIrreversibleAction()
	t.body.form.set(body.Form)
	t.body.parts.setParts(body.Parts)
	t.body.file.SetText(body.File)
	t.showBodyPage()
	t.tests.set(req.Tests, req.Extract)
	t.loading = false
	t.updateTitle()
}

// collect builds the request the tab shows. What the tab has no field
// for (cookies, the timeout, the notes, a content type typed by hand in
// the file) is carried over from the saved request.
func (t *apiTab) collect() *apiclient.Request {
	r := t.saved
	r.Method = apiclient.Methods[min(int(t.method.Selected()), len(apiclient.Methods)-1)]
	r.URL = strings.TrimSpace(t.url.Text())
	r.Params = t.params.get()
	r.Headers = t.headers.get()
	r.Tests = t.tests.getChecks()
	r.Extract = t.tests.getExtracts()

	r.Auth = nil
	switch kind := apiAuthTypes[min(int(t.authType.Selected()), len(apiAuthTypes)-1)]; kind {
	case apiclient.AuthNone:
		r.Auth = &apiclient.Auth{Type: kind}
	case apiclient.AuthBasic:
		r.Auth = &apiclient.Auth{Type: kind, Username: t.authUser.Text(), Password: t.authPass.Text()}
	case apiclient.AuthBearer:
		r.Auth = &apiclient.Auth{Type: kind, Token: t.authTok.Text()}
	case apiclient.AuthAPIKey:
		r.Auth = &apiclient.Auth{Type: kind, Key: t.authKey.Text(), Value: t.authValue.Text()}
		if t.authIn.Selected() == 1 {
			r.Auth.In = "query"
		}
	}

	contentType := ""
	if t.saved.Body != nil {
		contentType = t.saved.Body.ContentType
	}
	r.Body = nil
	switch kind := t.bodyKind(); kind {
	case apiclient.BodyJSON, apiclient.BodyXML, apiclient.BodyText:
		r.Body = &apiclient.Body{Type: kind, Text: t.bodyText(), ContentType: contentType}
	case apiclient.BodyForm:
		r.Body = &apiclient.Body{Type: kind, Form: t.body.form.get(), ContentType: contentType}
	case apiclient.BodyMultipart:
		r.Body = &apiclient.Body{Type: kind, Parts: t.body.parts.parts()}
	case apiclient.BodyFile:
		r.Body = &apiclient.Body{Type: kind, File: t.body.file.Text(), ContentType: contentType}
	}
	return &r
}

func (t *apiTab) name() string { return t.id[strings.LastIndex(t.id, "/")+1:] }

// dirty reports whether the tab differs from the file. The two are
// compared as they would be written, so that an empty list and a
// missing one are the same thing.
func (t *apiTab) dirty() bool {
	now, _ := json.Marshal(t.collect())
	saved := t.saved
	if saved.Auth != nil && (saved.Auth.Type == "" || saved.Auth.Type == apiclient.AuthInherit) {
		saved.Auth = nil
	}
	if saved.Body != nil && (saved.Body.Type == "" || saved.Body.Type == apiclient.BodyNone) {
		saved.Body = nil
	}
	saved.Method = strings.ToUpper(saved.Method)
	was, _ := json.Marshal(&saved)
	return string(now) != string(was)
}

func (t *apiTab) changed() {
	if !t.loading {
		t.updateTitle()
	}
}

func (t *apiTab) updateTitle() {
	title := t.name()
	if t.dirty() {
		title = "● " + title
	}
	t.title.SetText(title)
	t.title.SetWidthChars(min(len([]rune(title)), maxTabChars))
	t.title.SetMaxWidthChars(maxTabChars)
	t.title.SetTooltipText(t.id)
}

func (t *apiTab) setID(id string) {
	t.id = id
	t.saved.Name = t.name()
	t.updateTitle()
}

// save writes the request to its file.
func (t *apiTab) save() bool {
	r := t.collect()
	if err := t.a.store.SaveRequest(t.id, r); err != nil {
		showError(&t.a.w.win.Window, "Cannot save "+t.name(), err)
		return false
	}
	t.saved = *r
	t.updateTitle()
	t.a.reload()
	return true
}

func (t *apiTab) cancel() {
	if t.stop != nil {
		t.stop()
	}
}

// send sends the request as the tab shows it, saved or not, with the
// environment chosen in the window.
func (t *apiTab) send() {
	if t.stop != nil {
		return
	}
	a := t.a
	req := t.collect()
	scope, err := a.store.Scope(t.id, a.env, nil)
	if err != nil {
		t.res.showError("The environment cannot be read", err.Error())
		return
	}
	// What earlier responses in this window set.
	scope.SetRuntime(a.runtime)
	prepared, err := a.store.Prepare(t.id, req, scope)
	if err != nil {
		t.res.showError("The request cannot be sent", err.Error())
		return
	}
	if len(prepared.Missing) > 0 {
		where := "no environment is selected"
		if a.env != "" {
			where = "the environment is " + a.env
		}
		t.res.showError("Undefined variables: "+strings.Join(prepared.Missing, ", "),
			"Nothing was sent. Define them in the environment, the collection or the project ("+where+").")
		return
	}
	if scope.Protected && !prepared.ReadOnly() {
		choose(&a.w.win.Window, "Send "+prepared.Method+" to "+a.env+"?",
			a.env+" is a protected environment, and this request changes things there.\n"+prepared.DisplayURL,
			[]string{"Cancel", "Send"},
			func(choice int) {
				if choice == 1 {
					t.dispatch(req, scope, prepared)
				}
			})
		return
	}
	t.dispatch(req, scope, prepared)
}

func (t *apiTab) dispatch(req *apiclient.Request, scope *apiclient.Scope, prepared *apiclient.Prepared) {
	a := t.a
	sender, err := a.store.NewSender()
	if err != nil {
		t.res.showError("The project's API settings cannot be used", err.Error())
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.stop = cancel
	t.sendBtn.SetLabel("Cancel")
	t.sendBtn.RemoveCSSClass("suggested-action")
	t.res.showSending(prepared.Method + " " + prepared.DisplayURL)
	id := t.id
	go func() {
		res, err := sender.Send(ctx, prepared)
		cancelled := ctx.Err() == context.Canceled
		cancel()
		glib.IdleAdd(func() {
			t.stop = nil
			t.sendBtn.SetLabel("Send")
			t.sendBtn.AddCSSClass("suggested-action")
			// The history is this machine's; failing to write it is
			// not worth interrupting the answer for.
			_ = a.store.Record(id, scope, prepared, res, err)
			switch {
			case cancelled:
				t.res.showError("Cancelled", "The request was stopped before an answer arrived.")
			case err != nil:
				t.res.showError("No response", prepared.Redact(scope, err))
			default:
				t.res.show(res)
				values, problems := apiclient.Extracted(req, res)
				var set []string
				for _, name := range sortedNames(values) {
					a.runtime[name] = values[name]
					set = append(set, name)
				}
				t.res.showTests(a.store.Check(req, res, scope), set, problems)
			}
		})
	}()
}
