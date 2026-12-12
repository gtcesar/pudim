package ui

import (
	"context"
	"fmt"
	"os"
	goruntime "runtime"
	"strings"
	"unicode/utf8"

	"github.com/diamondburned/gotk4/pkg/gio/v2"
	"github.com/gtcesar/pudim/internal/product"
	"github.com/gtcesar/pudim/internal/toolchain"
	"github.com/gtcesar/pudim/internal/workspace"
	"path/filepath"

	"github.com/diamondburned/gotk4/pkg/gtk/v4"
	"github.com/diamondburned/gotk4/pkg/pango"
)

// sidePages are the sidebar's pages in rail order: stack name, icon, the
// word under the icon and the title shown above the page.
var sidePages = []struct{ name, icon, label, title string }{
	{"files", "folder", "Project", "Project"},
	{"search", "search", "Search", "Search in project"},
	{"git", "git-branch", "Git", "Source control"},
	{"outline", "list-tree", "Outline", "Outline"},
	{"modules", "package", "Modules", "Modules"},
	{"api", "api", "API", "API client"},
	{"db", "database", "Data", "Databases"},
}

// defaultToolsWidth is the right-hand panel's width until it is dragged.
const defaultToolsWidth = 290

// railWidth is roughly what the rail and its separator take; it only
// matters for placing the right-hand divider before the window is shown.
const railWidth = 72

// newRail builds the column of buttons that choose the sidebar page.
func (w *window) newRail() *gtk.Box {
	rail := gtk.NewBox(gtk.OrientationVertical, 0)
	rail.AddCSSClass("pudim-rail")
	w.rail = map[string]*gtk.ToggleButton{}
	var first *gtk.ToggleButton
	for _, page := range sidePages {
		inner := gtk.NewBox(gtk.OrientationVertical, 3)
		inner.Append(newIcon(page.icon, 20, ""))
		inner.Append(gtk.NewLabel(page.label))
		b := gtk.NewToggleButton()
		b.SetChild(inner)
		b.SetTooltipText(page.title)
		if first == nil {
			first = b
		} else {
			b.SetGroup(first)
		}
		name := page.name
		b.ConnectToggled(func() {
			if b.Active() {
				w.sidebar.SetVisibleChildName(name)
			}
		})
		w.rail[name] = b
		rail.Append(b)
	}
	return rail
}

// showSidePage brings the rail and the title in line with the page the
// sidebar shows, however it came to be shown.
func (w *window) showSidePage() {
	name := w.sidebar.VisibleChildName()
	for _, page := range sidePages {
		if page.name == name {
			w.sideTitle.SetText(page.title)
		}
	}
	if b := w.rail[name]; b != nil && !b.Active() {
		b.SetActive(true)
	}
}

// placeTools puts the right-hand divider so the panel is width wide in a
// window windowWidth wide.
func (w *window) placeTools(windowWidth, width int) {
	w.toolsPane.SetPosition(max(windowWidth-railWidth-width, 400))
}

