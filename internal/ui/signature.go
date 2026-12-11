package ui

import (
	"context"
	"strings"
	"time"

	"github.com/diamondburned/gotk4/pkg/gdk/v4"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
)

// signatureState is the small box above the cursor that shows the
// signature of the call being typed, with the current parameter in bold.
type signatureState struct {
	pop   *gtk.Popover
	label *gtk.Label
	// request numbers the questions put to gopls; only the answer to
	// the latest one is shown.
	request int
	// text is what the box shows, kept for the self-test.
	text string
}

// enableSignature shows the signature while the cursor is inside the
// arguments of a call. It appears when "(" or "," is typed, follows the
// cursor from one argument to the next, and goes away when the cursor
// leaves the call, on Escape, and when the editor loses focus.
func (d *document) enableSignature() {
	if !d.isGo() || d.readOnly {
		return
	}
	d.buf.ConnectChanged(func() { d.scheduleSignature(true) })
	d.buf.NotifyProperty("cursor-position", func() {
		if d.sig.pop != nil && d.sig.pop.Visible() {
			d.scheduleSignature(false)
		}
	})
	keys := gtk.NewEventControllerKey()
	keys.ConnectKeyPressed(func(keyval, _ uint, _ gdk.ModifierType) bool {
		if keyval == gdk.KEY_Escape {
			d.hideSignature()
		}
		return false // Escape keeps whatever else it does
	})
	d.view.AddController(keys)
	focus := gtk.NewEventControllerFocus()
	focus.ConnectLeave(d.hideSignature)
	d.view.AddController(focus)
}

func (d *document) hideSignature() {
	d.sig.request++
	d.sig.text = ""
	if d.sig.pop != nil {
		d.sig.pop.Popdown()
	}
}

// closeSignature detaches the box when the document is closed: a popover
// must not outlive its parent.
func (d *document) closeSignature() {
	d.sig.request++
	if d.sig.pop != nil {
		d.sig.pop.Unparent()
		d.sig.pop = nil
	}
}

// scheduleSignature asks gopls shortly after the last change. typed says
// the text changed; when the box is not showing, only "(" and "," open it.
func (d *document) scheduleSignature(typed bool) {
	d.sig.request++
	request := d.sig.request
	glib.TimeoutAdd(120, func() bool {
		if request != d.sig.request || d.client == nil {
			return false
		}
		cursor := d.buf.IterAtMark(d.buf.GetInsert())
		showing := d.sig.pop != nil && d.sig.pop.Visible()
		if !showing {
			before := cursor.Copy()
			if !typed || !before.BackwardChar() || !strings.ContainsRune("(,", rune(before.Char())) {
				return false
			}
		}
		client, path, pos := d.client, d.path, d.lspPosition(cursor)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			sig, err := client.SignatureHelp(ctx, path, pos)
			glib.IdleAdd(func() {
				if request != d.sig.request {
					return
				}
				if err != nil || sig == nil {
					d.hideSignature()
					return
				}
				markup := glib.MarkupEscapeText(sig.Label)
				if sig.ParamEnd > sig.ParamStart {
					markup = glib.MarkupEscapeText(sig.Label[:sig.ParamStart]) + "<b>" +
						glib.MarkupEscapeText(sig.Label[sig.ParamStart:sig.ParamEnd]) + "</b>" +
						glib.MarkupEscapeText(sig.Label[sig.ParamEnd:])
				}
				if line, _, _ := strings.Cut(sig.Doc, "\n"); line != "" {
					markup += "\n<span alpha=\"65%\">" + glib.MarkupEscapeText(line) + "</span>"
				}
				d.showSignature(markup)
			})
		}()
		return false
	})
}

func (d *document) showSignature(markup string) {
	if d.sig.pop == nil {
		d.sig.label = gtk.NewLabel("")
		d.sig.label.AddCSSClass("monospace")
		d.sig.label.SetXAlign(0)
		d.sig.label.SetWrap(true)
		d.sig.label.SetMaxWidthChars(hoverMaxWidth)
		d.sig.pop = gtk.NewPopover()
		d.sig.pop.SetParent(d.view)
		d.sig.pop.SetPosition(gtk.PosTop)
		d.sig.pop.SetHasArrow(false)
		// It informs and nothing else: typing goes on in the editor.
		d.sig.pop.SetAutohide(false)
		d.sig.pop.SetCanFocus(false)
		d.sig.pop.SetCanTarget(false)
		d.sig.pop.SetChild(d.sig.label)
	}
	d.sig.text = markup
	d.sig.label.SetMarkup(markup)
	cursor := d.view.IterLocation(d.buf.IterAtMark(d.buf.GetInsert()))
	x, y := d.view.BufferToWindowCoords(gtk.TextWindowWidget, cursor.X(), cursor.Y())
	rect := gdk.NewRectangle(x, y, max(cursor.Width(), 1), cursor.Height())
	d.sig.pop.SetPointingTo(&rect)
	d.sig.pop.Popup()
}
