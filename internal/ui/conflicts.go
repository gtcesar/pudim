package ui

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
	"github.com/diamondburned/gotk4/pkg/pango"

	"github.com/gtcesar/pudim/internal/git"
)

// conflictTags colour the two sides of a conflict and its marker lines.
var conflictTags = [][2]string{
	{"conflict-ours", "rgba(46,160,67,0.18)"},
	{"conflict-theirs", "rgba(56,139,253,0.20)"},
	{"conflict-mark", "rgba(128,128,128,0.25)"},
}

// conflictBar sits above the editor while the file in front has the
// conflicts of a merge in it: it counts them, moves between them and
// keeps one side or both of the one the cursor is in. The work on the
// text is internal/git's; this applies it to the buffer, where it can
// be undone.
type conflictBar struct {
	w      *window
	widget *gtk.Box
	label  *gtk.Label
	// sides are the buttons that need a conflict to act on; resolved
	// stages the file once none is left.
	sides    []*gtk.Button
	resolved *gtk.Button
	// edit counts requests to look again, so that only the last runs.
	edit int
}

func newConflictBar(w *window) *conflictBar {
	b := &conflictBar{w: w}
	b.label = gtk.NewLabel("")
	b.label.SetXAlign(0)
	b.label.SetHExpand(true)
	b.label.SetEllipsize(pango.EllipsizeEnd)
	b.widget = gtk.NewBox(gtk.OrientationHorizontal, 6)
	b.widget.AddCSSClass("pudim-conflicts")
	b.widget.SetMarginStart(8)
	b.widget.SetMarginEnd(8)
	b.widget.SetMarginTop(4)
	b.widget.SetMarginBottom(4)
	b.widget.Append(newIcon("git-merge", 16, "amber"))
	b.widget.Append(b.label)
	add := func(btn *gtk.Button, needsConflict bool) {
		b.widget.Append(btn)
		if needsConflict {
			b.sides = append(b.sides, btn)
		}
	}
	add(iconButton("arrow-up", "Previous conflict", func() { b.move(-1) }), true)
	add(iconButton("arrow-down", "Next conflict", func() { b.move(1) }), true)
	side := func(label, tip string, s git.Side) *gtk.Button {
		btn := gtk.NewButtonWithLabel(label)
		btn.SetTooltipText(tip)
		btn.ConnectClicked(func() { b.keep(s) })
		return btn
	}
	add(side("Keep mine", "Keep this branch's lines of the conflict the cursor is in (green)", git.Ours), true)
	add(side("Keep theirs", "Keep the lines of the branch being merged in (blue)", git.Theirs), true)
	add(side("Keep both", "Keep this branch's lines, then theirs", git.Both), true)
	b.resolved = gtk.NewButtonWithLabel("Mark as resolved")
	b.resolved.AddCSSClass("suggested-action")
	b.resolved.SetTooltipText("Save the file and tell Git its conflicts are resolved")
	b.resolved.ConnectClicked(b.markResolved)
	add(b.resolved, false)
	b.widget.SetVisible(false)
	return b
}

// schedule looks at the file in front again once typing pauses.
func (b *conflictBar) schedule() {
	b.edit++
	edit := b.edit
	glib.TimeoutAdd(250, func() bool {
		if edit == b.edit {
			b.refresh()
		}
		return false
	})
}

// inMerge reports whether Git still counts the document as unmerged.
func (b *conflictBar) inMerge(d *document) bool {
	g := b.w.git
	for _, f := range g.merge.Conflicts {
		if filepath.Join(g.state.Root, filepath.FromSlash(f)) == d.path {
			return true
		}
	}
	return false
}

// refresh shows or hides the bar for the document in front and paints
// its conflicts.
func (b *conflictBar) refresh() {
	d := b.w.current()
	if d == nil {
		b.widget.SetVisible(false)
		return
	}
	found := git.Conflicts(d.text())
	d.paintConflicts(found)
	// The Git page may never have been opened: whether this file is
	// part of a merge is read the first time it matters.
	if g := b.w.git; len(found) > 0 && !g.loaded && !g.busy {
		g.loaded = true
		g.load()
	}
	unmerged := b.inMerge(d)
	b.widget.SetVisible(len(found) > 0 || unmerged)
	for _, btn := range b.sides {
		btn.SetSensitive(len(found) > 0)
	}
	b.resolved.SetVisible(unmerged)
	b.resolved.SetSensitive(len(found) == 0)
	switch {
	case len(found) == 0:
		b.label.SetText("No conflicts left in this file")
	case len(found) == 1:
		b.label.SetText("1 conflict: green is this branch, blue is " + theirName(found[0]))
	default:
		b.label.SetText(fmt.Sprintf("%d conflicts: green is this branch, blue is %s", len(found), theirName(found[0])))
	}
}

