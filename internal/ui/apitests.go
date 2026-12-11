package ui

import (
	"fmt"

	"github.com/diamondburned/gotk4/pkg/gtk/v4"

	"github.com/gtcesar/pudim/internal/apiclient"
)

// What the drop-downs of a check say, in the order of apiclient.Sources
// and apiclient.Ops.
var (
	apiSourceLabels = []string{"Status", "JSON value", "Header", "Body text", "Time (ms)", "Size (bytes)"}
	apiOpLabels     = []string{"equals", "is not", "contains", "does not contain", "matches (regexp)",
		"is less than", "is greater than", "exists", "does not exist", "matches the schema in"}
)

// apiTestsEditor is the Tests section of a request: what its response
// has to satisfy, and which values of it become variables.
type apiTestsEditor struct {
	widget      *gtk.ScrolledWindow
	checks      *gtk.Box
	extracts    *gtk.Box
	checkRows   []*apiCheckRow
	extractRows []*apiExtractRow
	// sources and ops keep the drop-downs of every row the same width,
	// so the fields line up in columns.
	sources, ops *gtk.SizeGroup
	onChange     func()
	loading      bool
}

type apiCheckRow struct {
	box           *gtk.Box
	on            *gtk.CheckButton
	source, op    *gtk.DropDown
	target, value *gtk.Entry
}

type apiExtractRow struct {
	box              *gtk.Box
	on               *gtk.CheckButton
	variable, target *gtk.Entry
	source           *gtk.DropDown
}

func newAPITestsEditor(onChange func()) *apiTestsEditor {
	e := &apiTestsEditor{onChange: onChange,
		sources: gtk.NewSizeGroup(gtk.SizeGroupHorizontal), ops: gtk.NewSizeGroup(gtk.SizeGroupHorizontal)}
	title := func(text string) *gtk.Label {
		l := gtk.NewLabel(text)
		l.SetXAlign(0)
		l.AddCSSClass("pudim-section")
		return l
	}
	e.checks = gtk.NewBox(gtk.OrientationVertical, 4)
	e.extracts = gtk.NewBox(gtk.OrientationVertical, 4)
	addCheck := textButton("plus", "", "Add a check", "Something the response has to satisfy", func() {
		e.addCheck(apiclient.Check{Source: apiclient.SourceStatus, Op: apiclient.OpEquals, Value: "200"})
		e.changed()
	})
	addCheck.SetHAlign(gtk.AlignStart)
	addExtract := textButton("plus", "", "Add a variable", "Copy a value of the response into a variable", func() {
		e.addExtract(apiclient.Extract{Source: apiclient.SourceJSON})
		e.changed()
	})
	addExtract.SetHAlign(gtk.AlignStart)
	hint := gtk.NewLabel("A JSON value is found by its path: data.items[0].name, items.length, tags[-1]. " +
		"With no check on the status, the response is expected to be below 400.")
	hint.SetXAlign(0)
	hint.SetWrap(true)
	hint.AddCSSClass("dim-label")
	hint.AddCSSClass("caption")
	hint2 := gtk.NewLabel("Variables set here are used by the requests sent after this one: {{token}}. " +
		"They are kept in memory only, and forgotten when the environment changes or the window closes.")
	hint2.SetXAlign(0)
	hint2.SetWrap(true)
	hint2.AddCSSClass("dim-label")
	hint2.AddCSSClass("caption")

	box := gtk.NewBox(gtk.OrientationVertical, 6)
	box.SetMarginTop(8)
	box.SetMarginBottom(8)
	box.SetMarginStart(10)
	box.SetMarginEnd(10)
	box.Append(title("The response must satisfy"))
	box.Append(e.checks)
	box.Append(addCheck)
	box.Append(hint)
	box.Append(title("Keep from the response"))
	box.Append(e.extracts)
	box.Append(addExtract)
	box.Append(hint2)
	e.widget = gtk.NewScrolledWindow()
	e.widget.SetPolicy(gtk.PolicyNever, gtk.PolicyAutomatic)
	e.widget.SetVExpand(true)
	e.widget.SetChild(box)
	return e
}

func (e *apiTestsEditor) changed() {
	if !e.loading && e.onChange != nil {
		e.onChange()
	}
}

