package ui

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
	"github.com/diamondburned/gotk4/pkg/pango"

	"goforge/internal/modules"
	"goforge/internal/process"
)

// modulesPanel is the sidebar page listing the project's dependencies. It
// only shows and triggers; internal/modules does the work.
type modulesPanel struct {
	w      *window
	widget *gtk.Box
	entry  *gtk.Entry
	status *gtk.Label
	list   *gtk.ListBox
	mods   []modules.Module
	// loaded is set once the list has been read, so the panel costs nothing
	// until the user first opens it.
	loaded  bool
	loading bool
}

func newModulesPanel(w *window) *modulesPanel {
	m := &modulesPanel{w: w}

	m.entry = gtk.NewEntry()
	m.entry.SetPlaceholderText("module/path[@version]")
	m.entry.SetHExpand(true)
	m.entry.ConnectActivate(m.add)
	addBtn := iconButton("list-add-symbolic", "Add dependency (go get)", m.add)
	addRow := gtk.NewBox(gtk.OrientationHorizontal, 4)
	addRow.Append(m.entry)
	addRow.Append(addBtn)

	actions := gtk.NewBox(gtk.OrientationHorizontal, 4)
	actions.Append(iconButton("view-refresh-symbolic", "Reload the list", func() { m.load(false) }))
	actions.Append(iconButton("software-update-available-symbolic", "Check for updates (uses the network)", func() { m.load(true) }))
	actions.Append(iconButton("edit-clear-all-symbolic", "go mod tidy", m.tidy))
	m.status = gtk.NewLabel("")
	m.status.SetXAlign(0)
	m.status.SetHExpand(true)
	m.status.SetEllipsize(pango.EllipsizeEnd)
	m.status.AddCSSClass("dim-label")
	actions.Append(m.status)

	m.list = gtk.NewListBox()
	m.list.SetSelectionMode(gtk.SelectionNone)
	scroll := gtk.NewScrolledWindow()
	scroll.SetPolicy(gtk.PolicyNever, gtk.PolicyAutomatic)
	scroll.SetVExpand(true)
	scroll.SetChild(m.list)

	m.widget = gtk.NewBox(gtk.OrientationVertical, 6)
	m.widget.SetMarginTop(6)
	m.widget.SetMarginStart(6)
	m.widget.SetMarginEnd(6)
	m.widget.Append(addRow)
	m.widget.Append(actions)
	m.widget.Append(scroll)
	return m
}

// shown is called when the page becomes visible.
func (m *modulesPanel) shown() {
	if !m.loaded {
		m.load(false)
	}
}

// load reads the build list off the main thread. With updates it also asks
// the module proxy for newer versions, which can take a while.
func (m *modulesPanel) load(updates bool) {
	if m.loading {
		return
	}
	m.loading = true
	list, timeout := modules.List, time.Minute
	if updates {
		list, timeout = modules.Updates, 5*time.Minute
		m.status.SetText("Checking for updates…")
	} else {
		m.status.SetText("Loading…")
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		mods, err := list(ctx, m.w.root)
		glib.IdleAdd(func() {
			m.loading = false
			m.loaded = true
			if err != nil {
				m.status.SetText("Cannot list modules")
				m.status.SetTooltipText(err.Error())
				return
			}
			m.status.SetTooltipText("")
			m.show(mods, updates)
		})
	}()
}

func (m *modulesPanel) show(mods []modules.Module, checkedUpdates bool) {
	m.mods = mods
	m.list.RemoveAll()
	deps, available := 0, 0
	for _, mod := range mods {
		if !mod.Main {
			deps++
		}
		if mod.Update != "" {
			available++
		}
		m.list.Append(m.row(mod))
	}
	switch {
	case checkedUpdates && available > 0:
		m.status.SetText(fmt.Sprintf("%d dependencies, %d update(s)", deps, available))
	case checkedUpdates:
		m.status.SetText(fmt.Sprintf("%d dependencies, all up to date", deps))
	default:
		m.status.SetText(fmt.Sprintf("%d dependencies", deps))
	}
}

func (m *modulesPanel) row(mod modules.Module) gtk.Widgetter {
	name := gtk.NewLabel(mod.Path)
	name.SetXAlign(0)
	name.SetEllipsize(pango.EllipsizeMiddle)
	name.SetTooltipText(mod.Path)

	var notes []string
	if mod.Version != "" {
		notes = append(notes, mod.Version)
	}
	switch {
	case mod.Main:
		notes = append(notes, "this project")
	case mod.Indirect:
		notes = append(notes, "indirect")
	}
	if mod.Replace != "" {
		notes = append(notes, "→ "+mod.Replace)
	}
	if mod.Retracted {
		notes = append(notes, "RETRACTED")
	}
	detail := gtk.NewLabel(strings.Join(notes, "  ·  "))
	detail.SetXAlign(0)
	detail.SetEllipsize(pango.EllipsizeEnd)
	detail.AddCSSClass("dim-label")
	detail.AddCSSClass("caption")

	text := gtk.NewBox(gtk.OrientationVertical, 0)
	text.SetHExpand(true)
	text.Append(name)
	text.Append(detail)

	row := gtk.NewBox(gtk.OrientationHorizontal, 4)
	row.SetMarginTop(3)
	row.SetMarginBottom(3)
	row.Append(text)
	if mod.Update != "" {
		update := gtk.NewButtonWithLabel(mod.Update)
		update.SetTooltipText("Update to " + mod.Update)
		update.AddCSSClass("suggested-action")
		update.ConnectClicked(func() { m.get(mod.Path + "@" + mod.Update) })
		row.Append(update)
	}
	if !mod.Main && !mod.Indirect {
		remove := iconButton("user-trash-symbolic", "Remove this dependency", func() { m.remove(mod.Path) })
		remove.SetHasFrame(false)
		row.Append(remove)
	}
	return row
}

func (m *modulesPanel) add() {
	spec := strings.TrimSpace(m.entry.Text())
	if spec == "" {
		return
	}
	if err := modules.CheckSpec(spec); err != nil {
		showError(&m.w.win.Window, "That is not a module path", err)
		return
	}
	if m.get(spec) {
		m.entry.SetText("")
	}
}

// remove asks before dropping a requirement: code that still imports the
// module stops compiling.
func (m *modulesPanel) remove(path string) {
	choose(&m.w.win.Window, "Remove "+path+"?",
		"This runs go get "+path+"@none. Code that still imports it will stop compiling.",
		[]string{"Cancel", "Remove"},
		func(choice int) {
			if choice == 1 {
				m.get(path + "@none")
			}
		})
}

func (m *modulesPanel) get(spec string) bool {
	return m.w.run.runJob("go get "+spec, func(ctx context.Context, onLine func(process.Line)) (process.Result, error) {
		return modules.Get(ctx, m.w.root, spec, onLine)
	}, m.changed)
}

func (m *modulesPanel) tidy() {
	m.w.run.runJob("go mod tidy", func(ctx context.Context, onLine func(process.Line)) (process.Result, error) {
		return modules.Tidy(ctx, m.w.root, onLine)
	}, m.changed)
}

// changed runs after a command that may have rewritten go.mod and go.sum:
// the list, any open tab on those files and gopls all need to catch up.
func (m *modulesPanel) changed() {
	m.load(false)
	files := []string{filepath.Join(m.w.root, "go.mod"), filepath.Join(m.w.root, "go.sum")}
	for _, f := range files {
		m.w.reloadIfUnmodified(f)
	}
	if m.w.client != nil {
		m.w.client.DidChangeWatchedFiles(files...)
	}
}
