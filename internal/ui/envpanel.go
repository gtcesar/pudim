package ui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
	"github.com/diamondburned/gotk4/pkg/pango"

	"github.com/gtcesar/pudim/internal/toolchain"
)

// envPage is the position of the Environment tab in the bottom notebook.
const envPage = 6

// termPage is the position of the Terminal tab.
const termPage = 7

// envPanel shows which Go is in use and which of the tools the IDE relies
// on are installed, and installs them on request. internal/toolchain does
// the work. Nothing is installed without the user confirming it.
type envPanel struct {
	w      *window
	widget *gtk.Box
	goInfo *gtk.Label
	status *gtk.Label
	grid   *gtk.Grid
	env    toolchain.Env
	tools  []toolchain.Status
	// loaded once the tab has been shown; busy while reading or installing.
	loaded bool
	busy   bool
}

func newEnvPanel(w *window) *envPanel {
	p := &envPanel{w: w}
	// One line above the table: how many tools are missing, where they
	// are installed, and a way to look again.
	p.status = gtk.NewLabel("")
	p.status.SetXAlign(0)
	p.status.AddCSSClass("pudim-section")
	p.goInfo = gtk.NewLabel("")
	p.goInfo.SetXAlign(0)
	p.goInfo.SetSelectable(true)
	p.goInfo.SetEllipsize(pango.EllipsizeMiddle)
	p.goInfo.SetHExpand(true)
	p.goInfo.AddCSSClass("dim-label")
	top := gtk.NewBox(gtk.OrientationHorizontal, 14)
	top.Append(p.status)
	top.Append(p.goInfo)
	top.Append(iconButton("refresh-cw", "Check again", p.load))

	p.grid = gtk.NewGrid()
	p.grid.SetColumnSpacing(22)
	p.grid.SetRowSpacing(8)
	scroll := gtk.NewScrolledWindow()
	scroll.SetVExpand(true)
	scroll.SetChild(p.grid)

	p.widget = gtk.NewBox(gtk.OrientationVertical, 6)
	p.widget.SetMarginTop(6)
	p.widget.SetMarginStart(12)
	p.widget.SetMarginEnd(12)
	p.widget.Append(top)
	p.widget.Append(scroll)
	return p
}

// shown is called when the tab becomes visible.
func (p *envPanel) shown() {
	if !p.loaded {
		p.loaded = true
		p.load()
	}
}

func (p *envPanel) load() {
	if p.busy {
		return
	}
	p.busy = true
	p.status.SetText("Checking…")
	root := p.w.root
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		env, err := toolchain.Environment(ctx, root)
		tools := toolchain.Inspect(ctx)
		glib.IdleAdd(func() {
			p.busy = false
			p.show(env, err, tools)
		})
	}()
}

func (p *envPanel) show(env toolchain.Env, err error, tools []toolchain.Status) {
	p.env, p.tools = env, tools
	p.w.tools.update(env, err, tools)
	p.w.showGo(env, err)
	if err != nil {
		p.goInfo.SetText(strings.TrimPrefix(err.Error(), "toolchain: "))
	} else {
		p.goInfo.SetText(fmt.Sprintf("Tools are installed in %s", env.BinDir))
		p.goInfo.SetTooltipText("go command: " + env.Go + "\nGOPATH: " + env.GOPATH)
	}
	for c := p.grid.FirstChild(); c != nil; c = p.grid.FirstChild() {
		p.grid.Remove(c)
	}
	for col, title := range []string{"Tool", "Version", "Status", "Used for", ""} {
		head := gtk.NewLabel(title)
		head.SetXAlign(0)
		head.AddCSSClass("pudim-th")
		p.grid.Attach(head, col, 0, 1, 1)
	}
	// Go itself heads the table: every tool below needs it.
	goState := toolchain.Status{Tool: toolchain.Tool{Name: "go", Purpose: "the Go toolchain: build, test, modules"},
		Installed: err == nil, Version: env.Version, Path: env.Go}
	p.row(1, goState, false, false)
	missing := 0
	for i, st := range tools {
		if !st.Installed {
			missing++
		}
		p.row(i+2, st, true, err == nil)
	}
	switch {
	case err != nil:
		p.status.SetText("Go itself is needed before tools can be installed")
	case missing == 1:
		p.status.SetText("1 tool not installed")
	case missing == 0:
		p.status.SetText("All tools are installed")
	default:
		p.status.SetText(fmt.Sprintf("%d tools not installed", missing))
	}
	p.status.SetTooltipText("")
}

