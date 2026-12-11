package ui

import (
	"context"
	"time"

	gtksource "github.com/diamondburned/gotk4-sourceview/pkg/gtksource/v5"
	coreglib "github.com/diamondburned/gotk4/pkg/core/glib"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"

	"github.com/gtcesar/pudim/internal/git"
)

// changeMarks is the narrow gutter column that shows which lines differ
// from the last commit.
type changeMarks struct {
	renderer *gtksource.GutterRendererText
	// lines maps a 0-based line to 'a' (added), 'm' (modified), 'd'
	// (lines deleted below it) or 't' (lines deleted above the first).
	lines map[int]byte
	edit  int
}

// Colours that read on both light and dark schemes.
var changeMarkup = map[byte]string{
	'a': `<span foreground="#2da44e">▎</span>`,
	'm': `<span foreground="#4a90d9">▎</span>`,
	'd': `<span foreground="#d1242f">▁</span>`,
	't': `<span foreground="#d1242f">▔</span>`,
}

func (d *document) enableChangeMarks(w *window) {
	r := newGutterText()
	if r == nil {
		return
	}
	d.marks.renderer = r
	// The glyph can only be measured once the view has a font, which is
	// not yet the case here: start narrow and fix the width when first
	// drawn.
	r.SetSizeRequest(6, -1)
	sized := false
	r.ConnectQueryData(func(_ *coreglib.Object, line uint) {
		if !sized {
			sized = true
			glib.IdleAdd(func() {
				if width, _ := r.Measure("▎"); width > 0 {
					r.SetSizeRequest(width, -1)
				}
			})
		}
		r.SetMarkup(changeMarkup[d.marks.lines[int(line)]])
	})
	// After the line numbers, next to the text.
	d.view.Gutter(gtk.TextWindowLeft).Insert(r, 100)
	w.refreshChangeMarks(d)
}

// newGutterText makes a text gutter renderer through GtkBuilder.
// gtksource.NewGutterRendererText returns an object GTK rejects as not
// being a widget in the binding in use (seen with GtkSourceView 5.22);
// most likely its handling of the new widget's floating reference.
func newGutterText() *gtksource.GutterRendererText {
	b := gtk.NewBuilderFromString(`<interface><object class="GtkSourceGutterRendererText" id="r"/></interface>`)
	obj := b.GetObject("r")
	if obj == nil {
		return nil
	}
	r, _ := obj.Cast().(*gtksource.GutterRendererText)
	return r
}

// scheduleChangeMarks recomputes the marks once typing pauses.
func (w *window) scheduleChangeMarks(d *document) {
	d.marks.edit++
	edit := d.marks.edit
	glib.TimeoutAdd(500, func() bool {
		if edit == d.marks.edit {
			w.refreshChangeMarks(d)
		}
		return false
	})
}

// refreshChangeMarks compares the buffer, saved or not, with the last
// commit. Outside a repository, and for files Git does not have, the
// column stays empty.
func (w *window) refreshChangeMarks(d *document) {
	if d.readOnly || d.marks.renderer == nil {
		return
	}
	d.marks.edit++
	edit, root, path, text := d.marks.edit, w.root, d.path, d.text()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		changes, _ := git.Changes(ctx, root, path, text)
		glib.IdleAdd(func() {
			if edit != d.marks.edit {
				return // the text moved on; a newer answer is coming
			}
			d.marks.lines = changeLines(changes)
			d.marks.renderer.QueueDraw()
		})
	}()
}

// changeLines spreads the changes over the lines they mark.
func changeLines(changes []git.LineChange) map[int]byte {
	lines := map[int]byte{}
	for _, c := range changes {
		switch c.Kind {
		case "deleted":
			if c.Start == 0 {
				lines[0] = 't'
			} else if _, taken := lines[c.Start-1]; !taken {
				// An edited line says more than a deletion under it.
				lines[c.Start-1] = 'd'
			}
		default:
			kind := byte('a')
			if c.Kind == "modified" {
				kind = 'm'
			}
			for l := c.Start; l <= c.End; l++ {
				lines[l-1] = kind
			}
		}
	}
	return lines
}

// refreshAllChangeMarks is for when the commit compared with changed:
// after a commit or a switch of branch.
func (w *window) refreshAllChangeMarks() {
	for _, d := range w.docs {
		w.refreshChangeMarks(d)
	}
}
