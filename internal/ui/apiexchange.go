package ui

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/diamondburned/gotk4/pkg/gio/v2"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"

	"github.com/gtcesar/pudim/internal/apiexchange"
	"github.com/gtcesar/pudim/internal/product"
)

// apiExchangeLabels names the formats in the order of apiexchange.Formats.
var apiExchangeLabels = []string{"Pudim (one JSON file)", "Postman v2.1", "OpenAPI 3", "Insomnia v4", "Bruno (a folder)", "curl (a shell script)"}

// apiExchangeDialog brings collections in from other tools and writes
// them out for them.
type apiExchangeDialog struct {
	a          *apiPanel
	win        *gtk.Window
	paste      *gtk.TextBuffer
	into       *gtk.Entry
	merge      *gtk.CheckButton
	result     *gtk.Label
	collection *gtk.DropDown
	format     *gtk.DropDown
	names      []string
}

func (a *apiPanel) showExchange() *apiExchangeDialog {
	d := &apiExchangeDialog{a: a}
	d.win = gtk.NewWindow()
	d.win.SetTransientFor(&a.w.win.Window)
	d.win.SetTitle(product.Name + " — import and export")
	d.win.SetDefaultSize(640, 560)

	heading := func(text string) *gtk.Label {
		l := gtk.NewLabel(text)
		l.SetXAlign(0)
		l.AddCSSClass("heading")
		return l
	}
	dim := func(text string) *gtk.Label {
		l := gtk.NewLabel(text)
		l.SetXAlign(0)
		l.SetWrap(true)
		l.AddCSSClass("dim-label")
		return l
	}

	files := gtk.NewBox(gtk.OrientationHorizontal, 8)
	files.Append(textButton("file", "", "Choose a file…", "A Postman collection or environment, an OpenAPI or Swagger description, an Insomnia export, or a collection exported by "+product.Name,
		func() { d.chooseFile(false) }))
	files.Append(textButton("folder-open", "", "Choose a Bruno folder…", "The folder that holds bruno.json", func() { d.chooseFile(true) }))

	d.paste = gtk.NewTextBuffer(nil)
	view := gtk.NewTextViewWithBuffer(d.paste)
	view.SetMonospace(true)
	view.SetWrapMode(gtk.WrapWordChar)
	view.SetTopMargin(6)
	view.SetBottomMargin(6)
	view.SetLeftMargin(8)
	view.SetRightMargin(8)
	pasteScroll := gtk.NewScrolledWindow()
	pasteScroll.SetMinContentHeight(96)
	pasteScroll.SetVExpand(true)
	pasteScroll.SetChild(view)
	pasteScroll.AddCSSClass("pudim-api-editor")

	d.into = gtk.NewEntry()
	d.into.SetPlaceholderText("the file's own name")
	d.into.SetHExpand(true)
	if row := a.selected(); row != nil {
		name, _, _ := strings.Cut(row.node.ID, "/")
		d.into.SetText(name)
	}
	d.merge = gtk.NewCheckButtonWithLabel("Add to it if it exists")
	d.merge.SetActive(true)
	d.merge.SetTooltipText("Off: a collection of that name is never touched, and the import is refused")
	target := gtk.NewBox(gtk.OrientationHorizontal, 8)
	target.Append(gtk.NewLabel("Collection"))
	target.Append(d.into)
	target.Append(d.merge)
	importPasted := gtk.NewButtonWithLabel("Import what was pasted")
	importPasted.AddCSSClass("suggested-action")
	importPasted.ConnectClicked(d.importPasted)
	target.Append(importPasted)

	d.result = dim("")
	d.result.SetSelectable(false)
	resultScroll := gtk.NewScrolledWindow()
	resultScroll.SetPolicy(gtk.PolicyNever, gtk.PolicyAutomatic)
	resultScroll.SetMinContentHeight(84)
	resultScroll.SetMaxContentHeight(180)
	resultScroll.SetPropagateNaturalHeight(true)
	resultScroll.SetChild(d.result)

	tree, _ := a.store.Tree()
	for _, n := range tree {
		d.names = append(d.names, n.ID)
	}
	d.collection = gtk.NewDropDownFromStrings(d.names)
	if row := a.selected(); row != nil {
		name, _, _ := strings.Cut(row.node.ID, "/")
		for i, have := range d.names {
			if have == name {
				d.collection.SetSelected(uint(i))
			}
		}
	}
	d.format = gtk.NewDropDownFromStrings(apiExchangeLabels)
	export := gtk.NewBox(gtk.OrientationHorizontal, 8)
	export.Append(d.collection)
	export.Append(gtk.NewLabel("as"))
	export.Append(d.format)
	space := gtk.NewBox(gtk.OrientationHorizontal, 0)
	space.SetHExpand(true)
	export.Append(space)
	exportBtn := textButton("download", "", "Export…", "Write the collection to a file, or to a folder for the formats that are one", d.chooseExport)
	exportBtn.SetSensitive(len(d.names) > 0)
	export.Append(exportBtn)

	closeBtn := gtk.NewButtonWithLabel("Close")
	closeBtn.SetHAlign(gtk.AlignEnd)
	closeBtn.ConnectClicked(d.win.Close)

	body := gtk.NewBox(gtk.OrientationVertical, 10)
	body.SetMarginTop(14)
	body.SetMarginBottom(14)
	body.SetMarginStart(14)
	body.SetMarginEnd(14)
	body.Append(heading("Import"))
	body.Append(files)
	body.Append(dim("Or paste a curl command, or the JSON of a collection:"))
	body.Append(pasteScroll)
	body.Append(target)
	body.Append(resultScroll)
	body.Append(gtk.NewSeparator(gtk.OrientationHorizontal))
	body.Append(heading("Export"))
	body.Append(export)
	body.Append(dim("Secrets are exported by name, never by value. What a format has no place for is listed after the export."))
	body.Append(closeBtn)
	d.win.SetChild(body)
	d.win.Present()
	return d
}

