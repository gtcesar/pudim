package ui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
	"github.com/diamondburned/gotk4/pkg/pango"

	"goforge/internal/modules"
	"goforge/internal/toolchain"
)

// toolPanel is the right-hand summary of the Go side of the project: the
// toolchain in use, the module, where Go keeps things and which tools are
// installed. It shows what the Environment tab and the Modules page know
// and sends the user there to act; it has no logic of its own.
type toolPanel struct {
	w      *window
	widget *gtk.ScrolledWindow
	sdk    *gtk.Label
	module *gtk.Label
	deps   *gtk.Label
	vars   *gtk.Box
	tools  *gtk.Box
}

func newToolPanel(w *window) *toolPanel {
	t := &toolPanel{w: w}
	section := func(icon, text string) *gtk.Box {
		row := gtk.NewBox(gtk.OrientationHorizontal, 6)
		row.Append(newIcon(icon, 15, "dim"))
		label := gtk.NewLabel(text)
		label.SetXAlign(0)
		row.Append(label)
		row.AddCSSClass("goforge-section")
		return row
	}
	value := func() *gtk.Label {
		l := gtk.NewLabel("…")
		l.SetXAlign(0)
		l.SetEllipsize(pango.EllipsizeMiddle)
		l.SetSelectable(true)
		l.AddCSSClass("goforge-value")
		return l
	}

	title := gtk.NewBox(gtk.OrientationHorizontal, 8)
	badge := gtk.NewLabel("Go")
	badge.AddCSSClass("goforge-badge")
	badge.SetVAlign(gtk.AlignCenter)
	title.Append(badge)
	name := gtk.NewLabel("Go Toolchain")
	name.AddCSSClass("goforge-brand")
	title.Append(name)

	t.sdk = value()
	t.module = value()
	t.deps = gtk.NewLabel("")
	t.deps.SetXAlign(0)
	t.deps.AddCSSClass("dim-label")
	manage := gtk.NewButtonWithLabel("Manage modules…")
	manage.ConnectClicked(func() { w.sidebar.SetVisibleChildName("modules") })
	t.vars = gtk.NewBox(gtk.OrientationVertical, 4)
	t.tools = gtk.NewBox(gtk.OrientationVertical, 6)
	all := gtk.NewButtonWithLabel("Environment and tools…")
	all.ConnectClicked(func() { w.run.bottom.SetCurrentPage(envPage) })

	card := func(children ...gtk.Widgetter) *gtk.Box {
		b := gtk.NewBox(gtk.OrientationVertical, 6)
		b.AddCSSClass("goforge-card")
		for _, c := range children {
			b.Append(c)
		}
		return b
	}
	box := gtk.NewBox(gtk.OrientationVertical, 6)
	box.AddCSSClass("goforge-tools")
	box.Append(title)
	box.Append(section("box", "Go SDK"))
	box.Append(card(t.sdk))
	box.Append(section("package", "Module"))
	box.Append(card(t.module, t.deps, manage))
	box.Append(section("terminal", "Environment"))
	box.Append(card(t.vars))
	box.Append(section("wrench", "Go tools"))
	box.Append(card(t.tools, all))

	t.widget = gtk.NewScrolledWindow()
	t.widget.SetPolicy(gtk.PolicyNever, gtk.PolicyAutomatic)
	t.widget.SetSizeRequest(230, -1)
	t.widget.SetChild(box)
	return t
}

// loadModule reads the module path and the size of the build list.
func (t *toolPanel) loadModule() {
	root := t.w.root
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		mods, err := modules.List(ctx, root)
		glib.IdleAdd(func() {
			if err != nil {
				t.module.SetText("no module found")
				t.deps.SetText("")
				return
			}
			deps := 0
			for _, m := range mods {
				if m.Main {
					t.module.SetText(m.Path)
					t.module.SetTooltipText(m.Path)
				} else {
					deps++
				}
			}
			t.deps.SetText(fmt.Sprintf("%d dependencies", deps))
		})
	}()
}

// update shows what the Environment tab has just read.
func (t *toolPanel) update(env toolchain.Env, err error, tools []toolchain.Status) {
	clear := func(b *gtk.Box) {
		for c := b.FirstChild(); c != nil; c = b.FirstChild() {
			b.Remove(c)
		}
	}
	clear(t.vars)
	clear(t.tools)
	if err != nil {
		t.sdk.SetText(strings.TrimPrefix(err.Error(), "toolchain: "))
	} else {
		t.sdk.SetText(fmt.Sprintf("%s  ·  %s/%s", env.Version, env.GOOS, env.GOARCH))
		t.sdk.SetTooltipText("go command: " + env.Go)
		for _, v := range [][2]string{{"GOROOT", env.GOROOT}, {"GOPATH", env.GOPATH}} {
			key := gtk.NewLabel(v[0])
			key.SetXAlign(0)
			key.SetWidthChars(7)
			key.AddCSSClass("dim-label")
			val := gtk.NewLabel(v[1])
			val.SetXAlign(0)
			val.SetHExpand(true)
			val.SetEllipsize(pango.EllipsizeMiddle)
			val.SetTooltipText(v[1])
			val.AddCSSClass("goforge-value")
			text := v[1]
			copyBtn := iconButton("copy", "Copy "+v[0], func() { t.w.win.Clipboard().SetText(text) })
			copyBtn.SetHasFrame(false)
			row := gtk.NewBox(gtk.OrientationHorizontal, 6)
			row.Append(key)
			row.Append(val)
			row.Append(copyBtn)
			t.vars.Append(row)
		}
	}
	for _, st := range tools {
		icon, tint, state := "triangle-alert", "amber", "not installed"
		if st.Installed {
			icon, tint = "circle-check", "green"
			if state = st.Version; state == "" {
				state = "installed"
			}
		}
		name := gtk.NewLabel(st.Name)
		name.SetXAlign(0)
		name.SetHExpand(true)
		ver := gtk.NewLabel(state)
		ver.AddCSSClass("goforge-value")
		ver.AddCSSClass("dim-label")
		row := gtk.NewBox(gtk.OrientationHorizontal, 6)
		row.SetTooltipText(st.Purpose)
		row.Append(newIcon(icon, 15, tint))
		row.Append(name)
		row.Append(ver)
		t.tools.Append(row)
	}
}
