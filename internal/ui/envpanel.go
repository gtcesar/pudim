package ui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
	"github.com/diamondburned/gotk4/pkg/pango"

	"goforge/internal/toolchain"
)

// envPage is the position of the Environment tab in the bottom notebook.
const envPage = 6

// envPanel shows which Go is in use and which of the tools the IDE relies
// on are installed, and installs them on request. internal/toolchain does
// the work. Nothing is installed without the user confirming it.
type envPanel struct {
	w      *window
	widget *gtk.Box
	goInfo *gtk.Label
	status *gtk.Label
	list   *gtk.ListBox
	env    toolchain.Env
	tools  []toolchain.Status
	// loaded once the tab has been shown; busy while reading or installing.
	loaded bool
	busy   bool
}

func newEnvPanel(w *window) *envPanel {
	p := &envPanel{w: w}
	p.goInfo = gtk.NewLabel("")
	p.goInfo.SetXAlign(0)
	p.goInfo.SetSelectable(true)
	p.goInfo.SetEllipsize(pango.EllipsizeMiddle)
	p.goInfo.SetHExpand(true)
	top := gtk.NewBox(gtk.OrientationHorizontal, 6)
	top.Append(p.goInfo)
	top.Append(iconButton("refresh-cw", "Check again", p.load))

	p.status = gtk.NewLabel("")
	p.status.SetXAlign(0)
	p.status.SetEllipsize(pango.EllipsizeEnd)
	p.status.AddCSSClass("dim-label")

	p.list = gtk.NewListBox()
	p.list.SetSelectionMode(gtk.SelectionNone)
	scroll := gtk.NewScrolledWindow()
	scroll.SetVExpand(true)
	scroll.SetChild(p.list)

	p.widget = gtk.NewBox(gtk.OrientationVertical, 6)
	p.widget.SetMarginTop(6)
	p.widget.SetMarginStart(8)
	p.widget.SetMarginEnd(8)
	p.widget.Append(top)
	p.widget.Append(p.status)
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
	if err != nil {
		p.goInfo.SetText(strings.TrimPrefix(err.Error(), "toolchain: "))
	} else {
		p.goInfo.SetText(fmt.Sprintf("Go %s  ·  %s/%s  ·  %s", strings.TrimPrefix(env.Version, "go"), env.GOOS, env.GOARCH, env.GOROOT))
		p.goInfo.SetTooltipText("go command: " + env.Go + "\nGOPATH: " + env.GOPATH + "\nTools are installed in: " + env.BinDir)
	}
	p.list.RemoveAll()
	missing := 0
	for _, st := range tools {
		if !st.Installed {
			missing++
		}
		p.list.Append(p.row(st, err == nil))
	}
	switch {
	case err != nil:
		p.status.SetText("Go itself is needed before tools can be installed")
	case missing == 0:
		p.status.SetText("All tools are installed")
	default:
		p.status.SetText(fmt.Sprintf("%d tool(s) not installed", missing))
	}
	p.status.SetTooltipText("")
}

func (p *envPanel) row(st toolchain.Status, canInstall bool) gtk.Widgetter {
	name := gtk.NewLabel(st.Name)
	name.SetXAlign(0)
	name.SetWidthChars(12)
	name.AddCSSClass("heading")
	state, action := "not installed", "Install"
	if st.Installed {
		action = "Update"
		if state = st.Version; state == "" {
			state = "installed"
		}
	}
	version := gtk.NewLabel(state)
	version.SetXAlign(0)
	version.SetWidthChars(14)
	version.AddCSSClass("monospace")
	if !st.Installed {
		version.AddCSSClass("warning")
	}
	purpose := gtk.NewLabel(st.Purpose)
	purpose.SetXAlign(0)
	purpose.SetHExpand(true)
	purpose.SetEllipsize(pango.EllipsizeEnd)
	purpose.AddCSSClass("dim-label")
	if st.Path != "" {
		purpose.SetTooltipText(st.Path)
	}
	btn := gtk.NewButtonWithLabel(action)
	btn.SetSensitive(canInstall)
	btn.ConnectClicked(func() { p.request(st.Tool) })

	row := gtk.NewBox(gtk.OrientationHorizontal, 10)
	row.SetMarginTop(3)
	row.SetMarginBottom(3)
	row.Append(name)
	row.Append(version)
	row.Append(purpose)
	row.Append(btn)
	return row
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
