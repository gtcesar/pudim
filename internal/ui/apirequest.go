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
	"github.com/gtcesar/pudim/internal/process"
)

// flatText is text on one line and no longer than limit characters.
func flatText(text string, limit int) string {
	text = strings.Join(strings.Fields(text), " ")
	if r := []rune(text); len(r) > limit {
		return string(r[:limit]) + "…"
	}
	return text
}

// The authentication and body kinds, in the order the drop-downs list
// them.
var (
	apiAuthTypes = []string{apiclient.AuthInherit, apiclient.AuthNone, apiclient.AuthBasic, apiclient.AuthBearer, apiclient.AuthAPIKey,
		apiclient.AuthOAuth2}
	apiAuthLabels = []string{"Inherit from the folder or collection", "No authentication", "Basic", "Bearer token", "API key", "OAuth 2.0"}
	apiBodyTypes  = []string{apiclient.BodyNone, apiclient.BodyJSON, apiclient.BodyXML, apiclient.BodyText,
		apiclient.BodyForm, apiclient.BodyMultipart, apiclient.BodyFile, apiclient.BodyGraphQL}
	apiBodyLabels = []string{"No body", "JSON", "XML", "Text", "Form (URL encoded)", "Multipart form", "File", "GraphQL"}
	// apiGrantLabels goes with apiclient.Grants.
	apiGrantLabels = []string{"Client credentials (the application itself)", "Authorization code (sign in with the browser)", "Password (a user's name and password)"}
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
	// messages are what a WebSocket request says once it is open.
	messages *pairsEditor

	authType                    *gtk.DropDown
	authPages                   *gtk.Stack
	authInherited               *gtk.Label
	authUser, authPass, authTok *gtk.Entry
	authKey, authValue          *gtk.Entry
	authIn                      *gtk.DropDown
	oauth                       apiOAuthEditor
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
	// vars holds a GraphQL query's variables; varsBox is shown under
	// the query for that kind of body only.
	vars    *gtksource.Buffer
	varsBox *gtk.Box
}

// apiOAuthEditor is the OAuth 2.0 page of the authentication. What it
// has no field for (the audience, a fixed redirect address, where the
// client's secret goes) is kept from the saved request.
type apiOAuthEditor struct {
	grant                     *gtk.DropDown
	tokenURL, authURL         *gtk.Entry
	clientID, clientSecret    *gtk.Entry
	scope, user, pass         *gtk.Entry
	authRow, userRow, passRow *gtk.Box
	get, forget               *gtk.Button
	status                    *gtk.Label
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
	t.sendBtn.SetTooltipText(shortcut("Send the request (⌘Enter)"))
	t.sendBtn.ConnectClicked(func() {
		if t.stop != nil {
			t.cancel()
			return
		}
		t.send()
	})
	saveBtn := gtk.NewButtonWithLabel("Save")
	saveBtn.SetTooltipText(shortcut("Save the request to its file (⌘S)"))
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
	t.messages = newPairsEditor("label (optional)", "message", t.changed)
	messagesHint := gtk.NewLabel("For a WebSocket, an address that starts with ws:// or wss://: these are sent, in order, once it is open. " +
		"More can be typed while it is listened to.")
	messagesHint.SetXAlign(0)
	messagesHint.SetWrap(true)
	messagesHint.SetMarginStart(10)
	messagesHint.SetMarginEnd(10)
	messagesHint.SetMarginBottom(6)
	messagesHint.AddCSSClass("dim-label")
	messagesHint.AddCSSClass("caption")
	messagesPage := gtk.NewBox(gtk.OrientationVertical, 0)
	t.messages.widget.SetVExpand(true)
	messagesPage.Append(t.messages.widget)
	messagesPage.Append(messagesHint)
	sections.AppendPage(messagesPage, gtk.NewLabel("Messages"))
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
	closeBtn.SetTooltipText(shortcut("Close (⌘W)"))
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
		l.SetWidthChars(12)
		row := gtk.NewBox(gtk.OrientationHorizontal, 8)
		row.SetHExpand(true)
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

	o := &t.oauth
	o.grant = gtk.NewDropDownFromStrings(apiGrantLabels)
	o.tokenURL, o.authURL = entry("https://id.example.com/oauth/token"), entry("https://id.example.com/oauth/authorize")
	o.clientID, o.clientSecret = entry("{{client_id}}"), entry("{{client_secret}}")
	o.scope, o.user, o.pass = entry("read write"), entry("user"), entry("{{password}}")
	o.authRow, o.userRow, o.passRow = field("Sign-in URL", o.authURL), field("User", o.user), field("Password", o.pass)
	o.get = gtk.NewButtonWithLabel("Get a token")
	o.get.ConnectClicked(t.getToken)
	forget := gtk.NewButtonWithLabel("Forget tokens")
	forget.SetTooltipText("Drop every OAuth 2.0 token remembered on this machine for this project")
	forget.ConnectClicked(func() {
		n, err := t.a.store.ForgetTokens()
		if err != nil {
			o.status.SetText(err.Error())
			return
		}
		o.status.SetText(fmt.Sprintf("%d token(s) forgotten.", n))
	})
	o.status = gtk.NewLabel("")
	o.status.SetXAlign(0)
	o.status.SetWrap(true)
	o.status.SetHExpand(true)
	o.status.AddCSSClass("dim-label")
	o.forget = forget
	o.grant.NotifyProperty("selected", func() {
		t.showGrant()
		t.changed()
	})
	oauthPage := gtk.NewScrolledWindow()
	oauthPage.SetPolicy(gtk.PolicyNever, gtk.PolicyAutomatic)
	oauthPage.SetVExpand(true)
	// Two fields to a row: the page shares the height with the
	// response, and one to a row would leave the buttons out of sight.
	side := func(children ...gtk.Widgetter) *gtk.Box {
		row := gtk.NewBox(gtk.OrientationHorizontal, 16)
		for _, c := range children {
			row.Append(c)
		}
		return row
	}
	oauthPage.SetChild(page(side(field("Grant", o.grant), field("Scope", o.scope)), side(field("Token URL", o.tokenURL), o.authRow),
		side(field("Client ID", o.clientID), field("Client secret", o.clientSecret)), side(o.userRow, o.passRow), o.status))
	t.authPages.AddNamed(oauthPage, apiclient.AuthOAuth2)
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
	// The buttons sit beside the type so that they stay in sight
	// however little height the page has.
	typeRow := field("Type", t.authType)
	typeRow.Append(t.oauth.get)
	typeRow.Append(t.oauth.forget)
	box.Append(typeRow)
	box.Append(t.authPages)
	box.Append(hint)
	return box
}

