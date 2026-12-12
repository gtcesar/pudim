package ui

import (
	"fmt"
	"os"
	"runtime"
	"strings"

	"github.com/diamondburned/gotk4/pkg/gdk/v4"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"

	"github.com/gtcesar/pudim/internal/product"
	"github.com/gtcesar/pudim/internal/ui/vte"
)

// terminalTab is the Terminal tab, whichever of its two forms this build
// and this machine allow: the real terminal (VTE) or the command console.
type terminalTab interface {
	root() gtk.Widgetter
	// focus is called when the tab is shown.
	focus()
	// retheme follows the editor's light or dark scheme.
	retheme(dark bool)
	shutdown()
}

// newTerminalTab prefers the real terminal. PUDIM_TERMINAL=plain asks
// for the console, for the day VTE misbehaves on someone's machine.
func newTerminalTab(w *window) terminalTab {
	if vte.Available && product.Getenv("TERMINAL") != "plain" {
		if t, err := newVTermPanel(w); err == nil {
			return t
		}
	}
	return newTermPanel(w)
}

// vtermPanel is the Terminal tab as a real terminal: the user's shell in
// a pseudo-terminal, so interactive and full-screen programs work.
//
// It is GUI-only on purpose: nothing here is reachable from the MCP
// server, which never offers arbitrary command execution.
type vtermPanel struct {
	w      *window
	widget *gtk.Box
	term   *vte.Terminal
	// started is set once the first shell was asked for: the shell starts
	// when the tab is first shown, not with every window.
	started bool
	closed  bool
	// lastStatus is the exit code of the last shell that ended, -1 before.
	lastStatus int
}

// Colours: foreground, background and the 16-colour palette.
var (
	vtermDark = []string{"#d4d7dd", "#1e1f22",
		"#1e1f22", "#e06c75", "#98c379", "#e5c07b", "#61afef", "#c678dd", "#56b6c2", "#abb2bf",
		"#5c6370", "#ef7a85", "#a9d68a", "#f0cf8f", "#74bdf7", "#d48ae8", "#66c7d3", "#ffffff"}
	vtermLight = []string{"#24292f", "#ffffff",
		"#24292f", "#cf222e", "#116329", "#7d4e00", "#0969da", "#8250df", "#1b7c83", "#6e7781",
		"#57606a", "#a40e26", "#1a7f37", "#633c01", "#218bff", "#a475f9", "#3192aa", "#8c959f"}
)

const vtermScrollback = 10000

