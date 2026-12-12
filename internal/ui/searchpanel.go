package ui

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
	"github.com/diamondburned/gotk4/pkg/pango"

	"github.com/gtcesar/pudim/internal/lsp"
	"github.com/gtcesar/pudim/internal/search"
)

// searchPanel is the sidebar page that searches the whole project. The
// searching is internal/search's.
type searchPanel struct {
	w       *window
	widget  *gtk.Box
	entry   *gtk.SearchEntry
	replace *gtk.Entry
	// replacing is set while a replacement is being worked out.
	replacing bool
	caseBox   *gtk.CheckButton
	regex     *gtk.CheckButton
	status    *gtk.Label
	list      *gtk.ListBox
	matches   []search.Match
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

	s.replace = gtk.NewEntry()
	s.replace.SetPlaceholderText("Replace with")
	s.replace.SetHExpand(true)
	replaceBtn := gtk.NewButtonWithLabel("Replace all…")
	replaceBtn.SetTooltipText("Replace every match in the project; asks before changing anything")
	replaceBtn.ConnectClicked(s.replaceAll)
	replaceRow := gtk.NewBox(gtk.OrientationHorizontal, 4)
	replaceRow.Append(s.replace)
	replaceRow.Append(replaceBtn)

	s.status = gtk.NewLabel("Press Enter to search")
	s.status.SetXAlign(0)
	s.status.SetEllipsize(pango.EllipsizeEnd)
	s.status.AddCSSClass("dim-label")

	s.list = gtk.NewListBox()
	s.list.SetSelectionMode(gtk.SelectionSingle)
	s.list.AddCSSClass("pudim-list")
	empty := gtk.NewLabel("Results appear here.\nClick one to open it at that line.")
	empty.AddCSSClass("dim-label")
	empty.SetXAlign(0)
	empty.SetYAlign(0)
	empty.SetMarginTop(8)
	s.list.SetPlaceholder(empty)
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
	s.widget.SetMarginTop(2)
	s.widget.SetMarginStart(12)
	s.widget.SetMarginEnd(8)
	s.widget.Append(s.entry)
	s.widget.Append(options)
	s.widget.Append(replaceRow)
	s.widget.Append(s.status)
	s.widget.Append(scroll)
	return s
}

func (s *searchPanel) searching() bool { return s.cancel != nil }

// start searches for the entry's text, replacing any search still running.
// What is searched is what is on disk: unsaved edits are not seen.
func (s *searchPanel) start() {
	q := s.query()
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

func (s *searchPanel) query() search.Query {
	return search.Query{Text: s.entry.Text(), Regexp: s.regex.Active(), CaseSensitive: s.caseBox.Active()}
}

// planReplace works out, without changing anything, what replacing the
// query with the replacement field's text would do. Unsaved tabs are
// replaced as they are in the editor.
func (s *searchPanel) planReplace(then func([]search.Change, error)) {
	if s.replacing {
		return
	}
	s.replacing = true
	s.status.SetText("Working out the replacement…")
	q, replacement, root, overlay := s.query(), s.replace.Text(), s.w.root, s.w.overlay()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		changes, err := search.PlanReplace(ctx, root, q, replacement, overlay)
		glib.IdleAdd(func() {
			s.replacing = false
			then(changes, err)
		})
	}()
}

// applyReplace puts a plan into effect: open tabs are edited in place and
// left unsaved, other files are written to disk.
func (s *searchPanel) applyReplace(changes []search.Change) error {
	plan := make([]lsp.Rewrite, len(changes))
	total := 0
	for i, c := range changes {
		plan[i] = lsp.Rewrite{Path: c.Path, Old: c.Old, Text: c.Text, Edits: c.Count}
		total += c.Count
	}
	summary, err := s.w.applyRewrites(plan)
	s.matches = nil
	s.list.RemoveAll()
	s.status.SetText("Replaced: " + summary)
	s.status.SetTooltipText(summary)
	return err
}

// replaceAll is the button: plan, ask, apply.
func (s *searchPanel) replaceAll() {
	if s.entry.Text() == "" {
		return
	}
	s.planReplace(func(changes []search.Change, err error) {
		switch {
		case err != nil:
			s.status.SetText(err.Error())
			s.status.SetTooltipText(err.Error())
			return
		case len(changes) == 0:
			s.status.SetText("Nothing to replace")
			return
		}
		total, closed := 0, 0
		for _, c := range changes {
			total += c.Count
			if s.w.find(c.Path) == nil {
				closed++
			}
		}
		detail := fmt.Sprintf("%q becomes %q in %d place(s) across %d file(s).", s.entry.Text(), s.replace.Text(), total, len(changes))
		if closed > 0 {
			detail += fmt.Sprintf("\n\n%d of those files are not open: they are rewritten on disk now, which Undo in the editor "+
				"cannot take back. Open files are changed in their tabs and left unsaved.", closed)
		}
		choose(&s.w.win.Window, "Replace in the whole project?", detail, []string{"Cancel", "Replace"}, func(choice int) {
			if choice != 1 {
				s.status.SetText("Nothing was replaced")
				return
			}
			if err := s.applyReplace(changes); err != nil {
				showError(&s.w.win.Window, "The replacement stopped part way", err)
			}
		})
	})
}
