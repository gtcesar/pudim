package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
	"github.com/diamondburned/gotk4/pkg/pango"

	"github.com/gtcesar/pudim/internal/process"
	"github.com/gtcesar/pudim/internal/runconfig"
	"github.com/gtcesar/pudim/internal/runner"
)

// maxOutputLines bounds the output view so a chatty program cannot grow the
// IDE's memory without limit; the oldest lines are dropped.
const maxOutputLines = 10000

// mcpPage is the position of the MCP tab in the bottom notebook.
const mcpPage = 2

// runPanel is the toolbar's Run/Stop/Build controls together with the bottom
// panel showing output and problems. The work itself is internal/runner's.
type runPanel struct {
	// targetLabel is the word before the dropdown; a narrow window
	// does without it.
	targetLabel *gtk.Label
	w           *window

	toolbar   *gtk.Box
	statusBar *gtk.Box
	pkgDrop   *gtk.DropDown
	pkgs      []string
	configs   []runconfig.Config
	entries   []runEntry
	runBtn    *gtk.Button
	stopBtn   *gtk.Button
	buildBtn  *gtk.Button
	status    *gtk.Label
	notice    *gtk.Label

	bottom      *gtk.Notebook
	outView     *gtk.TextView
	outBuf      *gtk.TextBuffer
	problemList *gtk.ListBox
	problems    []problem
	problemTab  *gtk.Label
	mcp         *mcpPanel
	tests       *testPanel

	// cancel and done are set while a build or run is in progress.
	cancel context.CancelFunc
	done   chan struct{}

	// Output arrives on runner goroutines and is drained on the main thread
	// in batches: one idle callback per burst rather than one per line.
	mu          sync.Mutex
	pending     []runner.Output
	flushQueued bool
}