func newVTermPanel(w *window) (*vtermPanel, error) {
	term, err := vte.New("Monospace 12", vtermScrollback)
	if err != nil {
		return nil, err
	}
	t := &vtermPanel{w: w, term: term, lastStatus: -1}
	view := gtk.BaseWidget(term.Widget)
	view.SetHExpand(true)
	view.SetVExpand(true)
	scroll := gtk.NewScrolledWindow()
	scroll.SetPolicy(gtk.PolicyNever, gtk.PolicyAutomatic)
	scroll.SetHExpand(true)
	scroll.SetChild(term.Widget)

	term.OnSpawn = func(err error) {
		if err != nil && !t.closed {
			term.Print("\r\nCould not start the shell: " + err.Error() + "\r\n")
		}
	}
	term.OnExit = func(status int) {
		if t.closed {
			return
		}
		// A wait status: the exit code is the second byte, a signal the
		// low seven bits.
		t.lastStatus = (status >> 8) & 0xff
		why := fmt.Sprintf("exit status %d", t.lastStatus)
		if sig := status & 0x7f; sig != 0 {
			why = fmt.Sprintf("signal %d", sig)
		}
		term.Print("\r\n\x1b[2m[The shell ended: " + why + ". Press Enter to start a new one.]\x1b[0m\r\n")
		// The shell may have changed files.
		w.syncWithDisk()
	}

	// Copy and paste: a terminal has no bindings of its own, and Ctrl+C
	// must stay the interrupt. Enter restarts a shell that ended.
	keys := gtk.NewEventControllerKey()
	keys.SetPropagationPhase(gtk.PhaseCapture)
	keys.ConnectKeyPressed(func(keyval, _ uint, state gdk.ModifierType) bool {
		cmd := state&gdk.MetaMask != 0 ||
			state&(gdk.ControlMask|gdk.ShiftMask) == gdk.ControlMask|gdk.ShiftMask
		switch {
		case cmd && (keyval == gdk.KEY_c || keyval == gdk.KEY_C):
			if term.HasSelection() {
				term.Copy()
			}
			return true
		case cmd && (keyval == gdk.KEY_v || keyval == gdk.KEY_V):
			term.Paste()
			return true
		case !term.Running() && t.started && (keyval == gdk.KEY_Return || keyval == gdk.KEY_KP_Enter):
			t.start()
			return true
		}
		return false
	})
	view.AddController(keys)

	// While the terminal has the keyboard, Ctrl+R, Ctrl+D and the like
	// belong to the shell, not to the window. Leaving it is also the
	// moment to look at what its commands changed on disk.
	focus := gtk.NewEventControllerFocus()
	focus.ConnectEnter(func() { w.setTerminalKeys(true) })
	focus.ConnectLeave(func() {
		w.setTerminalKeys(false)
		if !t.closed && !w.closing {
			w.syncWithDisk()
		}
	})
	view.AddController(focus)

	bar := gtk.NewBox(gtk.OrientationVertical, 2)
	bar.SetMarginTop(4)
	bar.SetMarginStart(2)
	bar.SetMarginEnd(2)
	for _, b := range []*gtk.Button{
		iconButton("refresh-cw", "Start a new shell (ends the current one)", t.restart),
		iconButton("eraser", "Clear the screen and the scrollback", func() {
			term.Reset()
			if term.Running() {
				// Ctrl+L: have the shell draw its prompt again.
				term.Send("\x0c")
			}
			t.grab()
		}),
		iconButton("copy", copyHint(), func() { term.Copy(); t.grab() }),
	} {
		b.SetHasFrame(false)
		bar.Append(b)
	}

	t.widget = gtk.NewBox(gtk.OrientationHorizontal, 0)
	t.widget.Append(bar)
	t.widget.Append(gtk.NewSeparator(gtk.OrientationVertical))
	t.widget.Append(scroll)
	return t, nil
}

func (t *vtermPanel) root() gtk.Widgetter { return t.widget }

func (t *vtermPanel) grab() { gtk.BaseWidget(t.term.Widget).GrabFocus() }

func (t *vtermPanel) focus() {
	if !t.started {
		t.start()
	}
	t.grab()
}

func (t *vtermPanel) retheme(dark bool) {
	if dark {
		t.term.SetColours(vtermDark)
	} else {
		t.term.SetColours(vtermLight)
	}
}

// start runs the user's shell in the project folder.
func (t *vtermPanel) start() {
	t.started = true
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/sh"
	}
	argv := []string{shell}
	if runtime.GOOS == "darwin" {
		// A login shell, as Terminal.app starts: an app opened from the
		// Finder has almost no PATH until the shell's profile runs.
		argv = append(argv, "-l")
	}
	env := make([]string, 0, len(os.Environ())+2)
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "TERM=") && !strings.HasPrefix(kv, "COLORTERM=") {
			env = append(env, kv)
		}
	}
	env = append(env, "TERM=xterm-256color", "COLORTERM=truecolor")
	t.term.Spawn(t.w.root, argv, env)
}

// restart replaces the shell. The old one is hung up first; its exit
// message is skipped, since the user asked for this.
func (t *vtermPanel) restart() {
	if t.term.Running() {
		onExit := t.term.OnExit
		t.term.OnExit = func(int) {
			t.term.OnExit = onExit
			t.term.Reset()
			t.start()
		}
		t.term.Kill()
	} else {
		t.term.Reset()
		t.start()
	}
	t.grab()
}

func (t *vtermPanel) shutdown() {
	t.closed = true
	t.w.setTerminalKeys(false)
	t.term.Kill()
}

// copyHint names the keys that copy from the terminal. Off a Mac there
// is one: Ctrl+C is the shell's, to interrupt.
func copyHint() string {
	if runtime.GOOS == "darwin" {
		return "Copy the selection (⌘C, or Ctrl+Shift+C)"
	}
	return "Copy the selection (Ctrl+Shift+C)"
}
