package ui

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	coreglib "github.com/diamondburned/gotk4/pkg/core/glib"
	"github.com/diamondburned/gotk4/pkg/gdk/v4"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
	"github.com/diamondburned/gotk4/pkg/pango"

	"github.com/gtcesar/pudim/internal/debug"
	"github.com/gtcesar/pudim/internal/process"
	"github.com/gtcesar/pudim/internal/runner"
)

// debugPage is the position of the Debug tab.
const debugPage = 8

// debugPanel is the debugger as the window shows it: breakpoints in the
// editors' margins, the controls, and the Debug tab with the call stack
// and the variables. The debugging itself is internal/debug.
//
// Known limitation: a breakpoint is a line number. Lines inserted or
// removed above it while editing do not move it.
type debugPanel struct {
	w      *window
	widget *gtk.Box

	// breaks maps an absolute file path to its 1-based lines.
	breaks map[string][]int
	// conds are the conditions some of those lines have.
	conds map[string]map[int]string

	session *debug.Session
	// sessionDone is closed when the session is over, for the run panel.
	sessionDone chan struct{}
	// gen numbers sessions, so an event from one that has ended is
	// recognised and dropped.
	gen    int
	paused bool
	// stopFile and stopLine are where the program is paused.
	stopFile string
	stopLine int

	debugBtn *gtk.Button
	steps    []*gtk.Button
	pauseBtn *gtk.Button
	state    *gtk.Label
	stack    *gtk.ListBox
	routines *gtk.ListBox
	vars     *gtk.ListBox
	expr     *gtk.Entry
	result   *gtk.Label

	frames []debug.Frame
	frame  int
	// goroutines are the program's at the last stop.
	goroutines []debug.Goroutine
	rows       []varRow
}

// varRow is one line of the variables list; children of an expanded
// variable follow it, one level deeper.
type varRow struct {
	v        debug.Variable
	depth    int
	expanded bool
}

