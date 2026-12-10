package ui

import (
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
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
	dlg.SetTitle("GoForge")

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
	if detail != "" {
		body := gtk.NewLabel(detail)
		body.SetXAlign(0)
		body.SetWrap(true)
		body.SetMaxWidthChars(60)
		body.SetSelectable(true)
		box.Append(body)
	}

	choice := -1
	buttons := gtk.NewBox(gtk.OrientationHorizontal, 8)
	buttons.SetHAlign(gtk.AlignEnd)
	buttons.SetMarginTop(8)
	for i, label := range labels {
		b := gtk.NewButtonWithLabel(label)
		if i == len(labels)-1 {
			b.AddCSSClass("suggested-action")
			dlg.SetDefaultWidget(b)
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