// newHeader builds the window's top bar: what the project is, a way to
// find anything in it, and the actions on the program.
func (w *window) newHeader() *gtk.HeaderBar {
	brand := gtk.NewLabel(product.Name)
	brand.AddCSSClass("pudim-brand")
	// The project's name opens the menu for going somewhere else.
	inner := gtk.NewBox(gtk.OrientationHorizontal, 6)
	inner.Append(newIcon("folder", 15, "dim"))
	name := gtk.NewLabel(filepath.Base(w.root))
	name.SetEllipsize(pango.EllipsizeMiddle)
	name.SetMaxWidthChars(24)
	// A floor as well: squeezed by the header, an ellipsized label would
	// shrink to nothing but its "…".
	name.SetWidthChars(min(utf8.RuneCountInString(filepath.Base(w.root)), 14))
	inner.Append(name)
	inner.Append(newIcon("chevron-down", 13, "dim"))
	project := gtk.NewMenuButton()
	project.SetChild(inner)
	project.SetTooltipText(w.root)
	project.SetMarginStart(8)
	// A menu of window actions rather than buttons with handlers in a
	// popover: on macOS clicks on such buttons closed the popover without
	// ever reaching them, so neither dialog could be opened from here.
	menu := gio.NewMenu()
	menu.Append("Open file…", "win.open-file")
	menu.Append("Open project…", "win.open-project")
	project.SetMenuModel(menu)
	left := gtk.NewBox(gtk.OrientationHorizontal, 8)
	left.Append(brandMark(24))
	left.Append(brand)
	left.Append(project)

	// The search field is a button: it opens the prompt that finds files
	// and declarations, rather than being a second place to type.
	hint := gtk.NewBox(gtk.OrientationHorizontal, 8)
	hint.Append(newIcon("search", 15, "dim"))
	text := gtk.NewLabel("Go to file or symbol…")
	text.SetXAlign(0)
	text.SetHExpand(true)
	hint.Append(text)
	key := gtk.NewLabel(shortcut("⌘P"))
	key.AddCSSClass("pudim-key")
	hint.Append(key)
	search := gtk.NewButton()
	search.SetChild(hint)
	search.AddCSSClass("pudim-search")
	search.SetTooltipText(shortcut("Go to a file or a declaration by name (⌘P)"))
	search.ConnectClicked(w.showGoto)

	settings := gtk.NewMenuButton()
	settings.SetChild(newIcon("settings", 16, ""))
	settings.SetTooltipText("Settings")
	form := gtk.NewBox(gtk.OrientationVertical, 6)
	themeLabel := gtk.NewLabel("Editor theme")
	themeLabel.SetXAlign(0)
	themeLabel.AddCSSClass("dim-label")
	form.Append(themeLabel)
	form.Append(w.newThemePicker())
	hints := gtk.NewCheckButtonWithLabel("Types and parameter names beside lines")
	hints.SetTooltipText("After a line of Go, in grey: the type of each variable it declares and the parameter each argument goes to")
	hints.SetActive(!w.noHints)
	hints.ConnectToggled(func() { w.setHints(hints.Active()) })
	form.Append(hints)
	minimap := gtk.NewCheckButtonWithLabel("Minimap")
	minimap.SetTooltipText("A small picture of the whole file beside the editor; click or drag in it to move")
	minimap.SetActive(w.minimap)
	minimap.ConnectToggled(func() { w.setMinimap(minimap.Active()) })
	form.Append(minimap)
	spaces := gtk.NewCheckButtonWithLabel("Show tabs and spaces")
	spaces.SetTooltipText("Draw the tabs and the spaces of the file. Spaces left at the end of a line are always drawn.")
	spaces.SetActive(w.whitespace)
	spaces.ConnectToggled(func() { w.setWhitespace(spaces.Active()) })
	form.Append(spaces)
	pop := gtk.NewPopover()
	pop.SetChild(form)
	settings.SetPopover(pop)

	panel := gtk.NewToggleButton()
	panel.SetChild(newIcon("panel-right", 16, ""))
	panel.SetTooltipText("Show or hide the Go panel")
	panel.SetActive(true)
	panel.ConnectToggled(func() {
		w.tools.widget.SetVisible(panel.Active())
		w.saveSession()
	})
	w.toolsToggle = panel

	header := gtk.NewHeaderBar()
	if goruntime.GOOS == "darwin" {
		// Where a Mac user looks for them.
		header.SetDecorationLayout("close,minimize,maximize:")
	}
	header.PackStart(left)
	header.SetTitleWidget(search)
	header.PackEnd(panel)
	header.PackEnd(settings)
	header.PackEnd(w.run.toolbar)
	return header
}

// newWelcome is what the editor area shows while no file is open.
func (w *window) newWelcome() gtk.Widgetter {
	box := gtk.NewBox(gtk.OrientationVertical, 10)
	box.SetHAlign(gtk.AlignCenter)
	box.SetVAlign(gtk.AlignCenter)
	title := gtk.NewLabel(filepath.Base(w.root))
	title.AddCSSClass("pudim-welcome-title")
	box.Append(title)
	sub := gtk.NewLabel("Open a file from the project tree, or:")
	sub.AddCSSClass("dim-label")
	sub.SetMarginBottom(6)
	box.Append(sub)
	for _, line := range [][2]string{
		{shortcut("⌘P"), "Go to a file or symbol"},
		{shortcut("⌘⇧F"), "Search in the project"},
		{shortcut("⌘R"), "Run the program"},
		{shortcut("⌘T"), "Run the tests"},
		{shortcut("⌘⇧T"), "Run the test at the cursor"},
		{shortcut("⌥↩"), "Fix or rewrite at the cursor"},
	} {
		key := gtk.NewLabel(line[0])
		key.AddCSSClass("pudim-key")
		key.SetWidthChars(4)
		what := gtk.NewLabel(line[1])
		what.SetXAlign(0)
		row := gtk.NewBox(gtk.OrientationHorizontal, 12)
		row.Append(key)
		row.Append(what)
		box.Append(row)
	}
	// Buttons in the window itself: they work where a menu might not.
	open := gtk.NewBox(gtk.OrientationHorizontal, 8)
	open.SetHAlign(gtk.AlignCenter)
	open.SetMarginTop(14)
	open.Append(textButton("file-text", "", "Open file…", shortcut("Open a file (⌘O)"), w.openFileDialog))
	open.Append(textButton("folder-open", "", "Open project…", shortcut("Open another project in its own window (⌘⇧O)"), w.openProjectDialog))
	box.Append(open)
	return box
}

