package ui

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
	"github.com/diamondburned/gotk4/pkg/pango"

	"github.com/gtcesar/pudim/internal/apiclient"
)

// apiRunPage is the tab that shows a collection being run: one line per
// request as it finishes, with what failed under it. There is one such
// tab; running again reuses it.
type apiRunPage struct {
	a      *apiPanel
	widget *gtk.Box
	tab    *gtk.Box
	title  *gtk.Label

	heading, summary *gtk.Label
	stopOnFail       *gtk.CheckButton
	action           *gtk.Button
	list             *gtk.ListBox
	// ids are the requests in list order, to open one from its row.
	ids []string

	target string
	stop   context.CancelFunc
	// report is the last finished run.
	report *apiclient.RunReport
}

// runSelected runs what is selected in the tree.
func (a *apiPanel) runSelected() {
	row := a.selected()
	if row == nil {
		showError(&a.w.win.Window, "Nothing is selected", fmt.Errorf("select the collection, folder or request to run"))
		return
	}
	a.runTarget(row.node.ID)
}

func (a *apiPanel) runTarget(target string) {
	if a.run == nil {
		a.run = newAPIRunPage(a)
		a.notebook.AppendPage(a.run.widget, a.run.tab)
		a.notebook.SetVisible(true)
		a.pages.SetVisibleChildName("tabs")
	}
	a.notebook.SetCurrentPage(a.notebook.PageNum(a.run.widget))
	a.run.start(target, false)
}

func (a *apiPanel) closeRun() {
	p := a.run
	if p == nil {
		return
	}
	if p.stop != nil {
		p.stop()
	}
	a.notebook.RemovePage(a.notebook.PageNum(p.widget))
	a.run = nil
	if len(a.tabs) == 0 {
		a.pages.SetVisibleChildName("empty")
		a.notebook.SetVisible(false)
	}
}

func newAPIRunPage(a *apiPanel) *apiRunPage {
	p := &apiRunPage{a: a}
	p.heading = gtk.NewLabel("")
	p.heading.AddCSSClass("pudim-section")
	p.heading.SetXAlign(0)
	p.heading.SetEllipsize(pango.EllipsizeMiddle)
	p.heading.SetHExpand(true)
	p.summary = gtk.NewLabel("")
	p.summary.SetXAlign(0)
	p.summary.SetWrap(true)
	p.summary.AddCSSClass("dim-label")
	p.stopOnFail = gtk.NewCheckButtonWithLabel("Stop at the first failure")
	p.action = gtk.NewButtonWithLabel("Run again")
	p.action.ConnectClicked(func() {
		if p.stop != nil {
			p.stop()
			return
		}
		p.start(p.target, false)
	})
	// The summary has a line of its own: next to the rest it made the
	// page wider than the window had room for.
	top := gtk.NewBox(gtk.OrientationHorizontal, 10)
	top.Append(p.heading)
	top.Append(p.stopOnFail)
	top.Append(p.action)
	bar := gtk.NewBox(gtk.OrientationVertical, 4)
	bar.AddCSSClass("pudim-api-bar")
	bar.Append(top)
	bar.Append(p.summary)

	p.list = gtk.NewListBox()
	p.list.AddCSSClass("pudim-list")
	p.list.SetSelectionMode(gtk.SelectionNone)
	p.list.SetActivateOnSingleClick(true)
	p.list.ConnectRowActivated(func(row *gtk.ListBoxRow) {
		if i := row.Index(); i >= 0 && i < len(p.ids) {
			a.open(p.ids[i])
		}
	})
	scroll := gtk.NewScrolledWindow()
	scroll.SetPolicy(gtk.PolicyNever, gtk.PolicyAutomatic)
	scroll.SetVExpand(true)
	scroll.SetChild(p.list)

	p.widget = gtk.NewBox(gtk.OrientationVertical, 0)
	p.widget.Append(bar)
	p.widget.Append(gtk.NewSeparator(gtk.OrientationHorizontal))
	p.widget.Append(scroll)

	p.title = gtk.NewLabel("Run")
	closeBtn := gtk.NewButton()
	closeBtn.SetChild(newIcon("x", 12, "dim"))
	closeBtn.SetHasFrame(false)
	closeBtn.SetTooltipText(shortcut("Close (⌘W)"))
	closeBtn.ConnectClicked(a.closeRun)
	p.tab = gtk.NewBox(gtk.OrientationHorizontal, 6)
	p.tab.Append(newIcon("play", 14, "green"))
	p.tab.Append(p.title)
	p.tab.Append(closeBtn)
	return p
}

