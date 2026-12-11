package ui

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/diamondburned/gotk4/pkg/gdk/v4"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"

	"github.com/gtcesar/pudim/internal/process"
)

// termPanel is the Terminal tab: a command line that runs in the project
// folder and shows what the command prints.
//
// This is the fallback form of the tab, used when the build has no VTE
// (see vterm.go for the real terminal).
//
// Known limitation, stated in the tab itself: it is not a terminal
// emulator. Commands get no TTY and no keyboard input, so full-screen and
// interactive programs (vim, top, a REPL, anything that asks a question)
// do not work here.
type termPanel struct {
	w        *window
	widget   *gtk.Box
	view     *gtk.TextView
	buf      *gtk.TextBuffer
	entry    *gtk.Entry
	prompt   *gtk.Label
	stop     *gtk.Button
	stopIcon *gtk.Image

	cwd     string
	history []string
	at      int // position in history while browsing with the arrows
	cancel  context.CancelFunc

	mu      sync.Mutex
	pending []termLine
	queued  bool
}

type termLine struct{ text, tag string }

// ansi matches the colour and cursor sequences programs print for real
// terminals, which this view cannot interpret.
var ansi = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\a]*\a`)

// termMaxChars bounds the scrollback.
const termMaxChars = 400_000

func newTermPanel(w *window) *termPanel {
	t := &termPanel{w: w, cwd: w.root}
	t.view = gtk.NewTextView()
	t.view.SetEditable(false)
	t.view.SetCursorVisible(false)
	t.view.SetMonospace(true)
	t.view.SetLeftMargin(10)
	t.view.SetTopMargin(6)
	t.buf = t.view.Buffer()
	for name, colour := range map[string]string{"cmd": "#58a6ff", "err": "#e06c75", "info": "#7f848e"} {
		tag := gtk.NewTextTag(name)
		tag.SetObjectProperty("foreground", colour)
		t.buf.TagTable().Add(tag)
	}
	scroll := gtk.NewScrolledWindow()
	scroll.SetVExpand(true)
	scroll.SetChild(t.view)

	t.prompt = gtk.NewLabel("")
	t.prompt.AddCSSClass("pudim-value")
	t.entry = gtk.NewEntry()
	t.entry.SetHExpand(true)
	t.entry.SetPlaceholderText("Type a command and press Enter")
	t.entry.AddCSSClass("monospace")
	t.entry.ConnectActivate(t.submit)
	keys := gtk.NewEventControllerKey()
	keys.ConnectKeyPressed(func(keyval, _ uint, _ gdk.ModifierType) bool {
		switch keyval {
		case gdk.KEY_Up:
			t.browse(-1)
			return true
		case gdk.KEY_Down:
			t.browse(1)
			return true
		}
		return false
	})
	t.entry.AddController(keys)
	// Red while a command runs, so the square reads as Stop and not as
	// an empty checkbox.
	t.stopIcon = newIcon("square", 16, "")
	t.stop = gtk.NewButton()
	t.stop.SetChild(t.stopIcon)
	t.stop.SetTooltipText("Stop the running command")
	t.stop.ConnectClicked(func() {
		if t.cancel != nil {
			t.cancel()
		}
	})
	t.stop.SetSensitive(false)
	clear := iconButton("eraser", "Clear the output", func() { t.buf.SetText("") })

	line := gtk.NewBox(gtk.OrientationHorizontal, 8)
	line.SetMarginStart(10)
	line.SetMarginEnd(8)
	line.SetMarginTop(4)
	line.SetMarginBottom(4)
	line.Append(t.prompt)
	line.Append(t.entry)
	line.Append(t.stop)
	line.Append(clear)

	t.widget = gtk.NewBox(gtk.OrientationVertical, 0)
	t.widget.Append(scroll)
	t.widget.Append(gtk.NewSeparator(gtk.OrientationHorizontal))
	t.widget.Append(line)
	t.showPrompt()
	t.print("Commands run in the project folder with your shell. No interactive programs: there is no TTY here.\n", "info")
	return t
}

func (t *termPanel) showPrompt() {
	where := "."
	if rel, err := filepath.Rel(t.w.root, t.cwd); err == nil && rel != "." {
		where = rel
	} else if err != nil {
		where = t.cwd
	}
	t.prompt.SetText(filepath.Base(t.w.root) + ":" + where + " $")
}

// browse moves through earlier commands.
func (t *termPanel) browse(step int) {
	if len(t.history) == 0 {
		return
	}
	t.at = max(0, min(len(t.history), t.at+step))
	text := ""
	if t.at < len(t.history) {
		text = t.history[t.at]
	}
	t.entry.SetText(text)
	t.entry.SetPosition(-1)
}

func (t *termPanel) print(text, tag string) {
	start := t.buf.CharCount()
	t.buf.Insert(t.buf.EndIter(), text)
	if tag != "" {
		t.buf.ApplyTagByName(tag, t.buf.IterAtOffset(start), t.buf.EndIter())
	}
	if t.buf.CharCount() > termMaxChars {
		t.buf.Delete(t.buf.StartIter(), t.buf.IterAtOffset(t.buf.CharCount()-termMaxChars*3/4))
	}
	t.view.ScrollToMark(t.buf.CreateMark("", t.buf.EndIter(), false), 0, false, 0, 1)
}

// submit runs what is in the entry. cd and clear are handled here: a
// directory change inside a child shell would be gone when it exits.
func (t *termPanel) submit() {
	cmd := strings.TrimSpace(t.entry.Text())
	if cmd == "" || t.cancel != nil {
		return
	}
	t.entry.SetText("")
	if len(t.history) == 0 || t.history[len(t.history)-1] != cmd {
		t.history = append(t.history, cmd)
	}
	t.at = len(t.history)
	t.print(t.prompt.Text()+" "+cmd+"\n", "cmd")

	switch fields := strings.Fields(cmd); {
	case cmd == "clear":
		t.buf.SetText("")
		return
	case fields[0] == "cd" && len(fields) <= 2:
		dir := t.w.root
		if len(fields) == 2 {
			dir = fields[1]
			if strings.HasPrefix(dir, "~") {
				if home, err := os.UserHomeDir(); err == nil {
					dir = home + dir[1:]
				}
			}
			if !filepath.IsAbs(dir) {
				dir = filepath.Join(t.cwd, dir)
			}
		}
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			t.print("cd: no such directory: "+dir+"\n", "err")
			return
		}
		t.cwd = filepath.Clean(dir)
		t.showPrompt()
		return
	}
	t.run(cmd)
}

// run starts cmd in the user's shell. It goes through internal/process,
// so stopping it stops everything it started.
func (t *termPanel) run(cmd string) {
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/sh"
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.cancel = cancel
	t.stop.SetSensitive(true)
	setIcon(t.stopIcon, "square", "red")
	spec := process.Spec{Name: shell, Args: []string{"-c", cmd}, Dir: t.cwd,
		Env: append(os.Environ(), "TERM=dumb", "NO_COLOR=1")}
	go func() {
		res, err := process.Run(ctx, spec, func(l process.Line) {
			tag := ""
			if l.Stream == process.Stderr {
				tag = "err"
			}
			t.queue(termLine{ansi.ReplaceAllString(l.Text, "") + "\n", tag})
		})
		stopped := ctx.Err() != nil
		cancel()
		glib.IdleAdd(func() {
			t.flush()
			switch {
			case stopped:
				t.print("stopped\n", "info")
			case err != nil:
				t.print(err.Error()+"\n", "err")
			case res.ExitCode != 0:
				t.print("exit status "+strconv.Itoa(res.ExitCode)+"\n", "info")
			}
			t.cancel = nil
			t.stop.SetSensitive(false)
			setIcon(t.stopIcon, "square", "")
			// Commands often change files: show the editor the result.
			t.w.syncWithDisk()
		})
	}()
}

// queue collects output arriving on the command's goroutines; one idle
// callback then writes a whole burst, instead of one per line.
func (t *termPanel) queue(l termLine) {
	t.mu.Lock()
	t.pending = append(t.pending, l)
	schedule := !t.queued
	t.queued = true
	t.mu.Unlock()
	if schedule {
		glib.IdleAdd(t.flush)
	}
}

func (t *termPanel) flush() {
	t.mu.Lock()
	lines := t.pending
	t.pending, t.queued = nil, false
	t.mu.Unlock()
	for _, l := range lines {
		t.print(l.text, l.tag)
	}
}

func (t *termPanel) root() gtk.Widgetter { return t.widget }
func (t *termPanel) focus()              { t.entry.GrabFocus() }
func (t *termPanel) retheme(bool)        {}

// shutdown stops a command still running when the window closes.
func (t *termPanel) shutdown() {
	if t.cancel != nil {
		t.cancel()
	}
}