func newDebugPanel(w *window) *debugPanel {
	g := &debugPanel{w: w, breaks: map[string][]int{}, conds: map[string]map[int]string{}}
	for rel, lines := range debug.LoadBreakpoints(w.root) {
		g.breaks[filepath.Join(w.root, filepath.FromSlash(rel))] = lines
	}
	for rel, lines := range debug.LoadConditions(w.root) {
		g.conds[filepath.Join(w.root, filepath.FromSlash(rel))] = lines
	}

	g.debugBtn = textButton("debug-bug", "", "Debug", "Debug the program: run it under Delve (F5)", g.start)
	step := func(icon, tip string, run func()) *gtk.Button {
		b := iconButton(icon, tip, run)
		b.SetSensitive(false)
		g.steps = append(g.steps, b)
		return b
	}
	bar := gtk.NewBox(gtk.OrientationHorizontal, 6)
	bar.SetMarginStart(8)
	bar.SetMarginEnd(8)
	bar.SetMarginTop(4)
	bar.SetMarginBottom(4)
	bar.Append(step("debug-continue", "Continue to the next breakpoint (F5)", g.resume))
	bar.Append(step("debug-over", "Step over: run this line (F10)", func() { g.step((*debug.Session).Next) }))
	bar.Append(step("debug-into", "Step into the call on this line (F11)", func() { g.step((*debug.Session).StepIn) }))
	bar.Append(step("debug-out", "Step out of this function (⇧F11)", func() { g.step((*debug.Session).StepOut) }))
	g.pauseBtn = iconButton("debug-pause", "Pause the running program", g.pause)
	g.pauseBtn.SetSensitive(false)
	bar.Append(g.pauseBtn)
	g.state = gtk.NewLabel("Not debugging. Click beside a line number to set a breakpoint (right-click for a condition), then press Debug.")
	g.state.SetXAlign(0)
	g.state.SetHExpand(true)
	g.state.SetEllipsize(pango.EllipsizeEnd)
	g.state.AddCSSClass("dim-label")
	g.state.SetMarginStart(8)
	bar.Append(g.state)

	g.stack = gtk.NewListBox()
	g.stack.AddCSSClass("pudim-list")
	g.stack.SetSelectionMode(gtk.SelectionSingle)
	g.stack.ConnectRowActivated(func(row *gtk.ListBoxRow) { g.showFrame(row.Index(), true) })
	g.routines = gtk.NewListBox()
	g.routines.AddCSSClass("pudim-list")
	g.routines.SetSelectionMode(gtk.SelectionSingle)
	g.routines.ConnectRowActivated(func(row *gtk.ListBoxRow) { g.showGoroutine(row.Index()) })
	g.vars = gtk.NewListBox()
	g.vars.AddCSSClass("pudim-list")
	g.vars.SetSelectionMode(gtk.SelectionNone)
	g.vars.ConnectRowActivated(func(row *gtk.ListBoxRow) { g.toggleVar(row.Index()) })

	column := func(title string, list *gtk.ListBox) *gtk.Box {
		head := gtk.NewLabel(title)
		head.SetXAlign(0)
		head.AddCSSClass("pudim-th")
		head.SetMarginStart(10)
		scroll := gtk.NewScrolledWindow()
		scroll.SetVExpand(true)
		scroll.SetChild(list)
		box := gtk.NewBox(gtk.OrientationVertical, 2)
		box.Append(head)
		box.Append(scroll)
		return box
	}
	right := column("Variables", g.vars)
	g.expr = gtk.NewEntry()
	g.expr.SetPlaceholderText("Expression to evaluate in this frame, then Enter")
	g.expr.AddCSSClass("monospace")
	g.expr.SetHExpand(true)
	g.expr.SetSensitive(false)
	g.expr.ConnectActivate(g.evaluate)
	g.result = gtk.NewLabel("")
	g.result.SetXAlign(0)
	g.result.SetSelectable(true)
	g.result.SetEllipsize(pango.EllipsizeEnd)
	g.result.AddCSSClass("pudim-value")
	evalRow := gtk.NewBox(gtk.OrientationHorizontal, 8)
	evalRow.SetMarginStart(8)
	evalRow.SetMarginEnd(8)
	evalRow.SetMarginBottom(4)
	evalRow.Append(g.expr)
	right.Append(evalRow)
	g.result.SetMarginStart(10)
	g.result.SetMarginBottom(4)
	right.Append(g.result)

	split := gtk.NewPaned(gtk.OrientationHorizontal)
	split.SetWideHandle(true)
	left := gtk.NewPaned(gtk.OrientationHorizontal)
	left.SetWideHandle(true)
	left.SetStartChild(column("Goroutines", g.routines))
	left.SetEndChild(column("Call stack", g.stack))
	left.SetPosition(260)
	split.SetStartChild(left)
	split.SetEndChild(right)
	split.SetPosition(600)
	split.SetVExpand(true)

	g.widget = gtk.NewBox(gtk.OrientationVertical, 0)
	g.widget.Append(bar)
	g.widget.Append(gtk.NewSeparator(gtk.OrientationHorizontal))
	g.widget.Append(split)
	return g
}

// ---- breakpoints in the margin

const (
	breakMarkup = `<span foreground="#e5484d">●</span>`
	// A breakpoint with a condition: it does not stop every time.
	condMarkup = `<span foreground="#e5484d">◆</span>`
	stopMarkup = `<span foreground="#FFCC00">➤</span>`
)

