package ui

import (
	"bytes"
	"embed"
	"os"
	"path/filepath"
	"sync"

	"github.com/diamondburned/gotk4-sourceview/pkg/gtksource/v5"
	"github.com/diamondburned/gotk4/pkg/gio/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"

	"github.com/gtcesar/pudim/internal/product"
	"github.com/gtcesar/pudim/internal/settings"
	"github.com/gtcesar/pudim/internal/textedit"
)

// What is here is what GtkSourceView does by itself once asked: how a
// file indents, Home and Backspace that know about indentation, the
// tabs and spaces drawn, the small picture of the file, snippets, words
// of the file offered while typing, and the work on whole lines.
// Several cursors at once is not among them: GtkSourceView has one.

//go:embed snippets/go.snippets
var goSnippets []byte

// The grammars GtkSourceView does not have, for files met beside Go in
// a web project. They colour the text and do nothing else.
//
//go:embed languages/*.lang
var languageFiles embed.FS

// tabColumns is how wide a tab character is drawn.
const tabColumns = 4

// spacesByDefault is how many spaces a level takes in a new or flat
// file of these languages; the others take tabColumns. Go, Makefiles
// and go.mod are indented with tabs.
var spacesByDefault = map[string]int{
	"yaml": 2, "json": 2, "html": 2, "xml": 2, "css": 2, "js": 2, "typescript": 2, "markdown": 2,
}

// defaultIndent is how a file is indented when its text does not say.
func defaultIndent(language string) textedit.Indent {
	switch language {
	case "go", "makefile", "gomod":
		return textedit.Indent{Tabs: true}
	}
	if n, ok := spacesByDefault[language]; ok {
		return textedit.Indent{Width: n}
	}
	return textedit.Indent{Width: tabColumns}
}

// setUpEditing turns on what the editor does while text is typed.
func (d *document) setUpEditing(w *window, text string) {
	v := d.view
	v.SetAutoIndent(true)
	v.SetTabWidth(tabColumns)
	// Tab and Shift+Tab move the selected lines a level in or out.
	v.SetIndentOnTab(true)
	// Backspace in the indentation takes a whole level away.
	v.SetSmartBackspace(true)
	// Home goes to the first character of the line, then to column one.
	v.SetSmartHomeEnd(gtksource.SourceSmartHomeEndBefore)

	language := ""
	if lang := d.buf.Language(); lang != nil {
		language = lang.ID()
	}
	// gofmt decides for Go; any other file is continued the way it is
	// written, so that one edit does not mix tabs and spaces.
	d.indent = defaultIndent(language)
	if found, ok := textedit.DetectIndent(text); ok && language != "go" {
		d.indent = found
	}
	v.SetInsertSpacesInsteadOfTabs(!d.indent.Tabs)
	if d.indent.Tabs {
		v.SetIndentWidth(-1) // the width of a tab
	} else {
		v.SetIndentWidth(d.indent.Width)
	}
	d.showWhitespace(w.whitespace)
	if d.readOnly {
		return
	}
	installSnippets()
	// Tab after a snippet's short name writes the snippet, and they
	// are offered with the completions.
	v.SetEnableSnippets(true)
	v.Completion().AddProvider(gtksource.NewCompletionSnippets())
	if !d.isGo() {
		// gopls completes Go; elsewhere, the words of the file itself.
		words := gtksource.NewCompletionWords("Words")
		words.Register(&d.buf.TextBuffer)
		v.Completion().AddProvider(words)
	}
}

// showWhitespace draws the tabs and spaces of the file, or only the
// ones nobody means to have: those left at the end of a line, and
// no-break spaces, which look like spaces and are not.
func (d *document) showWhitespace(all bool) {
	drawer := d.view.SpaceDrawer()
	visible := gtksource.SourceSpaceTypeSpace | gtksource.SourceSpaceTypeTab | gtksource.SourceSpaceTypeNbsp
	rest := gtksource.SourceSpaceTypeNbsp
	if all {
		rest = visible
	}
	drawer.SetTypesForLocations(gtksource.SourceSpaceLocationLeading|gtksource.SourceSpaceLocationInsideText, rest)
	drawer.SetTypesForLocations(gtksource.SourceSpaceLocationTrailing, visible)
	drawer.SetEnableMatrix(true)
}

// showMinimap shows or hides the small picture of the file beside the
// text. It is made the first time it is asked for.
func (d *document) showMinimap(on bool) {
	if on && d.minimap == nil {
		d.minimap = gtksource.NewMap()
		d.minimap.SetView(d.view)
		d.page.Append(d.minimap)
	}
	if d.minimap != nil {
		d.minimap.SetVisible(on)
	}
}

// remember changes one preference in the settings file.
func (w *window) remember(change func(*settings.Settings)) {
	if w.settingsPath == "" {
		return
	}
	s := settings.Load(w.settingsPath)
	change(&s)
	// Failing to remember a preference is not worth a dialog.
	_ = settings.Save(w.settingsPath, s)
}

func (w *window) setMinimap(on bool) {
	w.minimap = on
	for _, d := range w.docs {
		d.showMinimap(on)
	}
	w.remember(func(s *settings.Settings) { s.Minimap = on })
}

func (w *window) setNumbers(on bool) {
	w.noNumbers = !on
	for _, d := range w.docs {
		d.showNumbers(on)
	}
	w.remember(func(s *settings.Settings) { s.NoLineNumbers = !on })
}

func (w *window) setWhitespace(on bool) {
	w.whitespace = on
	for _, d := range w.docs {
		d.showWhitespace(on)
	}
	w.remember(func(s *settings.Settings) { s.Whitespace = on })
}

var snippetsOnce sync.Once

