package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"

	"github.com/diamondburned/gotk4/pkg/gio/v2"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
	"github.com/diamondburned/gotk4/pkg/pango"

	"github.com/gtcesar/pudim/internal/gotest"
)

// testsPage is the position of the Tests tab in the bottom notebook.
const testsPage = 3

// testPanel is the Tests tab: the results of the last test run. Running
// them is internal/gotest's work; this shares the run panel's Stop button
// and its rule that one command runs at a time.
type testPanel struct {
	p      *runPanel
	widget *gtk.ScrolledWindow
	list   *gtk.ListBox
	tab    *gtk.Label
	button *gtk.Button
	// more opens the menu of the other ways to test.
	more *gtk.MenuButton
	// rows are the tests behind the list rows; a row for something other
	// than a test (compiler output, a package line) has an empty entry.
	rows   []gotest.Test
	report gotest.Report
}

func newTestPanel(p *runPanel) *testPanel {
	t := &testPanel{p: p}
	t.list = gtk.NewListBox()
	t.list.SetSelectionMode(gtk.SelectionSingle)
	t.list.ConnectRowActivated(func(row *gtk.ListBoxRow) {
		if i := row.Index(); i >= 0 && i < len(t.rows) && t.rows[i].File != "" {
			p.w.openFileAt(t.rows[i].File, t.rows[i].Line, 0, false)
		}
	})
	t.widget = gtk.NewScrolledWindow()
	t.widget.SetChild(t.list)
	t.tab = gtk.NewLabel("Tests")
	t.button = textButton("flask-conical", "", "Test", shortcut("Run all tests (⌘T)"), t.start)
	// A menu of window actions: see the project menu in chrome.go for
	// why not buttons in a popover.
	menu := gio.NewMenu()
	menu.Append(shortcut("Run all tests  (⌘T)"), "win.test")
	menu.Append(shortcut("Run the test at the cursor  (⌘⇧T)"), "win.test-here")
	menu.Append(shortcut("Debug the test at the cursor  (⌘⇧D)"), "win.debug-test-here")
	cover := gio.NewMenu()
	cover.Append("Run all tests with coverage", "win.test-cover")
	cover.Append("Clear coverage", "win.clear-coverage")
	menu.AppendSection("", cover)
	t.more = gtk.NewMenuButton()
	t.more.SetChild(newIcon("chevron-down", 13, "dim"))
	t.more.SetTooltipText("One test, a test under the debugger, coverage")
	t.more.SetMenuModel(menu)
	return t
}

// enableContextMenu adds to the menu a right-click opens the work on
// lines and, in a Go file, what the IDE knows about the name under the
// cursor and, in a test file, running and debugging the test the
// cursor is in. A right-click
// does not move the cursor: the items are about where it already is.
func (d *document) enableContextMenu() {
	menu := gio.NewMenu()
	if !d.readOnly {
		menu.AppendSubmenu("Lines and text", linesMenu())
	}
	if !d.isGo() {
		d.view.SetExtraMenu(menu)
		return
	}
	menu.Append("Go to definition  (F12)", "win.goto-definition")
	menu.Append(shortcut("Go to implementation  (⌘F12)"), "win.goto-implementation")
	menu.Append(shortcut("Find references  (⇧F12)"), "win.find-references")
	menu.Append("Rename…  (F2)", "win.rename-symbol")
	menu.Append(shortcut("Fix or rewrite…  (⌥↩)"), "win.code-actions")
	if strings.HasSuffix(d.path, "_test.go") {
		tests := gio.NewMenu()
		tests.Append(shortcut("Run this test  (⌘⇧T)"), "win.test-here")
		tests.Append(shortcut("Debug this test  (⌘⇧D)"), "win.debug-test-here")
		menu.AppendSection("", tests)
	}
	d.view.SetExtraMenu(menu)
}

// atCursor is what to run for the test the cursor is in. The file is
// saved first: the lines on disk are the ones the test is looked for
// in. If it has to be saved the answer is no for now, and again is
// called once it is.
func (t *testPanel) atCursor(again func()) (gotest.Config, gotest.Func, bool) {
	w := t.p.w
	d := w.current()
	if d == nil || !strings.HasSuffix(d.path, "_test.go") {
		t.p.setNotice("Put the cursor inside a test function of a _test.go file")
		return gotest.Config{}, gotest.Func{}, false
	}
	if d.buf.Modified() {
		// Not now: once the file is written, again asks anew.
		w.saveThen(d, false, func(ok bool) {
			if ok {
				again()
			}
		})
		return gotest.Config{}, gotest.Func{}, false
	}
	line := d.buf.IterAtMark(d.buf.GetInsert()).Line() + 1
	cfg, fn, err := gotest.AtFile(d.path, line)
	if err != nil {
		t.p.setNotice(fmt.Sprintf("Line %d of %s is not inside a test function", line, filepath.Base(d.path)))
		return gotest.Config{}, gotest.Func{}, false
	}
	return cfg, fn, true
}

// startHere runs the test the cursor is in, alone.
func (t *testPanel) startHere() {
	if cfg, fn, ok := t.atCursor(t.startHere); ok {
		t.run(cfg, "Testing "+fn.Name+"…")
	}
}

// debugHere runs the test the cursor is in under the debugger.
func (t *testPanel) debugHere() {
	if cfg, fn, ok := t.atCursor(t.debugHere); ok {
		t.p.w.dbg.startTest(cfg.Dir, fn.Name)
	}
}

