package ui

import (
	"path/filepath"
	"runtime"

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
}

// defaultToolsWidth is the right-hand panel's width until it is dragged.
const defaultToolsWidth = 290

// railWidth is roughly what the rail and its separator take; it only
// matters for placing the right-hand divider before the window is shown.
const railWidth = 72

// newRail builds the column of buttons that choose the sidebar page.
func (w *window) newRail() *gtk.Box {
	rail := gtk.NewBox(gtk.OrientationVertical, 0)
	rail.AddCSSClass("goforge-rail")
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
	badge := gtk.NewLabel("Go")
	badge.AddCSSClass("goforge-badge")
	badge.SetVAlign(gtk.AlignCenter)
	brand := gtk.NewLabel("GoForge")
	brand.AddCSSClass("goforge-brand")
	project := gtk.NewBox(gtk.OrientationHorizontal, 6)
	project.Append(newIcon("folder", 15, "dim"))
	name := gtk.NewLabel(filepath.Base(w.root))
	name.SetEllipsize(pango.EllipsizeMiddle)
	name.SetMaxWidthChars(24)
	project.Append(name)
	project.SetTooltipText(w.root)
	project.SetMarginStart(10)
	left := gtk.NewBox(gtk.OrientationHorizontal, 8)
	left.Append(badge)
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
	key := gtk.NewLabel("⌘P")
	key.AddCSSClass("goforge-key")
	hint.Append(key)
	search := gtk.NewButton()
	search.SetChild(hint)
	search.AddCSSClass("goforge-search")
	search.SetTooltipText("Go to a file or a declaration by name (⌘P)")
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
	if runtime.GOOS == "darwin" {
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
	title.AddCSSClass("goforge-welcome-title")
	box.Append(title)
	sub := gtk.NewLabel("Open a file from the project tree, or:")
	sub.AddCSSClass("dim-label")
	sub.SetMarginBottom(6)
	box.Append(sub)
	for _, line := range [][2]string{
		{"⌘P", "Go to a file or symbol"},
		{"⌘⇧F", "Search in the project"},
		{"⌘R", "Run the program"},
		{"⌘T", "Run the tests"},
		{"⌥↩", "Fix or rewrite at the cursor"},
	} {
		key := gtk.NewLabel(line[0])
		key.AddCSSClass("goforge-key")
		key.SetWidthChars(4)
		what := gtk.NewLabel(line[1])
		what.SetXAlign(0)
		row := gtk.NewBox(gtk.OrientationHorizontal, 12)
		row.Append(key)
		row.Append(what)
		box.Append(row)
	}
	return box
}
