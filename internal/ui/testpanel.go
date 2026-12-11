package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync/atomic"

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
	t.button = textButton("flask-conical", "", "Test", "Run all tests (⌘T)", t.start)
	return t
}

// start runs every test in the project. Modified documents are saved
// first, as for Run: what is tested must be what is on screen.
func (t *testPanel) start() {
	p := t.p
	if p.running() {
		return
	}
	for _, d := range p.w.docs {
		if d.buf.Modified() && !p.w.save(d) {
			return
		}
	}
	p.clear()
	p.status.SetText("Testing…")

	ctx, cancel := context.WithCancel(context.Background())
	p.cancel = cancel
	done := make(chan struct{})
	p.done = done
	p.setRunning(true)

	go func() {
		defer close(done)
		var finished atomic.Int64
		report, err := gotest.Run(ctx, gotest.Config{Dir: p.w.root}, func(gotest.Test) {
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