// grant is the grant the OAuth 2.0 page shows.
func (t *apiTab) grant() string {
	return apiclient.Grants[min(int(t.oauth.grant.Selected()), len(apiclient.Grants)-1)]
}

func (t *apiTab) showGrant() {
	o, grant := &t.oauth, t.grant()
	o.authRow.SetVisible(grant == apiclient.GrantCode)
	o.userRow.SetVisible(grant == apiclient.GrantPassword)
	o.passRow.SetVisible(grant == apiclient.GrantPassword)
	o.get.SetLabel("Get a token")
	if grant == apiclient.GrantCode {
		o.get.SetLabel("Sign in…")
	}
}

// getToken asks for a new token with the settings as the page shows
// them, opening the browser when the grant takes the user signing in.
func (t *apiTab) getToken() {
	if t.stop != nil {
		return
	}
	scope, err := t.a.store.Scope(t.id, t.a.env, nil)
	if err != nil {
		t.oauth.status.SetText(err.Error())
		return
	}
	scope.SetRuntime(t.a.runtime)
	t.authorize(t.collect(), scope, true, func(info *apiclient.TokenInfo) {
		t.res.showMessage("Token remembered", "It is kept on this machine only and sent with the request. Press Send.", false)
	})
}

// authorize gets the request's OAuth 2.0 token away from the GTK thread
// and calls then on it when there is one. The token goes into scope.
func (t *apiTab) authorize(req *apiclient.Request, scope *apiclient.Scope, fresh bool, then func(*apiclient.TokenInfo)) {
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
	t.oauth.get.SetSensitive(false)
	t.res.showMessage("Getting the token…", "Asking the OAuth 2.0 server.", true)
	id := t.id
	go func() {
		info, err := a.store.Authorize(ctx, sender, id, req, scope, apiclient.AuthorizeOptions{Fresh: fresh, Open: func(address string) error {
			glib.IdleAdd(func() {
				t.res.showMessage("Waiting for the sign-in…", "Finish signing in in the browser; Cancel stops waiting.", true)
			})
			return process.Browse(ctx, address)
		}})
		cancel()
		glib.IdleAdd(func() {
			t.stop = nil
			t.sendBtn.SetLabel("Send")
			t.sendBtn.AddCSSClass("suggested-action")
			t.oauth.get.SetSensitive(true)
			if err != nil {
				t.oauth.status.SetText("No token: " + err.Error())
				t.res.showError("No token", err.Error())
				return
			}
			status := "Token from " + info.Host + " (" + info.From + ")"
			if !info.Expires.IsZero() {
				status += ", good until " + info.Expires.Local().Format("15:04")
			}
			t.oauth.status.SetText(status + ".")
			then(info)
		})
	}()
}