// enableBreakpoints gives a Go document the margin column where
// breakpoints are set with a click.
func (d *document) enableBreakpoints(w *window) {
	if filepath.Ext(d.path) != ".go" {
		return
	}
	r := newGutterText()
	if r == nil {
		return
	}
	d.breakColumn = r
	r.SetSizeRequest(16, -1)
	r.SetTooltipText("Click to set or remove a breakpoint. Right-click, or ⌥-click, to stop only when a condition is true")
	r.ConnectQueryData(func(_ *coreglib.Object, line uint) {
		g := w.dbg
		n := int(line) + 1
		switch {
		case g == nil:
			r.SetMarkup("")
		case g.stopFile == d.path && g.stopLine == n:
			r.SetMarkup(stopMarkup)
		case g.has(d.path, n) && g.conds[d.path][n] != "":
			r.SetMarkup(condMarkup)
		case g.has(d.path, n):
			r.SetMarkup(breakMarkup)
		default:
			r.SetMarkup("")
		}
	})
	r.ConnectQueryActivatable(func(*gtk.TextIter, *gdk.Rectangle) bool { return true })
	r.ConnectActivate(func(iter *gtk.TextIter, _ *gdk.Rectangle, button uint, state gdk.ModifierType, _ int) {
		if button == gdk.BUTTON_SECONDARY || state&gdk.AltMask != 0 {
			w.dbg.askCondition(d.path, iter.Line()+1)
			return
		}
		w.dbg.toggle(d.path, iter.Line()+1)
	})
	// Before the line numbers: the leftmost thing in the margin.
	d.view.Gutter(gtk.TextWindowLeft).Insert(r, -100)
	tag := gtk.NewTextTag("debug-line")
	tag.SetObjectProperty("paragraph-background", "rgba(255,204,0,0.22)")
	d.buf.TagTable().Add(tag)
}

func (g *debugPanel) has(path string, line int) bool {
	for _, l := range g.breaks[path] {
		if l == line {
			return true
		}
	}
	return false
}

// toggle sets or removes a breakpoint, remembers it, and tells a running
// session.
func (g *debugPanel) toggle(path string, line int) {
	g.breaks[path] = debug.Toggle(g.breaks[path], line)
	if len(g.breaks[path]) == 0 {
		delete(g.breaks, path)
	}
	if !g.has(path, line) {
		// The condition goes with its breakpoint.
		delete(g.conds[path], line)
	}
	g.changed(path)
}

// setCondition gives a line a condition, setting the breakpoint if it
// is not there; an empty one makes it stop every time again.
func (g *debugPanel) setCondition(path string, line int, cond string) {
	if !g.has(path, line) {
		g.breaks[path] = debug.Toggle(g.breaks[path], line)
	}
	if cond = strings.TrimSpace(cond); cond == "" {
		delete(g.conds[path], line)
	} else {
		if g.conds[path] == nil {
			g.conds[path] = map[int]string{}
		}
		g.conds[path][line] = cond
	}
	g.changed(path)
}

// askCondition asks when a line should stop the program.
func (g *debugPanel) askCondition(path string, line int) {
	win := &g.w.win.Window
	ask := func() {
		prompt(win, fmt.Sprintf("Stop at line %d only when this Go expression is true", line), g.conds[path][line], "Set",
			func(text string) { g.setCondition(path, line, text) })
	}
	if old := g.conds[path][line]; old != "" {
		choose(win, fmt.Sprintf("Line %d stops only when: %s", line, old), "", []string{"Cancel", "Always stop", "Change…"}, func(choice int) {
			switch choice {
			case 1:
				g.setCondition(path, line, "")
			case 2:
				ask()
			}
		})
		return
	}
	ask()
}

// changed repaints a file's margin, saves the breakpoints and tells a
// running session about that file's.
func (g *debugPanel) changed(path string) {
	g.redraw(path)
	saved := map[string][]int{}
	conds := map[string]map[int]string{}
	for file, lines := range g.breaks {
		// Files outside the project, such as a dependency's, are kept
		// for this session only.
		if rel, err := filepath.Rel(g.w.root, file); err == nil && filepath.IsLocal(rel) {
			saved[filepath.ToSlash(rel)] = lines
			conds[filepath.ToSlash(rel)] = g.conds[file]
		}
	}
	err := debug.SaveBreakpoints(g.w.root, saved)
	if err == nil {
		err = debug.SaveConditions(g.w.root, saved, conds)
	}
	if err != nil {
		g.w.run.setNotice("Breakpoints not saved: " + err.Error())
	}
	if s := g.session; s != nil {
		spots := debug.Spots(g.breaks[path], g.conds[path])
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			set, err := s.SetSpots(ctx, path, spots)
			glib.IdleAdd(func() {
				if err != nil {
					return
				}
				for _, line := range refusals(path, spots, set) {
					g.w.run.appendLine(line, "info")
				}
			})
		}()
	}
}

