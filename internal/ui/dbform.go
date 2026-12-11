package ui

import (
	"context"
	"regexp"
	"strconv"
	"strings"

	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"

	"github.com/gtcesar/pudim/internal/database"
	"github.com/gtcesar/pudim/internal/product"
)

// dbForm is the window where a connection is made or changed. Nothing is
// saved, and no password goes anywhere, until Save; Test opens the
// connection as the form has it and closes it again.
type dbForm struct {
	p   *dbPanel
	win *gtk.Window
	// old is the connection being changed; nil for a new one.
	old *database.Connection

	name, id                   *gtk.Entry
	driver, scope, environment *gtk.DropDown
	host, port, user, db, file *gtk.Entry
	password                   *gtk.PasswordEntry
	readOnly                   *gtk.CheckButton
	timeout                    *gtk.Entry
	// server holds the rows a file needs none of; fileRow the opposite.
	server  []gtk.Widgetter
	fileRow []gtk.Widgetter

	tlsMode                           *gtk.DropDown
	tlsCA, tlsCert, tlsKey, tlsName   *gtk.Entry
	sshOn                             *gtk.CheckButton
	sshHost, sshPort, sshUser, sshKey *gtk.Entry
	sshSecret                         *gtk.PasswordEntry
	network                           []gtk.Widgetter // the TLS and SSH pages

	result *gtk.Label
	test   *gtk.Button
	// testing cancels the test that is running.
	testing context.CancelFunc
}

var (
	dbScopes   = []string{database.ScopeProject, database.ScopeGlobal}
	dbTLSModes = []string{"", database.TLSRequire, database.TLSVerifyCA, database.TLSVerifyFull}
	notInID    = regexp.MustCompile(`[^a-z0-9._-]+`)
)

