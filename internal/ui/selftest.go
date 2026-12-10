package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/diamondburned/gotk4/pkg/glib/v2"
)

// selfTest drives the window the way a person would and prints what
// happened, so the UI can be checked without anyone at the keyboard. It runs
// when GOFORGE_SELFTEST is set and expects a project with a main.go that
// imports "os". It edits and saves that file: point it at a scratch copy.
func selfTest(w *window) {
	say := func(format string, args ...any) { fmt.Printf("selftest: "+format+"\n", args...) }
	fail := func(format string, args ...any) {
		say("FAIL "+format, args...)
		w.closing = true
		w.app.Quit()
	}

	// Tree: lazy expansion must add rows.
	before := w.tree.model.NItems()
	expanded := false
	for i := uint(0); i < before; i++ {
		if row := w.tree.model.Row(i); row != nil && row.IsExpandable() {
			w.tree.activate(i)
			expanded = true
			break
		}
	}
	say("tree rows=%d, after expanding a directory=%d (expanded=%v)", before, w.tree.model.NItems(), expanded)

	// Tabs: opening twice must reuse the tab; a second file adds one.
	mainGo := filepath.Join(w.root, "main.go")
	w.openFile(mainGo)
	w.openFile(mainGo)
	w.openFile(filepath.Join(w.root, "go.mod"))
	say("tabs=%d after opening main.go twice and go.mod", w.notebook.NPages())
	w.openFile(mainGo)

	d := w.find(mainGo)
	if d == nil {
		fail("main.go did not open")
		return
	}
	say("title=%q modified=%v", d.title(), d.buf.Modified())

	// Edit: the title must show the unsaved marker.
	_, end := d.buf.Bounds()
	d.buf.Insert(end, "\nvar _ = os.")
	say("after edit title=%q modified=%v", d.title(), d.buf.Modified())

	// Completion needs gopls, which starts asynchronously.
	tries := 0
	glib.TimeoutAdd(100, func() bool {
		tries++
		if d.client == nil {
			if tries > 150 {
				fail("gopls never attached")
				return false
			}
			return true
		}
		_, end := d.buf.Bounds()
		d.buf.PlaceCursor(end)
		d.view.GrabFocus()
		d.view.Completion().Show()

		glib.TimeoutAdd(1500, func() bool {
			// Finish the line so the file stays valid Go, then save.
			_, end := d.buf.Bounds()
			d.buf.Insert(end, "Args\n")
			ok := w.save(d)
			disk, _ := os.ReadFile(mainGo)
			say("save ok=%v title=%q modified=%v on-disk has edit=%v",
				ok, d.title(), d.buf.Modified(), strings.Contains(string(disk), "var _ = os.Args"))

			w.closeDoc(d)
			say("tabs=%d after closing main.go", w.notebook.NPages())

			// Binary files must be refused, not opened. This raises a modal
			// error dialog, so it goes last: a modal would steal focus from
			// the completion popup.
			bin := filepath.Join(w.root, "blob.bin")
			if os.WriteFile(bin, []byte{0xff, 0x00, 0xfe}, 0o644) == nil {
				w.openFile(bin)
				say("tabs=%d after trying to open a binary file", w.notebook.NPages())
				os.Remove(bin)
			}
			w.app.Quit()
			return false
		})
		return false
	})
}
