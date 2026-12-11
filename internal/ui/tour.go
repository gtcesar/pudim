package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"

	"github.com/gtcesar/pudim/internal/product"
	"github.com/gtcesar/pudim/internal/runner"
)

// tourDir, when PUDIM_TOUR names a folder, makes the window walk through
// its own screens and save a picture of each there, then quit. The
// pictures are drawn by GTK from the widgets, not taken from the
// screen, so it works with the display off or locked: it is how the
// look of every page is checked when nobody is at the machine, and how
// pictures for the documentation are made. It runs tests, a merge and
// the debugger on the project it is given: point it at a scratch copy
// with a branch called "feature" that conflicts with the current one.
var tourDir = product.Getenv("TOUR")

// shoot saves a picture of every window the application has open:
// name.png for the project window, name-dialog1.png and so on for dialogs.
// Popovers are surfaces of their own and are not in the picture.
func shoot(dir, name string) {
	n := 0
	for _, top := range gtk.WindowListToplevels() {
		file := filepath.Join(dir, name+".png")
		win, ok := top.(*gtk.Window)
		if ok {
			// A dialog: the project window is an application window.
			n++
			file = filepath.Join(dir, fmt.Sprintf("%s-dialog%d.png", name, n))
		} else if aw, isApp := top.(*gtk.ApplicationWindow); isApp {
			win, ok = &aw.Window, true
		}
		if !ok || !win.IsVisible() || win.Width() == 0 {
			continue
		}
		if err := shootWindow(win, file); err != nil {
			fmt.Printf("tour: %s: %v\n", name, err)
			continue
		}
		fmt.Printf("tour: %s\n", file)
	}
}

// tour is the walk. Each step does something and says how long to let
// the window settle before its picture is taken.
func tour(w *window) {
	dir := tourDir
	if err := os.MkdirAll(dir, 0o755); err != nil {
		fmt.Println("tour:", err)
		w.app.Quit()
		return
	}
	type step struct {
		name string
		wait uint
		do   func()
	}
	file := func(rel string) string { return filepath.Join(w.root, filepath.FromSlash(rel)) }
	steps := []step{{"01-welcome", 1500, func() {}}}
	steps = append(steps, step{"02-editor-hints", 9000, func() { w.openFileAt(file("main.go"), 18, 1, false) }})
	for i, page := range sidePages {
		name := page.name
		steps = append(steps, step{fmt.Sprintf("03-%d-side-%s", i, name), 3000, func() {
			if b := w.rail[name]; b != nil {
				b.SetActive(true)
			}
		}})
	}
	steps = append(steps, step{"04-files-again", 1000, func() {
		if b := w.rail[sidePages[0].name]; b != nil {
			b.SetActive(true)
		}
		w.openFileAt(file("main.go"), 18, 1, false)
	}})
	for i := 0; i < w.run.bottom.NPages(); i++ {
		steps = append(steps, step{fmt.Sprintf("05-%d-bottom", i), 2500, func() { w.run.bottom.SetCurrentPage(i) }})
	}
	steps = append(steps,
		step{"06-tests-coverage", 25000, func() { w.run.tests.startCover() }},
		step{"07-coverage-in-editor", 2500, func() { w.openFileAt(file("shapes/shapes.go"), 20, 1, false) }},
		step{"08-test-file-menu", 2000, func() { w.openFileAt(file("shapes/shapes_test.go"), 6, 1, false) }},
		step{"09-git-page", 4000, func() {
			w.showCoverage(nil)
			if b := w.rail["git"]; b != nil {
				b.SetActive(true)
			}
		}},
		step{"10-merge-conflict", 8000, func() { w.git.mergeBranch("feature") }},
		step{"11-merge-kept-both", 2000, func() { w.conflicts.keep("both") }},
		step{"12-merge-aborted", 6000, func() { w.git.doAbortMerge() }},
		step{"13-debug-paused", 40000, func() {
			w.openFileAt(file("main.go"), 22, 1, false)
			w.dbg.setCondition(file("main.go"), 22, "i == 1")
			w.dbg.toggle(file("main.go"), 26)
			w.dbg.startWith(runner.Config{Dir: w.root, Package: "."}, false)
		}},
		step{"14-debug-ended", 6000, func() {
			w.dbg.setCondition(file("main.go"), 22, "")
			w.dbg.toggle(file("main.go"), 22)
			w.dbg.toggle(file("main.go"), 26)
			w.run.stop()
		}},
	)
	// Dialogs are windows of their own; each is closed before the next
	// step so that the pictures do not pile up.
	closeDialogs := func() {
		for _, top := range gtk.WindowListToplevels() {
			if win, ok := top.(*gtk.Window); ok && win.IsVisible() {
				win.Close()
			}
		}
	}
	for i, d := range []struct {
		name string
		open func()
	}{
		{"goto-anything", w.showGoto},
		{"run-configuration", w.run.editConfig},
		{"new-file", w.newFile},
		{"delete-file", func() {
			w.rail[sidePages[0].name].SetActive(true)
			w.tree.reveal(file("notes.txt"))
			w.deleteSelected()
		}},
		{"db-connection", func() { w.db.edit(nil) }},
		{"rename-symbol", func() {
			w.openFileAt(file("main.go"), 13, 6, false)
			w.win.ActivateAction("win.rename-symbol", nil)
		}},
		{"find-bar", func() { w.win.ActivateAction("win.find", nil) }},
	} {
		steps = append(steps,
			step{fmt.Sprintf("15-%d-%s", i, d.name), 2500, d.open},
			step{fmt.Sprintf("15-%d-closed", i), 300, closeDialogs},
		)
	}
	steps = append(steps,
		step{"16-minimap-and-spaces", 2500, func() {
			w.openFileAt(file("shapes/shapes.go"), 22, 1, false)
			w.setMinimap(true)
			w.setWhitespace(true)
		}},
		step{"16-view-closed", 300, func() {
			w.setMinimap(false)
			w.setWhitespace(false)
		}},
	)
	var run func(i int)
	run = func(i int) {
		if i == len(steps) {
			fmt.Println("tour: done")
			w.closing = true
			w.app.Quit()
			return
		}
		s := steps[i]
		s.do()
		glib.TimeoutAdd(s.wait, func() bool {
			if !strings.HasSuffix(s.name, "-closed") {
				shoot(dir, s.name)
			}
			run(i + 1)
			return false
		})
	}
	run(0)
}