func indexOf(list []string, s string) uint {
	for i, item := range list {
		if item == s {
			return uint(i)
		}
	}
	return 0
}

func pick(list []string, i uint) string { return list[min(int(i), len(list)-1)] }

func (e *apiTestsEditor) addCheck(c apiclient.Check) {
	r := &apiCheckRow{box: gtk.NewBox(gtk.OrientationHorizontal, 6)}
	r.on = gtk.NewCheckButton()
	r.on.SetActive(!c.Disabled)
	r.on.SetTooltipText("Apply this check")
	r.source = gtk.NewDropDownFromStrings(apiSourceLabels)
	r.source.SetSelected(indexOf(apiclient.Sources, c.Source))
	e.sources.AddWidget(r.source)
	r.target = gtk.NewEntry()
	r.target.SetText(c.Target)
	r.target.SetWidthChars(10)
	r.op = gtk.NewDropDownFromStrings(apiOpLabels)
	r.op.SetSelected(indexOf(apiclient.Ops, c.Op))
	e.ops.AddWidget(r.op)
	r.value = gtk.NewEntry()
	r.value.SetText(c.Value)
	r.value.SetWidthChars(8)
	r.value.SetHExpand(true)
	// Only the fields that mean something for the choice can be typed
	// in, and they say what they want.
	adapt := func() {
		source, op := pick(apiclient.Sources, r.source.Selected()), pick(apiclient.Ops, r.op.Selected())
		r.target.SetSensitive(source == apiclient.SourceJSON || source == apiclient.SourceHeader)
		r.target.SetPlaceholderText(map[string]string{apiclient.SourceJSON: "path.to[0].value", apiclient.SourceHeader: "Header-Name"}[source])
		r.value.SetSensitive(op != apiclient.OpExists && op != apiclient.OpNotExists)
		r.value.SetPlaceholderText("value")
		if op == apiclient.OpSchema {
			r.value.SetPlaceholderText("path/of/the/schema.json")
		}
	}
	adapt()
	for _, d := range []*gtk.DropDown{r.source, r.op} {
		d.NotifyProperty("selected", func() {
			adapt()
			e.changed()
		})
	}
	r.on.ConnectToggled(e.changed)
	r.target.ConnectChanged(e.changed)
	r.value.ConnectChanged(e.changed)
	del := iconButton("x", "Remove this check", func() {
		for i, other := range e.checkRows {
			if other == r {
				e.checkRows = append(e.checkRows[:i], e.checkRows[i+1:]...)
			}
		}
		e.checks.Remove(r.box)
		e.changed()
	})
	del.SetHasFrame(false)
	for _, w := range []gtk.Widgetter{r.on, r.source, r.target, r.op, r.value, del} {
		r.box.Append(w)
	}
	e.checkRows = append(e.checkRows, r)
	e.checks.Append(r.box)
}

func (e *apiTestsEditor) addExtract(x apiclient.Extract) {
	r := &apiExtractRow{box: gtk.NewBox(gtk.OrientationHorizontal, 6)}
	r.on = gtk.NewCheckButton()
	r.on.SetActive(!x.Disabled)
	r.on.SetTooltipText("Set this variable")
	r.variable = gtk.NewEntry()
	r.variable.SetText(x.Variable)
	r.variable.SetPlaceholderText("variable")
	r.variable.SetWidthChars(10)
	from := gtk.NewLabel("from")
	from.AddCSSClass("dim-label")
	r.source = gtk.NewDropDownFromStrings(apiSourceLabels)
	r.source.SetSelected(indexOf(apiclient.Sources, x.Source))
	e.sources.AddWidget(r.source)
	r.target = gtk.NewEntry()
	r.target.SetText(x.Target)
	r.target.SetWidthChars(8)
	r.target.SetHExpand(true)
	adapt := func() {
		source := pick(apiclient.Sources, r.source.Selected())
		r.target.SetSensitive(source == apiclient.SourceJSON || source == apiclient.SourceHeader)
		r.target.SetPlaceholderText(map[string]string{apiclient.SourceJSON: "path.to[0].value", apiclient.SourceHeader: "Header-Name"}[source])
	}
	adapt()
	r.source.NotifyProperty("selected", func() {
		adapt()
		e.changed()
	})
	r.on.ConnectToggled(e.changed)
	r.variable.ConnectChanged(e.changed)
	r.target.ConnectChanged(e.changed)
	del := iconButton("x", "Remove this variable", func() {
		for i, other := range e.extractRows {
			if other == r {
				e.extractRows = append(e.extractRows[:i], e.extractRows[i+1:]...)
			}
		}
		e.extracts.Remove(r.box)
		e.changed()
	})
	del.SetHasFrame(false)
	for _, w := range []gtk.Widgetter{r.on, r.variable, from, r.source, r.target, del} {
		r.box.Append(w)
	}
	e.extractRows = append(e.extractRows, r)
	e.extracts.Append(r.box)
}