func (d *apiExchangeDialog) options() apiexchange.Options {
	return apiexchange.Options{Collection: strings.TrimSpace(d.into.Text()), Merge: d.merge.Active()}
}

func (d *apiExchangeDialog) chooseFile(folder bool) {
	dialog := gtk.NewFileDialog()
	dialog.SetInitialFolder(gio.NewFileForPath(d.a.w.root))
	d.a.w.dialog = dialog
	if folder {
		dialog.SetTitle("Choose a Bruno collection")
		dialog.SelectFolder(context.Background(), d.win, func(res gio.AsyncResulter) {
			if file, err := dialog.SelectFolderFinish(res); err == nil && file != nil {
				d.importPath(file.Path())
			}
		})
		return
	}
	dialog.SetTitle("Choose a collection to import")
	dialog.Open(context.Background(), d.win, func(res gio.AsyncResulter) {
		if file, err := dialog.OpenFinish(res); err == nil && file != nil {
			d.importPath(file.Path())
		}
	})
}

// importPath reads a file or a folder. A large description takes a
// moment to read, so it is read off the main loop.
func (d *apiExchangeDialog) importPath(path string) {
	d.result.SetText("Reading " + filepath.Base(path) + "…")
	opt := d.options()
	go func() {
		bundle, err := apiexchange.Read(path, "")
		glib.IdleAdd(func() { d.finish(bundle, err, opt) })
	}()
}

func (d *apiExchangeDialog) importPasted() {
	start, end := d.paste.Bounds()
	text := d.paste.Text(start, end, false)
	if strings.TrimSpace(text) == "" {
		d.result.SetText("Nothing was pasted.")
		return
	}
	bundle, err := apiexchange.Parse([]byte(text), "")
	d.finish(bundle, err, d.options())
}

func (d *apiExchangeDialog) finish(bundle *apiexchange.Bundle, err error, opt apiexchange.Options) {
	var report *apiexchange.Report
	if err == nil {
		report, err = apiexchange.Import(d.a.store, bundle, opt)
	}
	if err != nil {
		d.result.SetText("Not imported: " + strings.TrimPrefix(err.Error(), "apiexchange: "))
		return
	}
	a := d.a
	a.reloadEnvironments()
	if report.Collection != "" {
		a.collapsed[report.Collection] = false
	}
	a.reload()
	switch {
	case len(report.Requests) == 1:
		a.selectID(report.Requests[0])
		a.open(report.Requests[0])
	case report.Collection != "":
		a.selectID(report.Collection)
	}
	d.result.SetText(importSummary(report))
}

// importSummary says what an import did, and then what it did not.
func importSummary(r *apiexchange.Report) string {
	var lines []string
	if r.Collection != "" {
		lines = append(lines, fmt.Sprintf("%d request(s) imported into %s.", len(r.Requests), r.Collection))
	}
	if len(r.Environments) > 0 {
		lines = append(lines, "Environments: "+strings.Join(r.Environments, ", ")+".")
	}
	if r.Secrets > 0 {
		lines = append(lines, fmt.Sprintf("%d secret value(s) stored on this machine only.", r.Secrets))
	}
	for _, note := range r.Notes {
		lines = append(lines, "• "+note)
	}
	return strings.Join(lines, "\n")
}

func (d *apiExchangeDialog) chosen() (collection, format string, ok bool) {
	i, f := int(d.collection.Selected()), int(d.format.Selected())
	if i < 0 || i >= len(d.names) || f < 0 || f >= len(apiexchange.Formats) {
		return "", "", false
	}
	return d.names[i], apiexchange.Formats[f], true
}

// chooseExport asks where to write. The formats that are several files
// get a folder of their own inside the one chosen.
func (d *apiExchangeDialog) chooseExport() {
	collection, format, ok := d.chosen()
	if !ok {
		return
	}
	files, notes, err := apiexchange.Export(d.a.store, collection, format)
	if err != nil {
		d.result.SetText("Not exported: " + strings.TrimPrefix(err.Error(), "apiexchange: "))
		return
	}
	dialog := gtk.NewFileDialog()
	dialog.SetInitialFolder(gio.NewFileForPath(d.a.w.root))
	d.a.w.dialog = dialog
	if len(files) > 1 {
		dialog.SetTitle("Choose where the folder of the export goes")
		dialog.SelectFolder(context.Background(), d.win, func(res gio.AsyncResulter) {
			if file, err := dialog.SelectFolderFinish(res); err == nil && file != nil {
				d.write(files, notes, filepath.Join(file.Path(), apiexchange.FileName(collection+" "+format)))
			}
		})
		return
	}
	dialog.SetTitle("Export the collection")
	dialog.SetInitialName(files[0].Name)
	dialog.Save(context.Background(), d.win, func(res gio.AsyncResulter) {
		if file, err := dialog.SaveFinish(res); err == nil && file != nil {
			d.write(files, notes, file.Path())
		}
	})
}

func (d *apiExchangeDialog) write(files []apiexchange.File, notes []string, path string) {
	if err := apiexchange.Save(files, path); err != nil {
		d.result.SetText("Not exported: " + strings.TrimPrefix(err.Error(), "apiexchange: "))
		return
	}
	lines := []string{fmt.Sprintf("%d file(s) written to %s.", len(files), path)}
	for _, note := range notes {
		lines = append(lines, "• "+note)
	}
	d.result.SetText(strings.Join(lines, "\n"))
	d.a.w.syncWithDisk()
}