// refusals says, in words, which of a file's breakpoints the debugger
// did not take.
func refusals(file string, spots []debug.Spot, set []debug.Breakpoint) []string {
	var out []string
	for i, b := range set {
		if b.Verified {
			continue
		}
		why := "no statement on that line"
		if i < len(spots) && spots[i].Condition != "" && b.Message != "" {
			why = "its condition (" + spots[i].Condition + ") is not understood: " + b.Message
		}
		out = append(out, fmt.Sprintf("Breakpoint ignored at %s:%d: %s", filepath.Base(file), b.Line, why))
	}
	return out
}

// redraw repaints the margin of a file if it is open.
func (g *debugPanel) redraw(path string) {
	if d := g.w.find(path); d != nil && d.breakColumn != nil {
		d.breakColumn.QueueDraw()
	}
}

// ---- the session

// start debugs what Run would run.
func (g *debugPanel) start() {
	p := g.w.run
	if g.session != nil {
		g.resume()
		return
	}
	if p.running() || len(p.entries) == 0 {
		return
	}
	for _, d := range g.w.docs {
		if d.buf.Modified() && !g.w.save(d) {
			return
		}
	}
	cfg := runner.Config{Dir: g.w.root, Package: p.selectedPackage()}
	if e, ok := p.selectedEntry(); ok && e.config != nil {
		var err error
		if cfg, err = e.config.Runner(g.w.root); err != nil {
			p.status.SetText(err.Error())
			return
		}
	}
	g.startWith(cfg, false)
}

// startTest debugs one test of a package: dir is the package's folder
// and name the test function.
func (g *debugPanel) startTest(dir, name string) {
	if g.session != nil || g.w.run.running() {
		g.w.run.setNotice("Stop what is running before debugging a test")
		return
	}
	for _, d := range g.w.docs {
		if d.buf.Modified() && !g.w.save(d) {
			return
		}
	}
	g.startWith(runner.Config{Dir: dir, Package: ".", Args: []string{"-test.run", "^" + name + "$", "-test.v"}}, true)
}

// startWith debugs cfg. It takes the run panel's place as the thing
// running, so Stop and quitting the IDE end it the same way.
func (g *debugPanel) startWith(cfg runner.Config, test bool) {
	p := g.w.run
	if p.running() {
		return
	}
	g.gen++
	gen := g.gen
	p.clear()
	p.status.SetText("Building " + cfg.Package + " for debugging…")
	g.state.SetText("Building…")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	p.cancel = func() {
		cancel()
		if s := g.session; s != nil {
			go s.Stop()
		}
	}
	p.done = done
	p.setRunning(true)
	g.debugBtn.SetSensitive(false)

	breaks := map[string][]debug.Spot{}
	for file, lines := range g.breaks {
		breaks[file] = debug.Spots(lines, g.conds[file])
	}
	begin := debug.Start
	if test {
		begin = debug.StartTest
	}
	go func() {
		s, err := begin(ctx, cfg, func(e debug.Event) {
			glib.IdleAdd(func() { g.onEvent(gen, e) })
		})
		if err != nil {
			glib.IdleAdd(func() {
				g.report(err)
				p.status.SetText("Debugging did not start")
				g.state.SetText("Not debugging.")
				g.finish(done)
			})
			return
		}
		// The window learns of the session before the program runs: a
		// stop can arrive as soon as Run is called, and handling it needs
		// the session. Idle callbacks run in the order they were queued.
		glib.IdleAdd(func() {
			g.session = s
			g.sessionDone = done
			p.status.SetText("Debugging " + cfg.Package)
			g.setPaused(false, "Running")
		})
		var refused []string
		for file, spots := range breaks {
			var set []debug.Breakpoint
			if set, err = s.SetSpots(ctx, file, spots); err != nil {
				break
			}
			refused = append(refused, refusals(file, spots, set)...)
		}
		glib.IdleAdd(func() {
			for _, line := range refused {
				p.appendLine(line, "info")
			}
		})
		if err == nil {
			err = s.Run(ctx)
		}
		if err != nil {
			// Ending the session reports Terminated, which cleans up.
			glib.IdleAdd(func() { g.report(err) })
			s.Stop()
		}
	}()
}

