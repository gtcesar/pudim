package ui

import (
	"path/filepath"
	"strings"

	gtksource "github.com/diamondburned/gotk4-sourceview/pkg/gtksource/v5"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
	"github.com/diamondburned/gotk4/pkg/pango"

	"goforge/internal/lsp"
)

// document is one open file: its buffer, its editor view and its tab.
type document struct {
	path string
	buf  *gtksource.Buffer
	view *gtksource.View
	page *gtk.ScrolledWindow // the notebook page
	tab  *gtk.Box            // the tab label widget
	name *gtk.Label

	// readOnly is set for files outside the project, such as the standard
	// library reached through go-to-definition: they can be read, not edited.
	readOnly bool

	// client is set once the document has been opened in gopls.
	client  *lsp.Client
	version int
	hover   hoverState
	fold    foldState
	marks   changeMarks
	// search is the find-in-file state, created when first needed.
	search *gtksource.SearchContext
}

func newDocument(w *window, path, text string) *document {
	d := &document{path: path, readOnly: !inside(w.root, path)}

	d.buf = gtksource.NewBuffer(nil)
	if lang := gtksource.LanguageManagerGetDefault().GuessLanguage(filepath.Base(path), ""); lang != nil {
		d.buf.SetLanguage(lang)
	}
	if scheme := gtksource.StyleSchemeManagerGetDefault().Scheme(w.theme); scheme != nil {
		d.buf.SetStyleScheme(scheme)
	}
	// Loading is not an edit: it must not be undoable or mark the file dirty.
	d.buf.BeginIrreversibleAction()
	d.buf.SetText(text)
	d.buf.EndIrreversibleAction()
	d.buf.SetModified(false)
	d.buf.PlaceCursor(d.buf.StartIter())

	d.view = gtksource.NewViewWithBuffer(d.buf)
	d.view.SetMonospace(true)
	d.view.SetShowLineNumbers(true)
	d.view.SetHighlightCurrentLine(true)
	d.view.SetAutoIndent(true)
	d.view.SetTabWidth(4)
	d.view.SetEditable(!d.readOnly)
	d.createDiagnosticTags()
	d.enableHover(w)
	d.enableFolding()
	d.enableChangeMarks(w)

	d.page = gtk.NewScrolledWindow()
	d.page.SetChild(d.view)

	d.name = gtk.NewLabel("")
	d.name.SetEllipsize(pango.EllipsizeMiddle)
	d.name.SetTooltipText(path)
	closeBtn := gtk.NewButtonFromIconName("window-close-symbolic")
	closeBtn.SetHasFrame(false)
	closeBtn.SetTooltipText("Close")
	closeBtn.ConnectClicked(func() { w.closeDoc(d) })
	d.tab = gtk.NewBox(gtk.OrientationHorizontal, 4)
	d.tab.Append(d.name)
	d.tab.Append(closeBtn)

	d.updateTitle()
	d.buf.ConnectModifiedChanged(d.updateTitle)
	d.buf.ConnectChanged(func() {
		if d.client != nil {
			d.version++
			d.client.DidChange(d.path, d.version, d.text())
		}
		d.scheduleFolds()
		w.outline.schedule()
		w.scheduleChangeMarks(d)
	})
	return d
}

func (d *document) isGo() bool { return filepath.Ext(d.path) == ".go" }

func (d *document) text() string {
	start, end := d.buf.Bounds()
	return d.buf.Text(start, end, true)
}

// title is the tab text; a leading dot marks unsaved changes.
func (d *document) title() string {
	if d.readOnly {
		return filepath.Base(d.path) + " [read-only]"
	}
	if d.buf.Modified() {
		return "● " + filepath.Base(d.path)
	}
	return filepath.Base(d.path)
}

func (d *document) updateTitle() { d.name.SetText(d.title()) }

// attachLSP opens the document in gopls with its current text, which may
// already differ from disk, and enables completion in its view.
func (d *document) attachLSP(client *lsp.Client) {
	if d.client != nil {
		return
	}
	d.version = 1
	if err := client.DidOpen(d.path, d.text()); err != nil {
		return
	}
	d.client = client
	d.view.Completion().AddProvider(newProvider(client, d).iface())
	d.refreshFolds()
}

// inside reports whether path is root or lies beneath it.
func inside(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
