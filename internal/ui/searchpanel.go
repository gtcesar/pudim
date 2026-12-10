package ui

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
	"github.com/diamondburned/gotk4/pkg/pango"

	"goforge/internal/search"
)

// searchPanel is the sidebar page that searches the whole project. The
// searching is internal/search's.
type searchPanel struct {
	w       *window
	widget  *gtk.Box
	entry   *gtk.SearchEntry
	caseBox *gtk.CheckButton
	regex   *gtk.CheckButton
	status  *gtk.Label
	list    *gtk.ListBox
	matches []search.Match
	// cancel stops the search in progress; run counts searches so a late
	// answer from a superseded one is dropped.
	cancel context.CancelFunc
	run    int
}

func newSearchPanel(w *window) *searchPanel {
	s := &searchPanel{w: w}
	s.entry = gtk.NewSearchEntry()
	s.entry.SetPlaceholderText("Search in project")
	s.entry.ConnectActivate(s.start)

	s.caseBox = gtk.NewCheckButtonWithLabel("Match case")
	s.regex = gtk.NewCheckButtonWithLabel("Regexp")
	options := gtk.NewBox(gtk.OrientationHorizontal, 8)
	options.Append(s.caseBox)
	options.Append(s.regex)

	s.status = gtk.NewLabel("Press Enter to search")
	s.status.SetXAlign(0)
	s.status.SetEllipsize(pango.EllipsizeEnd)
	s.status.AddCSSClass("dim-label")

	s.list = gtk.NewListBox()
	s.list.SetSelectionMode(gtk.SelectionSingle)
	s.list.ConnectRowActivated(func(row *gtk.ListBoxRow) {
		if i := row.Index(); i >= 0 && i < len(s.matches) {
			m := s.matches[i]
			w.openFileAt(m.File, m.Line, m.Column, false)
		}
	})
	scroll := gtk.NewScrolledWindow()
	scroll.SetPolicy(gtk.PolicyNever, gtk.PolicyAutomatic)
	scroll.SetVExpand(true)
	scroll.SetChild(s.list)

	s.widget = gtk.NewBox(gtk.OrientationVertical, 6)
	s.widget.SetMarginTop(6)
	s.widget.SetMarginStart(6)
	s.widget.SetMarginEnd(6)
	s.widget.Append(s.entry)
	s.widget.Append(options)
	s.widget.Append(s.status)
	s.widget.Append(scroll)
	return s
}

func (s *searchPanel) searching() bool { return s.cancel != nil }

// start searches for the entry's text, replacing any search still running.
// What is searched is what is on disk: unsaved edits are not seen.
func (s *searchPanel) start() {
	q := search.Query{Text: s.entry.Text(), Regexp: s.regex.Active(), CaseSensitive: s.caseBox.Active()}
	if q.Text == "" {
		return
	}
	if s.cancel != nil {
		s.cancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.run++
	run := s.run
	s.status.SetText("Searching…")

	go func() {
		res, err := search.Text(ctx, s.w.root, q)
		glib.IdleAdd(func() {
			if run != s.run {
				return
			}
			s.cancel = nil
			cancel()
			s.show(res, err)
		})
	}()
}

func (s *searchPanel) show(res search.Result, err error) {
	s.matches = res.Matches
	s.list.RemoveAll()
	switch {
	case errors.Is(err, search.ErrBadQuery):
		s.status.SetText(err.Error())
		s.status.SetTooltipText(err.Error())
		return
	case err != nil:
		s.status.SetText("Search failed: " + err.Error())
		return
	}
	s.status.SetTooltipText("")
	for _, m := range res.Matches {
		rel, relErr := filepath.Rel(s.w.root, m.File)
		if relErr != nil {
			rel = m.File
		}
		where := gtk.NewLabel(fmt.Sprintf("%s:%d", rel, m.Line))
		where.SetXAlign(0)
		where.SetEllipsize(pango.EllipsizeStart)
		where.AddCSSClass("caption")
		where.AddCSSClass("dim-label")
		text := gtk.NewLabel(m.Text)
		text.SetXAlign(0)
		text.SetEllipsize(pango.EllipsizeEnd)
		text.AddCSSClass("monospace")
		row := gtk.NewBox(gtk.OrientationVertical, 0)
		row.SetMarginTop(2)
		row.SetMarginBottom(2)
		row.Append(where)
		row.Append(text)
		s.list.Append(row)
	}
	switch {
	case len(res.Matches) == 0:
		s.status.SetText(fmt.Sprintf("No matches in %d files", res.Files))
	case res.Truncated:
		s.status.SetText(fmt.Sprintf("First %d matches; refine the search to see the rest", len(res.Matches)))
	default:
		s.status.SetText(fmt.Sprintf("%d matches", len(res.Matches)))
	}
}
