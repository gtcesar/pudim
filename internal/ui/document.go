package ui

import (
	"github.com/gtcesar/pudim/internal/textedit"
	"path/filepath"
	"strings"

	gtksource "github.com/diamondburned/gotk4-sourceview/pkg/gtksource/v5"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
	"github.com/diamondburned/gotk4/pkg/pango"

	"github.com/gtcesar/pudim/internal/lsp"
)

// document is one open file: its buffer, its editor view and its tab.
type document struct {
	path string
	buf  *gtksource.Buffer
	view *gtksource.View
	page *gtk.Box // the notebook page: the text and, beside it, the minimap
	// minimap is nil until it is first shown.
	minimap *gtksource.Map
	// indent is how the file indents: found in its text, or its
	// language's usual way.
	indent textedit.Indent
	tab    *gtk.Box // the tab label widget
	name   *gtk.Label

	// readOnly is set for files outside the project, such as the standard
	// library reached through go-to-definition: they can be read, not edited.
	readOnly bool

	// client is set once the document has been opened in gopls.
	client  *lsp.Client
	version int
	// saveWaiters is who is to be told how a save went, while one is
	// waiting for gopls to format; empty otherwise.
	saveWaiters []func(ok bool)
	hover       hoverState
	sig         signatureState
	disk        diskStamp
	fold        foldState
	hint        hintState
	marks       changeMarks
	// scrollPending is set while a scroll to the cursor waits for the
	// tab to be shown.
	scrollPending bool
	// breakColumn is the margin column for breakpoints; nil for files
	// that are not Go.
	breakColumn *gtksource.GutterRendererText
	// search is the find-in-file state, created when first needed.
	search *gtksource.SearchContext
}

func newDocument(w *window, path, text string) *document {
	d := &document{path: path, readOnly: !inside(w.root, path)}

	d.buf = gtksource.NewBuffer(nil)
	if lang := sourceLanguage(path); lang != nil {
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
	d.stamp()

	d.view = gtksource.NewViewWithBuffer(d.buf)
	d.view.SetMonospace(true)
	d.view.SetShowLineNumbers(true)
	d.view.SetHighlightCurrentLine(true)
	d.view.SetEditable(!d.readOnly)
	d.setUpEditing(w, text)
	d.createDiagnosticTags()
	d.enableHover(w)
	d.enableSignature()
	d.enableFolding()
	d.enableChangeMarks(w)
	d.enableBreakpoints(w)
	d.enableContextMenu()
	d.paintCoverage(w)

	scroll := gtk.NewScrolledWindow()
	scroll.SetChild(d.view)
	scroll.SetHExpand(true)
	d.page = gtk.NewBox(gtk.OrientationHorizontal, 0)
	d.page.Append(scroll)
	d.showMinimap(w.minimap)

	d.name = gtk.NewLabel("")
	d.name.SetEllipsize(pango.EllipsizeMiddle)
	d.name.SetTooltipText(path)
	closeBtn := gtk.NewButton()
	closeBtn.SetChild(newIcon("x", 12, "dim"))
	closeBtn.SetHasFrame(false)
	closeBtn.SetTooltipText(shortcut("Close (⌘W)"))
	closeBtn.ConnectClicked(func() { w.closeDoc(d) })
	d.tab = gtk.NewBox(gtk.OrientationHorizontal, 6)
	d.tab.Append(newIcon(fileIcon(filepath.Base(path)), 14, "blue"))
	d.tab.Append(d.name)
	d.tab.Append(closeBtn)

	d.updateTitle()
	d.buf.ConnectModifiedChanged(d.updateTitle)
	d.buf.NotifyProperty("cursor-position", func() {
		if w.current() == d {
			w.showCursor()
		}
	})
	d.buf.ConnectChanged(func() {
		if d.client != nil {
			d.version++
			d.client.DidChange(d.path, d.version, d.text())
		}
		d.scheduleFolds()
		d.scheduleHints(w)
		if w.conflicts != nil && w.current() == d {
			w.conflicts.schedule()
		}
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

// maxTabChars is where a tab's name starts to be shortened.
const maxTabChars = 30

// updateTitle sets the tab's text. The label is told how wide the name
// is: an ellipsizing label otherwise asks for no room at all, and the
// notebook then shows nothing but the ellipsis.
func (d *document) updateTitle() {
	title := d.title()
	d.name.SetText(title)
	d.name.SetWidthChars(min(len([]rune(title)), maxTabChars))
	d.name.SetMaxWidthChars(maxTabChars)
}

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

// borrowed maps file types GtkSourceView has no grammar for to the nearest
// one it has, so they are at least coloured. Highlighting only: these
// files get no tooling, as for every language but Go.
var borrowed = map[string]string{
	".vue": "html", ".svelte": "html", ".templ": "html", ".tmpl": "html", ".gohtml": "html",
	".gitignore": "sh", ".dockerignore": "sh",
	"Makefile": "makefile", "go.mod": "go", "go.work": "go",
}

// sourceLanguage picks the highlighting for a file, or nil.
func sourceLanguage(path string) *gtksource.Language {
	m := gtksource.LanguageManagerGetDefault()
	name := filepath.Base(path)
	if lang := m.GuessLanguage(name, ""); lang != nil {
		return lang
	}
	id, ok := borrowed[name]
	if !ok {
		id, ok = borrowed[filepath.Ext(name)]
	}
	if !ok && strings.HasPrefix(name, ".env") {
		id, ok = "sh", true
	}
	if !ok {
		return nil
	}
	return m.Language(id)
}