// row fills one line of the table. Every line has the same five cells,
// so names, versions and buttons line up whatever their text.
func (p *envPanel) row(n int, st toolchain.Status, action, canInstall bool) {
	cell := func(text string, classes ...string) *gtk.Label {
		l := gtk.NewLabel(text)
		l.SetXAlign(0)
		for _, c := range classes {
			l.AddCSSClass(c)
		}
		return l
	}
	version := st.Version
	if version == "" {
		version = "—"
	}
	icon, tint, state, label := "triangle-alert", "amber", "Not installed", "Install"
	if st.Installed {
		icon, tint, state, label = "circle-check", "green", "Installed", "Update"
	}
	status := gtk.NewBox(gtk.OrientationHorizontal, 6)
	status.Append(newIcon(icon, 15, tint))
	status.Append(cell(state))
	purpose := cell(st.Purpose, "dim-label")
	purpose.SetHExpand(true)
	purpose.SetEllipsize(pango.EllipsizeEnd)
	if st.Path != "" {
		purpose.SetTooltipText(st.Path)
	}
	p.grid.Attach(cell(st.Name, "pudim-td-name"), 0, n, 1, 1)
	p.grid.Attach(cell(version, "pudim-value"), 1, n, 1, 1)
	p.grid.Attach(status, 2, n, 1, 1)
	p.grid.Attach(purpose, 3, n, 1, 1)
	if action {
		btn := gtk.NewButtonWithLabel(label)
		btn.SetSizeRequest(84, -1)
		btn.SetVAlign(gtk.AlignCenter)
		btn.AddCSSClass("pudim-compact")
		btn.SetSensitive(canInstall)
		btn.SetTooltipText("go install " + st.Package + "@latest")
		btn.ConnectClicked(func() { p.request(st.Tool) })
		p.grid.Attach(btn, 4, n, 1, 1)
	}
}

// request asks before installing: it downloads code from the network and
// writes a program outside the project.
func (p *envPanel) request(t toolchain.Tool) {
	if p.busy {
		return
	}
	detail := fmt.Sprintf("This runs:\n\ngo install %s@latest\n\nIt downloads the latest version through your Go proxy settings, "+
		"compiles it and puts the program in %s, replacing a version already there. Nothing else on the system is changed.",
		t.Package, p.env.BinDir)
	choose(&p.w.win.Window, "Install "+t.Name+"?", detail, []string{"Cancel", "Install"}, func(choice int) {
		if choice == 1 {
			p.install(t)
		}
	})
}

// install runs go install for t. Only request and the self-test call it.
func (p *envPanel) install(t toolchain.Tool) {
	if p.busy {
		return
	}
	p.busy = true
	p.status.SetText("Installing " + t.Name + "…")
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		st, err := toolchain.Install(ctx, t, "", func(line string) {
			glib.IdleAdd(func() { p.status.SetText(t.Name + ": " + line) })
		})
		tools := toolchain.Inspect(ctx)
		glib.IdleAdd(func() {
			p.busy = false
			p.show(p.env, nil, tools)
			if err != nil {
				msg := strings.TrimPrefix(err.Error(), "toolchain: ")
				p.status.SetText(msg)
				p.status.SetTooltipText(msg)
				return
			}
			p.status.SetText(fmt.Sprintf("Installed %s %s", st.Name, st.Version))
			// Code intelligence was off for lack of gopls: turn it on now
			// rather than ask for a restart.
			if t.Name == "gopls" && p.w.client == nil {
				p.w.lspStarting = false
				p.w.run.setNotice("")
				p.w.startLSP()
			}
		})
	}()
}
