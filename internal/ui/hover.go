package ui

import (
	"context"
	"strings"
	"time"

	"github.com/diamondburned/gotk4/pkg/gdk/v4"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
)

// hoverState remembers the last symbol asked about, so moving the pointer
// within one identifier costs one request and the tooltip query, which GTK
// repeats often, never waits for gopls.
type hoverState struct {
	version int // document version the answer is for
	word    int // buffer offset where the hovered word starts
	text    string
	pending bool
}

const (
	hoverMaxLines = 24
	hoverMaxWidth = 90
)

// enableHover shows gopls's description of the symbol under the pointer as
// a tooltip, and makes Ctrl+click or Cmd+click go to its definition.
func (d *document) enableHover(w *window) {
	d.view.SetHasTooltip(true)
	d.view.ConnectQueryTooltip(func(x, y int, keyboard bool, tip *gtk.Tooltip) bool {
		if keyboard {
			return false
		}
		iter, ok := d.iterAtPointer(float64(x), float64(y))
		if !ok {
			return false
		}
		text, ready := d.hoverText(iter)
		if !ready || text == "" {
			return false
		}
		label := gtk.NewLabel(text)
		label.AddCSSClass("monospace")
		label.SetXAlign(0)
		label.SetWrap(true)
		label.SetMaxWidthChars(hoverMaxWidth)
		tip.SetCustom(label)
		return true
	})

	click := gtk.NewGestureClick()
	click.SetButton(1)
	// Capture, so the click is seen before the text view moves the cursor
	// or starts a selection.
	click.SetPropagationPhase(gtk.PhaseCapture)
	click.ConnectPressed(func(_ int, x, y float64) {
		if click.CurrentEventState()&(gdk.ControlMask|gdk.MetaMask) == 0 {
			return
		}
		iter, ok := d.iterAtPointer(x, y)
		if !ok {
			return
		}
		click.SetState(gtk.EventSequenceClaimed)
		d.buf.PlaceCursor(iter)
		w.gotoDefinition()
	})
	d.view.AddController(click)
}

// iterAtPointer maps widget coordinates to the character under them. It
// reports false over blank space.
func (d *document) iterAtPointer(x, y float64) (*gtk.TextIter, bool) {
	bx, by := d.view.WindowToBufferCoords(gtk.TextWindowWidget, int(x), int(y))
	iter, ok := d.view.IterAtLocation(bx, by)
	if !ok || !(iter.InsideWord() || iter.StartsWord()) {
		return nil, false
	}
	return iter, true
}

// hoverText returns the description of the word at iter if it is already
// known. Otherwise it asks gopls in the background and, when the answer
// arrives, has GTK query the tooltip again.
func (d *document) hoverText(iter *gtk.TextIter) (text string, ready bool) {
	if d.client == nil {
		return "", false
	}
	start := iter.Copy()
	if !start.StartsWord() {
		start.BackwardWordStart()
	}
	word, version := start.Offset(), d.version
	if d.hover.version == version && d.hover.word == word {
		return d.hover.text, !d.hover.pending
	}
	d.hover = hoverState{version: version, word: word, pending: true}

	client, path, pos := d.client, d.path, d.lspPosition(iter)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		text, _ := client.Hover(ctx, path, pos)
		glib.IdleAdd(func() {
			// The pointer may have moved on, or the text changed.
			if d.hover.version != version || d.hover.word != word {
				return
			}
			d.hover.text, d.hover.pending = clipHover(text), false
			if d.hover.text != "" {
				d.view.TriggerTooltipQuery()
			}
		})
	}()
	return "", false
}

// clipHover keeps a tooltip to a readable size: package documentation can
// run to hundreds of lines.
func clipHover(text string) string {
	lines := strings.Split(text, "\n")
	if len(lines) > hoverMaxLines {
		lines = append(lines[:hoverMaxLines], "…")
	}
	return strings.Join(lines, "\n")
}