// snippetsDir is the folder of the user's snippets, "" when there is
// no configuration folder to keep it in.
func snippetsDir() string {
	dir, err := product.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "snippets")
}

var languagesOnce sync.Once

// languages is GtkSourceView's language manager, taught the grammars
// the IDE carries. They are written to a folder of the user's cache,
// because the manager reads grammars from folders; a grammar that
// cannot be written is done without. It has to be asked for here and
// nowhere else: the manager takes new folders only before its first use.
func languages() *gtksource.LanguageManager {
	manager := gtksource.LanguageManagerGetDefault()
	languagesOnce.Do(func() {
		cache, err := os.UserCacheDir()
		if err != nil {
			return
		}
		dir := filepath.Join(cache, product.Command, "language-specs")
		if os.MkdirAll(dir, 0o755) != nil {
			return
		}
		entries, _ := languageFiles.ReadDir("languages")
		for _, e := range entries {
			data, err := languageFiles.ReadFile("languages/" + e.Name())
			if err != nil {
				continue
			}
			file := filepath.Join(dir, e.Name())
			if have, err := os.ReadFile(file); err != nil || !bytes.Equal(have, data) {
				_ = os.WriteFile(file, data, 0o644)
			}
		}
		manager.SetSearchPath(append(manager.SearchPath(), dir))
	})
	return manager
}

// installSnippets puts the IDE's snippets where GtkSourceView reads
// them: a folder of the user's configuration, which is also where
// snippets of the user's own go, in any other .snippets file. Without
// that folder there are no snippets, and nothing else is the worse.
func installSnippets() {
	snippetsOnce.Do(func() {
		dir := snippetsDir()
		if dir == "" || os.MkdirAll(dir, 0o755) != nil {
			return
		}
		file := filepath.Join(dir, product.Command+"-go.snippets")
		if have, err := os.ReadFile(file); err != nil || !bytes.Equal(have, goSnippets) {
			if os.WriteFile(file, goSnippets, 0o644) != nil {
				return
			}
		}
		manager := gtksource.SnippetManagerGetDefault()
		manager.SetSearchPath(append([]string{dir}, manager.SearchPath()...))
	})
}

// lineRange is the selection grown to whole lines, or the cursor's
// line: start at the beginning of the first, end at the end of the last.
func (d *document) lineRange() (start, end *gtk.TextIter) {
	first, last := d.selectedLines()
	start, _ = d.buf.IterAtLine(first)
	end, _ = d.buf.IterAtLine(last)
	if !end.EndsLine() {
		end.ForwardToLineEnd()
	}
	return start, end
}

// joinLines makes one line of the selected ones, or of the cursor's
// line and the next, with one space where each break was.
func (d *document) joinLines() {
	start, end := d.lineRange()
	if start.Line() == end.Line() {
		if !end.ForwardLine() {
			return
		}
		if !end.EndsLine() {
			end.ForwardToLineEnd()
		}
	}
	d.buf.JoinLines(start, end)
}

// sortLines puts the selected lines in alphabetical order.
func (d *document) sortLines() {
	start, end := d.lineRange()
	if start.Line() == end.Line() {
		return
	}
	d.buf.SortLines(start, end, gtksource.SourceSortFlagsCaseSensitive, 0)
}

// changeCase rewrites the selection, or the word the cursor is in.
func (d *document) changeCase(to gtksource.ChangeCaseType) {
	start, end, has := d.buf.SelectionBounds()
	if !has {
		start = d.buf.IterAtMark(d.buf.GetInsert())
		end = start.Copy()
		if !start.StartsWord() {
			start.BackwardWordStart()
		}
		if !end.EndsWord() {
			end.ForwardWordEnd()
		}
	}
	d.buf.ChangeCase(to, start, end)
}

// addLineActions adds what works on whole lines and on the selection.
// Moving lines is GtkSourceView's own, on Alt+Up and Alt+Down; the
// actions are for the menu.
func (w *window) addLineActions() {
	edit := func(run func(d *document)) func() {
		return func() {
			if d := w.current(); d != nil && !d.readOnly {
				run(d)
			}
		}
	}
	w.addAction("join-lines", edit((*document).joinLines), "<Meta>j", "<Control>j")
	w.addAction("sort-lines", edit((*document).sortLines))
	w.addAction("format-document", w.formatDocument, "<Meta><Alt>l", "<Control><Alt>l")
	w.addAction("upper-case", edit(func(d *document) { d.changeCase(gtksource.SourceChangeCaseUpper) }))
	w.addAction("lower-case", edit(func(d *document) { d.changeCase(gtksource.SourceChangeCaseLower) }))
	w.addAction("move-lines-up", edit(func(d *document) { d.view.Emit("move-lines", false) }))
	w.addAction("move-lines-down", edit(func(d *document) { d.view.Emit("move-lines", true) }))
}

// linesMenu is the part of the editor's menu about lines.
func linesMenu() *gio.Menu {
	menu := gio.NewMenu()
	menu.Append(shortcut("Move up  (⌥↑)"), "win.move-lines-up")
	menu.Append(shortcut("Move down  (⌥↓)"), "win.move-lines-down")
	menu.Append(shortcut("Duplicate  (⌘D)"), "win.duplicate-line")
	menu.Append(shortcut("Join  (⌘J)"), "win.join-lines")
	menu.Append("Sort the selected lines", "win.sort-lines")
	menu.Append(shortcut("Comment or uncomment  (⌘/)"), "win.toggle-comment")
	menu.Append(shortcut("Format the document  (⌘⌥L)"), "win.format-document")
	text := gio.NewMenu()
	text.Append("UPPER CASE", "win.upper-case")
	text.Append("lower case", "win.lower-case")
	menu.AppendSection("", text)
	return menu
}