func newRunPanel(w *window) *runPanel {
	p := &runPanel{w: w}

	p.pkgDrop = gtk.NewDropDownFromStrings(nil)
	p.pkgDrop.SetTooltipText("What to run: a saved configuration or a main package")
	p.runBtn = textButton("play", "green", "Run", shortcut("Run the program (⌘R)"), func() { p.start(true) })
	p.stopBtn = iconButton("square", "Stop the running program", p.stop)
	p.buildBtn = textButton("hammer", "", "Build", shortcut("Build without running (⌘B)"), func() { p.start(false) })
	p.status = gtk.NewLabel("Looking for main packages…")
	p.status.SetXAlign(0)
	p.status.SetHExpand(true)
	p.status.AddCSSClass("dim-label")

	// toolbar holds the run controls and goes in the window's header;
	// statusBar, along the bottom edge, says what the last run did.
	p.toolbar = gtk.NewBox(gtk.OrientationHorizontal, 6)
	p.statusBar = gtk.NewBox(gtk.OrientationHorizontal, 10)
	p.statusBar.AddCSSClass("pudim-status")
	// The project's name is also in the header's project menu: say that
	// this one chooses what Run starts.
	target := gtk.NewLabel("Target")
	target.AddCSSClass("dim-label")
	target.SetMarginStart(4)
	p.toolbar.Append(target)
	p.targetLabel = target
	p.toolbar.Append(p.pkgDrop)
	p.toolbar.Append(iconButton("sliders-horizontal", "Edit run configuration: arguments, environment, working directory", p.editConfig))
	p.toolbar.Append(p.runBtn)
	p.toolbar.Append(w.dbg.debugBtn)
	p.toolbar.Append(p.stopBtn)
	p.toolbar.Append(p.buildBtn)
	p.statusBar.Append(p.status)
	p.notice = gtk.NewLabel("")
	p.notice.AddCSSClass("warning")
	p.notice.SetEllipsize(pango.EllipsizeEnd)
	p.notice.SetSelectable(true)
	p.notice.SetVisible(false)
	p.statusBar.Append(p.notice)

	p.outView = gtk.NewTextView()
	p.outView.SetEditable(false)
	p.outView.SetCursorVisible(false)
	p.outView.SetMonospace(true)
	p.outView.SetLeftMargin(8)
	p.outView.SetTopMargin(4)
	p.outBuf = p.outView.Buffer()
	for name, colour := range map[string]string{"stderr": "#e06c75", "build": "#d19a66", "info": "#7f848e"} {
		tag := gtk.NewTextTag(name)
		tag.SetObjectProperty("foreground", colour)
		p.outBuf.TagTable().Add(tag)
	}
	outScroll := gtk.NewScrolledWindow()
	outScroll.SetChild(p.outView)

	p.problemList = gtk.NewListBox()
	p.problemList.SetSelectionMode(gtk.SelectionSingle)
	p.problemList.ConnectRowActivated(func(row *gtk.ListBoxRow) {
		if i := row.Index(); i >= 0 && i < len(p.problems) {
			pr := p.problems[i]
			w.openFileAt(pr.File, pr.Line, pr.Column, pr.ColumnUTF16)
		}
	})
	problemScroll := gtk.NewScrolledWindow()
	problemScroll.SetChild(p.problemList)

	p.bottom = gtk.NewNotebook()
	// More tabs than a narrow window is wide: they scroll rather than
	// keep the window from getting narrower.
	p.bottom.SetScrollable(true)
	p.bottom.SetShowBorder(false)
	p.bottom.AppendPage(outScroll, tabLabel("terminal", gtk.NewLabel("Output")))
	p.problemTab = gtk.NewLabel("Problems")
	p.bottom.AppendPage(problemScroll, tabLabel("triangle-alert", p.problemTab))
	p.mcp = newMCPPanel(w)
	p.bottom.AppendPage(p.mcp.widget, tabLabel("plug", gtk.NewLabel("MCP")))
	p.tests = newTestPanel(p)
	p.bottom.AppendPage(p.tests.widget, tabLabel("flask-conical", p.tests.tab))
	p.toolbar.InsertChildAfter(p.tests.button, p.buildBtn)
	p.toolbar.InsertChildAfter(p.tests.more, p.tests.button)
	p.bottom.ConnectSwitchPage(func(_ gtk.Widgetter, page uint) {
		if page == mcpPage {
			p.mcp.reload()
		}
	})

	p.setRunning(false)
	p.runBtn.SetSensitive(false)
	p.buildBtn.SetSensitive(false)
	p.loadPackages()
	return p
}

// loadPackages finds the project's main packages off the main thread.
func (p *runPanel) loadPackages() {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		pkgs, err := runner.MainPackages(ctx, p.w.root)
		glib.IdleAdd(func() {
			p.pkgs = pkgs
			p.loadConfigs()
			switch {
			case err != nil:
				p.status.SetText("Not a Go project")
			case len(pkgs) == 0:
				p.status.SetText("No main package to run")
				p.buildBtn.SetSensitive(p.cancel == nil)
			default:
				p.status.SetText("Ready")
				p.setRunning(p.cancel != nil)
			}
		})
	}()
}

// setNotice shows a standing warning at the right of the toolbar, for
// conditions the user should know about that are not tied to one action.
func (p *runPanel) setNotice(text string) {
	p.notice.SetText(text)
	p.notice.SetTooltipText(text)
	p.notice.SetVisible(text != "")
}

func (p *runPanel) running() bool { return p.cancel != nil }

func (p *runPanel) setRunning(running bool) {
	p.runBtn.SetSensitive(!running && len(p.entries) > 0)
	p.buildBtn.SetSensitive(!running)
	if p.tests != nil {
		p.tests.button.SetSensitive(!running)
		p.tests.more.SetSensitive(!running)
	}
	p.stopBtn.SetSensitive(running)
	p.pkgDrop.SetSensitive(!running)
}

// selectedPackage is the package of the dropdown's choice; "./..." when the
// project has no main package, which is still buildable.
func (p *runPanel) selectedPackage() string {
	if e, ok := p.selectedEntry(); ok {
		return e.pkg
	}
	return "./..."
}