func (t *apiTab) showAuthPage() {
	kind := apiAuthTypes[min(int(t.authType.Selected()), len(apiAuthTypes)-1)]
	t.authPages.SetVisibleChildName(kind)
	t.oauth.get.SetVisible(kind == apiclient.AuthOAuth2)
	t.oauth.forget.SetVisible(kind == apiclient.AuthOAuth2)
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
	scrolled := gtk.NewScrolledWindow()
	scrolled.SetChild(b.view)
	scrolled.SetVExpand(true)

	b.vars = gtksource.NewBuffer(nil)
	if scheme := gtksource.StyleSchemeManagerGetDefault().Scheme(t.a.w.theme); scheme != nil {
		b.vars.SetStyleScheme(scheme)
	}
	b.vars.SetLanguage(gtksource.LanguageManagerGetDefault().Language("json"))
	b.vars.ConnectChanged(t.changed)
	varsView := gtksource.NewViewWithBuffer(b.vars)
	varsView.SetMonospace(true)
	varsView.SetAutoIndent(true)
	varsView.SetTabWidth(2)
	varsScrolled := gtk.NewScrolledWindow()
	varsScrolled.SetChild(varsView)
	varsScrolled.SetMinContentHeight(84)
	varsLabel := gtk.NewLabel("Variables, as a JSON object")
	varsLabel.SetXAlign(0)
	varsLabel.SetMarginStart(10)
	varsLabel.SetMarginTop(4)
	varsLabel.SetMarginBottom(2)
	varsLabel.AddCSSClass("dim-label")
	varsLabel.AddCSSClass("caption")
	b.varsBox = gtk.NewBox(gtk.OrientationVertical, 0)
	b.varsBox.Append(gtk.NewSeparator(gtk.OrientationHorizontal))
	b.varsBox.Append(varsLabel)
	b.varsBox.Append(varsScrolled)
	b.varsBox.SetVisible(false)
	text := gtk.NewBox(gtk.OrientationVertical, 0)
	text.Append(scrolled)
	text.Append(b.varsBox)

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
	lang := map[string]string{apiclient.BodyJSON: "json", apiclient.BodyXML: "xml", apiclient.BodyGraphQL: "graphql"}[kind]
	t.body.buf.SetLanguage(gtksource.LanguageManagerGetDefault().Language(lang))
	t.body.varsBox.SetVisible(kind == apiclient.BodyGraphQL)
}

