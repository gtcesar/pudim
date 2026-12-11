package ui

import (
	"fmt"
	"os"
	"sort"
	"time"

	"github.com/diamondburned/gotk4/pkg/gtk/v4"

	"github.com/gtcesar/pudim/internal/gotest"
)

// coverTags are the line backgrounds of the last coverage run: what the
// tests ran, what they did not, and lines with some of each.
var coverTags = map[gotest.LineState]struct{ name, colour string }{
	gotest.Hit:    {"cover-hit", "rgba(46,160,67,0.16)"},
	gotest.Missed: {"cover-miss", "rgba(229,72,77,0.20)"},
	gotest.Partly: {"cover-part", "rgba(255,170,0,0.20)"},
}

// coverage is the last coverage run, kept so that a file opened later
// is painted too.
type coverage struct {
	// lines maps an absolute path to its lines' states.
	lines map[string]map[int]gotest.LineState
	// at is when the tests ran: a file saved since is not painted, its
	// lines are no longer the ones measured.
	at time.Time
}

// showCoverage paints the open documents with a run's coverage, or
// clears them when c is nil.
func (w *window) showCoverage(c *gotest.Coverage) {
	w.cover = nil
	if c != nil {
		w.cover = &coverage{lines: map[string]map[int]gotest.LineState{}, at: time.Now()}
		for _, f := range c.Files {
			w.cover.lines[f.File] = f.Lines()
		}
	}
	for _, d := range w.docs {
		d.paintCoverage(w)
	}
}

// paintCoverage gives a document the line backgrounds of the last
// coverage run, or takes them away when there is none for it.
func (d *document) paintCoverage(w *window) {
	table := d.buf.TagTable()
	for _, t := range coverTags {
		if table.Lookup(t.name) != nil {
			d.buf.RemoveTagByName(t.name, d.buf.StartIter(), d.buf.EndIter())
		}
	}
	if w.cover == nil || !d.isGo() {
		return
	}
	lines := w.cover.lines[d.path]
	if info, err := os.Stat(d.path); len(lines) == 0 || err != nil || info.ModTime().After(w.cover.at) {
		return
	}
	for _, t := range coverTags {
		if table.Lookup(t.name) == nil {
			tag := gtk.NewTextTag(t.name)
			tag.SetObjectProperty("paragraph-background", t.colour)
			table.Add(tag)
		}
	}
	for line, state := range lines {
		start, ok := d.buf.IterAtLine(line - 1)
		if !ok {
			continue
		}
		end := start.Copy()
		end.ForwardLine()
		d.buf.ApplyTagByName(coverTags[state].name, start, end)
	}
}

// coverState is what the last coverage run says of a line of a
// document, as painted: the self-test reads it.
func (d *document) coverState(line int) gotest.LineState {
	iter, ok := d.buf.IterAtLine(line - 1)
	if !ok {
		return gotest.Uncounted
	}
	for state, t := range coverTags {
		if tag := d.buf.TagTable().Lookup(t.name); tag != nil && iter.HasTag(tag) {
			return state
		}
	}
	return gotest.Uncounted
}

// coverageRows are the lines the Tests tab shows for a coverage run:
// the total, then the files, least covered first.
func coverageRows(c *gotest.Coverage, add func(icon, text, detail string, test gotest.Test)) {
	add("shield-check", fmt.Sprintf("Coverage  %.1f%% of %d statements", c.Percent, c.Statements),
		"Lines the tests ran are green in the editor, lines they did not are red. Tests ▾ Clear coverage removes the colours.", gotest.Test{})
	files := append([]gotest.FileCoverage{}, c.Files...)
	sort.SliceStable(files, func(i, j int) bool { return files[i].Percent < files[j].Percent })
	for _, f := range files {
		// Opening the row goes to the first line no test ran.
		at := gotest.Test{File: f.File, Line: 1}
		if missed := f.MissedRanges(); len(missed) > 0 {
			at.Line = missed[0][0]
		}
		add("file-code", fmt.Sprintf("%5.1f%%  %s  (%d of %d)", f.Percent, shortPath(f.File), f.Covered, f.Statements), "", at)
	}
}

// shortPath is a file's folder and name: enough to tell it in a list.
func shortPath(path string) string {
	return shortPackage(path)
}