// start builds, and if run is set also runs, the selected package. Modified
// documents are saved first: what runs must be what is on screen.
func (p *runPanel) start(run bool) {
	if p.running() || (run && len(p.entries) == 0) {
		return
	}
	if !p.w.savedOr(func() { p.start(run) }) {
		return
	}

	cfg := runner.Config{Dir: p.w.root, Package: p.selectedPackage()}
	var unset []string
	if e, ok := p.selectedEntry(); ok && e.config != nil && run {
		var err error
		if cfg, err = e.config.Runner(p.w.root); err != nil {
			p.status.SetText(err.Error())
			return
		}
		unset = e.config.Unset()
	}
	p.clear()
	if len(unset) > 0 {
		p.appendLine("No value on this computer for: "+strings.Join(unset, ", ")+" (set them with the gear button)", "info")
	}
	p.bottom.SetCurrentPage(0)
	p.status.SetText("Building " + cfg.Package + "…")

	ctx, cancel := context.WithCancel(context.Background())
	p.cancel = cancel
	done := make(chan struct{})
	p.done = done
	p.setRunning(true)

	go func() {
		defer close(done)
		var res runner.Result
		var err error
		if run {
			res, err = runner.Run(ctx, cfg, p.enqueue, func() {
				glib.IdleAdd(func() { p.status.SetText("Running " + cfg.Package) })
			})
		} else {
			res, err = runner.Build(ctx, cfg, "", p.enqueue)
		}
		glib.IdleAdd(func() { p.finish(run, res, err) })
	}()
}

// runJob runs a one-off command, such as go get, with its output in the
// Output tab and Stop available, the same as a build. after, if not nil,
// runs on the main thread when the command has ended, however it ended. It
// reports false, and does nothing, when something is already running.
func (p *runPanel) runJob(label string, job func(context.Context, func(process.Line)) (process.Result, error), after func()) bool {
	if p.running() {
		p.status.SetText("Busy: wait for the current command or stop it")
		return false
	}
	p.clear()
	p.bottom.SetCurrentPage(0)
	p.status.SetText(label + "…")

	ctx, cancel := context.WithCancel(context.Background())
	p.cancel = cancel
	done := make(chan struct{})
	p.done = done
	p.setRunning(true)

	go func() {
		defer close(done)
		// The go command reports progress on stderr; show it as tool
		// output, not as an error stream.
		res, err := job(ctx, func(l process.Line) {
			p.enqueue(runner.Output{Stage: runner.StageBuild, Line: l})
		})
		glib.IdleAdd(func() {
			p.flush()
			p.cancel = nil
			p.done = nil
			p.setRunning(false)

			var msg string
			switch {
			case errors.Is(err, context.Canceled):
				msg = "Stopped"
			case err != nil:
				msg = "Failed: " + err.Error()
			case res.ExitCode != 0:
				msg = fmt.Sprintf("%s failed (exit code %d)", label, res.ExitCode)
			default:
				msg = label + " done"
			}
			p.status.SetText(msg)
			p.appendLine(msg, "info")
			p.trimAndScroll()
			if selfTesting {
				fmt.Fprintf(os.Stdout, "selftest: job finished: %s\n", msg)
			}
			if after != nil {
				after()
			}
		})
	}()
	return true
}

// stop cancels the build or run in progress. The buttons change when the
// process has actually gone, in finish.
func (p *runPanel) stop() {
	if p.cancel != nil {
		p.status.SetText("Stopping…")
		p.cancel()
	}
}

// shutdown stops anything still running and waits for it to be gone, so
// quitting the IDE never leaves the user's program behind.
func (p *runPanel) shutdown() {
	if p.cancel == nil {
		return
	}
	p.cancel()
	select {
	case <-p.done:
	case <-time.After(5 * time.Second):
	}
}

// enqueue is called from runner goroutines.
func (p *runPanel) enqueue(o runner.Output) {
	p.mu.Lock()
	p.pending = append(p.pending, o)
	queue := !p.flushQueued
	p.flushQueued = true
	p.mu.Unlock()
	if queue {
		glib.IdleAdd(p.flush)
	}
}

