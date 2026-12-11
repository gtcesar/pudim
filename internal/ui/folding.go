package ui

import (
	"context"
	"time"

	gtksource "github.com/diamondburned/gotk4-sourceview/pkg/gtksource/v5"
	"github.com/diamondburned/gotk4/pkg/gdk/v4"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"

	"github.com/gtcesar/pudim/internal/lsp"
)

// Code folding. GtkSourceView has none, so it is built from two pieces it
// does have: an "invisible" text tag hides the lines of a collapsed block,
// and source marks draw the expand/collapse arrows in the gutter. gopls says
// where the blocks are.
//
// Known limitation: there is one tag, so hidden regions that touch merge.
// Expanding an outer block therefore also expands blocks folded inside it.

const (
	foldTag    = "pudim-folded"
	markOpen   = "pudim-fold-open"   // block is shown; click to collapse
	markClosed = "pudim-fold-closed" // block is hidden; click to expand
)

type foldState struct {
	tag    *gtk.TextTag
	ranges []lsp.FoldingRange
	// edit counts buffer changes, to debounce and to drop stale answers.
	edit int
}

// foldAt returns the block that starts on line. When several do, it is the
// one reaching furthest, so one click collapses everything the line opens.
func foldAt(ranges []lsp.FoldingRange, line int) (lsp.FoldingRange, bool) {
	var best lsp.FoldingRange
	found := false
	for _, r := range ranges {
		if r.StartLine == line && (!found || r.EndLine > best.EndLine) {
			best, found = r, true
		}
	}
	return best, found
}

// foldAround returns the innermost block that contains line.
func foldAround(ranges []lsp.FoldingRange, line int) (lsp.FoldingRange, bool) {
	var best lsp.FoldingRange
	found := false
	for _, r := range ranges {
		if r.StartLine <= line && line <= r.EndLine &&
			(!found || r.EndLine-r.StartLine < best.EndLine-best.StartLine) {
			best, found = r, true
		}
	}
	return best, found
}

func (d *document) enableFolding() {
	d.fold.tag = gtk.NewTextTag(foldTag)
	d.fold.tag.SetObjectProperty("invisible", true)
	d.buf.TagTable().Add(d.fold.tag)

	for category, icon := range map[string]string{markOpen: "pan-down-symbolic", markClosed: "pan-end-symbolic"} {
		attrs := gtksource.NewMarkAttributes()
		attrs.SetIconName(icon)
		d.view.SetMarkAttributes(category, attrs, 0)
	}
	d.view.SetShowLineMarks(true)
	d.view.ConnectLineMarkActivated(func(iter *gtk.TextIter, _ uint, _ gdk.ModifierType, _ int) {
		d.toggleFold(iter.Line())
	})
}

// scheduleFolds asks for fresh folding ranges once typing pauses.
func (d *document) scheduleFolds() {
	d.fold.edit++
	edit := d.fold.edit
	glib.TimeoutAdd(400, func() bool {
		if edit == d.fold.edit {
			d.refreshFolds()
		}
		return false
	})
}

// refreshFolds fetches the document's blocks from gopls and redraws the
// gutter. It does nothing until the document is open in gopls.
func (d *document) refreshFolds() {
	if d.client == nil {
		return
	}
	client, path, edit := d.client, d.path, d.fold.edit
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		ranges, err := client.FoldingRanges(ctx, path)
		glib.IdleAdd(func() {
			// A failed request (the file does not parse right now)
			// keeps the previous blocks rather than losing the arrows.
			if err != nil || edit != d.fold.edit {
				return
			}
			d.fold.ranges = d.fold.ranges[:0]
			for _, r := range ranges {
				if r.EndLine > r.StartLine && r.EndLine < d.buf.LineCount() {
					d.fold.ranges = append(d.fold.ranges, r)
				}
			}
			d.dropStaleFolds()
			d.drawFoldMarks()
		})
	}()
}