// report shows why debugging failed, in the Output tab.
func (g *debugPanel) report(err error) {
	p := g.w.run
	for _, line := range strings.Split(strings.TrimPrefix(err.Error(), "debug: "), "\n") {
		p.appendLine(line, "build")
	}
	p.bottom.SetCurrentPage(0)
}

// shutdown ends a session and waits for dlv and the program to be gone:
// the main loop is about to stop, so nothing asynchronous would finish.
func (g *debugPanel) shutdown() {
	if s := g.session; s != nil {
		g.gen++ // its late events are no longer wanted
		g.session = nil
		s.Stop()
		g.finish(g.sessionDone)
		g.sessionDone = nil
	}
}

// finish gives the run controls back.
func (g *debugPanel) finish(done chan struct{}) {
	p := g.w.run
	p.cancel = nil
	if done != nil {
		close(done)
	}
	p.setRunning(false)
	g.debugBtn.SetSensitive(true)
}

func (g *debugPanel) onEvent(gen int, e debug.Event) {
	if gen != g.gen {
		return
	}
	p := g.w.run
	switch e.Kind {
	case debug.Output:
		stream := process.Stdout
		if e.Stderr {
			stream = process.Stderr
		}
		for _, line := range strings.Split(strings.TrimSuffix(e.Text, "\n"), "\n") {
			p.enqueue(runner.Output{Stage: runner.StageRun, Line: process.Line{Stream: stream, Text: line}})
		}
	case debug.Stopped:
		why := e.Reason
		if e.Text != "" {
			why += ": " + e.Text
		}
		g.setPaused(true, "Paused ("+why+")")
		g.loadStack()
	case debug.Continued:
		g.setPaused(false, "Running")
	case debug.Exited:
		p.flush() // what the program printed comes first
		p.appendLine(fmt.Sprintf("Process exited with code %d", e.ExitCode), "info")
		// The Debug tab is about to empty; the result is in Output.
		p.bottom.SetCurrentPage(0)
	case debug.Terminated:
		g.ended(gen)
	}
}

// ended cleans up after a session, once.
func (g *debugPanel) ended(gen int) {
	if gen != g.gen || g.session == nil {
		return
	}
	s := g.session
	g.session = nil
	go s.Stop() // reap dlv; harmless if it is already gone
	g.setPaused(false, "Not debugging.")
	g.pauseBtn.SetSensitive(false)
	g.frames, g.rows = nil, nil
	g.stack.RemoveAll()
	g.vars.RemoveAll()
	g.result.SetText("")
	g.w.run.status.SetText("Debugging ended")
	done := g.sessionDone
	g.sessionDone = nil
	g.finish(done)
}

// setPaused switches the controls and clears or keeps the paused line.
func (g *debugPanel) setPaused(paused bool, text string) {
	g.paused = paused
	g.state.SetText(text)
	for _, b := range g.steps {
		b.SetSensitive(paused)
	}
	g.pauseBtn.SetSensitive(!paused && g.session != nil)
	g.expr.SetSensitive(paused)
	if !paused {
		g.markStop("", 0)
		// The goroutines of a running program are not these any more.
		g.goroutines = nil
		g.routines.RemoveAll()
	}
}