func (t *apiTab) bodyVars() string {
	start, end := t.body.vars.Bounds()
	return t.body.vars.Text(start, end, true)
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
	o := &t.oauth
	o.grant.SetSelected(0)
	for i, grant := range apiclient.Grants {
		if grant == auth.Grant {
			o.grant.SetSelected(uint(i))
		}
	}
	o.tokenURL.SetText(auth.TokenURL)
	o.authURL.SetText(auth.AuthURL)
	o.clientID.SetText(auth.ClientID)
	o.clientSecret.SetText(auth.ClientSecret)
	o.scope.SetText(auth.Scope)
	if auth.Type == apiclient.AuthOAuth2 {
		o.user.SetText(auth.Username)
		o.pass.SetText(auth.Password)
	} else {
		o.user.SetText("")
		o.pass.SetText("")
	}
	o.status.SetText("")
	t.showGrant()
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
	t.body.vars.BeginIrreversibleAction()
	t.body.vars.SetText(body.Variables)
	t.body.vars.EndIrreversibleAction()
	t.body.form.set(body.Form)
	t.body.parts.setParts(body.Parts)
	t.body.file.SetText(body.File)
	t.showBodyPage()
	t.messages.set(req.Messages)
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
	r.Messages = t.messages.get()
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
	case apiclient.AuthOAuth2:
		o := &t.oauth
		auth := apiclient.Auth{Type: kind}
		if s := t.saved.Auth; s != nil && s.Type == kind {
			auth.Audience, auth.RedirectURL, auth.ClientIn = s.Audience, s.RedirectURL, s.ClientIn
		}
		auth.Grant = t.grant()
		if s := t.saved.Auth; auth.Grant == apiclient.GrantClient && s != nil && s.Type == kind && s.Grant == "" {
			// The file leaves the usual grant out, and stays as it is.
			auth.Grant = ""
		}
		auth.TokenURL, auth.ClientID, auth.ClientSecret = strings.TrimSpace(o.tokenURL.Text()), o.clientID.Text(), o.clientSecret.Text()
		auth.Scope = strings.TrimSpace(o.scope.Text())
		switch auth.Grant {
		case apiclient.GrantCode:
			auth.AuthURL = strings.TrimSpace(o.authURL.Text())
		case apiclient.GrantPassword:
			auth.Username, auth.Password = o.user.Text(), o.pass.Text()
		}
		r.Auth = &auth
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
	case apiclient.BodyGraphQL:
		r.Body = &apiclient.Body{Type: kind, Text: t.bodyText(), Variables: strings.TrimSpace(t.bodyVars())}
		if s := t.saved.Body; s != nil && s.Type == kind {
			r.Body.Operation = s.Operation
		}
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
	// One more than the text: the width is in average characters, and a
	// short name of wide ones ("me") would not fit in its own count.
	t.title.SetWidthChars(min(len([]rune(title))+1, maxTabChars))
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
	if a.store.UsesOAuth(t.id, req) {
		// The token comes first, and may take the network or the user
		// in a browser; the question about a protected environment
		// comes before either.
		method := strings.ToUpper(req.Method)
		ask := func(asked bool) {
			t.authorize(req, scope, false, func(*apiclient.TokenInfo) { t.prepareAndSend(req, scope, asked) })
		}
		if scope.Protected && !(&apiclient.Prepared{Method: method}).ReadOnly() {
			choose(&a.w.win.Window, "Send "+method+" to "+a.env+"?",
				a.env+" is a protected environment, and this request changes things there.",
				[]string{"Cancel", "Send"},
				func(choice int) {
					if choice == 1 {
						ask(true)
					}
				})
			return
		}
		// A WebSocket still gets the question, once its address is known.
		ask(false)
		return
	}
	t.prepareAndSend(req, scope, false)
}

// prepareAndSend fills the request in and sends it. confirmed says the
// user was already asked about a protected environment.
func (t *apiTab) prepareAndSend(req *apiclient.Request, scope *apiclient.Scope, confirmed bool) {
	a := t.a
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
	if scope.Protected && !prepared.ReadOnly() && !confirmed {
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
	// The events of a stream show as they arrive; Cancel stops the
	// listening and keeps what came.
	stream := prepared.Stream
	events := 0
	what, last := "event", "Last: "
	if prepared.WebSocket {
		// Somebody is here to close it, and to say more meanwhile.
		what, stream.KeepOpen = "message", true
		outgoing := make(chan string, 16)
		stream.Outgoing = outgoing
		t.res.showMessage("Connecting…", prepared.DisplayURL, true)
		stream.OnOpen = func() {
			glib.IdleAdd(func() {
				if t.stop != nil && events == 0 {
					t.res.showMessage("Open", "Nothing was said yet. Type a message below, or Cancel to close.", true)
				}
			})
		}
		t.res.startLive(func(text string) {
			select {
			case outgoing <- text:
			default: // nobody is taking them: the connection is gone
			}
		})
	}
	stream.OnEvent = func(e apiclient.Event) {
		glib.IdleAdd(func() {
			if t.stop == nil {
				return
			}
			events++
			label := e.Type
			if prepared.WebSocket {
				label = "←"
				if e.Sent {
					label = "→"
				}
			}
			t.res.showMessage(fmt.Sprintf("Listening… %d %s(s)", events, what),
				last+flatText(scope.Redact(label+"  "+e.Data), 300)+"\nCancel stops listening and shows what arrived.", true)
		})
	}
	go func() {
		res, err := sender.SendStream(ctx, prepared, stream)
		// A stream that was being listened to has an answer to show.
		cancelled := ctx.Err() == context.Canceled && err != nil
		cancel()
		glib.IdleAdd(func() {
			t.stop = nil
			t.res.stopLive()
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
