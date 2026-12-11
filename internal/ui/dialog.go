package ui

import (
	"strings"

	"github.com/diamondburned/gotk4/pkg/gtk/v4"

	"github.com/gtcesar/pudim/internal/product"
)

// choose shows a modal question over parent with one button per label and
// calls done with the index of the button pressed, or -1 if the dialog was
// dismissed. The last label is styled as the suggested action.
//
// GtkAlertDialog would be the natural widget, but the binding has no
// constructor for it, so this is a small modal window instead.
func choose(parent *gtk.Window, message, detail string, labels []string, done func(choice int)) {
	dlg := gtk.NewWindow()
	dlg.SetTransientFor(parent)
	dlg.SetModal(true)
	dlg.SetResizable(false)
	dlg.SetTitle(product.Name)

	box := gtk.NewBox(gtk.OrientationVertical, 12)
	box.SetMarginTop(20)
	box.SetMarginBottom(16)
	box.SetMarginStart(20)
	box.SetMarginEnd(20)

	title := gtk.NewLabel(message)
	title.AddCSSClass("title-4")
	title.SetXAlign(0)
	title.SetWrap(true)
	title.SetMaxWidthChars(60)
	box.Append(title)
	var detailLabel *gtk.Label
	if detail != "" {
		body := gtk.NewLabel(detail)
		body.SetXAlign(0)
		body.SetWrap(true)
		body.SetMaxWidthChars(60)
		body.SetSelectable(true)
		box.Append(body)
		detailLabel = body
	}

	choice := -1
	var first *gtk.Button
	buttons := gtk.NewBox(gtk.OrientationHorizontal, 8)
	buttons.SetHAlign(gtk.AlignEnd)
	buttons.SetMarginTop(8)
	for i, label := range labels {
		b := gtk.NewButtonWithLabel(label)
		if i == len(labels)-1 {
			b.AddCSSClass("suggested-action")
			dlg.SetDefaultWidget(b)
		}
		if i == 0 {
			first = b
		}
		b.ConnectClicked(func() {
			choice = i
			dlg.Close()
		})
		buttons.Append(b)
	}
	box.Append(buttons)
	dlg.SetChild(box)

	// close-request fires for buttons and for dismissal alike, so done is
	// called exactly once from here.
	dlg.ConnectCloseRequest(func() bool {
		if done != nil {
			done(choice)
		}
		return false
	})
	dlg.Present()
	// Focus goes to the first button, the one that does nothing. Left to
	// GTK it lands on the selectable text, which then shows up fully
	// selected; and it must be moved after the window is presented.
	if first != nil {
		dlg.SetFocus(first)
	}
	if detailLabel != nil {
		detailLabel.SelectRegion(0, 0)
	}
}

// showError reports a failure the user needs to know about.
func showError(parent *gtk.Window, message string, err error) {
	choose(parent, message, err.Error(), []string{"OK"}, nil)
}

// closeModals dismisses every open dialog without choosing anything, as the
// user closing them would. The self-test uses it.
func closeModals() int {
	n := 0
	for _, top := range gtk.WindowListToplevels() {
		if win, ok := top.(*gtk.Window); ok && win.Modal() {
			win.Close()
			n++
		}
	}
	return n
}

// prompt asks for one line of text. done is called with the trimmed text
// only if the user confirms with something in the field.
func prompt(parent *gtk.Window, message, initial, action string, done func(text string)) {
	dlg := gtk.NewWindow()
	dlg.SetTransientFor(parent)
	dlg.SetModal(true)
	dlg.SetResizable(false)
	dlg.SetTitle(product.Name)

	title := gtk.NewLabel(message)
	title.AddCSSClass("title-4")
	title.SetXAlign(0)
	entry := gtk.NewEntry()
	entry.SetText(initial)
	entry.SetWidthChars(40)

	confirm := func() {
		text := strings.TrimSpace(entry.Text())
		if text == "" {
			return
		}
		dlg.Close()
		done(text)
	}
	entry.ConnectActivate(confirm)
	cancel := gtk.NewButtonWithLabel("Cancel")
	cancel.ConnectClicked(dlg.Close)
	ok := gtk.NewButtonWithLabel(action)
	ok.AddCSSClass("suggested-action")
	ok.ConnectClicked(confirm)
	buttons := gtk.NewBox(gtk.OrientationHorizontal, 8)
	buttons.SetHAlign(gtk.AlignEnd)
	buttons.Append(cancel)
	buttons.Append(ok)

	box := gtk.NewBox(gtk.OrientationVertical, 12)
	box.SetMarginTop(20)
	box.SetMarginBottom(16)
	box.SetMarginStart(20)
	box.SetMarginEnd(20)
	box.Append(title)
	box.Append(entry)
	box.Append(buttons)
	dlg.SetChild(box)
	dlg.Present()
	entry.GrabFocus()
}