// markStop moves the paused-line highlight; an empty path removes it.
func (g *debugPanel) markStop(path string, line int) {
	old := g.stopFile
	g.stopFile, g.stopLine = path, line
	for _, file := range []string{old, path} {
		d := g.w.find(file)
		if file == "" || d == nil {
			continue
		}
		d.buf.RemoveTagByName("debug-line", d.buf.StartIter(), d.buf.EndIter())
		if file == path && d.buf.TagTable().Lookup("debug-line") != nil {
			if start, ok := d.buf.IterAtLine(line - 1); ok {
				end := start.Copy()
				end.ForwardLine()
				d.buf.ApplyTagByName("debug-line", start, end)
			}
		}
		if d.breakColumn != nil {
			d.breakColumn.QueueDraw()
		}
	}
}

func (g *debugPanel) command(run func(*debug.Session, context.Context) error) {
	s := g.session
	if s == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		run(s, ctx)
	}()
}

func (g *debugPanel) step(run func(*debug.Session, context.Context) error) {
	if g.session == nil || !g.paused {
		return
	}
	g.setPaused(false, "Running")
	g.command(run)
}

func (g *debugPanel) resume() { g.step((*debug.Session).Continue) }

func (g *debugPanel) pause() {
	if g.session != nil && !g.paused {
		g.command((*debug.Session).Pause)
	}
}

// loadStack reads the call stack after a stop and shows its first frame
// that has a file in view.
func (g *debugPanel) loadStack() {
	s, gen := g.session, g.gen
	if s == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		frames, err := s.Stack(ctx)
		// Without the goroutines the stack is still worth showing.
		routines, _ := s.Goroutines(ctx)
		glib.IdleAdd(func() {
			if gen != g.gen || g.session != s || !g.paused {
				return
			}
			if err != nil {
				g.state.SetText("Paused; the call stack could not be read: " + err.Error())
				return
			}
			g.showGoroutines(routines)
			g.frames = frames
			g.stack.RemoveAll()
			for _, f := range frames {
				name := gtk.NewLabel(f.Function)
				name.SetXAlign(0)
				name.SetEllipsize(pango.EllipsizeMiddle)
				where := gtk.NewLabel(fmt.Sprintf("%s:%d", filepath.Base(f.File), f.Line))
				where.AddCSSClass("dim-label")
				where.SetHExpand(true)
				where.SetXAlign(1)
				row := gtk.NewBox(gtk.OrientationHorizontal, 8)
				row.SetMarginStart(8)
				row.SetMarginEnd(8)
				row.SetMarginTop(2)
				row.SetMarginBottom(2)
				row.Append(name)
				row.Append(where)
				row.SetTooltipText(f.File)
				g.stack.Append(row)
			}
			g.w.run.bottom.SetCurrentPage(debugPage)
			if len(frames) > 0 {
				g.showFrame(0, true)
			}
		})
	}()
}

// showGoroutines lists the program's goroutines, the one the stack is
// of selected.
func (g *debugPanel) showGoroutines(list []debug.Goroutine) {
	g.goroutines = list
	g.routines.RemoveAll()
	for i, r := range list {
		label := gtk.NewLabel(fmt.Sprintf("%d  %s", r.ID, r.Name))
		label.SetXAlign(0)
		label.SetEllipsize(pango.EllipsizeEnd)
		label.SetMarginStart(8)
		label.SetMarginEnd(8)
		label.SetMarginTop(2)
		label.SetMarginBottom(2)
		label.SetTooltipText(r.Name)
		g.routines.Append(label)
		if r.Current {
			g.routines.SelectRow(g.routines.RowAtIndex(i))
		}
	}
}

// showGoroutine makes a goroutine the one the stack, the variables and
// the steps are about.
func (g *debugPanel) showGoroutine(i int) {
	if i < 0 || i >= len(g.goroutines) || g.session == nil || !g.paused {
		return
	}
	g.session.Select(g.goroutines[i].ID)
	g.loadStack()
}

