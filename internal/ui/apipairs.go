package ui

import (
	"github.com/diamondburned/gotk4/pkg/gtk/v4"

	"github.com/gtcesar/pudim/internal/apiclient"
)

// pairsEditor is a table of names and values: query parameters, headers,
// form fields, variables. There is always one empty row at the end, so
// adding one is just typing in it.
type pairsEditor struct {
	widget *gtk.ScrolledWindow
	box    *gtk.Box
	rows   []*pairRow
	// files adds a switch per row that makes the value a file to upload.
	files bool
	// noToggle leaves out the check box that turns a row off.
	noToggle bool
	name     string // placeholder of the first column
	value    string
	onChange func()
	// loading is set while rows are being filled in, when a change is
	// not the user's.
	loading bool
}

type pairRow struct {
	box         *gtk.Box
	on          *gtk.CheckButton
	name, value *gtk.Entry
	file        *gtk.ToggleButton
}

func newPairsEditor(name, value string, onChange func()) *pairsEditor {
	return (&pairsEditor{name: name, value: value, onChange: onChange}).build()
}

// newVarsEditor is a pairs editor for variables, which are not turned
// on and off one by one.
func newVarsEditor() *pairsEditor {
	return (&pairsEditor{name: "name", value: "value", noToggle: true}).build()
}

// newPartsEditor is a pairs editor whose rows can each be a file.
func newPartsEditor(onChange func()) *pairsEditor {
	return (&pairsEditor{name: "field", value: "value, or the path of a file", onChange: onChange, files: true}).build()
}

func (p *pairsEditor) build() *pairsEditor {
	p.box = gtk.NewBox(gtk.OrientationVertical, 4)
	p.box.SetMarginTop(8)
	p.box.SetMarginBottom(8)
	p.box.SetMarginStart(10)
	p.box.SetMarginEnd(10)
	p.widget = gtk.NewScrolledWindow()
	p.widget.SetPolicy(gtk.PolicyNever, gtk.PolicyAutomatic)
	p.widget.SetVExpand(true)
	p.widget.SetChild(p.box)
	p.addRow()
	return p
}

func (p *pairsEditor) addRow() *pairRow {
	r := &pairRow{box: gtk.NewBox(gtk.OrientationHorizontal, 6)}
	r.on = gtk.NewCheckButton()
	r.on.SetActive(true)
	r.on.SetTooltipText("Send this one")
	r.on.ConnectToggled(p.changed)
	r.name = gtk.NewEntry()
	r.name.SetPlaceholderText(p.name)
	r.name.SetWidthChars(18)
	r.value = gtk.NewEntry()
	r.value.SetPlaceholderText(p.value)
	r.value.SetHExpand(true)
	edited := func() {
		// Typing in the last row makes the next one.
		if !p.loading && p.rows[len(p.rows)-1] == r && (r.name.Text() != "" || r.value.Text() != "") {
			p.addRow()
		}
		p.changed()
	}
	r.name.ConnectChanged(edited)
	r.value.ConnectChanged(edited)
	if !p.noToggle {
		r.box.Append(r.on)
	}
	r.box.Append(r.name)
	r.box.Append(r.value)
	if p.files {
		r.file = gtk.NewToggleButtonWithLabel("File")
		r.file.SetTooltipText("The value is the path of a file in the project to upload")
		r.file.ConnectToggled(p.changed)
		r.box.Append(r.file)
	}
	del := iconButton("x", "Remove this row", func() { p.removeRow(r) })
	del.SetHasFrame(false)
	r.box.Append(del)
	p.rows = append(p.rows, r)
	p.box.Append(r.box)
	return r
}

func (p *pairsEditor) removeRow(r *pairRow) {
	for i, other := range p.rows {
		if other == r {
			p.rows = append(p.rows[:i], p.rows[i+1:]...)
			p.box.Remove(r.box)
			break
		}
	}
	if len(p.rows) == 0 || p.rows[len(p.rows)-1].name.Text() != "" || p.rows[len(p.rows)-1].value.Text() != "" {
		p.addRow()
	}
	p.changed()
}

func (p *pairsEditor) changed() {
	if !p.loading && p.onChange != nil {
		p.onChange()
	}
}

func (p *pairsEditor) clear() {
	for _, r := range p.rows {
		p.box.Remove(r.box)
	}
	p.rows = nil
}

// set replaces the rows.
func (p *pairsEditor) set(pairs []apiclient.Pair) {
	p.loading = true
	p.clear()
	for _, pair := range pairs {
		r := p.addRow()
		r.name.SetText(pair.Name)
		r.value.SetText(pair.Value)
		r.on.SetActive(!pair.Disabled)
	}
	p.addRow()
	p.loading = false
}

// get returns the rows that say something.
func (p *pairsEditor) get() []apiclient.Pair {
	var out []apiclient.Pair
	for _, r := range p.rows {
		if r.name.Text() == "" && r.value.Text() == "" {
			continue
		}
		out = append(out, apiclient.Pair{Name: r.name.Text(), Value: r.value.Text(), Disabled: !r.on.Active()})
	}
	return out
}

// setParts and parts are set and get for a multipart body.
func (p *pairsEditor) setParts(parts []apiclient.Part) {
	p.loading = true
	p.clear()
	for _, part := range parts {
		r := p.addRow()
		r.name.SetText(part.Name)
		r.on.SetActive(!part.Disabled)
		if part.File != "" {
			r.value.SetText(part.File)
			r.file.SetActive(true)
		} else {
			r.value.SetText(part.Value)
		}
	}
	p.addRow()
	p.loading = false
}

func (p *pairsEditor) parts() []apiclient.Part {
	var out []apiclient.Part
	for _, r := range p.rows {
		if r.name.Text() == "" && r.value.Text() == "" {
			continue
		}
		part := apiclient.Part{Name: r.name.Text(), Disabled: !r.on.Active()}
		if r.file != nil && r.file.Active() {
			part.File = r.value.Text()
		} else {
			part.Value = r.value.Text()
		}
		out = append(out, part)
	}
	return out
}

// setMap and getMap are set and get for variables, which have no order
// of their own: they are shown sorted by name.
func (p *pairsEditor) setMap(m map[string]string) {
	pairs := make([]apiclient.Pair, 0, len(m))
	for _, name := range sortedNames(m) {
		pairs = append(pairs, apiclient.Pair{Name: name, Value: m[name]})
	}
	p.set(pairs)
}

func (p *pairsEditor) getMap() map[string]string {
	out := map[string]string{}
	for _, pair := range p.get() {
		if pair.Name != "" {
			out[pair.Name] = pair.Value
		}
	}
	return out
}