// edit opens the form on a connection, or on a new one when c is nil.
func (p *dbPanel) edit(c *database.Connection) *dbForm {
	f := &dbForm{p: p, old: c}
	f.win = gtk.NewWindow()
	f.win.SetTransientFor(&p.w.win.Window)
	f.win.SetModal(true)
	f.win.SetResizable(false)
	f.win.SetTitle(product.Name)

	entry := func(placeholder string, width int) *gtk.Entry {
		e := gtk.NewEntry()
		e.SetPlaceholderText(placeholder)
		e.SetWidthChars(width)
		e.SetHExpand(true)
		return e
	}
	drop := func(labels ...string) *gtk.DropDown {
		d := gtk.NewDropDownFromStrings(labels)
		d.SetHExpand(true)
		return d
	}
	// grid lays labels and fields in two columns; add returns the two
	// widgets of a row, to show and hide together.
	grid := func() (*gtk.Grid, func(label string, field gtk.Widgetter) []gtk.Widgetter) {
		g := gtk.NewGrid()
		g.SetRowSpacing(6)
		g.SetColumnSpacing(10)
		g.SetMarginTop(12)
		g.SetMarginBottom(8)
		g.SetMarginStart(4)
		g.SetMarginEnd(4)
		row := 0
		return g, func(label string, field gtk.Widgetter) []gtk.Widgetter {
			l := gtk.NewLabel(label)
			l.SetXAlign(1)
			l.AddCSSClass("dim-label")
			g.Attach(l, 0, row, 1, 1)
			g.Attach(field, 1, row, 1, 1)
			row++
			return []gtk.Widgetter{l, field}
		}
	}

	general, add := grid()
	f.name = entry("Shop (production)", 34)
	f.id = entry("shop-prod", 34)
	f.id.SetTooltipText("What the command line and agents call the connection. Lower-case letters, digits, '.', '_' and '-'. It does not change afterwards.")
	f.driver = drop("MySQL", "MariaDB", "PostgreSQL", "SQLite", "SQL Server")
	f.scope = drop("With the project (.pudim/db, shared with the team)", "With my own connections (this machine only)")
	f.environment = drop("Not said", "Development", "Staging", "Production")
	f.host, f.port = entry("127.0.0.1", 22), entry("default", 6)
	f.port.SetHExpand(false)
	hostPort := gtk.NewBox(gtk.OrientationHorizontal, 6)
	hostPort.Append(f.host)
	hostPort.Append(f.port)
	f.user, f.db = entry("", 34), entry("the server's default", 34)
	f.password = gtk.NewPasswordEntry()
	f.password.SetShowPeekIcon(true)
	f.password.SetHExpand(true)
	f.file = entry("data/app.db", 34)
	f.file.SetTooltipText("The SQLite file. A path that is not absolute is relative to the project. It has to exist: a mistyped path is an error, not a new database.")
	f.readOnly = gtk.NewCheckButtonWithLabel("Read-only")
	f.readOnly.SetTooltipText("Asks the server itself to refuse changes on this connection, where the server can be asked.")
	f.timeout = entry(strconv.Itoa(int(database.DefaultTimeout.Seconds())), 6)
	f.timeout.SetHExpand(false)
	options := gtk.NewBox(gtk.OrientationHorizontal, 14)
	options.Append(f.readOnly)
	seconds := gtk.NewLabel("Timeout (s)")
	seconds.AddCSSClass("dim-label")
	options.Append(seconds)
	options.Append(f.timeout)

	add("Name", f.name)
	add("Id", f.id)
	add("Server", f.driver)
	add("Kept", f.scope)
	add("Environment", f.environment)
	f.server = append(f.server, add("Host", hostPort)...)
	f.server = append(f.server, add("User", f.user)...)
	f.server = append(f.server, add("Password", f.password)...)
	f.server = append(f.server, add("Database", f.db)...)
	f.fileRow = add("File", f.file)
	add("", options)

	tlsPage, add := grid()
	f.tlsMode = drop("Off", "Require: encrypted, certificate not checked", "Verify CA: and signed by a known authority", "Verify full: and issued for this host")
	f.tlsCA, f.tlsCert, f.tlsKey = entry("the system's authorities", 34), entry("", 34), entry("", 34)
	f.tlsName = entry("the host", 34)
	add("TLS", f.tlsMode)
	add("Authorities (PEM)", f.tlsCA)
	add("Client certificate", f.tlsCert)
	add("Client key", f.tlsKey)
	add("Name in certificate", f.tlsName)

	sshPage, add := grid()
	f.sshOn = gtk.NewCheckButtonWithLabel("Reach the server through another machine, over SSH")
	f.sshHost, f.sshPort = entry("bastion.example.com", 22), entry("22", 6)
	f.sshPort.SetHExpand(false)
	sshHostPort := gtk.NewBox(gtk.OrientationHorizontal, 6)
	sshHostPort.Append(f.sshHost)
	sshHostPort.Append(f.sshPort)
	f.sshUser, f.sshKey = entry("", 34), entry("none: a password, or the SSH agent", 34)
	f.sshSecret = gtk.NewPasswordEntry()
	f.sshSecret.SetShowPeekIcon(true)
	f.sshSecret.SetHExpand(true)
	f.sshSecret.SetTooltipText("The SSH user's password, or the passphrase of the key.")
	add("", f.sshOn)
	add("SSH host", sshHostPort)
	add("SSH user", f.sshUser)
	add("Private key", f.sshKey)
	add("Password or passphrase", f.sshSecret)
	known := gtk.NewLabel("The machine's key is checked against ~/.ssh/known_hosts, like ssh does.\nOne that is not there is refused: connect to it once with ssh first.")
	known.SetXAlign(0)
	known.AddCSSClass("dim-label")
	known.AddCSSClass("caption")
	sshPage.Attach(known, 1, 5, 1, 1)
	f.network = []gtk.Widgetter{tlsPage, sshPage}

	pages := gtk.NewNotebook()
	pages.SetShowBorder(false)
	pages.AppendPage(general, gtk.NewLabel("Connection"))
	pages.AppendPage(tlsPage, gtk.NewLabel("TLS"))
	pages.AppendPage(sshPage, gtk.NewLabel("SSH tunnel"))

	f.result = gtk.NewLabel("")
	f.result.SetXAlign(0)
	f.result.SetWrap(true)
	f.result.SetSelectable(true)
	f.result.SetMaxWidthChars(64)
	f.result.SetHExpand(true)

	f.test = gtk.NewButtonWithLabel("Test")
	f.test.SetTooltipText("Connect with what the form says, without saving anything")
	f.test.ConnectClicked(f.runTest)
	cancel := gtk.NewButtonWithLabel("Cancel")
	cancel.ConnectClicked(f.win.Close)
	save := gtk.NewButtonWithLabel("Save")
	save.AddCSSClass("suggested-action")
	save.ConnectClicked(f.save)
	buttons := gtk.NewBox(gtk.OrientationHorizontal, 8)
	buttons.Append(f.test)
	spacer := gtk.NewBox(gtk.OrientationHorizontal, 0)
	spacer.SetHExpand(true)
	buttons.Append(spacer)
	buttons.Append(cancel)
	buttons.Append(save)

	title := gtk.NewLabel("New connection")
	if c != nil {
		title.SetText("Connection " + c.ID)
	}
	title.AddCSSClass("title-4")
	title.SetXAlign(0)
	box := gtk.NewBox(gtk.OrientationVertical, 10)
	box.SetMarginTop(18)
	box.SetMarginBottom(14)
	box.SetMarginStart(20)
	box.SetMarginEnd(20)
	box.Append(title)
	box.Append(pages)
	box.Append(f.result)
	box.Append(buttons)
	f.win.SetChild(box)
	f.win.ConnectCloseRequest(func() bool {
		if f.testing != nil {
			f.testing()
		}
		return false
	})

	f.fill()
	f.driver.NotifyProperty("selected", f.shape)
	f.shape()
	// A new connection's id follows its name until the id is typed in.
	typed := c != nil
	f.id.ConnectChanged(func() {
		if f.id.HasFocus() {
			typed = true
		}
	})
	f.name.ConnectChanged(func() {
		if !typed {
			f.id.SetText(strings.Trim(notInID.ReplaceAllString(strings.ToLower(f.name.Text()), "-"), "-._"))
		}
	})
	f.win.Present()
	f.name.GrabFocus()
	return f
}