// startCover runs every test and paints what they ran.
func (t *testPanel) startCover() {
	t.run(gotest.Config{Dir: t.p.w.root, Cover: true}, "Testing with coverage…")
}

// start runs every test in the project. Modified documents are saved
// first, as for Run: what is tested must be what is on screen.
func (t *testPanel) start() { t.run(gotest.Config{Dir: t.p.w.root}, "Testing…") }

// run runs some tests; what is the status line while they do.
func (t *testPanel) run(cfg gotest.Config, what string) {
	p := t.p
	if p.running() {
		p.setNotice("Stop what is running before testing")
		return
	}
	if !p.w.savedOr(func() { t.run(cfg, what) }) {
		return
	}
	p.clear()
	p.status.SetText(what)

	ctx, cancel := context.WithCancel(context.Background())
	p.cancel = cancel
	done := make(chan struct{})
	p.done = done
	p.setRunning(true)

	go func() {
		defer close(done)
		var finished atomic.Int64
		report, err := gotest.Run(ctx, cfg, func(gotest.Test) {
			n := finished.Add(1)
			// Progress for long suites, without a callback per test.
			if n%25 == 0 {
				glib.IdleAdd(func() {
					if p.running() {
						p.status.SetText(fmt.Sprintf("Testing… %d done", n))
					}
				})
			}
		})
		glib.IdleAdd(func() {
			p.cancel = nil
			p.done = nil
			p.setRunning(false)
			t.finish(report, err)
			// A run that measured replaces what was painted; one that
			// did not leaves it, so that a single test run after a
			// coverage run does not wipe the colours.
			if err == nil && report.Coverage != nil {
				p.w.showCoverage(report.Coverage)
			}
		})
	}()
}

func (t *testPanel) finish(report gotest.Report, err error) {
	p := t.p
	var msg string
	switch {
	case errors.Is(err, context.Canceled):
		msg = "Stopped"
	case err != nil:
		msg = "Tests could not run: " + err.Error()
	default:
		msg = report.Summary()
		if c := report.Coverage; c != nil {
			msg += fmt.Sprintf(", coverage %.1f%%", c.Percent)
		}
	}
	p.status.SetText(msg)
	if err == nil {
		t.show(report)
		p.bottom.SetCurrentPage(testsPage)
	}
	if selfTesting {
		fmt.Fprintf(os.Stdout, "selftest: tests finished: %s\n", msg)
	}
}

// show fills the list: what needs attention first, then the rest.
func (t *testPanel) show(report gotest.Report) {
	t.report = report
	t.rows = t.rows[:0]
	t.list.RemoveAll()
	add := func(icon, text, detail string, test gotest.Test) {
		t.rows = append(t.rows, test)
		t.list.Append(testRow(icon, text, detail))
	}

	if report.BuildOutput != "" {
		add("circle-x", "Compiler output", strings.TrimSpace(report.BuildOutput), gotest.Test{})
	}
	for _, f := range report.Failures() {
		add("circle-x", shortPackage(f.Package)+"  "+f.Name, failureDetail(f), f)
	}
	if report.Coverage != nil {
		coverageRows(report.Coverage, add)
	}
	for _, pkg := range report.Packages {
		for _, test := range pkg.Tests {
			switch test.Status {
			case gotest.Pass:
				add("circle-check", fmt.Sprintf("%s  %s  (%.2fs)", shortPackage(test.Package), test.Name, test.Seconds), "", test)
			case gotest.Skip:
				add("skip-forward", shortPackage(test.Package)+"  "+test.Name+"  skipped", "", test)
			}
		}
	}
	if report.Failed > 0 {
		t.tab.SetText(fmt.Sprintf("Tests (%d failed)", report.Failed))
	} else {
		t.tab.SetText("Tests")
	}
}

// failureDetail is the part of a failed test's output worth a glance: the
// lines it logged, without go test's own RUN and FAIL framing.
func failureDetail(test gotest.Test) string {
	var keep []string
	for _, line := range strings.Split(test.Output, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "=== ") || strings.HasPrefix(trimmed, "--- ") {
			continue
		}
		keep = append(keep, trimmed)
	}
	return strings.Join(keep, "\n")
}

// shortPackage drops everything up to the last two path elements, which is
// enough to tell packages of one project apart.
func shortPackage(path string) string {
	parts := strings.Split(path, "/")
	if len(parts) > 2 {
		parts = parts[len(parts)-2:]
	}
	return strings.Join(parts, "/")
}

func testRow(icon, text, detail string) gtk.Widgetter {
	head := gtk.NewBox(gtk.OrientationHorizontal, 8)
	head.Append(newIcon(icon, 15, map[string]string{"circle-x": "red", "circle-check": "green"}[icon]))
	label := gtk.NewLabel(text)
	label.SetXAlign(0)
	label.SetEllipsize(pango.EllipsizeEnd)
	head.Append(label)

	row := gtk.NewBox(gtk.OrientationVertical, 2)
	row.SetMarginStart(8)
	row.SetMarginTop(3)
	row.SetMarginBottom(3)
	row.Append(head)
	if detail != "" {
		sub := gtk.NewLabel(detail)
		sub.SetXAlign(0)
		sub.SetMarginStart(24)
		sub.SetWrap(true)
		sub.SetSelectable(true)
		sub.AddCSSClass("monospace")
		sub.AddCSSClass("caption")
		row.Append(sub)
	}
	return row
}