// flush moves pending output into the view. Main thread only.
func (p *runPanel) flush() {
	p.mu.Lock()
	batch := p.pending
	p.pending = nil
	p.flushQueued = false
	p.mu.Unlock()

	for _, o := range batch {
		tag := ""
		switch {
		case o.Stage == runner.StageBuild:
			tag = "build"
		case o.Stream == process.Stderr:
			tag = "stderr"
		}
		p.appendLine(o.Text, tag)
	}
	if len(batch) > 0 {
		p.trimAndScroll()
	}
}

func (p *runPanel) appendLine(text, tag string) {
	from := p.outBuf.CharCount()
	p.outBuf.Insert(p.outBuf.EndIter(), text+"\n")
	if tag != "" {
		p.outBuf.ApplyTagByName(tag, p.outBuf.IterAtOffset(from), p.outBuf.EndIter())
	}
}

func (p *runPanel) trimAndScroll() {
	if extra := p.outBuf.LineCount() - maxOutputLines; extra > 0 {
		if cut, ok := p.outBuf.IterAtLine(extra); ok {
			p.outBuf.Delete(p.outBuf.StartIter(), cut)
		}
	}
	mark := p.outBuf.CreateMark("", p.outBuf.EndIter(), false)
	p.outView.ScrollToMark(mark, 0, false, 0, 0)
	p.outBuf.DeleteMark(mark)
}

func (p *runPanel) clear() {
	p.outBuf.SetText("")
}

// showProblems replaces the rows of the Problems list.
func (p *runPanel) showProblems(problems []problem) {
	p.problems = problems
	p.problemList.RemoveAll()
	for _, pr := range problems {
		rel, err := filepath.Rel(p.w.root, pr.File)
		if err != nil {
			rel = pr.File
		}
		icon, tint := "circle-x", "red"
		if pr.Warning {
			icon, tint = "triangle-alert", "amber"
		}
		row := gtk.NewBox(gtk.OrientationHorizontal, 8)
		row.SetMarginStart(8)
		row.SetMarginTop(3)
		row.SetMarginBottom(3)
		row.Append(newIcon(icon, 15, tint))
		label := gtk.NewLabel(fmt.Sprintf("%s:%d  %s", rel, pr.Line, pr.Message))
		label.SetXAlign(0)
		label.SetEllipsize(pango.EllipsizeEnd)
		row.Append(label)
		p.problemList.Append(row)
	}
	if len(problems) == 0 {
		p.problemTab.SetText("Problems")
	} else {
		p.problemTab.SetText(fmt.Sprintf("Problems (%d)", len(problems)))
	}
}

// finish runs on the main thread when the build or run has ended.
func (p *runPanel) finish(run bool, res runner.Result, err error) {
	p.flush()
	p.cancel = nil
	p.done = nil
	p.setRunning(false)

	took := res.Duration.Round(10 * time.Millisecond)
	var msg string
	switch {
	case errors.Is(err, context.Canceled):
		msg = "Stopped"
	case err != nil:
		msg = "Failed: " + err.Error()
	case res.BuildFailed:
		msg = fmt.Sprintf("Build failed — %d problem(s)", len(res.Problems))
	case !run:
		msg = fmt.Sprintf("Build succeeded in %s", took)
	default:
		msg = fmt.Sprintf("Exited with code %d after %s", res.ExitCode, took)
	}
	p.status.SetText(msg)
	p.appendLine(msg, "info")
	p.trimAndScroll()

	// A build that was stopped says nothing about the code.
	if !errors.Is(err, context.Canceled) {
		p.w.problems.setBuild(res.Problems)
		p.showProblems(p.w.problems.list())
	}
	if res.BuildFailed && len(res.Problems) > 0 {
		p.bottom.SetCurrentPage(1)
	}
	if selfTesting {
		fmt.Fprintf(os.Stdout, "selftest: run finished: %s\n", msg)
	}
}

// outputText is the whole output view, for the self-test.
func (p *runPanel) outputText() string {
	return p.outBuf.Text(p.outBuf.StartIter(), p.outBuf.EndIter(), true)
}
