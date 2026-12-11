package ui

import (
	"fmt"
	"sort"

	"github.com/diamondburned/gotk4/pkg/gtk/v4"

	"github.com/gtcesar/pudim/internal/apiclient"
	"github.com/gtcesar/pudim/internal/product"
)

func sortedNames(m map[string]string) []string {
	names := make([]string, 0, len(m))
	for name := range m {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// apiEnvDialog edits the project's environments: their variables, which
// go in the shared file, and their secrets, whose values stay on this
// machine and are never shown back.
type apiEnvDialog struct {
	a    *apiPanel
	win  *gtk.Window
	list *gtk.ListBox
	// names are the environments in list order; current is the one in
	// the editor, empty when none.
	names   []string
	current string

	editor    *gtk.Box
	title     *gtk.Label
	protected *gtk.CheckButton
	vars      *pairsEditor
	secrets   *gtk.Box
	rows      []*apiSecretRow
	// removed are secrets of the saved environment taken off the list.
	removed []string
}

type apiSecretRow struct {
	box   *gtk.Box
	name  *gtk.Entry
	value *gtk.PasswordEntry
	// existing is set for a secret the environment already declares.
	existing bool
}

func (a *apiPanel) manageEnvironments() {
	d := &apiEnvDialog{a: a}
	d.win = gtk.NewWindow()
	d.win.SetTransientFor(&a.w.win.Window)
	d.win.SetModal(true)
	d.win.SetTitle(product.Name + " — environments")
	d.win.SetDefaultSize(760, 520)

	d.list = gtk.NewListBox()
	d.list.AddCSSClass("pudim-list")
	d.list.SetSelectionMode(gtk.SelectionSingle)
	d.list.ConnectRowSelected(func(row *gtk.ListBoxRow) {
		if row != nil && row.Index() < len(d.names) && d.names[row.Index()] != d.current {
			d.edit(d.names[row.Index()])
		}
	})
	listScroll := gtk.NewScrolledWindow()
	listScroll.SetPolicy(gtk.PolicyNever, gtk.PolicyAutomatic)
	listScroll.SetVExpand(true)
	listScroll.SetChild(d.list)
	listButtons := gtk.NewBox(gtk.OrientationHorizontal, 4)
	listButtons.Append(iconButton("plus", "New environment", d.create))
	listButtons.Append(iconButton("trash-2", "Delete the selected environment", d.remove))
	left := gtk.NewBox(gtk.OrientationVertical, 6)
	left.SetSizeRequest(190, -1)
	left.Append(listScroll)
	left.Append(listButtons)

	d.title = gtk.NewLabel("")
	d.title.AddCSSClass("title-4")
	d.title.SetXAlign(0)
	d.protected = gtk.NewCheckButtonWithLabel("Protected: ask before sending anything but GET, HEAD or OPTIONS")
	varsTitle := gtk.NewLabel("Variables — saved in the project, shared with the repository")
	varsTitle.SetXAlign(0)
	varsTitle.AddCSSClass("pudim-section")
	d.vars = newVarsEditor()
	secretsTitle := gtk.NewLabel("Secrets — only the name is shared; the value stays on this machine")
	secretsTitle.SetXAlign(0)
	secretsTitle.AddCSSClass("pudim-section")
	d.secrets = gtk.NewBox(gtk.OrientationVertical, 4)
	secretScroll := gtk.NewScrolledWindow()
	secretScroll.SetPolicy(gtk.PolicyNever, gtk.PolicyAutomatic)
	secretScroll.SetVExpand(true)
	secretScroll.SetChild(d.secrets)
	addSecret := textButton("plus", "", "Add a secret", "A variable whose value is kept out of the project's files", func() { d.addSecret("", false, false) })
	addSecret.SetHAlign(gtk.AlignStart)
	save := gtk.NewButtonWithLabel("Save")
	save.AddCSSClass("suggested-action")
	save.ConnectClicked(func() { d.save() })
	closeBtn := gtk.NewButtonWithLabel("Close")
	closeBtn.ConnectClicked(d.win.Close)
	buttons := gtk.NewBox(gtk.OrientationHorizontal, 8)
	buttons.SetHAlign(gtk.AlignEnd)
	buttons.Append(closeBtn)
	buttons.Append(save)

	d.editor = gtk.NewBox(gtk.OrientationVertical, 6)
	d.editor.SetHExpand(true)
	d.editor.Append(d.title)
	d.editor.Append(d.protected)
	d.editor.Append(varsTitle)
	d.editor.Append(d.vars.widget)
	d.editor.Append(secretsTitle)
	d.editor.Append(secretScroll)
	d.editor.Append(addSecret)
	d.editor.Append(buttons)

	body := gtk.NewBox(gtk.OrientationHorizontal, 14)
	body.SetMarginTop(14)
	body.SetMarginBottom(14)
	body.SetMarginStart(14)
	body.SetMarginEnd(14)
	body.Append(left)
	body.Append(gtk.NewSeparator(gtk.OrientationVertical))
	body.Append(d.editor)
	d.win.SetChild(body)
	d.win.ConnectCloseRequest(func() bool {
		a.reloadEnvironments()
		return false
	})

	d.fill(a.env)
	d.win.Present()
}

// fill lists the environments and puts one in the editor: want if it
// exists, else the first.
func (d *apiEnvDialog) fill(want string) {
	envs, err := d.a.store.Environments()
	if err != nil {
		showError(d.win, "Cannot read the environments", err)
	}
	d.names = d.names[:0]
	d.list.RemoveAll()
	selected := -1
	for i, e := range envs {
		label := gtk.NewLabel(e.Name)
		label.SetXAlign(0)
		label.SetMarginTop(3)
		label.SetMarginBottom(3)
		d.list.Append(label)
		d.names = append(d.names, e.Name)
		if e.Name == want || selected < 0 {
			selected = i
		}
	}
	d.current = ""
	if selected < 0 {
		d.editor.SetSensitive(false)
		d.title.SetText("No environments yet")
		return
	}
	d.edit(d.names[selected])
	d.list.SelectRow(d.list.RowAtIndex(selected))
}

func (d *apiEnvDialog) edit(name string) {
	env, err := d.a.store.Environment(name)
	if err != nil {
		showError(d.win, "Cannot read "+name, err)
		return
	}
	set, _ := d.a.store.SecretsSet(name)
	d.current = name
	d.editor.SetSensitive(true)
	d.title.SetText(name)
	d.protected.SetActive(env.Protected)
	d.vars.setMap(env.Variables)
	for _, r := range d.rows {
		d.secrets.Remove(r.box)
	}
	d.rows, d.removed = nil, nil
	for _, secret := range env.Secrets {
		d.addSecret(secret, true, set[secret])
	}
}

func (d *apiEnvDialog) addSecret(name string, existing, hasValue bool) {
	r := &apiSecretRow{box: gtk.NewBox(gtk.OrientationHorizontal, 6), existing: existing}
	r.name = gtk.NewEntry()
	r.name.SetText(name)
	r.name.SetPlaceholderText("name")
	r.name.SetWidthChars(18)
	// Renaming a secret would orphan its value; remove and add instead.
	r.name.SetEditable(!existing)
	r.value = gtk.NewPasswordEntry()
	r.value.SetShowPeekIcon(true)
	r.value.SetHExpand(true)
	hint := "value"
	switch {
	case existing && hasValue:
		hint = "set on this machine — type to replace it"
	case existing:
		hint = "not set on this machine"
	}
	r.value.SetObjectProperty("placeholder-text", hint)
	del := iconButton("x", "Remove this secret and forget its value", func() {
		for i, other := range d.rows {
			if other == r {
				d.rows = append(d.rows[:i], d.rows[i+1:]...)
			}
		}
		d.secrets.Remove(r.box)
		if r.existing {
			d.removed = append(d.removed, r.name.Text())
		}
	})
	del.SetHasFrame(false)
	r.box.Append(r.name)
	r.box.Append(r.value)
	r.box.Append(del)
	d.rows = append(d.rows, r)
	d.secrets.Append(r.box)
	if !existing {
		r.name.GrabFocus()
	}
}

// save writes the environment in the editor. A value typed for a secret
// goes to this machine's store; one left empty keeps what was there.
func (d *apiEnvDialog) save() bool {
	if d.current == "" {
		return false
	}
	store := d.a.store
	fail := func(err error) bool {
		showError(d.win, "Cannot save "+d.current, err)
		return false
	}
	env := apiclient.Environment{Name: d.current, Protected: d.protected.Active(), Variables: d.vars.getMap()}
	seen := map[string]bool{}
	for _, r := range d.rows {
		name := r.name.Text()
		if name == "" {
			continue
		}
		if _, plain := env.Variables[name]; plain || seen[name] {
			return fail(fmt.Errorf("%s is listed twice; a name is a variable or a secret, once", name))
		}
		seen[name] = true
		env.Secrets = append(env.Secrets, name)
	}
	for _, name := range d.removed {
		if !seen[name] {
			if err := store.RemoveSecret(d.current, name); err != nil {
				return fail(err)
			}
		}
	}
	if err := store.SaveEnvironment(env); err != nil {
		return fail(err)
	}
	for _, r := range d.rows {
		if value := r.value.Text(); r.name.Text() != "" && value != "" {
			if err := store.SetSecret(d.current, r.name.Text(), value); err != nil {
				return fail(err)
			}
		}
	}
	d.edit(d.current)
	d.a.reloadEnvironments()
	return true
}

func (d *apiEnvDialog) create() {
	prompt(d.win, "New environment", "", "Create", func(name string) {
		if _, err := d.a.store.Environment(name); err == nil {
			showError(d.win, "Cannot create the environment", fmt.Errorf("%s already exists", name))
			return
		}
		if err := d.a.store.SaveEnvironment(apiclient.Environment{Name: name}); err != nil {
			showError(d.win, "Cannot create the environment", err)
			return
		}
		d.fill(name)
		d.a.reloadEnvironments()
	})
}

func (d *apiEnvDialog) remove() {
	name := d.current
	if name == "" {
		return
	}
	choose(d.win, "Delete the environment "+name+"?",
		"Its variables are deleted, and the values of its secrets are forgotten on this machine.",
		[]string{"Cancel", "Delete"}, func(choice int) {
			if choice != 1 {
				return
			}
			if err := d.a.store.DeleteEnvironment(name); err != nil {
				showError(d.win, "Cannot delete "+name, err)
				return
			}
			d.fill("")
			d.a.reloadEnvironments()
		})
}