// start runs target with the environment chosen in the window. The run
// reads the requests from their files: changes in a tab that were not
// saved are not part of it, and the page says so.
func (p *apiRunPage) start(target string, allowWrites bool) {
	if p.stop != nil {
		return
	}
	a := p.a
	p.target = target
	p.report = nil
	p.ids = nil
	p.list.RemoveAll()
	where := "no environment"
	if a.env != "" {
		where = a.env
	}
	p.title.SetText("Run: " + target[strings.LastIndex(target, "/")+1:])
	p.heading.SetText(target + "  ·  " + where)
	note := ""
	for _, t := range a.tabs {
		if (t.id == target || strings.HasPrefix(t.id, target+"/")) && t.dirty() {
			note = "  (unsaved changes in open tabs are not part of the run)"
		}
	}
	p.summary.SetText("Running…" + note)
	p.action.SetLabel("Stop")

	ctx, cancel := context.WithCancel(context.Background())
	p.stop = cancel
	opt := apiclient.RunOptions{Environment: a.env, StopOnFailure: p.stopOnFail.Active(), AllowWrites: allowWrites}
	go func() {
		report, err := a.store.Run(ctx, target, opt, func(item apiclient.RunItem) {
			glib.IdleAdd(func() { p.add(item) })
		})
		cancel()
		glib.IdleAdd(func() {
			p.stop = nil
			p.action.SetLabel("Run again")
			switch {
			case errors.Is(err, apiclient.ErrProtected):
				p.summary.SetText("Not run: " + where + " is protected")
				choose(&a.w.win.Window, "Run "+target+" in "+where+"?",
					where+" is a protected environment, and this run has requests that change things there.\n"+err.Error(),
					[]string{"Cancel", "Run"},
					func(choice int) {
						if choice == 1 {
							p.start(target, true)
						}
					})
			case err != nil:
				p.summary.SetText("Not run: " + err.Error())
			default:
				p.finish(report, note)
			}
		})
	}()
}

func (p *apiRunPage) add(item apiclient.RunItem) {
	icon, tint := "circle-check", "green"
	if !item.Passed {
		icon, tint = "circle-x", "red"
	}
	status := "—"
	if item.StatusCode > 0 {
		status = strconv.Itoa(item.StatusCode)
	}
	head := gtk.NewBox(gtk.OrientationHorizontal, 8)
	head.Append(newIcon(icon, 15, tint))
	code := gtk.NewLabel(status)
	code.SetWidthChars(3)
	code.AddCSSClass("pudim-value")
	head.Append(code)
	method := gtk.NewLabel(shortMethod(item.Method))
	method.AddCSSClass("pudim-method")
	method.AddCSSClass("pudim-method-" + strings.ToLower(item.Method))
	method.SetWidthChars(4)
	method.SetXAlign(0)
	head.Append(method)
	name := gtk.NewLabel(item.ID)
	name.SetXAlign(0)
	name.SetHExpand(true)
	name.SetEllipsize(pango.EllipsizeMiddle)
	name.SetTooltipText(item.URL)
	head.Append(name)
	took := gtk.NewLabel(fmt.Sprintf("%d ms", item.Millis))
	took.AddCSSClass("dim-label")
	head.Append(took)

	box := gtk.NewBox(gtk.OrientationVertical, 0)
	box.SetMarginTop(4)
	box.SetMarginBottom(4)
	box.SetMarginStart(8)
	box.SetMarginEnd(10)
	box.Append(head)
	detail := func(text string) {
		l := gtk.NewLabel(text)
		l.SetXAlign(0)
		l.SetWrap(true)
		l.SetSelectable(true)
		l.SetMarginStart(31)
		l.AddCSSClass("dim-label")
		l.AddCSSClass("caption")
		box.Append(l)
	}
	if item.Error != "" {
		detail(item.Error)
	}
	for _, c := range item.Checks {
		if !c.Passed {
			detail("✗ " + c.Name + ": " + c.Message)
		}
	}
	for _, problem := range item.Problems {
		detail("! " + problem)
	}
	p.ids = append(p.ids, item.ID)
	p.list.Append(box)
}

func (p *apiRunPage) finish(report *apiclient.RunReport, note string) {
	p.report = report
	verdict := "All passed"
	switch {
	case report.Stopped && report.Failed == 0:
		verdict = "Stopped"
	case report.Stopped:
		verdict = "Stopped at a failure"
	case !report.Passed:
		verdict = fmt.Sprintf("%d of %d failed", report.Failed, report.Requests)
	}
	p.summary.SetText(fmt.Sprintf("%s  ·  %d request(s)  ·  checks: %d passed, %d failed  ·  %s%s", verdict,
		report.Requests, report.ChecksPassed, report.ChecksFailed, apiDuration(msDuration(report.Millis)), note))
}