// showFrame selects a frame: its line in the editor and its variables.
func (g *debugPanel) showFrame(i int, open bool) {
	if i < 0 || i >= len(g.frames) || !g.paused {
		return
	}
	g.frame = i
	f := g.frames[i]
	if row := g.stack.RowAtIndex(i); row != nil {
		g.stack.SelectRow(row)
	}
	if open && f.File != "" {
		g.w.openFileAt(f.File, f.Line, 1, false)
		g.markStop(f.File, f.Line)
	}
	s, gen := g.session, g.gen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		locals, err := s.Locals(ctx, f.ID)
		glib.IdleAdd(func() {
			if gen != g.gen || g.session != s || g.frame != i || !g.paused {
				return
			}
			g.rows = g.rows[:0]
			if err == nil {
				for _, v := range locals {
					g.rows = append(g.rows, varRow{v: v})
				}
			}
			g.showVars()
		})
	}()
}

func (g *debugPanel) showVars() {
	g.vars.RemoveAll()
	for _, r := range g.rows {
		mark := "  "
		if r.v.Ref != 0 {
			mark = "▸ "
			if r.expanded {
				mark = "▾ "
			}
		}
		name := gtk.NewLabel(mark + r.v.Name)
		name.SetXAlign(0)
		name.AddCSSClass("pudim-td-name")
		value := gtk.NewLabel(r.v.Value)
		value.SetXAlign(0)
		value.SetEllipsize(pango.EllipsizeEnd)
		value.SetHExpand(true)
		value.AddCSSClass("pudim-value")
		kind := gtk.NewLabel(r.v.Type)
		kind.AddCSSClass("dim-label")
		kind.SetEllipsize(pango.EllipsizeStart)
		kind.SetMaxWidthChars(28)
		row := gtk.NewBox(gtk.OrientationHorizontal, 10)
		row.SetMarginStart(8 + 16*r.depth)
		row.SetMarginEnd(8)
		row.SetMarginTop(1)
		row.SetMarginBottom(1)
		row.Append(name)
		row.Append(value)
		row.Append(kind)
		row.SetTooltipText(r.v.Name + " " + r.v.Type + " = " + r.v.Value)
		g.vars.Append(row)
	}
	if len(g.rows) == 0 {
		none := gtk.NewLabel("No local variables in this frame")
		none.AddCSSClass("dim-label")
		none.SetXAlign(0)
		none.SetMarginStart(10)
		g.vars.Append(none)
	}
}

// toggleVar opens or closes a variable that has parts.
func (g *debugPanel) toggleVar(i int) {
	if i < 0 || i >= len(g.rows) || g.rows[i].v.Ref == 0 || g.session == nil || !g.paused {
		return
	}
	r := g.rows[i]
	if r.expanded {
		end := i + 1
		for end < len(g.rows) && g.rows[end].depth > r.depth {
			end++
		}
		g.rows = append(g.rows[:i+1], g.rows[end:]...)
		g.rows[i].expanded = false
		g.showVars()
		return
	}
	s, gen, ref := g.session, g.gen, r.v.Ref
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		children, err := s.Children(ctx, ref)
		glib.IdleAdd(func() {
			if err != nil || gen != g.gen || g.session != s || !g.paused || i >= len(g.rows) || g.rows[i].v.Ref != ref || g.rows[i].expanded {
				return
			}
			g.rows[i].expanded = true
			added := make([]varRow, len(children))
			for j, c := range children {
				added[j] = varRow{v: c, depth: r.depth + 1}
			}
			g.rows = append(g.rows[:i+1], append(added, g.rows[i+1:]...)...)
			g.showVars()
		})
	}()
}

// evaluate computes the expression in the entry in the selected frame.
func (g *debugPanel) evaluate() {
	text := strings.TrimSpace(g.expr.Text())
	if text == "" || g.session == nil || !g.paused || g.frame >= len(g.frames) {
		return
	}
	s, gen, frame := g.session, g.gen, g.frames[g.frame].ID
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		v, err := s.Evaluate(ctx, frame, text)
		glib.IdleAdd(func() {
			if gen != g.gen {
				return
			}
			if err != nil {
				g.result.SetText(strings.TrimPrefix(err.Error(), "debug: "))
				return
			}
			g.result.SetText(text + " = " + v.Value)
		})
	}()
}