func theirName(c git.Conflict) string {
	if c.TheirsLabel == "" {
		return "the other"
	}
	return c.TheirsLabel
}

// paintConflicts colours the sides and the marker lines of a document's
// conflicts.
func (d *document) paintConflicts(found []git.Conflict) {
	table := d.buf.TagTable()
	for _, t := range conflictTags {
		if table.Lookup(t[0]) != nil {
			d.buf.RemoveTagByName(t[0], d.buf.StartIter(), d.buf.EndIter())
		} else if len(found) > 0 {
			tag := gtk.NewTextTag(t[0])
			tag.SetObjectProperty("paragraph-background", t[1])
			table.Add(tag)
		}
	}
	// from and to are 1-based lines, to exclusive.
	paint := func(name string, from, to int) {
		start, ok := d.buf.IterAtLine(from - 1)
		if !ok || to <= from {
			return
		}
		end, ok := d.buf.IterAtLine(to - 1)
		if !ok {
			end = d.buf.EndIter()
		}
		d.buf.ApplyTagByName(name, start, end)
	}
	for _, c := range found {
		paint("conflict-mark", c.Start, c.Start+1)
		paint("conflict-ours", c.Start+1, c.Middle)
		paint("conflict-mark", c.Middle, c.Middle+1)
		paint("conflict-theirs", c.Middle+1, c.End)
		paint("conflict-mark", c.End, c.End+1)
	}
}

// at is the conflict the cursor is in, or the first after it, or the
// last: the one the buttons act on.
func (b *conflictBar) at(d *document, found []git.Conflict) int {
	line := d.buf.IterAtMark(d.buf.GetInsert()).Line() + 1
	for i, c := range found {
		if line <= c.End {
			return i
		}
	}
	return len(found) - 1
}

// move puts the cursor on the next or the previous conflict.
func (b *conflictBar) move(step int) {
	d := b.w.current()
	if d == nil {
		return
	}
	found := git.Conflicts(d.text())
	if len(found) == 0 {
		return
	}
	line := d.buf.IterAtMark(d.buf.GetInsert()).Line() + 1
	target := -1
	if step > 0 {
		for i, c := range found {
			if c.Start > line {
				target = i
				break
			}
		}
		if target < 0 {
			target = 0
		}
	} else {
		for i := len(found) - 1; i >= 0; i-- {
			if found[i].Start < line {
				target = i
				break
			}
		}
		// Inside the first one, or before it: go round to the last.
		if target < 0 || target == 0 && line <= found[0].End && line > found[0].Start {
			target = (b.at(d, found) + len(found) - 1) % len(found)
		}
	}
	b.w.openFileAt(d.path, found[target].Start, 1, false)
}

// keep replaces the conflict the cursor is in by one side's lines, or
// both, as one step Undo takes back.
func (b *conflictBar) keep(side git.Side) {
	d := b.w.current()
	if d == nil || d.readOnly {
		return
	}
	text := d.text()
	found := git.Conflicts(text)
	if len(found) == 0 {
		return
	}
	i := b.at(d, found)
	c := found[i]
	keep := c.Ours
	switch side {
	case git.Theirs:
		keep = c.Theirs
	case git.Both:
		keep = c.Ours + c.Theirs
	}
	start, ok := d.buf.IterAtLine(c.Start - 1)
	if !ok {
		return
	}
	end, ok := d.buf.IterAtLine(c.End)
	if !ok {
		end = d.buf.EndIter()
		// The closing marker was the last line and had no newline.
		keep = strings.TrimSuffix(keep, "\n")
	}
	d.buf.BeginUserAction()
	d.buf.Delete(start, end)
	d.buf.Insert(start, keep)
	d.buf.EndUserAction()
	b.refresh()
	if left := git.Conflicts(d.text()); len(left) > 0 {
		b.w.openFileAt(d.path, left[min(i, len(left)-1)].Start, 1, false)
	}
}

// markResolved saves the file and stages it, which is how Git is told.
func (b *conflictBar) markResolved() {
	d := b.w.current()
	if d == nil || len(git.Conflicts(d.text())) > 0 {
		return
	}
	if d.buf.Modified() {
		b.w.saveThen(d, false, func(ok bool) {
			if ok {
				b.markResolved()
			}
		})
		return
	}
	g := b.w.git
	path := d.path
	g.call("Marking as resolved", func(ctx context.Context) error { return git.Stage(ctx, g.state.Root, path) },
		func(err error) {
			if err != nil {
				showError(&b.w.win.Window, "Could not mark the file as resolved", err)
			}
		})
}
