package ui

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	gtksource "github.com/diamondburned/gotk4-sourceview/pkg/gtksource/v5"
	coreglib "github.com/diamondburned/gotk4/pkg/core/glib"
	"github.com/diamondburned/gotk4/pkg/gdk/v4"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"

	"github.com/gtcesar/pudim/internal/lsp"
)

// Code folding. GtkSourceView has none, so it is built from what it
// does have: an "invisible" text tag hides the lines of a collapsed block,
// and a column of the margin shows [-] where a block can be collapsed and
// [+] where one is. gopls says where the blocks are.
//
// The line numbers are a column of our own too. GtkSourceView's numbers
// every line of the buffer, hidden or not: the numbers of a collapsed
// block were all written on top of each other, where the block began.
//
// Known limitation: there is one tag, so hidden regions that touch merge.
// Expanding an outer block therefore also expands blocks folded inside it.

const (
	foldTag  = "pudim-folded"
	hoverTag = "pudim-fold-hover"
	// What the margin shows where a block starts. The brackets make a
	// target large enough to hit, which an arrow of a few pixels is not.
	foldOpenMarkup   = `<span alpha="55%">[-]</span>`
	foldClosedMarkup = `<span foreground="#d19a66" weight="bold">[+]</span>`
	numberMarkup     = `<span alpha="55%%">%d</span>`
	numberHereMarkup = `<b>%d</b>`
)