// fill writes the connection being changed into the fields.
func (f *dbForm) fill() {
	c := f.old
	if f.p.w.root == "" {
		f.scope.SetSelected(1)
		f.scope.SetSensitive(false)
	}
	if c == nil {
		f.driver.SetSelected(2)
		f.password.SetObjectProperty("placeholder-text", "none")
		return
	}
	position := func(list []string, s string) uint {
		for i, v := range list {
			if v == s {
				return uint(i)
			}
		}
		return 0
	}
	f.name.SetText(c.Name)
	f.id.SetText(c.ID)
	// The id names the secrets; the place decides who sees the file.
	// Changing either is making another connection.
	f.id.SetSensitive(false)
	f.scope.SetSensitive(false)
	f.driver.SetSelected(position(database.Drivers, c.Driver))
	f.scope.SetSelected(position(dbScopes, c.Scope))
	f.environment.SetSelected(position(append([]string{""}, database.Environments...), c.Environment))
	f.host.SetText(c.Host)
	if c.Port > 0 {
		f.port.SetText(strconv.Itoa(c.Port))
	}
	f.user.SetText(c.User)
	f.db.SetText(c.Database)
	f.file.SetText(c.File)
	f.readOnly.SetActive(c.ReadOnly)
	if c.TimeoutSeconds > 0 {
		f.timeout.SetText(strconv.Itoa(c.TimeoutSeconds))
	}
	// A kept password is not shown, and stays when the field is left
	// empty.
	kept := func(kind string) string {
		if v, _ := f.p.store.Secret(c, kind); v != "" {
			return "kept; type to replace it"
		}
		return "none"
	}
	f.password.SetObjectProperty("placeholder-text", kept(database.SecretPassword))
	f.sshSecret.SetObjectProperty("placeholder-text", kept(database.SecretSSH))
	if t := c.TLS; t != nil {
		f.tlsMode.SetSelected(position(dbTLSModes, t.Mode))
		f.tlsCA.SetText(t.CAFile)
		f.tlsCert.SetText(t.CertFile)
		f.tlsKey.SetText(t.KeyFile)
		f.tlsName.SetText(t.ServerName)
	}
	if s := c.SSH; s != nil {
		f.sshOn.SetActive(true)
		f.sshHost.SetText(s.Host)
		if s.Port > 0 {
			f.sshPort.SetText(strconv.Itoa(s.Port))
		}
		f.sshUser.SetText(s.User)
		f.sshKey.SetText(s.KeyFile)
	}
}

// shape shows the fields the chosen kind of server has.
func (f *dbForm) shape() {
	isFile := database.Drivers[f.driver.Selected()] == database.SQLite
	for _, w := range f.server {
		gtk.BaseWidget(w).SetVisible(!isFile)
	}
	for _, w := range f.fileRow {
		gtk.BaseWidget(w).SetVisible(isFile)
	}
	for _, w := range f.network {
		gtk.BaseWidget(w).SetSensitive(!isFile)
	}
}