// lineEnd returns the iterator at the end of a line, before its newline.
func (d *document) lineEnd(line int) *gtk.TextIter {
	iter, _ := d.buf.IterAtLine(line)
	if !iter.EndsLine() {
		iter.ForwardToLineEnd()
	}
	return iter
}

// folded reports whether the block opened on line is collapsed: the hidden
// region begins with that line's newline.
func (d *document) folded(line int) bool {
	return d.lineEnd(line).HasTag(d.fold.tag)
}

// toggleFold collapses or expands the block that starts on line.
func (d *document) toggleFold(line int) {
	if d.folded(line) {
		start := d.lineEnd(line)
		end := start.Copy()
		end.ForwardToTagToggle(d.fold.tag)
		d.buf.RemoveTag(d.fold.tag, start, end)
	} else {
		r, ok := foldAt(d.fold.ranges, line)
		if !ok {
			return
		}
		start, end := d.lineEnd(r.StartLine), d.lineEnd(r.EndLine)
		// A cursor left inside hidden text would type where the user
		// cannot see; park it on the line that stays visible.
		cursor := d.buf.IterAtMark(d.buf.GetInsert())
		if cursor.Compare(start) > 0 && cursor.Compare(end) <= 0 {
			d.buf.PlaceCursor(start)
		}
		d.buf.ApplyTag(d.fold.tag, start, end)
	}
	d.drawFoldMarks()
}

// toggleFoldAtCursor acts on the innermost block around the cursor.
func (d *document) toggleFoldAtCursor() {
	line := d.buf.IterAtMark(d.buf.GetInsert()).Line()
	if r, ok := foldAround(d.fold.ranges, line); ok {
		d.toggleFold(r.StartLine)
	}
}

// reveal expands whatever hides iter, so that a jump to a definition or a
// compiler error never lands in text the user cannot see.
func (d *document) reveal(iter *gtk.TextIter) {
	if !iter.HasTag(d.fold.tag) || iter.StartsTag(d.fold.tag) {
		return
	}
	start, end := iter.Copy(), iter.Copy()
	start.BackwardToTagToggle(d.fold.tag)
	end.ForwardToTagToggle(d.fold.tag)
	d.buf.RemoveTag(d.fold.tag, start, end)
	d.drawFoldMarks()
}

// dropStaleFolds expands hidden regions that no longer begin where a block
// begins, which happens when the code around a collapsed block is edited.
// Without it such a region would have no arrow to bring it back.
func (d *document) dropStaleFolds() {
	iter := d.buf.StartIter()
	for {
		if iter.StartsTag(d.fold.tag) {
			_, isBlock := foldAt(d.fold.ranges, iter.Line())
			if !isBlock || !iter.EndsLine() {
				end := iter.Copy()
				end.ForwardToTagToggle(d.fold.tag)
				d.buf.RemoveTag(d.fold.tag, iter, end)
			}
		}
		if !iter.ForwardToTagToggle(d.fold.tag) {
			return
		}
	}
}

// drawFoldMarks puts an arrow on the first line of every block.
func (d *document) drawFoldMarks() {
	start, end := d.buf.Bounds()
	d.buf.RemoveSourceMarks(start, end, markOpen)
	d.buf.RemoveSourceMarks(start, end, markClosed)
	seen := map[int]bool{}
	for _, r := range d.fold.ranges {
		if seen[r.StartLine] {
			continue
		}
		seen[r.StartLine] = true
		category := markOpen
		if d.folded(r.StartLine) {
			category = markClosed
		}
		if iter, ok := d.buf.IterAtLine(r.StartLine); ok {
			d.buf.CreateSourceMark("", category, iter)
		}
	}
}

// visibleText is the document as displayed, without collapsed lines.
func (d *document) visibleText() string {
	start, end := d.buf.Bounds()
	return d.buf.Text(start, end, false)
}