type foldState struct {
	tag    *gtk.TextTag
	hover  *gtk.TextTag
	ranges []lsp.FoldingRange
	// edit counts buffer changes, to debounce and to drop stale answers.
	edit int
	// column is where [-] and [+] are; numbers the line numbers, and
	// digits how many of them it is wide enough for.
	column  *gtksource.GutterRendererText
	numbers *gtksource.GutterRendererText
	digits  int
	// hovered is the first line of the block the pointer shows, or -1.
	hovered int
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

func (d *document) enableFolding(w *window) {
	d.fold.hovered = -1
	d.fold.tag = gtk.NewTextTag(foldTag)
	d.fold.tag.SetObjectProperty("invisible", true)
	d.buf.TagTable().Add(d.fold.tag)
	// What a block looks like while the pointer is on its [-]: its
	// lines stand out, so it is plain what a click would put away.
	d.fold.hover = gtk.NewTextTag(hoverTag)
	d.fold.hover.SetObjectProperty("paragraph-background", "rgba(255,204,0,0.13)")
	d.buf.TagTable().Add(d.fold.hover)

	gutter := d.view.Gutter(gtk.TextWindowLeft)
	if r := newGutterText(); r != nil {
		d.fold.numbers = r
		r.SetXAlign(1)
		r.SetXpad(4)
		r.ConnectQueryData(func(_ *coreglib.Object, line uint) {
			d.fitNumbers()
			switch n := int(line); {
			case d.hidden(n):
				r.SetMarkup("")
			case n == d.buf.IterAtMark(d.buf.GetInsert()).Line():
				r.SetMarkup(fmt.Sprintf(numberHereMarkup, n+1))
			default:
				r.SetMarkup(fmt.Sprintf(numberMarkup, n+1))
			}
		})
		r.SetVisible(!w.noNumbers)
		gutter.Insert(r, 0)
	}
	r := newGutterText()
	if r == nil {
		return
	}
	d.fold.column = r
	r.SetXpad(2)
	sized := false
	r.ConnectQueryData(func(_ *coreglib.Object, line uint) {
		if !sized {
			sized = true
			glib.IdleAdd(func() {
				if width, _ := r.Measure("[+]"); width > 0 {
					r.SetSizeRequest(width+4, -1)
				}
			})
		}
		n := int(line)
		_, starts := foldAt(d.fold.ranges, n)
		switch {
		case !starts || d.hidden(n):
			r.SetMarkup("")
		case d.folded(n):
			r.SetMarkup(foldClosedMarkup)
		default:
			r.SetMarkup(foldOpenMarkup)
		}
	})
	r.ConnectQueryActivatable(func(iter *gtk.TextIter, _ *gdk.Rectangle) bool {
		_, starts := foldAt(d.fold.ranges, iter.Line())
		return starts
	})
	r.ConnectActivate(func(iter *gtk.TextIter, _ *gdk.Rectangle, _ uint, _ gdk.ModifierType, _ int) {
		d.toggleFold(iter.Line())
	})
	motion := gtk.NewEventControllerMotion()
	motion.ConnectMotion(func(_, y float64) { d.hoverFold(d.lineAtY(y)) })
	motion.ConnectLeave(func() { d.hoverFold(-1) })
	r.AddController(motion)
	// After the numbers, before the marks of what changed.
	gutter.Insert(r, 50)
}

// fitNumbers makes the column of numbers as wide as the last line's.
func (d *document) fitNumbers() {
	digits := max(len(strconv.Itoa(d.buf.LineCount())), 2)
	if digits == d.fold.digits {
		return
	}
	d.fold.digits = digits
	r := d.fold.numbers
	// Not while the margin is being drawn, which is when this is called.
	glib.IdleAdd(func() {
		if width, _ := r.Measure(strings.Repeat("8", digits)); width > 0 {
			r.SetSizeRequest(width+10, -1)
		}
	})
}

// showNumbers shows or hides the line numbers.
func (d *document) showNumbers(on bool) {
	if d.fold.numbers != nil {
		d.fold.numbers.SetVisible(on)
	}
}

// lineAtY is the line drawn at a height of the margin.
func (d *document) lineAtY(y float64) int {
	_, bufferY := d.view.WindowToBufferCoords(gtk.TextWindowWidget, 0, int(y))
	iter, _ := d.view.LineAtY(bufferY)
	return iter.Line()
}

// hidden reports whether a line is inside a collapsed block.
func (d *document) hidden(line int) bool {
	iter, ok := d.buf.IterAtLine(line)
	return ok && iter.HasTag(d.fold.tag)
}

// hoverFold makes the block that starts on line stand out, and no
// block when line starts none or the block is already collapsed.
func (d *document) hoverFold(line int) {
	r, ok := foldAt(d.fold.ranges, line)
	if !ok || d.folded(line) {
		line = -1
	}
	if line == d.fold.hovered {
		return
	}
	d.fold.hovered = line
	start, end := d.buf.Bounds()
	d.buf.RemoveTag(d.fold.hover, start, end)
	if line < 0 {
		return
	}
	from, _ := d.buf.IterAtLine(r.StartLine)
	// The block's last line is the one before the brace that closes it.
	to := d.lineEnd(min(r.EndLine+1, d.buf.LineCount()-1))
	to.ForwardChar()
	d.buf.ApplyTag(d.fold.hover, from, to)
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

// lineStart returns the iterator at the start of a line, or at the end
// of the text when there is no such line.
func (d *document) lineStart(line int) *gtk.TextIter {
	if iter, ok := d.buf.IterAtLine(line); ok {
		return iter
	}
	return d.buf.EndIter()
}

// folded reports whether the block opened on line is collapsed: the line
// after it is hidden.
//
// What is hidden is whole lines, each with its line break. Hiding from
// the end of one line to the end of another, as was done before, left a
// line whose break alone could be seen: an empty row in the middle of
// the collapsed block.
func (d *document) folded(line int) bool {
	return line+1 < d.buf.LineCount() && d.lineStart(line+1).HasTag(d.fold.tag)
}

// toggleFold collapses or expands the block that starts on line.
func (d *document) toggleFold(line int) {
	d.hoverFold(-1)
	if d.folded(line) {
		start := d.lineStart(line + 1)
		end := start.Copy()
		end.ForwardToTagToggle(d.fold.tag)
		d.buf.RemoveTag(d.fold.tag, start, end)
	} else {
		r, ok := foldAt(d.fold.ranges, line)
		if !ok {
			return
		}
		start, end := d.lineStart(r.StartLine+1), d.lineStart(r.EndLine+1)
		// A cursor left inside hidden text would type where the user
		// cannot see; park it on the line that stays visible.
		cursor := d.buf.IterAtMark(d.buf.GetInsert())
		if cursor.Compare(start) >= 0 && cursor.Compare(end) < 0 {
			d.buf.PlaceCursor(d.lineEnd(r.StartLine))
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
	if !iter.HasTag(d.fold.tag) {
		return
	}
	start, end := iter.Copy(), iter.Copy()
	if !start.StartsTag(d.fold.tag) {
		start.BackwardToTagToggle(d.fold.tag)
	}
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
			// What is hidden begins on the line after the block's first.
			_, isBlock := foldAt(d.fold.ranges, iter.Line()-1)
			if !isBlock || !iter.StartsLine() {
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

// drawFoldMarks draws the margin again, after what it shows changed.
func (d *document) drawFoldMarks() {
	// The hints of lines that went out of sight go with them.
	if d.hint.provider != nil {
		d.showHints(d.hint.lines)
	}
	for _, r := range []*gtksource.GutterRendererText{d.fold.column, d.fold.numbers} {
		if r != nil {
			r.QueueDraw()
		}
	}
}

// visibleText is the document as displayed, without collapsed lines.
func (d *document) visibleText() string {
	start, end := d.buf.Bounds()
	return d.buf.Text(start, end, false)
}