// addStatusItems puts the facts worth a glance at the right of the status
// line: the branch, where the cursor is, the Go in use and the machine.
func (w *window) addStatusItems() {
	item := func(icon string, label *gtk.Label, tooltip string) {
		box := gtk.NewBox(gtk.OrientationHorizontal, 5)
		if icon != "" {
			box.Append(newIcon(icon, 13, "dim"))
		}
		box.Append(label)
		box.SetTooltipText(tooltip)
		w.run.statusBar.Append(box)
	}
	w.statusBranch = gtk.NewLabel("")
	w.statusCursor = gtk.NewLabel("")
	w.statusGo = gtk.NewLabel("Go …")
	item("git-branch", w.statusBranch, "Git branch")
	item("", w.statusCursor, "Line and column of the cursor")
	item("box", w.statusGo, "Go version in use for this project")
	machine := gtk.NewLabel(fmt.Sprintf("%s/%s · %d CPUs", goruntime.GOOS, goruntime.GOARCH, goruntime.NumCPU()))
	item("", machine, "This machine: operating system, architecture and processors")
	w.statusBranch.Parent().(*gtk.Box).SetVisible(false)
}

// showBranch updates the status line; an empty name means no repository.
func (w *window) showBranch(name string) {
	w.statusBranch.SetText(name)
	w.statusBranch.Parent().(*gtk.Box).SetVisible(name != "")
}

// showGo updates the status line with the Go version found.
func (w *window) showGo(env toolchain.Env, err error) {
	if err != nil {
		w.statusGo.SetText("Go not found")
		return
	}
	w.statusGo.SetText("Go " + strings.TrimPrefix(env.Version, "go"))
}

// showCursor shows where the cursor of the tab in front is.
func (w *window) showCursor() {
	d := w.current()
	if d == nil {
		w.statusCursor.SetText("")
		return
	}
	it := d.buf.IterAtMark(d.buf.GetInsert())
	w.statusCursor.SetText(fmt.Sprintf("Ln %d, Col %d", it.Line()+1, it.LineOffset()+1))
}

// openFileDialog asks for a file and opens it in a tab. A file outside
// the project opens read-only, as one reached by go-to-definition does.
func (w *window) openFileDialog() {
	dialog := gtk.NewFileDialog()
	dialog.SetTitle("Open file")
	w.dialog = dialog // kept until it answers: a collected dialog never calls back
	dialog.SetInitialFolder(gio.NewFileForPath(w.root))
	dialog.Open(context.Background(), &w.win.Window, func(res gio.AsyncResulter) {
		file, err := dialog.OpenFinish(res)
		if err != nil || file == nil {
			return // dismissed
		}
		if path, err := filepath.EvalSymlinks(file.Path()); err == nil {
			w.openFile(path)
		}
	})
}

// openProjectDialog asks for a folder and opens it in a window of its
// own; this window and its unsaved work are left alone.
func (w *window) openProjectDialog() {
	dialog := gtk.NewFileDialog()
	dialog.SetTitle("Open project")
	w.dialog = dialog
	dialog.SelectFolder(context.Background(), &w.win.Window, func(res gio.AsyncResulter) {
		file, err := dialog.SelectFolderFinish(res)
		if err != nil || file == nil {
			return
		}
		path, err := filepath.EvalSymlinks(file.Path())
		if err != nil {
			showError(&w.win.Window, "Cannot open the project", err)
			return
		}
		root, err := workspace.FindRoot(path)
		if err != nil {
			showError(&w.win.Window, "Cannot open the project", err)
			return
		}
		if info, err := os.Stat(root); err != nil || !info.IsDir() {
			return
		}
		openProject(w.app, root, "")
	})
}