// set replaces what the section shows.
func (e *apiTestsEditor) set(checks []apiclient.Check, extracts []apiclient.Extract) {
	e.loading = true
	for _, r := range e.checkRows {
		e.checks.Remove(r.box)
	}
	for _, r := range e.extractRows {
		e.extracts.Remove(r.box)
	}
	e.checkRows, e.extractRows = nil, nil
	for _, c := range checks {
		e.addCheck(c)
	}
	for _, x := range extracts {
		e.addExtract(x)
	}
	e.loading = false
}

func (e *apiTestsEditor) getChecks() []apiclient.Check {
	var out []apiclient.Check
	for _, r := range e.checkRows {
		c := apiclient.Check{Source: pick(apiclient.Sources, r.source.Selected()), Op: pick(apiclient.Ops, r.op.Selected()),
			Disabled: !r.on.Active()}
		// A field that is greyed out says nothing, whatever was typed
		// in it before the choice changed.
		if r.target.Sensitive() {
			c.Target = r.target.Text()
		}
		if r.value.Sensitive() {
			c.Value = r.value.Text()
		}
		out = append(out, c)
	}
	return out
}

func (e *apiTestsEditor) getExtracts() []apiclient.Extract {
	var out []apiclient.Extract
	for _, r := range e.extractRows {
		x := apiclient.Extract{Variable: r.variable.Text(), Source: pick(apiclient.Sources, r.source.Selected()), Disabled: !r.on.Active()}
		if r.target.Sensitive() {
			x.Target = r.target.Text()
		}
		out = append(out, x)
	}
	return out
}

// apiResultRow is one line of a list of check results.
func apiResultRow(icon, tint, text, detail string) gtk.Widgetter {
	row := gtk.NewBox(gtk.OrientationHorizontal, 8)
	row.SetMarginTop(3)
	row.SetMarginBottom(3)
	row.SetMarginStart(10)
	row.SetMarginEnd(10)
	row.Append(newIcon(icon, 15, tint))
	label := gtk.NewLabel(text)
	label.SetXAlign(0)
	row.Append(label)
	if detail != "" {
		d := gtk.NewLabel(detail)
		d.SetXAlign(0)
		d.SetHExpand(true)
		d.SetWrap(true)
		d.AddCSSClass("dim-label")
		row.Append(d)
	}
	return row
}

// showTests fills the response's Tests tab.
func (r *apiResponse) showTests(results []apiclient.CheckResult, set, problems []string) {
	for _, row := range r.testRows {
		r.tests.Remove(row)
	}
	r.testRows = nil
	add := func(row gtk.Widgetter) {
		r.testRows = append(r.testRows, row)
		r.tests.Append(row)
	}
	passed := 0
	for _, c := range results {
		if c.Passed {
			passed++
			add(apiResultRow("circle-check", "green", c.Name, ""))
		} else {
			add(apiResultRow("circle-x", "red", c.Name, c.Message))
		}
	}
	for _, name := range set {
		add(apiResultRow("link", "blue", "{{"+name+"}} was set from this response", "for the requests sent next"))
	}
	for _, p := range problems {
		add(apiResultRow("triangle-alert", "amber", p, ""))
	}
	r.testsTab.SetText(fmt.Sprintf("Tests %d/%d", passed, len(results)))
	r.testsTab.RemoveCSSClass("pudim-tests-failed")
	if passed != len(results) {
		r.testsTab.AddCSSClass("pudim-tests-failed")
	}
	r.checks = results
}