// read is the connection the form describes, and the secrets typed in.
func (f *dbForm) read() (c database.Connection, password, sshSecret string, err error) {
	number := func(e *gtk.Entry, what string) int {
		text := strings.TrimSpace(e.Text())
		if text == "" {
			return 0
		}
		n, convErr := strconv.Atoi(text)
		if convErr != nil && err == nil {
			err = &formError{what + " is a number, not \"" + text + "\""}
		}
		return n
	}
	text := func(e *gtk.Entry) string { return strings.TrimSpace(e.Text()) }
	c = database.Connection{
		ID: text(f.id), Name: text(f.name), Driver: database.Drivers[f.driver.Selected()],
		Scope:          dbScopes[f.scope.Selected()],
		Environment:    append([]string{""}, database.Environments...)[f.environment.Selected()],
		ReadOnly:       f.readOnly.Active(),
		TimeoutSeconds: number(f.timeout, "The timeout"),
	}
	if c.Driver == database.SQLite {
		c.File = text(f.file)
		return c, "", "", err
	}
	c.Host, c.Port, c.User, c.Database = text(f.host), number(f.port, "The port"), text(f.user), text(f.db)
	if mode := dbTLSModes[f.tlsMode.Selected()]; mode != "" {
		c.TLS = &database.TLS{Mode: mode, CAFile: text(f.tlsCA), CertFile: text(f.tlsCert), KeyFile: text(f.tlsKey), ServerName: text(f.tlsName)}
	}
	if f.sshOn.Active() {
		c.SSH = &database.SSH{Host: text(f.sshHost), Port: number(f.sshPort, "The SSH port"), User: text(f.sshUser), KeyFile: text(f.sshKey)}
	}
	return c, f.password.Text(), f.sshSecret.Text(), err
}

type formError struct{ text string }

func (e *formError) Error() string { return e.text }

// say shows how something went, under the fields.
func (f *dbForm) say(text string, bad bool) {
	f.result.SetText(text)
	f.result.RemoveCSSClass("error")
	f.result.RemoveCSSClass("success")
	if bad {
		f.result.AddCSSClass("error")
	} else {
		f.result.AddCSSClass("success")
	}
}

// secrets are the ones to connect with: what was typed, else what is
// kept for the connection being changed.
func (f *dbForm) secrets(c *database.Connection, password, sshSecret string) (string, string) {
	if f.old == nil {
		return password, sshSecret
	}
	if password == "" {
		password, _ = f.p.store.Secret(f.old, database.SecretPassword)
	}
	if sshSecret == "" {
		sshSecret, _ = f.p.store.Secret(f.old, database.SecretSSH)
	}
	return password, sshSecret
}

func (f *dbForm) runTest() {
	if f.testing != nil {
		f.testing()
		return
	}
	c, password, sshSecret, err := f.read()
	if err == nil {
		if c.ID == "" {
			c.ID = "test" // a test needs no name
		}
		err = c.Validate()
	}
	if err != nil {
		f.say(strings.TrimPrefix(err.Error(), "database: "), true)
		return
	}
	password, sshSecret = f.secrets(&c, password, sshSecret)
	ctx, cancel := context.WithCancel(context.Background())
	f.testing = cancel
	f.test.SetLabel("Stop")
	f.say("Connecting to "+c.Address()+"…", false)
	f.result.RemoveCSSClass("success")
	store := f.p.store
	go func() {
		var version, note string
		se, err := store.ConnectWith(ctx, c, password, sshSecret)
		if err == nil {
			version, err = se.Version(ctx)
			note = readOnlyNote(se)
			se.Close()
		}
		glib.IdleAdd(func() {
			cancel()
			f.testing = nil
			f.test.SetLabel("Test")
			switch {
			case ctx.Err() != nil && err != nil:
				f.say("Stopped.", true)
			case err != nil:
				f.say(strings.TrimPrefix(err.Error(), "database: "), true)
			default:
				f.say("Connected: "+version+note, false)
			}
		})
	}()
}

func (f *dbForm) save() {
	c, password, sshSecret, err := f.read()
	if err == nil {
		err = c.Validate()
	}
	if err == nil && f.old == nil {
		if _, getErr := f.p.store.Get(c.ID); getErr == nil {
			err = &formError{"There is already a connection with the id " + c.ID}
		}
	}
	if err == nil {
		err = f.p.store.Save(c)
	}
	// An empty field leaves a kept secret alone.
	if err == nil && password != "" {
		err = f.p.store.SetSecret(&c, database.SecretPassword, password)
	}
	if err == nil && sshSecret != "" {
		err = f.p.store.SetSecret(&c, database.SecretSSH, sshSecret)
	}
	if err != nil {
		f.say(strings.TrimPrefix(err.Error(), "database: "), true)
		return
	}
	// What was open was opened with the old settings.
	for i := uint(0); i < f.p.roots.NItems(); i++ {
		if n := f.p.nodes[f.p.roots.String(i)]; n != nil && n.conn == c.ID && f.p.sessions[c.ID] != nil {
			f.p.disconnect(n)
		}
	}
	f.win.Close()
	f.p.reload()
	if (password != "" || sshSecret != "") && !f.p.store.SecretsLast() {
		f.p.status.SetText("This machine has no credential store that answers: the password is kept until the window closes, and nowhere after.")
	}
}
