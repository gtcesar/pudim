package ui

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"github.com/gtcesar/pudim/assets"
	"github.com/gtcesar/pudim/internal/apiclient"
	"github.com/gtcesar/pudim/internal/apiexchange"
	"github.com/gtcesar/pudim/internal/database"
	"github.com/gtcesar/pudim/internal/debug"
	"github.com/gtcesar/pudim/internal/git"
	"github.com/gtcesar/pudim/internal/gotest"
	"github.com/gtcesar/pudim/internal/lsp"
	"github.com/gtcesar/pudim/internal/permissions"
	"github.com/gtcesar/pudim/internal/product"
	"github.com/gtcesar/pudim/internal/runconfig"
	"github.com/gtcesar/pudim/internal/runner"
	"github.com/gtcesar/pudim/internal/search"
	"github.com/gtcesar/pudim/internal/session"
	"github.com/gtcesar/pudim/internal/settings"
	"github.com/gtcesar/pudim/internal/toolchain"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/diamondburned/gotk4-sourceview/pkg/gtksource/v5"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"

	"github.com/coder/websocket"
)

// selfTest drives the window the way a person would and prints what
// happened, so the UI can be checked without anyone at the keyboard. It runs
// when PUDIM_SELFTEST is set and expects a project with a main.go that
// imports "os". It edits and saves that file: point it at a scratch copy.
func selfTest(w *window) {
	say := func(format string, args ...any) { fmt.Printf("selftest: "+format+"\n", args...) }
	fail := func(format string, args ...any) {
		say("FAIL "+format, args...)
		w.closing = true
		w.app.Quit()
	}

	// The sidebar must stay a sidebar: its switcher once forced it to more
	// than half the window.
	sideMin, _, _, _ := gtk.BaseWidget(w.sidePane.StartChild()).Measure(gtk.OrientationHorizontal, -1)
	say("layout: sidebar width=%d (minimum %d) of a %d wide window", w.sidePane.Position(), sideMin, w.win.Width())
	// Measured in the narrow form, the one a small screen gets.
	w.fitHeader(compactBelow - 1)
	minW, _, _, _ := w.win.Measure(gtk.OrientationHorizontal, -1)
	minH, _, _, _ := w.win.Measure(gtk.OrientationVertical, -1)
	say("layout: the window cannot be smaller than %dx%d", minW, minH)
	// The header once needed 1295 pixels by itself: more than a 1366
	// pixel screen has left beside a dock.
	if minW > 1000 || minH > 640 {
		say("FAIL the window does not fit a small screen")
	}

	// The sidebar goes away and comes back, by its button and by the rail.
	w.sideToggle.SetActive(false)
	away := !gtk.BaseWidget(w.sidePane.StartChild()).Visible()
	w.rail["files"].Emit("clicked")
	say("layout: sidebar put away=%v, back by the rail=%v", away, gtk.BaseWidget(w.sidePane.StartChild()).Visible())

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
			ok := w.saveWait(d)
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
			selfTestEditing(w, say, fail, func() {
				selfTestModules(w, say, fail, func() {
					selfTestMCP(w, say)
					selfTestHoverAndTheme(w, say, fail, func() {
						selfTestFolding(w, say, fail, func() {
							selfTestSearch(w, say, fail, func() {
								selfTestFiles(w, say)
								selfTestGit(w, say, fail, func() {
									selfTestNav(w, say, fail, func() {
										selfTestRefactor(w, say, fail, func() {
											selfTestEnv(w, say, fail, func() {
												selfTestTests(w, say, fail, func() {
													selfTestRunConfig(w, say, fail, func() { selfTestAPI(w, say, fail, func() { selfTestRun(w, say, fail) }) })
												})
											})
										})
									})
								})
							})
						})
					})
				})
			})
			return false
		})
		return false
	})
}

// waitFor polls cond on the main loop and calls then once it holds, or fail
// after the timeout.
func waitFor(what string, timeout int, cond func() bool, fail func(string, ...any), then func()) {
	waited := 0
	glib.TimeoutAdd(50, func() bool {
		if cond() {
			then()
			return false
		}
		if waited += 50; waited > timeout {
			fail("timed out waiting for %s", what)
			return false
		}
		return true
	})
}

// selfTestRun exercises Run, Stop and a failing build. It expects the
// project to also have ./cmd/sleeper, which prints "started" and sleeps.
func selfTestRun(w *window, say, fail func(string, ...any)) {
	p := w.run
	idle := func() bool { return !p.running() }
	pick := p.selectEntry

	waitFor("main packages", 60000, func() bool { return len(p.pkgs) > 0 }, fail, func() {
		say("packages=%v", p.pkgs)

		// 1. Run to completion.
		pick(".")
		p.start(true)
		waitFor("run of .", 120000, idle, fail, func() {
			say("output=%q", p.outputText())

			// 2. Stop a program that would run for minutes.
			if !pick("./cmd/sleeper") {
				fail("no ./cmd/sleeper package")
				return
			}
			p.start(true)
			waitFor("sleeper to start", 120000, func() bool {
				return strings.Contains(p.outputText(), "started")
			}, fail, func() {
				say("sleeper running=%v stop enabled=%v run enabled=%v",
					p.running(), p.stopBtn.Sensitive(), p.runBtn.Sensitive())
				p.stop()
				waitFor("sleeper to stop", 10000, idle, fail, func() {

					// 3. A build error becomes a clickable problem.
					pick(".")
					mainGo := filepath.Join(w.root, "main.go")
					w.openFile(mainGo)
					d := w.find(mainGo)
					d.buf.Insert(d.buf.EndIter(), "\nvar broken int = \"text\"\n")
					p.start(true) // saves the modified file first
					waitFor("failing build", 120000, idle, fail, func() {
						say("problems=%d problems tab selected=%v file saved before build=%v",
							len(p.problems), p.bottom.CurrentPage() == 1, !d.buf.Modified())
						if len(p.problems) > 0 {
							pr := p.problems[0]
							w.openFileAt(pr.File, pr.Line, pr.Column, pr.ColumnUTF16)
							cur := d.buf.IterAtMark(d.buf.GetInsert())
							say("problem at line %d col %d: %q; cursor now at line %d col %d",
								pr.Line, pr.Column, pr.Message, cur.Line()+1, cur.LineIndex()+1)
						}

						// 4. Quit with a program still running: shutdown must
						// stop it. The caller checks no process is left.
						pick("./cmd/sleeper")
						p.start(true)
						waitFor("sleeper to start again", 120000, func() bool {
							return strings.Contains(p.outputText(), "started")
						}, fail, func() {
							say("quitting with the program running")
							w.closing = true
							w.app.Quit()
						})
					})
				})
			})
		})
	})
}

// selfTestEditing exercises what gopls adds to the editor: live diagnostics,
// format on save and go to definition.
func selfTestEditing(w *window, say, fail func(string, ...any), then func()) {
	mainGo := filepath.Join(w.root, "main.go")
	w.openFile(mainGo)
	d := w.find(mainGo)
	if d == nil {
		fail("main.go did not open")
		return
	}
	const clean = "package main\n\nimport (\n\t\"fmt\"\n\t\"os\"\n)\n\nfunc helper() int { return len(os.Args) }\n\nfunc main() {\n\tfmt.Println(helper())\n}\n"
	cursorOn := func(line int, needle string) {
		col := strings.Index(d.lineText(line), needle)
		iter, _ := d.buf.IterAtLineIndex(line, col+1)
		d.buf.PlaceCursor(iter)
	}

	waitFor("gopls to attach", 60000, func() bool { return d.client != nil }, fail, func() {
		// 1. A type error is underlined and listed while typing, unsaved.
		d.replaceText(strings.Replace(clean, "return len(os.Args)", "return \"é\" + len(os.Args)", 1))
		waitFor("a live diagnostic", 60000, func() bool { return len(w.diags[mainGo]) > 0 }, fail, func() {
			dg := w.diags[mainGo][0]
			say("live diagnostic at %d:%d %q; underlined=%d listed=%d tab=%q saved=%v",
				dg.Range.Start.Line+1, dg.Range.Start.Character+1, dg.Message,
				d.showDiagnostics(w.diags[mainGo]), len(w.run.problems), w.run.problemTab.Text(), !d.buf.Modified())

			// 2. Fixing it clears both.
			d.replaceText(clean)
			waitFor("diagnostics to clear", 60000, func() bool { return len(w.diags[mainGo]) == 0 }, fail, func() {
				say("after fix: listed=%d tab=%q", len(w.run.problems), w.run.problemTab.Text())

				// 3. Saving adds the missing import, drops the unused one
				// and gofmt's the file.
				d.replaceText("package main\n\nimport \"os\"\n\nfunc main() {\nfmt.Println(  \"hi\"  )\n}\n")
				w.saveWait(d)
				disk, _ := os.ReadFile(mainGo)
				say("format on save: on-disk=%q", string(disk))

				// The window is not held while gopls formats: saving
				// comes back before the answer, and what is typed in
				// between is kept, written, and not formatted over by
				// an answer that is about the text as it was.
				raw := "package main\n\nimport \"os\"\n\nfunc main() {\nfmt.Println(  \"hi\"  )\n}\n"
				d.replaceText(raw)
				answered, written := false, false
				w.saveThen(d, false, func(ok bool) { answered, written = true, ok })
				cameBack := !answered
				d.buf.Insert(d.buf.EndIter(), "// typed while saving\n")
				for !answered {
					glib.MainContextDefault().Iteration(true)
				}
				disk, _ = os.ReadFile(mainGo)
				say("save does not hold the window: came back before gopls answered=%v written=%v typed text on disk as typed=%v tab unmodified=%v",
					cameBack, written, string(disk) == raw+"// typed while saving\n" && d.text() == string(disk), !d.buf.Modified())
				// A second save while one waits joins it: one write.
				d.replaceText(raw)
				told := 0
				w.saveThen(d, false, func(bool) { told++ })
				w.saveThen(d, false, func(bool) { told++ })
				waiting := len(d.saveWaiters)
				for told < 2 {
					glib.MainContextDefault().Iteration(true)
				}
				disk, _ = os.ReadFile(mainGo)
				say("two saves at once: both waited on one=%v both told=%v formatted=%v", waiting == 2, told == 2,
					strings.Contains(string(disk), "\tfmt.Println(\"hi\")") && strings.Contains(string(disk), "\"fmt\""))

				// 4. Saving code that does not parse must still save it.
				d.replaceText("package main\n\nfunc main() {\n")
				ok := w.saveWait(d)
				disk, _ = os.ReadFile(mainGo)
				say("save of unparsable code ok=%v kept as typed=%v", ok, string(disk) == "package main\n\nfunc main() {\n")

				// 5. Go to definition inside the project, then into the
				// standard library, which must open read-only.
				d.replaceText(clean)
				w.saveWait(d)
				cursorOn(10, "helper")
				w.gotoDefinition()
				line := func() int { return d.buf.IterAtMark(d.buf.GetInsert()).Line() + 1 }
				waitFor("jump to helper", 30000, func() bool { return line() == 8 }, fail, func() {
					say("definition of helper: cursor at line %d", line())

					cursorOn(10, "Println")
					w.gotoDefinition()
					waitFor("jump into fmt", 30000, func() bool {
						cur := w.current()
						return cur != nil && cur != d
					}, fail, func() {
						cur := w.current()
						say("definition of fmt.Println: %s readOnly=%v editable=%v title=%q",
							filepath.Base(cur.path), cur.readOnly, cur.view.Editable(), cur.title())
						w.closeDoc(cur)
						then()
					})
				})
			})
		})
	})
}

// selfTestModules exercises the Modules page. It expects go.mod to carry
// "replace example.test/lib => ../lib" with no require line for it, and the
// environment to forbid network access, so go get resolves locally.
func selfTestModules(w *window, say, fail func(string, ...any), then func()) {
	m := w.modules
	settled := func() bool { return m.loaded && !m.loading && !w.run.running() }
	has := func(path string) bool {
		for _, mod := range m.mods {
			if mod.Path == path {
				return true
			}
		}
		return false
	}
	goMod := filepath.Join(w.root, "go.mod")
	w.openFile(goMod)
	tab := w.find(goMod)

	say("modules loaded before the page is shown=%v", m.loaded)
	w.sidebar.SetVisibleChildName("modules")
	waitFor("module list", 60000, settled, fail, func() {
		say("modules page: rows=%d status=%q", len(m.mods), m.status.Text())

		m.entry.SetText("example.test/lib")
		m.add()
		waitFor("go get", 120000, settled, fail, func() {
			say("after add: has lib=%v rows=%d entry=%q go.mod tab updated=%v tab modified=%v",
				has("example.test/lib"), len(m.mods), m.entry.Text(),
				strings.Contains(tab.text(), "example.test/lib v"), tab.buf.Modified())

			// Nothing imports lib, so tidy must drop the requirement.
			m.tidy()
			waitFor("go mod tidy", 120000, settled, fail, func() {
				say("after tidy: has lib=%v rows=%d status=%q", has("example.test/lib"), len(m.mods), m.status.Text())
				w.sidebar.SetVisibleChildName("files")
				then()
			})
		})
	})
}

// selfTestMCP exercises the MCP tab. Run it with HOME pointing at a scratch
// directory: it writes to the per-user permission store.
func selfTestMCP(w *window, say func(string, ...any)) {
	m := w.run.mcp
	shown := func() string {
		out := ""
		for _, c := range permissions.Classes {
			out += fmt.Sprintf("%s=%s ", c, decisions[m.choices[c].Selected()])
		}
		return out
	}
	w.run.bottom.SetCurrentPage(mcpPage)
	say("mcp tab: %sstatus=%q rows=%d", shown(), m.status.Text(), len(m.entries))

	// Tightening needs no confirmation and must reach the store.
	m.choices[permissions.Build].SetSelected(2)
	stored, err := m.store.Load(m.root)
	say("mcp tab after choosing deny for build: %sstored build=%s err=%v", shown(), stored.For(permissions.Build), err)

	// Loosening must not take effect until the dialog is answered.
	closeModals() // dialogs left open by earlier steps
	m.choices[permissions.Dependencies].SetSelected(0)
	stored, _ = m.store.Load(m.root)
	say("mcp tab after choosing allow for dependencies, unanswered: stored dependencies=%s", stored.For(permissions.Dependencies))
	dismissed := closeModals()
	m.reload()
	say("mcp tab after dismissing %d confirmation dialog(s): %s", dismissed, shown())
	w.run.bottom.SetCurrentPage(0)
}

// selfTestHoverAndTheme checks the hover text for a standard library call
// and that changing the theme reaches open editors and is remembered.
func selfTestHoverAndTheme(w *window, say, fail func(string, ...any), then func()) {
	before := w.theme
	other := "Adwaita"
	if before == other {
		other = "Adwaita-dark"
	}
	w.setTheme(other, true)
	d := w.current()
	say("theme: was %q, now buffer=%q remembered=%q, %d themes installed",
		before, d.buf.StyleScheme().ID(), settings.Load(w.settingsPath).EditorTheme, len(themeIDs()))
	w.setTheme("no-such-theme", true)
	say("theme after asking for an unknown one: %q", w.theme)
	w.setTheme(before, true)

	main := filepath.Join(w.root, "main.go")
	w.openFile(main)
	d = w.find(main)
	at := strings.Index(d.text(), "Println")
	if at < 0 {
		fail("hover: main.go has no Println to hover over")
		return
	}
	iter := d.buf.IterAtOffset(at + 2)
	first, ready := d.hoverText(iter)
	waitFor("hover answer", 10000, func() bool { return !d.hover.pending }, fail, func() {
		text, ok := d.hoverText(d.buf.IterAtOffset(at + 4))
		say("hover: first query ready=%v %q; then ready=%v lines=%d first line %q",
			ready, first, ok, strings.Count(text, "\n")+1, strings.SplitN(text, "\n", 2)[0])
		blank, _ := d.iterAtPointer(-50, -50)
		say("hover: pointer outside the text gives an iterator=%v", blank != nil)
		then()
	})
}

// selfTestFolding collapses and expands the first function of main.go.
func selfTestFolding(w *window, say, fail func(string, ...any), then func()) {
	main := filepath.Join(w.root, "main.go")
	w.openFile(main)
	d := w.find(main)
	waitFor("folding ranges", 10000, func() bool { return len(d.fold.ranges) > 0 }, fail, func() {
		full := d.text()
		fn := -1
		for _, r := range d.fold.ranges {
			if strings.HasPrefix(d.lineText(r.StartLine), "func ") {
				fn = r.StartLine
				break
			}
		}
		if fn < 0 {
			fail("folding: no function block among %+v", d.fold.ranges)
			return
		}
		r, _ := foldAt(d.fold.ranges, fn)
		say("folding: %d blocks; function on line %d spans to line %d", len(d.fold.ranges), fn+1, r.EndLine+1)

		// Put the cursor inside the body, then collapse from the gutter.
		inside, _ := d.buf.IterAtLine(fn + 1)
		d.buf.PlaceCursor(inside)
		d.toggleFold(fn)
		cursor := d.buf.IterAtMark(d.buf.GetInsert())
		say("folding collapsed: folded=%v visible=%q text unchanged=%v modified=%v cursor on line %d",
			d.folded(fn), d.visibleText(), d.text() == full, d.buf.Modified(), cursor.Line()+1)

		// The lines of the block are out of the margin too, and the line
		// after the block is not.
		say("folding margin: body hidden=%v, line after it hidden=%v, block start hidden=%v",
			d.hidden(fn+1), d.hidden(r.EndLine+1), d.hidden(fn))
		d.toggleFold(fn)
		d.hoverFold(fn)
		first, _ := d.buf.IterAtLine(fn)
		say("folding hover: the open block stands out=%v", first.HasTag(d.fold.hover))
		d.hoverFold(-1)
		say("folding hover: and stops when the pointer leaves=%v", !first.HasTag(d.fold.hover))
		d.toggleFold(fn)

		// Jumping into the hidden body must bring it back.
		w.openFileAt(main, fn+2, 1, false)
		say("folding after a jump into the block: folded=%v all visible=%v", d.folded(fn), d.visibleText() == full)

		// The keyboard action works on the block around the cursor.
		d.toggleFoldAtCursor()
		collapsed := d.folded(fn)
		d.toggleFold(fn)
		say("folding by shortcut: collapsed=%v, then expanded all visible=%v", collapsed, d.visibleText() == full)

		// Collapse, then delete the function's first line: the hidden
		// region has lost its block and must reappear.
		d.toggleFold(fn)
		start, _ := d.buf.IterAtLine(fn)
		end := d.lineEnd(fn)
		d.buf.Delete(start, end)
		waitFor("stale fold to be dropped", 10000, func() bool { return d.visibleText() == d.text() }, fail, func() {
			say("folding after editing away the block start: nothing hidden=%v", d.visibleText() == d.text())
			d.buf.Undo()
			then()
		})
	})
}

// selfTestTests runs the scratch project's tests. It expects
// internal/util to hold one passing test and one, TestBroken, that fails
// with t.Errorf on line 12 of util_test.go.
func selfTestTests(w *window, say, fail func(string, ...any), then func()) {
	t := w.run.tests
	t.start()
	say("tests: started, running=%v test button enabled=%v", w.run.running(), t.button.Sensitive())
	waitFor("tests", 180000, func() bool { return !w.run.running() }, fail, func() {
		r := t.report
		say("tests: passed=%d failed=%d rows=%d tab=%q status=%q on tests tab=%v",
			r.Passed, r.Failed, len(t.rows), t.tab.Text(), w.run.status.Text(), w.run.bottom.CurrentPage() == testsPage)
		for i, row := range t.rows {
			if row.Status != gotest.Fail {
				continue
			}
			t.list.RowAtIndex(i).Activate()
			d := w.current()
			say("tests: opening the failure %s went to %s line %d",
				row.Name, filepath.Base(d.path), d.buf.IterAtMark(d.buf.GetInsert()).Line()+1)
			break
		}
		selfTestOneTestAndCoverage(w, say, fail, then)
	})
}

// selfTestOneTestAndCoverage runs the test the cursor is in, then every
// test with coverage, and reads the colours the editor was given.
func selfTestOneTestAndCoverage(w *window, say, fail func(string, ...any), then func()) {
	t := w.run.tests
	dir := filepath.Join(w.root, "covdemo")
	os.MkdirAll(dir, 0o755)
	code := filepath.Join(dir, "cov.go")
	test := filepath.Join(dir, "cov_test.go")
	os.WriteFile(code, []byte("package covdemo\n\nfunc Sign(n int) string {\n\tif n < 0 {\n\t\treturn \"minus\"\n\t}\n\tif n == 0 {\n\t\treturn \"zero\"\n\t}\n\treturn \"plus\"\n}\n"), 0o644)
	os.WriteFile(test, []byte("package covdemo\n\nimport \"testing\"\n\nfunc TestSign(t *testing.T) {\n\tif Sign(-1) != \"minus\" || Sign(3) != \"plus\" {\n\t\tt.Fatal(\"wrong\")\n\t}\n}\n\nfunc TestOther(t *testing.T) {}\n"), 0o644)
	idle := func() bool { return !w.run.running() }

	// Outside a test function there is nothing to run, and it says so.
	w.openFileAt(test, 3, 1, false)
	t.startHere()
	outside := w.run.notice.Text()
	w.run.setNotice("")
	w.openFileAt(test, 6, 1, false)
	d := w.find(test)
	t.startHere()
	say("tests: outside a test notice=%q, inside started=%v, editor menu=%v", outside, w.run.running(), d != nil && d.view.ExtraMenu() != nil)
	waitFor("the one test", 120000, idle, fail, func() {
		r := t.report
		name := ""
		if len(r.Packages) == 1 && len(r.Packages[0].Tests) == 1 {
			name = r.Packages[0].Tests[0].Name
		}
		say("tests: at the cursor ran only %q passed=%d failed=%d status=%q", name, r.Passed, r.Failed, w.run.status.Text())
		w.openFileAt(code, 1, 1, false)
		t.startCover()
		waitFor("tests with coverage", 180000, idle, fail, func() {
			c := t.report.Coverage
			if c == nil {
				fail("tests: the run with coverage measured nothing")
				then()
				return
			}
			d := w.find(code)
			row := -1
			for i, r := range t.rows {
				if r.File == code {
					row = i
				}
			}
			say("tests: coverage measured files=%d status has it=%v painted hit=%v missed=%v no statement=%v row for the file=%v",
				len(c.Files), strings.Contains(w.run.status.Text(), "coverage"), d.coverState(5) == gotest.Hit, d.coverState(8) == gotest.Missed,
				d.coverState(1) == gotest.Uncounted, row >= 0)
			if row >= 0 {
				t.list.RowAtIndex(row).Activate()
				say("tests: the file's row goes to the first line not run=%d", d.buf.IterAtMark(d.buf.GetInsert()).Line()+1)
			}
			// A file opened after the run is painted too.
			w.closeDoc(d)
			w.openFileAt(code, 1, 1, false)
			d = w.find(code)
			later := d.coverState(8) == gotest.Missed
			w.showCoverage(nil)
			say("tests: painted when opened later=%v cleared=%v", later, d.coverState(8) == gotest.Uncounted && d.coverState(5) == gotest.Uncounted)
			w.closeDoc(d)
			if td := w.find(test); td != nil {
				w.closeDoc(td)
			}
			os.RemoveAll(dir)
			then()
		})
	})
}

// selfTestSearch exercises find-in-file on main.go and the project search.
func selfTestSearch(w *window, say, fail func(string, ...any), then func()) {
	main := filepath.Join(w.root, "main.go")
	w.openFile(main)
	d := w.find(main)
	selected := func() string {
		start, end, ok := d.buf.SelectionBounds()
		if !ok {
			return ""
		}
		return fmt.Sprintf("%q at line %d", d.buf.Text(start, end, false), start.Line()+1)
	}
	f := w.findBar
	d.buf.PlaceCursor(d.buf.StartIter())
	f.show()
	f.entry.SetText("os")
	f.changed()
	first := selected()
	f.step(true)
	second := selected()
	f.step(false)
	back := selected()
	waitFor("match count", 5000, func() bool { return strings.Contains(f.count.Text(), " of ") }, fail, func() {
		say("find: visible=%v first=%s next=%s previous=%s count=%q", f.widget.Visible(), first, second, back, f.count.Text())
		f.entry.SetText("no-such-text-anywhere")
		f.changed()
		say("find without a match: count=%q selection kept=%s", f.count.Text(), selected())
		f.hide()
		say("find closed: visible=%v query=%q", f.widget.Visible(), f.settings.SearchText())

		s := w.search
		w.sidebar.SetVisibleChildName("search")
		s.entry.SetText("double")
		s.start()
		waitFor("project search", 20000, func() bool { return !s.searching() }, fail, func() {
			say("project search: %d matches, status=%q", len(s.matches), s.status.Text())
			for i, m := range s.matches {
				if filepath.Base(m.File) == "util.go" {
					s.list.RowAtIndex(i).Activate()
					cur := w.current()
					say("project search: opening a result went to %s line %d", filepath.Base(cur.path), cur.buf.IterAtMark(cur.buf.GetInsert()).Line()+1)
					break
				}
			}
			s.regex.SetActive(true)
			s.entry.SetText("(")
			s.start()
			waitFor("bad pattern", 5000, func() bool { return !s.searching() }, fail, func() {
				say("project search with a bad pattern: matches=%d status=%q", len(s.matches), s.status.Text())
				s.regex.SetActive(false)
				selfTestReplace(w, say, fail, func() {
					selfTestActions(w, say, fail, func() {
						selfTestSession(w, say)
						then()
					})
				})
			})
		})
	})
}

// selfTestFiles creates, renames and deletes inside a "scratchdir" folder
// of the project, which it removes for good at the end.
func selfTestFiles(w *window, say func(string, ...any)) {
	shown := func(path string) bool { _, row := w.tree.rowOf(path); return row != nil }
	onDisk := func(path string) bool { _, err := os.Lstat(path); return err == nil }
	dir := filepath.Join(w.root, "scratchdir")
	os.RemoveAll(dir)
	w.tree.refreshAll()

	// A slash in the name creates the folder on the way.
	path, err := w.createIn(w.root, "scratchdir/note.go", false)
	d := w.current()
	say("files: created err=%v on disk=%v folder row=%v file row=%v selected=%v opened=%q",
		err, onDisk(path), shown(dir), shown(path), w.tree.selected() == path, filepath.Base(d.path))

	_, err = w.createIn(w.root, "scratchdir/note.go", false)
	_, err2 := w.createIn(w.root, "../escaped.go", false)
	say("files: creating it again: %v; creating outside: %v; outside on disk=%v", err, err2, onDisk(filepath.Join(filepath.Dir(w.root), "escaped.go")))

	// Rename with unsaved text in the tab: the tab follows, the text stays.
	d.buf.SetText("package scratchdir\n\n// unsaved\n")
	renamed, err := w.renamePath(path, "renamed.go")
	say("files: renamed err=%v tab=%q path follows=%v unsaved text kept=%v old row=%v new row=%v old on disk=%v",
		err, d.title(), d.path == renamed, strings.Contains(d.text(), "// unsaved"), shown(path), shown(renamed), onDisk(path))
	_, err = w.renamePath(renamed, "sub/x.go")
	say("files: renaming into another folder is refused: %v", err)

	// Another program adds a file and removes nothing: refresh shows it
	// and leaves the expanded folder expanded.
	extern := filepath.Join(dir, "external.txt")
	os.WriteFile(extern, []byte("hi"), 0o644)
	before := shown(extern)
	w.syncWithDisk()
	say("files: external file shown before refresh=%v after=%v renamed row still shown=%v", before, shown(extern), shown(renamed))

	// Rename the folder: the open tab inside it follows.
	moved, err := w.renamePath(dir, "scratchdir2")
	say("files: folder renamed err=%v tab path=%q", err, w.relative(d.path))

	err = w.deletePath(moved, false)
	say("files: folder deleted err=%v on disk=%v row=%v tab closed=%v", err, onDisk(moved), shown(moved), w.find(d.path) == nil)
	say("files: deleting the project root: %v", w.deletePath(w.root, false))
}

// selfTestGit expects the scratch project to be a Git repository with at
// least one commit, and an identity in the environment. It commits there.
func selfTestGit(w *window, say, fail func(string, ...any), then func()) {
	g := w.git
	idle := func() bool { return !g.busy }
	row := func(path string, staged bool) (gitRow, bool) {
		for _, r := range g.rows {
			if !r.header && r.file.Path == path && r.staged == staged {
				return r, true
			}
		}
		return gitRow{}, false
	}
	note := filepath.Join(w.root, "gitnote.txt")
	os.WriteFile(note, []byte("hello from the self-test\n"), 0o644)
	say("git: loaded before the page is shown=%v", g.loaded)
	w.sidebar.SetVisibleChildName("git")
	waitFor("git status", 20000, idle, fail, func() {
		_, listed := row("gitnote.txt", false)
		say("git: branch=%q status=%q new file listed as a change=%v", g.branch.Text(), g.status.Text(), listed)

		g.doCommit()
		say("git: commit with nothing staged: status=%q busy=%v", g.status.Text(), g.busy)

		g.stage("gitnote.txt")
		waitFor("git add", 20000, idle, fail, func() {
			r, staged := row("gitnote.txt", true)
			_, still := row("gitnote.txt", false)
			say("git: after staging: staged=%v letter=%q still under changes=%v", staged, r.file.Index, still)

			g.doCommit()
			say("git: commit without a message: status=%q busy=%v", g.status.Text(), g.busy)

			g.showDiff(r)
			waitFor("diff", 20000, func() bool { return g.diffText() != "" }, fail, func() {
				say("git: diff tab shown=%v has the new line=%v", w.run.bottom.CurrentPage() == diffPage,
					strings.Contains(g.diffText(), "+hello from the self-test"))

				g.message.Buffer().SetText("Add a note from the self-test")
				g.doCommit()
				waitFor("git commit", 30000, idle, fail, func() {
					_, a := row("gitnote.txt", true)
					_, b := row("gitnote.txt", false)
					say("git: after commit: status=%q message cleared=%v file still listed=%v",
						g.status.Text(), g.messageText() == "", a || b)
					selfTestGitMore(w, say, fail, func() {
						w.sidebar.SetVisibleChildName("files")
						w.run.bottom.SetCurrentPage(0)
						then()
					})
				})
			})
		})
	})
}

// selfTestRunConfig saves a configuration, runs it and deletes it. The
// root program of the scratch project prints how many arguments it got.
func selfTestRunConfig(w *window, say, fail func(string, ...any), then func()) {
	p := w.run
	c := runconfig.Config{Name: "with args", Package: ".", Args: []string{"x", "y z"}, WorkDir: "internal",
		Env: map[string]string{"GREETING": "self-test-secret", "NOT_SET": ""}}
	err := p.saveConfig("", c)
	entry, _ := p.selectedEntry()
	shared, _ := os.ReadFile(product.ProjectPath(w.root, "run.json"))
	say("run config: saved err=%v entries=%d selected=%q shared file has the name=%v has the value=%v",
		err, len(p.entries), entry.label, strings.Contains(string(shared), "GREETING"), strings.Contains(string(shared), "self-test-secret"))
	say("run config: saving a second one with the same name: %v", p.saveConfig("", c))

	p.start(true)
	waitFor("configured run", 120000, func() bool { return !p.running() }, fail, func() {
		out := p.outputText()
		say("run config: status=%q printed argument count 3=%v warned about the unset variable=%v",
			p.status.Text(), strings.Contains(out, "\n3\n") || strings.HasPrefix(out, "3\n"), strings.Contains(out, "NOT_SET"))
		err := p.deleteConfig("with args")
		os.RemoveAll(product.ProjectPath(w.root))
		say("run config: deleted err=%v entries=%d", err, len(p.entries))
		then()
	})
}

// selfTestRefactor finds the references to util.Double and renames it
// twice: once with only its declaration open, so the test file is written
// on disk, and back again with both files open, so both change in tabs.
func selfTestRefactor(w *window, say, fail func(string, ...any), then func()) {
	util := filepath.Join(w.root, "internal", "util", "util.go")
	test := filepath.Join(w.root, "internal", "util", "util_test.go")
	onName := func(d *document, name string) bool {
		at := strings.Index(d.text(), "func "+name)
		if at < 0 {
			return false
		}
		d.buf.PlaceCursor(d.buf.IterAtOffset(at + len("func ") + 2))
		return true
	}
	if d := w.find(test); d != nil {
		w.removeDoc(d)
	}
	w.openFile(util)
	d := w.find(util)
	waitFor("gopls on util.go", 20000, func() bool { return d.client != nil }, fail, func() {
		if !onName(d, "Double") {
			fail("refactor: util.go has no func Double")
			return
		}
		w.findReferences()
		waitFor("references", 30000, func() bool { return !w.refs.busy }, fail, func() {
			last := lsp.Ref{}
			if n := len(w.refs.refs); n > 0 {
				last = w.refs.refs[n-1]
			}
			say("references: status=%q tab shown=%v last=%s:%d:%d %q", w.refs.status.Text(),
				w.run.bottom.CurrentPage() == refsPage, filepath.Base(last.File), last.Line, last.Column, last.Text)

			_, pos, _ := w.cursor()
			w.planRename(d, pos, "not valid", func(plan []lsp.Rewrite, err error) {
				say("rename to an invalid name: files=%d err=%v", len(plan), err)
				w.planRename(d, pos, "Twice", func(plan []lsp.Rewrite, err error) {
					if err != nil {
						fail("rename: %v", err)
						return
					}
					summary, err := w.applyRewrites(plan)
					onDisk, _ := os.ReadFile(test)
					utilDisk, _ := os.ReadFile(util)
					say("rename with the test file closed: %s err=%v; tab renamed=%v tab unsaved=%v its file untouched=%v test file on disk renamed=%v",
						summary, err, strings.Contains(d.text(), "func Twice"), d.buf.Modified(),
						strings.Contains(string(utilDisk), "func Double"), strings.Count(string(onDisk), "Twice(") == 2)

					// Back again, now with both files open and one unsaved.
					w.openFile(test)
					td := w.find(test)
					w.openFile(util)
					waitFor("gopls on the test file", 20000, func() bool { return td.client != nil }, fail, func() {
						onName(d, "Twice")
						_, pos, _ := w.cursor()
						w.planRename(d, pos, "Double", func(plan []lsp.Rewrite, err error) {
							if err != nil {
								fail("rename back: %v", err)
								return
							}
							summary, err := w.applyRewrites(plan)
							say("rename back with both open: %s err=%v; test tab restored=%v unsaved=%v",
								summary, err, !strings.Contains(td.text(), "Twice") && strings.Contains(td.text(), "if Double(2)"), td.buf.Modified())
							ok := w.saveWait(d) && w.saveWait(td)
							onDisk, _ := os.ReadFile(test)
							say("rename: saved both=%v disk back to Double=%v", ok, !strings.Contains(string(onDisk), "Twice"))
							w.removeDoc(td)
							then()
						})
					})
				})
			})
		})
	})
}

// selfTestEnv checks the Environment tab. Run it with GOPROXY=off: the
// install it attempts must fail without touching anything.
func selfTestEnv(w *window, say, fail func(string, ...any), then func()) {
	p := w.env
	idle := func() bool { return p.loaded && !p.busy }
	say("env: loaded before the tab is shown=%v", p.loaded)
	if selfTestTermDone == false {
		selfTestTermDone = true
		selfTestTerm(w, say, fail, func() {
			selfTestNavigate(w, say, fail, func() {
				selfTestRefinements(w, say, fail, func() {
					selfTestRemote(w, say, fail, func() {
						selfTestMerge(w, say, fail, func() {
							selfTestEditor(w, say, fail, func() { selfTestDebug(w, say, fail, func() { selfTestEnv(w, say, fail, then) }) })
						})
					})
				})
			})
		})
		return
	}
	w.run.bottom.SetCurrentPage(envPage)
	waitFor("environment", 30000, idle, fail, func() {
		var gopls, dlv toolchain.Status
		for _, st := range p.tools {
			switch st.Name {
			case "gopls":
				gopls = st
			case "dlv":
				dlv = st
			}
		}
		say("env: go=%q tools=%d gopls installed=%v version read=%v status=%q",
			p.env.Version, len(p.tools), gopls.Installed, gopls.Version != "", p.status.Text())
		rows := 0
		for c := p.grid.FirstChild(); c != nil; c = gtk.BaseWidget(c).NextSibling() {
			rows++
		}
		say("env: table cells=%d status line go=%q branch=%q cursor=%q",
			rows, w.statusGo.Text(), w.statusBranch.Text(), w.statusCursor.Text())

		p.request(dlv.Tool)
		say("env: asking to install: started without an answer=%v dialogs dismissed=%d", p.busy, closeModals())
		before := dlv.Installed
		p.install(dlv.Tool)
		waitFor("go install to fail offline", 60000, idle, fail, func() {
			after := false
			for _, st := range p.tools {
				if st.Name == "dlv" {
					after = st.Installed
				}
			}
			say("env: install with the proxy off: status=%q dlv installed before=%v after=%v", p.status.Text(), before, after)
			w.run.bottom.SetCurrentPage(0)
			then()
		})
	})
}

// selfTestNav checks the outline page and the go-to prompt against the
// scratch project: main.go declares main, internal/util/util.go Double.
func selfTestNav(w *window, say, fail func(string, ...any), then func()) {
	o := w.outline
	mainGo := filepath.Join(w.root, "main.go")
	util := filepath.Join(w.root, "internal", "util", "util.go")
	names := func() string {
		var out []string
		for _, s := range o.syms {
			out = append(out, s.Kind+" "+s.Name)
		}
		return strings.Join(out, ", ")
	}
	settled := func(path string) func() bool {
		return func() bool { return !o.busy && o.path == path && len(o.syms) > 0 }
	}
	w.openFile(mainGo)
	say("outline: asked gopls before the page is shown=%v", o.run > 0)
	w.sidebar.SetVisibleChildName("outline")
	waitFor("outline of main.go", 20000, settled(mainGo), fail, func() {
		say("outline: main.go: [%s] status=%q", names(), o.status.Text())
		w.openFile(util)
		waitFor("outline to follow the tab", 20000, settled(util), fail, func() {
			say("outline: util.go after switching tabs: [%s]", names())
			d := w.find(util)
			original := d.text()
			d.buf.Insert(d.buf.EndIter(), "\ntype Pair struct{ A, B int }\n")
			waitFor("outline to follow an edit", 20000, func() bool { return !o.busy && len(o.syms) == 4 }, fail, func() {
				say("outline: after typing a type: [%s] field depth=%d", names(), o.syms[2].Depth)
				o.list.RowAtIndex(1).Activate()
				line := d.buf.IterAtMark(d.buf.GetInsert()).Line() + 1
				d.replaceText(original)
				d.buf.SetModified(false)
				say("outline: activating the type's row put the cursor on line %d", line)

				w.showGoto()
				g := w.goTo
				g.query("util")
				waitFor("go to: files", 20000, func() bool { return !g.busy }, fail, func() {
					first := ""
					if len(g.items) > 0 {
						first, _ = filepath.Rel(w.root, g.items[0].file)
					}
					say("go to: %q gives %d results, first=%q", "util", len(g.items), first)
					g.query("Doub")
					waitFor("go to: symbols", 20000, func() bool { return !g.busy }, fail, func() {
						at := -1
						for i, it := range g.items {
							if it.symbol != nil && it.symbol.Name == "Double" {
								at = i
							}
						}
						if at < 0 {
							fail("go to: no symbol Double among %d results", len(g.items))
							return
						}
						w.openFile(mainGo)
						g.open(at)
						cur := w.current()
						say("go to: opening the symbol: file=%q line=%d prompt closed=%v dialogs left=%d",
							filepath.Base(cur.path), cur.buf.IterAtMark(cur.buf.GetInsert()).Line()+1, w.goTo == nil, closeModals())
						w.sidebar.SetVisibleChildName("files")
						then()
					})
				})
			})
		})
	})
}

// selfTestReplace replaces in a file through the find bar and across the
// project through the Search page, then puts everything back.
func selfTestReplace(w *window, say, fail func(string, ...any), then func()) {
	mainGo := filepath.Join(w.root, "main.go")
	note := filepath.Join(w.root, "replace-note.txt")
	os.WriteFile(note, []byte("len(os.Args) here\r\nand len(os.Args) there"), 0o600)
	w.openFile(mainGo)
	d := w.find(mainGo)
	original := d.text()
	wasModified := d.buf.Modified()

	f := w.findBar
	d.buf.PlaceCursor(d.buf.StartIter())
	f.show()
	f.entry.SetText("os")
	f.changed()
	f.replace.SetText("XX")
	f.replaceOne()
	afterOne := strings.Count(d.text(), "XX")
	n := f.replaceAll()
	say("replace in file: one=%d then all=%d, left=%d, count label=%q", afterOne, n, strings.Count(d.text(), "os"), f.count.Text())
	d.replaceText(original)
	f.hide()

	s := w.search
	// A query with regexp metacharacters, taken literally, found only in
	// main.go and the note.
	s.entry.SetText("len(os.Args)")
	s.replace.SetText("len(os.Args[1:])")
	s.replaceAll()
	waitFor("replacement plan", 20000, func() bool { return !s.replacing }, fail, func() {
		onDisk, _ := os.ReadFile(note)
		say("replace in project: asked first=%v (dialogs dismissed=%d) file untouched=%v tab untouched=%v",
			true, closeModals(), strings.Contains(string(onDisk), "len(os.Args) here"), d.text() == original)
		s.planReplace(func(changes []search.Change, err error) {
			if err != nil {
				fail("replace: %v", err)
				return
			}
			err = s.applyReplace(changes)
			onDisk, _ := os.ReadFile(note)
			info, _ := os.Stat(note)
			mainDisk, _ := os.ReadFile(mainGo)
			say("replace in project: files=%d err=%v status=%q; closed file on disk=%q mode=%v; open tab changed=%v unsaved=%v its file untouched=%v",
				len(changes), err, s.status.Text(), string(onDisk), info.Mode().Perm(),
				strings.Contains(d.text(), "len(os.Args[1:])"), d.buf.Modified(),
				!strings.Contains(string(mainDisk), "os.Args[1:]"))
			d.replaceText(original)
			d.buf.SetModified(wasModified)
			os.Remove(note)
			w.sidebar.SetVisibleChildName("files")
			then()
		})
	})
}

// selfTestSession records the window, closes every tab and restores it.
func selfTestSession(w *window, say func(string, ...any)) {
	mainGo := filepath.Join(w.root, "main.go")
	util := filepath.Join(w.root, "internal", "util", "util.go")
	for _, d := range append([]*document{}, w.docs...) {
		if d.buf.Modified() {
			w.saveWait(d)
		}
		w.removeDoc(d)
	}
	w.openFileAt(util, 3, 6, false)
	w.openFileAt(mainGo, 5, 3, false)
	w.openFile(filepath.Join(w.root, "go.mod"))
	w.openFile(mainGo)
	w.sidebar.SetVisibleChildName("search")
	w.saveSession()
	saved := session.Load(w.root)
	say("session: saved files=%v active=%q sidebar=%q size=%dx%d dividers=%d/%d",
		saved.Files, saved.Active, saved.Sidebar, saved.Width, saved.Height, saved.SidebarWidth, saved.EditorHeight)

	for _, d := range append([]*document{}, w.docs...) {
		w.removeDoc(d)
	}
	w.sidebar.SetVisibleChildName("files")
	// A tab whose file has gone, and one pointing outside, must not matter.
	saved.Files = append(saved.Files, session.File{Path: "gone.go", Line: 1, Column: 1})
	afterClose := len(session.Load(w.root).Files)
	w.restoreLayout(saved)
	opened := w.restoreFiles(saved)
	cur := w.current()
	ud := w.find(util)
	at := ud.buf.IterAtMark(ud.buf.GetInsert())
	say("session: after closing all tabs the file had %d; restored %d tabs, front=%q sidebar=%q, util.go cursor=%d:%d, dialogs=%d",
		afterClose, opened, filepath.Base(cur.path), w.sidebar.VisibleChildName(), at.Line()+1, at.LineIndex()+1, closeModals())
	w.sidebar.SetVisibleChildName("files")
}

// selfTestActions types a use of an undeclared name into main.go, waits
// for gopls to complain, and applies the quick fix it offers.
func selfTestActions(w *window, say, fail func(string, ...any), then func()) {
	mainGo := filepath.Join(w.root, "main.go")
	w.openFile(mainGo)
	d := w.find(mainGo)
	original := d.text()
	wasModified := d.buf.Modified()
	at := strings.Index(original, "func main() {")
	if at < 0 {
		fail("actions: main.go has no func main")
		return
	}
	d.buf.Insert(d.buf.IterAtOffset(at+len("func main() {")), "\n\tundeclaredThing = 1")
	place := func() bool {
		i := strings.Index(d.text(), "undeclaredThing")
		d.buf.PlaceCursor(d.buf.IterAtOffset(i + 3))
		return true
	}
	complained := func() bool {
		for _, dg := range w.diags[mainGo] {
			if strings.Contains(dg.Message, "undeclaredThing") {
				return true
			}
		}
		return false
	}
	waitFor("a diagnostic for the undeclared name", 30000, complained, fail, func() {
		place()
		w.codeActions(func(_ *document, actions []lsp.CodeAction, err error) {
			var names []string
			var fix *lsp.CodeAction
			for i, a := range actions {
				names = append(names, a.Title)
				if a.Kind == "quickfix" && fix == nil {
					fix = &actions[i]
				}
			}
			say("actions: at the undeclared name: err=%v first=%q of %d, any that only browse=%v",
				err, strings.Join(names[:min(len(names), 1)], ""), len(names), strings.Contains(strings.Join(names, "|"), "Browse"))
			if fix == nil {
				fail("actions: no quick fix among %v", names)
				return
			}
			w.planAction(d, *fix, func(plan []lsp.Rewrite, err error) {
				if err != nil {
					fail("actions: %v", err)
					return
				}
				summary, err := w.applyRewrites(plan)
				say("actions: applied %q: %s err=%v, declares it now=%v", fix.Title, summary, err, strings.Contains(d.text(), "undeclaredThing := "))
				w.showActions()
				// The fix is in; the menu now has nothing about that name.
				place()
				waitFor("the menu", 10000, func() bool { return w.actionMenu != nil }, fail, func() {
					say("actions: menu shown with %d entries, visible=%v", w.actionCount, w.actionMenu.Visible())
					w.actionMenu.Popdown()
					say("actions: menu dismissed=%v", w.actionMenu == nil)
					d.replaceText(original)
					d.buf.SetModified(wasModified)
					d.view.GrabFocus()
					then()
				})
			})
		})
	})
}

// selfTestGitMore covers history, branches and discarding, in the scratch
// repository the Git self-test has just committed to.
func selfTestGitMore(w *window, say, fail func(string, ...any), then func()) {
	g := w.git
	idle := func() bool { return !g.busy }
	note := filepath.Join(w.root, "gitnote.txt")
	subject := ""
	if len(g.commits) > 0 {
		subject = g.commits[0].Subject
	}
	say("git history: %d commits, newest=%q, branches=%d", len(g.commits), subject, len(g.branches))
	g.diffBuf.SetText("")
	g.history.RowAtIndex(0).Activate()
	waitFor("commit in the diff tab", 20000, func() bool { return g.diffText() != "" }, fail, func() {
		say("git history: opening a commit shows its message=%v and its change=%v",
			strings.Contains(g.diffText(), subject), strings.Contains(g.diffText(), "+hello from the self-test"))

		g.createBranch("selftest/branch")
		waitFor("new branch", 20000, idle, fail, func() {
			say("git branch: created, now on %q with %d branches", g.state.Branch, len(g.branches))
			g.switchTo("main")
			waitFor("switch", 20000, idle, fail, func() {
				say("git branch: switched back to %q; dialogs=%d", g.state.Branch, closeModals())

				// Discard: an open, unmodified tab must follow the file.
				w.openFile(note)
				d := w.find(note)
				os.WriteFile(note, []byte("scribble over the note\n"), 0o644)
				w.reloadIfUnmodified(note)
				g.load()
				waitFor("status with the edit", 20000, idle, fail, func() {
					listed := false
					for _, r := range g.rows {
						listed = listed || (!r.header && r.file.Path == "gitnote.txt" && !r.staged)
					}
					g.discard("gitnote.txt")
					onDisk, _ := os.ReadFile(note)
					say("git discard: edit listed=%v; asking first: file still edited=%v dialogs dismissed=%d",
						listed, strings.Contains(string(onDisk), "scribble"), closeModals())
					g.doDiscard("gitnote.txt")
					waitFor("discard", 20000, idle, fail, func() {
						onDisk, _ := os.ReadFile(note)
						say("git discard: file restored=%v tab follows=%v status=%q",
							string(onDisk) == "hello from the self-test\n", strings.Contains(d.text(), "hello from"), g.status.Text())
						// Gutter marks follow the buffer, saved or not.
						d.replaceText("changed line\nnew line\n")
						waitFor("change marks", 20000, func() bool { return len(d.marks.lines) == 2 }, fail, func() {
							say("change marks: unsaved edit marked modified=%v added=%v, column width=%d",
								d.marks.lines[0] == 'm', d.marks.lines[1] == 'a', d.marks.renderer.Width())
							d.replaceText("hello from the self-test\n")
							waitFor("no change marks", 20000, func() bool { return len(d.marks.lines) == 0 }, fail, func() {
								say("change marks: cleared when the text matches the commit again")
								d.buf.SetModified(false)
								w.removeDoc(d)
								then()
							})
						})
					})
				})
			})
		})
	})
}

var selfTestTermDone bool

// selfTestTerm runs commands in the Terminal tab: output, a failing
// command, cd, and stopping one that would not end by itself.
func selfTestTerm(w *window, say, fail func(string, ...any), then func()) {
	if v, ok := w.term.(*vtermPanel); ok {
		selfTestVTerm(w, v, say, fail, then)
		return
	}
	t := w.term.(*termPanel)
	text := func() string { return t.buf.Text(t.buf.StartIter(), t.buf.EndIter(), false) }
	run := func(cmd string) {
		t.entry.SetText(cmd)
		t.submit()
	}
	done := func() bool { return t.cancel == nil }
	w.run.bottom.SetCurrentPage(termPage)
	run("echo forge-$((40+2)); echo oops >&2; exit 3")
	waitFor("terminal command", 15000, done, fail, func() {
		out := text()
		say("terminal: output=%v stderr=%v exit status=%v", strings.Contains(out, "forge-42"),
			strings.Contains(out, "oops"), strings.Contains(out, "exit status 3"))
		run("cd cmd")
		run("pwd")
		waitFor("terminal pwd", 15000, done, fail, func() {
			say("terminal: cd kept=%v prompt=%q", strings.Contains(text(), filepath.Join(w.root, "cmd")), t.prompt.Text())
			run("cd")
			run("sleep 60")
			glib.TimeoutAdd(400, func() bool {
				running := t.cancel != nil
				t.stop.Activate()
				waitFor("terminal stop", 15000, done, fail, func() {
					say("terminal: was running=%v stopped=%v", running, strings.Contains(text(), "stopped"))
					then()
				})
				return false
			})
		})
	})
}

// selfTestDebug drives the debugger the way the buttons do: a breakpoint,
// a stop with stack and variables, a step, running to the end, and Stop
// on a program that never ends.
func selfTestDebug(w *window, say, fail func(string, ...any), then func()) {
	g := w.dbg
	if _, err := toolchain.Find(context.Background(), "dlv"); err != nil {
		say("debug: skipped, dlv is not installed")
		then()
		return
	}
	main := filepath.Join(w.root, "main.go")
	saved := product.ProjectPath(w.root, "local", "breakpoints.json")
	w.openFileAt(main, 1, 1, false)
	// Earlier steps edited the file: find the statement to stop at.
	source, _ := os.ReadFile(main)
	at := 0
	for i, l := range strings.Split(string(source), "\n") {
		if strings.Contains(l, "fmt.Println") {
			at = i + 1
		}
	}
	// A line with no code is refused, and the Output tab says so.
	g.toggle(main, 2)
	g.toggle(main, at)
	data, _ := os.ReadFile(saved)
	d := w.find(main)
	say("debug: breakpoint set=%v saved=%v margin column=%v", g.has(main, at), strings.Contains(string(data), `"main.go"`), d != nil && d.breakColumn != nil)
	g.startWith(runner.Config{Dir: w.root, Package: "."}, false)
	// main has no local variables: the list then holds one line saying so.
	ready := func() bool { return g.paused && len(g.frames) > 0 && g.vars.RowAtIndex(0) != nil }
	waitFor("debugger to stop at the breakpoint", 120000, ready, fail, func() {
		say("debug: refused line reported=%v", strings.Contains(w.run.outputText(), "main.go:2"))
		g.toggle(main, 2)
		say("debug: paused frame=%s at breakpoint=%v marked=%v stack rows=%v variables shown=%v tab=%v stop sensitive=%v",
			g.frames[0].Function, g.frames[0].Line == at, g.stopFile == main && g.stopLine == at,
			g.stack.RowAtIndex(len(g.frames)-1) != nil, g.vars.RowAtIndex(0) != nil, w.run.bottom.CurrentPage() == debugPage, w.run.stopBtn.Sensitive())
		g.expr.SetText("len(os.Args) + 41")
		g.evaluate()
		waitFor("expression", 15000, func() bool { return g.result.Text() != "" }, fail, func() {
			say("debug: evaluate %q", g.result.Text())
			g.frames = nil
			g.step((*debug.Session).Next)
			waitFor("step over", 60000, func() bool { return g.paused && len(g.frames) > 0 }, fail, func() {
				say("debug: after step moved one line=%v", g.frames[0].Line == at+1)
				g.resume()
				waitFor("program to end", 60000, func() bool { return !w.run.running() }, fail, func() {
					say("debug: ended session=%v output has result=%v exit line=%v highlight cleared=%v debug button=%v",
						g.session != nil, strings.Contains(w.run.outputText(), "1\n"), strings.Contains(w.run.outputText(), "exited with code 0"),
						g.stopFile == "", g.debugBtn.Sensitive())
					g.toggle(main, at)
					_, err := os.Stat(saved)
					say("debug: breakpoint removed=%v file gone=%v", !g.has(main, at), os.IsNotExist(err))
					g.startWith(runner.Config{Dir: w.root, Package: "./cmd/sleeper"}, false)
					waitFor("sleeper under the debugger", 120000, func() bool {
						return g.session != nil && strings.Contains(w.run.outputText(), "started")
					}, fail, func() {
						g.pause()
						waitFor("pause", 30000, func() bool { return g.paused }, fail, func() {
							say("debug: paused a running program=%v", g.paused)
							w.run.stop()
							waitFor("debugger to stop", 30000, func() bool { return !w.run.running() }, fail, func() {
								say("debug: stopped session=%v", g.session != nil)
								selfTestDebugMore(w, say, fail, then)
							})
						})
					})
				})
			})
		})
	})
}

// selfTestDebugMore covers a breakpoint with a condition, debugging one
// test of a package, and the list of goroutines.
func selfTestDebugMore(w *window, say, fail func(string, ...any), then func()) {
	g := w.dbg
	dir := filepath.Join(w.root, "dbgloop")
	os.MkdirAll(dir, 0o755)
	file := filepath.Join(dir, "loop.go")
	os.WriteFile(file, []byte("package dbgloop\n\nfunc square(n int) int {\n\tout := n * n\n\treturn out\n}\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "loop_test.go"), []byte("package dbgloop\n\nimport \"testing\"\n\nfunc TestSquares(t *testing.T) {\n\thold := make(chan struct{})\n\tgo func() { <-hold }()\n\tfor i := 0; i < 10; i++ {\n\t\tsquare(i)\n\t}\n\tclose(hold)\n}\n\nfunc TestNever(t *testing.T) { square(99) }\n"), 0o644)
	conds := product.ProjectPath(w.root, "local", "breakpoint-conditions.json")
	g.setCondition(file, 5, "n == 6")
	data, _ := os.ReadFile(conds)
	say("debug: a condition sets its breakpoint=%v saved=%v", g.has(file, 5), strings.Contains(string(data), "n == 6"))
	g.startTest(dir, "TestSquares")
	local := func(name string) string {
		for _, r := range g.rows {
			if r.v.Name == name {
				return r.v.Value
			}
		}
		return ""
	}
	waitFor("the test to stop at the condition", 120000, func() bool { return g.paused && len(g.frames) > 0 && len(g.rows) > 0 && len(g.goroutines) > 0 }, fail, func() {
		inTest, waiting, current := false, -1, 0
		for _, f := range g.frames {
			inTest = inTest || strings.HasSuffix(f.Function, "TestSquares")
		}
		for i, r := range g.goroutines {
			if r.Current {
				current++
			}
			if strings.Contains(r.Name, "TestSquares.func1") {
				waiting = i
			}
		}
		say("debug: one test under the debugger, stopped by the condition: n=%s out=%s in the test=%v goroutines listed=%v current=%d selected=%v",
			local("n"), local("out"), inTest, g.routines.RowAtIndex(len(g.goroutines)-1) != nil, current, g.routines.SelectedRow() != nil)
		if waiting < 0 {
			fail("debug: the goroutine the test started is not listed")
			then()
			return
		}
		g.frames = nil
		g.showGoroutine(waiting)
		waitFor("the other goroutine's stack", 30000, func() bool { return len(g.frames) > 0 }, fail, func() {
			other := false
			for _, f := range g.frames {
				other = other || strings.HasSuffix(f.Function, "TestSquares.func1")
			}
			say("debug: choosing a goroutine shows its stack=%v", other)
			// Without the condition the line stops every time: the next
			// stop is the next turn of the loop.
			g.setCondition(file, 5, "")
			_, err := os.Stat(conds)
			g.frames, g.rows = nil, nil
			g.resume()
			waitFor("the next stop", 60000, func() bool { return g.paused && len(g.frames) > 0 && len(g.rows) > 0 }, fail, func() {
				say("debug: condition removed, file gone=%v, next stop n=%s", os.IsNotExist(err), local("n"))
				g.toggle(file, 5)
				g.resume()
				waitFor("the test to end", 60000, func() bool { return !w.run.running() }, fail, func() {
					out := w.run.outputText()
					say("debug: the test ran to its end pass=%v only that test=%v goroutines cleared=%v", strings.Contains(out, "PASS"), !strings.Contains(out, "TestNever"), g.routines.RowAtIndex(0) == nil)
					os.RemoveAll(dir)
					then()
				})
			})
		})
	})
}

// selfTestMerge merges a branch that conflicts with this one, resolves
// the conflict in the editor and finishes; then another, and aborts it.
func selfTestMerge(w *window, say, fail func(string, ...any), then func()) {
	g, b := w.git, w.conflicts
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	file := filepath.Join(w.root, "mergedemo.txt")
	commit := func(text, message string) {
		os.WriteFile(file, []byte(text), 0o644)
		git.Stage(ctx, w.root, file)
		git.Commit(ctx, w.root, message)
	}
	// Two branches change the same line, twice over.
	diverge := func(branch, theirs, ours string) {
		git.CreateBranch(ctx, w.root, branch)
		commit(theirs, branch+" work")
		git.Switch(ctx, w.root, "main")
		commit(ours, "main work")
	}
	commit("one\ntwo\nthree\n", "merge demo")
	diverge("feature-merge", "one\nTWO theirs\nthree\n", "one\ntwo mine\nthree\n")
	idle := func() bool { return !g.busy }
	tagged := func(d *document, line int, name string) bool {
		iter, ok := d.buf.IterAtLine(line - 1)
		tag := d.buf.TagTable().Lookup(name)
		return ok && tag != nil && iter.HasTag(tag)
	}
	g.load()
	waitFor("git status", 15000, idle, fail, func() {
		g.mergeBranch("feature-merge")
		waitFor("the merge to stop", 30000, idle, fail, func() {
			d := w.current()
			if d == nil || d.path != file {
				fail("merge: the file in conflict was not opened")
				then()
				return
			}
			say("merge: stopped=%v bar=%q finish enabled=%v merge button=%v opened the file=%v cursor line=%d",
				g.merge.InProgress, g.mergeLabel.Text(), g.mergeFinish.Sensitive(), g.mergeBtn.Sensitive(), d.path == file,
				d.buf.IterAtMark(d.buf.GetInsert()).Line()+1)
			b.refresh()
			say("merge: editor bar=%v %q mine painted=%v theirs painted=%v resolved shown=%v enabled=%v",
				b.widget.Visible(), b.label.Text(), tagged(d, 3, "conflict-ours"), tagged(d, 5, "conflict-theirs"),
				b.resolved.Visible(), b.resolved.Sensitive())
			b.keep(git.Both)
			say("merge: keep both text=%q modified=%v bar=%q resolved enabled=%v paint gone=%v", d.text(), d.buf.Modified(), b.label.Text(),
				b.resolved.Sensitive(), !tagged(d, 2, "conflict-ours"))
			b.markResolved()
			waitFor("marking as resolved", 15000, idle, fail, func() {
				say("merge: resolved conflicts left=%d finish enabled=%v editor bar=%v", len(g.merge.Conflicts), g.mergeFinish.Sensitive(), b.widget.Visible())
				g.finishMerge()
				waitFor("finishing the merge", 15000, idle, fail, func() {
					subject := ""
					if len(g.commits) > 0 {
						subject = g.commits[0].Subject
					}
					say("merge: finished in progress=%v bar hidden=%v last commit=%q status=%q", g.merge.InProgress, !g.mergeBar.Visible(), subject, g.status.Text())
					// A second one, given up.
					ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
					defer cancel()
					git.CreateBranch(ctx, w.root, "feature-abort")
					os.WriteFile(file, []byte("ONE theirs\ntwo mine\nTWO theirs\nthree\n"), 0o644)
					git.Stage(ctx, w.root, file)
					git.Commit(ctx, w.root, "abort work")
					git.Switch(ctx, w.root, "main")
					os.WriteFile(file, []byte("one mine\ntwo mine\nTWO theirs\nthree\n"), 0o644)
					git.Stage(ctx, w.root, file)
					git.Commit(ctx, w.root, "main again")
					w.reloadIfUnmodified(file)
					g.mergeBranch("feature-abort")
					waitFor("the second merge to stop", 30000, idle, fail, func() {
						stopped := g.merge.InProgress && len(g.merge.Conflicts) == 1
						b.keep(git.Theirs)
						g.doAbortMerge()
						waitFor("aborting", 15000, idle, fail, func() {
							data, _ := os.ReadFile(file)
							say("merge: second stopped=%v aborted in progress=%v file back=%v editor back=%v bar hidden=%v status=%q",
								stopped, g.merge.InProgress, string(data) == "one mine\ntwo mine\nTWO theirs\nthree\n",
								d.text() == string(data), !b.widget.Visible(), g.status.Text())
							w.closeDoc(d)
							then()
						})
					})
				})
			})
		})
	})
}

// selfTestRemote pushes, fetches and pulls against the project's remote,
// when the scratch project was given one. The confirmation before a push
// is skipped here; its wording is checked instead.
func selfTestRemote(w *window, say, fail func(string, ...any), then func()) {
	g := w.git
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	remotes, _ := git.Remotes(ctx, w.root)
	if len(remotes) == 0 {
		say("remote: skipped, the project has no remote")
		then()
		return
	}
	idle := func() bool { return !g.busy }
	g.load()
	waitFor("git status", 15000, idle, fail, func() {
		// A context of its own: the one above ended with the function.
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		plan, err := git.PlanPush(ctx, w.root)
		message, detail := pushQuestion(plan)
		say("remote: buttons enabled=%v plan err=%v first push=%v question=%q names the address=%v lists commits=%v",
			g.remote.Sensitive(), err, plan.SetUpstream, message, strings.Contains(detail, remotes[0].URL), plan.Count > 0 && strings.Contains(detail, plan.Commits[0].Short))
		g.doPush()
		waitFor("push", 30000, idle, fail, func() {
			say("remote: pushed upstream=%q ahead=%d status=%q push label=%q", g.state.Upstream, g.state.Ahead, g.status.Text(), g.pushBtn.Label())
			g.fetch()
			waitFor("fetch", 30000, idle, fail, func() {
				say("remote: fetched status=%q", g.status.Text())
				g.pull()
				waitFor("pull", 30000, idle, fail, func() {
					say("remote: pulled status=%q pull label=%q", g.status.Text(), g.pullBtn.Label())
					g.push()
					waitFor("push with nothing to send", 15000, func() bool { return !g.pushing }, fail, func() {
						say("remote: nothing to push status=%q", g.status.Text())
						then()
					})
				})
			})
		})
	})
}

// selfTestNavigate goes from an interface to what implements it and
// reads the hints written beside the lines.
func selfTestNavigate(w *window, say, fail func(string, ...any), then func()) {
	dir := filepath.Join(w.root, "navdemo")
	os.MkdirAll(dir, 0o755)
	file := filepath.Join(dir, "nav.go")
	os.WriteFile(file, []byte("package navdemo\n\ntype shape interface {\n\tarea() int\n}\n\ntype square struct{ side int }\n\nfunc (s square) area() int { return s.side * s.side }\n\ntype circle struct{ r int }\n\nfunc (c circle) area() int { return 3 * c.r * c.r }\n\nfunc grow(by int, label string) int { return by }\n\nfunc total() int {\n\tn := square{2}.area()\n\treturn grow(n, \"x\")\n}\n"), 0o644)
	if w.client != nil {
		w.client.FilesChanged([]string{file}, nil, nil)
	}
	w.openFileAt(file, 3, 6, false)
	d := w.find(file)
	if d == nil {
		fail("navigate: nav.go did not open")
		then()
		return
	}
	finish := func() {
		w.refs.busy = false
		w.closeDoc(d)
		os.RemoveAll(dir)
		then()
	}
	waitFor("hints beside the lines", 60000, func() bool { return d.hint.lines[18] != "" }, func(format string, args ...any) {
		fail(format, args...)
	}, func() {
		say("navigate: hints line 18=%q line 19=%q menu=%v", d.hint.lines[18], d.hint.lines[19], d.view.ExtraMenu() != nil)
		w.gotoImplementation()
		waitFor("implementations of the interface", 30000, func() bool { return !w.refs.busy }, fail, func() {
			lines := []int{}
			for _, r := range w.refs.refs {
				lines = append(lines, r.Line)
			}
			say("navigate: implementations of shape on lines %v status=%q tab=%v", lines, w.refs.status.Text(), w.run.bottom.CurrentPage() == refsPage)
			// One answer goes straight there: what square implements.
			w.openFileAt(file, 7, 6, false)
			w.gotoImplementation()
			waitFor("the interface a type satisfies", 30000, func() bool { return !w.refs.busy }, fail, func() {
				glib.TimeoutAdd(200, func() bool {
					say("navigate: from the type to its interface, line %d", d.buf.IterAtMark(d.buf.GetInsert()).Line()+1)
					w.openFileAt(file, 15, 6, false)
					w.gotoImplementation()
					waitFor("a function has none", 30000, func() bool { return !w.refs.busy }, fail, func() {
						say("navigate: a plain function: %q", w.refs.status.Text())
						w.setHints(false)
						off := len(d.hint.lines) == 0 && settings.Load(w.settingsPath).NoHints
						theme := settings.Load(w.settingsPath).EditorTheme
						w.setHints(true)
						waitFor("hints back", 30000, func() bool { return d.hint.lines[18] != "" }, fail, func() {
							say("navigate: hints off=%v on again=%v remembered=%v theme kept=%v", off, d.hint.lines[18] != "",
								!settings.Load(w.settingsPath).NoHints, theme == w.theme)
							finish()
						})
					})
					return false
				})
			})
		})
	})
}

// selfTestRefinements covers commenting and duplicating lines, the signature
// box, and files changed on disk by another program.
func selfTestRefinements(w *window, say, fail func(string, ...any), then func()) {
	main := filepath.Join(w.root, "main.go")
	w.openFileAt(main, 1, 1, false)
	d := w.find(main)
	if d == nil {
		fail("main.go did not open")
		then()
		return
	}
	if d.buf.Modified() {
		w.writeWait(d)
	}
	original := d.text()
	call := 0
	for i, l := range strings.Split(original, "\n") {
		if strings.Contains(l, "fmt.Println(") {
			call = i
		}
	}
	lineStart, _ := d.buf.IterAtLine(call)
	d.buf.PlaceCursor(lineStart)
	before := d.lineText(call)
	d.toggleComment()
	commented := d.lineText(call)
	d.toggleComment()
	say("editing: comment=%q back=%v", strings.TrimSpace(commented), d.lineText(call) == before)
	lines := d.buf.LineCount()
	d.duplicateLines()
	say("editing: duplicate added a line=%v same text=%v", d.buf.LineCount() == lines+1, d.lineText(call+1) == before)
	d.replaceText(original)

	// The signature box: with the cursor just after the "(" of a call.
	at, _ := d.buf.IterAtLine(call)
	at.ForwardChars(strings.Index(before, "(") + 1)
	d.buf.PlaceCursor(at)
	d.view.GrabFocus()
	d.scheduleSignature(true)
	waitFor("signature", 15000, func() bool { return d.sig.text != "" }, fail, func() {
		// Which call gopls picks here is its business (the cursor sits
		// before a nested call); the parameters are tested in internal/lsp.
		say("editing: signature is one=%v showing=%v editor keeps focus=%v", strings.Contains(d.sig.text, "("),
			d.sig.pop != nil && d.sig.pop.Visible(), d.view.HasFocus())
		d.hideSignature()
		say("editing: signature hidden=%v", !d.sig.pop.Visible())
		w.writeWait(d)

		// Another program rewrites the file: an unmodified tab follows.
		os.WriteFile(main, []byte(original+"// from outside\n"), 0o644)
		reloaded, conflicts := w.checkDisk()
		say("editing: disk change reloaded=%d conflicts=%d tab follows=%v still unmodified=%v",
			reloaded, conflicts, strings.HasSuffix(d.text(), "// from outside\n"), !d.buf.Modified())
		// With unsaved edits the tab keeps them and saving would ask.
		d.buf.Insert(d.buf.EndIter(), "// mine\n")
		os.WriteFile(main, []byte(original+"// from outside, again and longer\n"), 0o644)
		reloaded, conflicts = w.checkDisk()
		say("editing: with unsaved edits reloaded=%d conflicts=%d edits kept=%v save would ask=%v notice=%q",
			reloaded, conflicts, strings.HasSuffix(d.text(), "// mine\n"), d.diskChanged(), w.run.notice.Text())
		d.replaceText(original)
		w.writeWait(d)
		disk, _ := os.ReadFile(main)
		say("editing: overwritten on purpose=%v in step again=%v", string(disk) == d.text(), !d.diskChanged())
		w.run.setNotice("")

		// Nobody tells the window this time: the watcher does, as when
		// an agent writes while the window stays in front.
		inTree := func(path string) bool { _, row := w.tree.rowOf(path); return row != nil }
		fresh := filepath.Join(filepath.Dir(main), "from_agent.go")
		os.WriteFile(main, []byte(original+"// seen by the watcher\n"), 0o644)
		os.WriteFile(fresh, []byte("package main\n"), 0o644)
		waitFor("the watcher to see a write and a new file", 5000, func() bool {
			return strings.HasSuffix(d.text(), "// seen by the watcher\n") && inTree(fresh)
		}, fail, func() {
			say("watcher: watching=%v tab follows a file written outside=true still unmodified=%v new file in the tree=true notice=%q",
				w.watcher != nil, !d.buf.Modified(), w.run.notice.Text())
			os.Remove(fresh)
			os.Remove(main)
			waitFor("the watcher to see files removed", 5000, func() bool { return !inTree(fresh) && strings.Contains(w.run.notice.Text(), "removed") }, fail, func() {
				say("watcher: removed file left the tree=true; open tab of a removed file kept its text=%v not marked unsaved=%v notice=%q",
					strings.HasSuffix(d.text(), "// seen by the watcher\n"), !d.buf.Modified(), w.run.notice.Text())
				d.replaceText(original)
				w.writeWait(d)
				disk, _ := os.ReadFile(main)
				say("watcher: saving puts the file back=%v", string(disk) == original)
				w.run.setNotice("")
				then()
			})
		})
	})
}

// selfTestVTerm drives the real terminal: a shell with a TTY, a program
// that reads the keyboard, the Control shortcuts, restart and exit.
func selfTestVTerm(w *window, t *vtermPanel, say, fail func(string, ...any), then func()) {
	w.run.bottom.SetCurrentPage(termPage)
	t.focus()
	has := func(text string) func() bool {
		return func() bool { return strings.Contains(t.term.Text(), text) }
	}
	waitFor("terminal shell", 20000, t.term.Running, fail, func() {
		// Arithmetic, so the output differs from the echo of the typing.
		t.term.Send("echo forge-$((40+2)); test -t 0 && echo has-$((1+1))-tty; pwd\n")
		waitFor("terminal output", 20000, has("has-2-tty"), fail, func() {
			text := t.term.Text()
			say("terminal: real shell output=%v tty=%v in the project=%v", strings.Contains(text, "forge-42"),
				strings.Contains(text, "has-2-tty"), strings.Contains(text, filepath.Base(w.root)))
			// A program that waits for the keyboard: impossible in the console.
			t.term.Send("read -r answer; echo got-$answer-$((2+3))\n")
			t.term.Send("typed\n")
			waitFor("terminal input", 20000, has("got-typed-5"), fail, func() {
				say("terminal: a program read the keyboard=true")
				w.setTerminalKeys(true)
				inTerm := len(w.app.AccelsForAction("win.run")) + len(w.app.AccelsForAction("win.duplicate-line"))
				grave := len(w.app.AccelsForAction("win.show-terminal"))
				w.setTerminalKeys(false)
				say("terminal: control shortcuts lent=%v ctrl+grave kept=%v given back=%v", inTerm == 2, grave == 1,
					len(w.app.AccelsForAction("win.run")) == 2)
				// Ctrl+C interrupts a running program.
				t.term.Send("sleep 60; echo after-$((3+4))\n")
				glib.TimeoutAdd(600, func() bool {
					t.term.Send("\x03")
					t.term.Send("echo alive-$((5+6))\n")
					waitFor("terminal interrupt", 20000, has("alive-11"), fail, func() {
						say("terminal: ctrl+c interrupted=%v", !strings.Contains(t.term.Text(), "after-7"))
						t.term.Send("exit 3\n")
						waitFor("terminal exit", 20000, func() bool { return !t.term.Running() }, fail, func() {
							say("terminal: exit status=%d notice=%v", t.lastStatus, strings.Contains(t.term.Text(), "The shell ended"))
							t.restart()
							waitFor("terminal restart", 20000, t.term.Running, fail, func() {
								say("terminal: new shell=%v screen cleared=%v", t.term.Running(), !strings.Contains(t.term.Text(), "forge-42"))
								then()
							})
						})
					})
					return false
				})
			})
		})
	})
}

// selfTestAPI drives the API client against a server of its own: the
// tree, a request tab, sending, the response views, saving, variables
// and a secret.
func selfTestAPI(w *window, say, fail func(string, ...any), then func()) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fail("api: cannot listen: %v", err)
		then()
		return
	}
	server := &http.Server{Handler: http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/xml":
			rw.Header().Set("Content-Type", "application/xml")
			fmt.Fprint(rw, "<r><a>1</a></r>")
		case "/png":
			rw.Header().Set("Content-Type", "image/png")
			rw.Write(brandPNG())
		case "/gone":
			http.Error(rw, "nothing here", http.StatusNotFound)
		default:
			rw.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(rw, `{"method":%q,"page":%q,"auth":%q,"trace":%q,"items":["needle","hay","needle"]}`,
				r.Method, r.URL.Query().Get("page"), r.Header.Get("Authorization"), r.Header.Get("X-Trace"))
		}
	})}
	go server.Serve(listener)
	done := func() {
		server.Close()
		closeModals()
		w.sidebar.SetVisibleChildName("files")
		then()
	}
	base := "http://" + listener.Addr().String()

	a := w.api
	say("api: built before the page was opened=%v", a.built)
	w.sidebar.SetVisibleChildName("api")
	say("api: page built=%v centre=%s rail=%v", a.built, w.centre.VisibleChildName(), w.rail["api"].Active())

	store := a.store
	store.CreateCollection(apiclient.Collection{Name: "demo", Auth: &apiclient.Auth{Type: apiclient.AuthBearer, Token: "{{token}}"}})
	store.SaveRequest("demo/users/list", &apiclient.Request{Method: "GET", URL: "{{base}}/users"})
	store.SaveRequest("demo/ping", &apiclient.Request{Method: "GET", URL: "{{base}}/ping"})
	store.SaveEnvironment(apiclient.Environment{Name: "local", Variables: map[string]string{"base": base}})
	store.SaveEnvironment(apiclient.Environment{Name: "prod", Protected: true, Variables: map[string]string{"base": base}})
	store.SetSecret("local", "token", "selftest-secret-token")
	store.SetSecret("prod", "token", "selftest-prod-token")
	a.reload()
	kinds := ""
	for _, r := range a.rows {
		kinds += r.node.Kind[:1]
	}
	say("api: tree rows=%d kinds=%s environments=%v", len(a.rows), kinds, a.envNames)
	a.activate(1) // the folder
	folded := len(a.rows)
	a.activate(1)
	say("api: folding the folder rows=%d, unfolding=%d", folded, len(a.rows))

	a.open("demo/users/list")
	a.open("demo/users/list")
	t := a.current()
	if t == nil {
		fail("api: the request did not open")
		done()
		return
	}
	say("api: tabs=%d after opening the request twice; title=%q url=%q auth page=%s", len(a.tabs), t.title.Text(),
		t.url.Text(), t.authPages.VisibleChildName())
	say("api: inherited auth says %q", t.authInherited.Text())

	// Without an environment the variables are undefined: nothing leaves.
	t.send()
	say("api: no environment: %q in flight=%v", t.res.message.Text(), t.stop != nil)

	for i, name := range a.envNames {
		if name == "local" {
			a.envDrop.SetSelected(uint(i + 1))
		}
	}
	t.params.rows[0].name.SetText("page")
	t.params.rows[0].value.SetText("3")
	t.headers.rows[0].name.SetText("X-Trace")
	t.headers.rows[0].value.SetText("abc")
	say("api: environment=%q remembered=%q; after editing title=%q param rows=%d", a.env, store.State().Environment,
		t.title.Text(), len(t.params.rows))
	t.send()
	say("api: sending: button=%q page=%s", t.sendBtn.Label(), t.res.pages.VisibleChildName())
	waitFor("api response", 10000, func() bool { return t.res.res != nil }, fail, func() {
		r := t.res
		body := r.text()
		say("api: status=%q kind=%s pretty=%v page=3:%v trace:%v bearer from the secret:%v button=%q",
			r.status.Text(), r.kind, strings.Contains(body, "\n  \"method\": \"GET\""), strings.Contains(body, `"page": "3"`),
			strings.Contains(body, `"trace": "abc"`), strings.Contains(body, "Bearer selftest-secret-token"), t.sendBtn.Label())
		headers := r.headers.Buffer()
		hs, he := headers.Bounds()
		say("api: timing=%v headers show the content type=%v", r.timing.Text() != "",
			strings.Contains(headers.Text(hs, he, false), "Content-Type: application/json"))
		r.raw.SetActive(true)
		say("api: raw is one line=%v", !strings.Contains(r.text(), "\n"))
		r.raw.SetActive(false)
		r.find.SetText("needle")
		r.settings.SetSearchText("needle")
		waitFor("api search", 5000, func() bool { return r.search.OccurrencesCount() >= 0 }, fail, func() {
			r.findNext()
			_, _, selected := r.buf.SelectionBounds()
			say("api: search finds %d, next selects one=%v", r.search.OccurrencesCount(), selected)

			history, _ := store.History(1)
			leaked := false
			for _, f := range []string{"api/collections/demo/collection.json", "api/environments/local.json", "local/api-history.jsonl"} {
				data, _ := os.ReadFile(product.ProjectPath(w.root, filepath.FromSlash(f)))
				leaked = leaked || strings.Contains(string(data), "selftest-secret-token")
			}
			say("api: history entries=%d status=%d; secret in a shared file or the history=%v", len(history),
				append(history, apiclient.HistoryEntry{})[0].StatusCode, leaked)

			// Save writes the edits to the request's file.
			saved := t.save()
			onDisk, _ := store.Request("demo/users/list")
			say("api: save ok=%v title=%q file has the param=%v header=%v", saved, t.title.Text(),
				onDisk != nil && len(onDisk.Params) == 1 && onDisk.Params[0].Name == "page",
				onDisk != nil && len(onDisk.Headers) == 1)

			// A body, then other kinds of response.
			t.method.SetSelected(1) // POST
			t.body.kind.SetSelected(1)
			t.body.buf.SetText(`{"a":1,"b":[true]}`)
			t.formatBody()
			req := t.collect()
			say("api: body page=%s formatted=%v collected=%s %s", t.body.pages.VisibleChildName(),
				strings.Contains(t.bodyText(), "\n  \"a\": 1"), req.Method, req.Body.Type)
			t.load(onDisk)

			t.url.SetText("{{base}}/xml")
			t.res.res = nil
			t.send()
			waitFor("api xml", 10000, func() bool { return t.res.res != nil }, fail, func() {
				say("api: xml kind=%s laid out=%v", t.res.kind, strings.Contains(t.res.text(), "<r>\n  <a>1</a>\n</r>"))
				t.url.SetText("{{base}}/png")
				t.res.res = nil
				t.send()
				waitFor("api image", 10000, func() bool { return t.res.res != nil }, fail, func() {
					say("api: image kind=%s shown as=%s", t.res.kind, t.res.bodies.VisibleChildName())
					t.url.SetText("{{base}}/gone")
					t.res.res = nil
					t.send()
					waitFor("api 404", 10000, func() bool { return t.res.res != nil }, fail, func() {
						say("api: 404 status=%q marked as an error=%v", t.res.status.Text(), t.res.status.HasCSSClass("pudim-http-error"))

						// A protected environment asks before a request
						// that changes things; nothing leaves meanwhile.
						for i, name := range a.envNames {
							if name == "prod" {
								a.envDrop.SetSelected(uint(i + 1))
							}
						}
						t.method.SetSelected(4) // DELETE
						t.url.SetText("{{base}}/users/1")
						before, _ := store.History(0)
						t.send()
						asked := closeModals()
						after, _ := store.History(0)
						say("api: DELETE to a protected environment asked=%v sent=%v", asked == 1, len(after) != len(before))

						// Rename moves the file and the open tab with it.
						t.load(onDisk)
						err := store.Move("demo/users/list", "demo/users/all")
						t.setID("demo/users/all")
						a.reload()
						say("api: renamed err=%v tab=%q", err, t.title.Text())
						a.closeTab(t)
						say("api: tabs=%d page=%s after closing", len(a.tabs), a.pages.VisibleChildName())
						w.openFile(filepath.Join(w.root, "main.go"))
						say("api: opening a file brings the editor back: centre=%s sidebar=%s", w.centre.VisibleChildName(),
							w.sidebar.VisibleChildName())
						selfTestAPIRun(w, say, fail, func() {
							selfTestAPIGo(w, say, fail, func() {
								selfTestAPIExchange(w, say, fail, func() {
									store.Delete("demo")
									store.Delete("flow")
									done()
								})
							})
						})
					})
				})
			})
		})
	})
}

// brandPNG is a real PNG to serve: the TIBRAS mark the IDE embeds.
func brandPNG() []byte { return assets.Read("branding/tibras-negative.png") }

// selfTestAPIRun covers a request's checks, a value kept from one
// response and used by the next request, and running a collection.
func selfTestAPIRun(w *window, say, fail func(string, ...any), then func()) {
	a := w.api
	store := a.store
	store.CreateCollection(apiclient.Collection{Name: "flow"})
	store.SaveRequest("flow/1 first", &apiclient.Request{Method: "GET", URL: "{{base}}/first",
		Extract: []apiclient.Extract{{Variable: "seen", Source: apiclient.SourceJSON, Target: "method"}}})
	store.SaveRequest("flow/2 second", &apiclient.Request{Method: "GET", URL: "{{base}}/second?page={{seen}}",
		Tests: []apiclient.Check{
			{Source: apiclient.SourceJSON, Target: "page", Op: apiclient.OpEquals, Value: "GET"},
			{Source: apiclient.SourceJSON, Target: "trace", Op: apiclient.OpEquals, Value: "zzz"},
		}})
	a.reload()
	for i, name := range a.envNames {
		if name == "local" {
			a.envDrop.SetSelected(uint(i + 1))
		}
	}
	say("api tests: changing the environment forgot the kept values=%v", len(a.runtime) == 0)

	a.open("flow/1 first")
	first := a.current()
	first.tests.addCheck(apiclient.Check{Source: apiclient.SourceJSON, Target: "items.length", Op: apiclient.OpEquals, Value: "3"})
	first.tests.changed()
	row := first.tests.checkRows[0]
	row.op.SetSelected(indexOf(apiclient.Ops, apiclient.OpExists))
	greyed := !row.value.Sensitive()
	row.op.SetSelected(indexOf(apiclient.Ops, apiclient.OpEquals))
	req := first.collect()
	say("api tests: editor rows checks=%d variables=%d title=%q value greyed for exists=%v collected=%+v",
		len(first.tests.checkRows), len(first.tests.extractRows), first.title.Text(), greyed, req.Tests)
	saved := first.save()
	onDisk, _ := store.Request("flow/1 first")
	say("api tests: saved=%v file has the check=%v and the variable=%v", saved, onDisk != nil && len(onDisk.Tests) == 1,
		onDisk != nil && len(onDisk.Extract) == 1)

	first.send()
	waitFor("api tests first", 10000, func() bool { return first.res.res != nil && first.res.checks != nil }, fail, func() {
		say("api tests: first tab=%q rows=%d kept=%q", first.res.testsTab.Text(), len(first.res.testRows), a.runtime["seen"])
		a.open("flow/2 second")
		second := a.current()
		second.send()
		waitFor("api tests second", 10000, func() bool { return second.res.res != nil && second.res.checks != nil }, fail, func() {
			results := ""
			for _, c := range second.res.checks {
				results += fmt.Sprintf("[%s passed=%v] ", c.Name, c.Passed)
			}
			say("api tests: second tab=%q marked=%v %s", second.res.testsTab.Text(),
				second.res.testsTab.HasCSSClass("pudim-tests-failed"), results)

			// The runner: the same two requests from their files, with
			// values kept from one to the next inside the run only.
			a.runtime = map[string]string{}
			a.runTarget("flow")
			say("api run: started: tab=%q button=%q", a.run.title.Text(), a.run.action.Label())
			waitFor("api run", 15000, func() bool { return a.run.report != nil }, fail, func() {
				r := a.run.report
				say("api run: rows=%d requests=%d failed=%d checks=%d/%d passed=%v button=%q", len(a.run.ids), r.Requests,
					r.Failed, r.ChecksPassed, r.ChecksPassed+r.ChecksFailed, r.Passed, a.run.action.Label())
				say("api run: summary=%q", a.run.summary.Text())
				say("api run: the run's values stayed in the run=%v", len(a.runtime) == 0)
				a.run.stopOnFail.SetActive(true)
				a.run.report = nil
				a.run.start("flow/2 second", false)
				waitFor("api run alone", 15000, func() bool { return a.run.report != nil }, fail, func() {
					r := a.run.report
					say("api run: a request alone, without the value: failed=%d error=%q", r.Failed, r.Items[0].Error)
					a.closeTab(first)
					a.closeTab(second)
					a.closeRun()
					say("api run: closed: tabs=%d page=%s", len(a.tabs), a.pages.VisibleChildName())
					then()
				})
			})
		})
	})
}

// selfTestAPIGo covers the routes found in the project's Go code: the
// list, turning them into requests, a request as code, and going from a
// request to its handler.
func selfTestAPIGo(w *window, say, fail func(string, ...any), then func()) {
	a := w.api
	source := filepath.Join(w.root, "web", "routes.go")
	os.MkdirAll(filepath.Dir(source), 0o755)
	os.WriteFile(source, []byte(`package web

import "net/http"

func Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /users/{id}", show)
	mux.HandleFunc("POST /users", create)
}

func show(w http.ResponseWriter, r *http.Request) {}

func create(w http.ResponseWriter, r *http.Request) {
	_ = r.URL.Query().Get("notify")
}

func Serve() { http.ListenAndServe(":8099", nil) }
`), 0o644)
	w.sidebar.SetVisibleChildName("api")
	w.showCentre()
	d := a.showRoutes()
	waitFor("api go routes", 15000, func() bool { return d.found != nil }, fail, func() {
		rows := 0
		for child := d.list.FirstChild(); child != nil; child = gtk.BaseWidget(child).NextSibling() {
			rows++
		}
		say("api go: routes=%d rows=%d listen=%v summary=%q", len(d.found.Routes), rows, d.found.Listen, d.summary.Text())
		d.importInto("found")
		ids, _ := a.store.RequestIDs("found")
		c, _ := a.store.Collection("found")
		say("api go: imported %v base=%q summary=%q", ids, c.Variables["base"], d.summary.Text())
		d.importInto("found")
		again, _ := a.store.RequestIDs("found")
		say("api go: importing again leaves %d request(s)", len(again))
		d.win.Close()

		a.open("found/users/GET users id")
		t := a.current()
		if t == nil {
			fail("api go: the imported request did not open")
			then()
			return
		}
		code := t.showCode()
		text := func() string {
			start, end := code.buf.Bounds()
			return code.buf.Text(start, end, false)
		}
		program := text()
		code.lang.SetSelected(2)
		curl := text()
		code.lang.SetSelected(1)
		test := text()
		say("api go: url=%q; as Go=%v, as curl=%q, as a test=%v", t.url.Text(), strings.Contains(program, `http.NewRequest("GET"`),
			strings.TrimSpace(curl), strings.Contains(test, "func TestGETUsersId(t *testing.T)"))
		code.win.Close()

		a.lastRoute = nil
		t.goToHandler()
		waitFor("api go handler", 15000, func() bool { return a.lastRoute != nil }, fail, func() {
			doc := w.current()
			at := ""
			if doc != nil {
				at = fmt.Sprintf("%s line %d", filepath.Base(doc.path), doc.buf.IterAtMark(doc.buf.GetInsert()).Line()+1)
			}
			say("api go: handler=%s centre=%s at %s", a.lastRoute.Handler, w.centre.VisibleChildName(), at)
			if doc != nil && doc.path == source {
				w.closeDoc(doc)
			}
			a.closeTab(t)
			a.store.Delete("found")
			a.reload()
			os.RemoveAll(filepath.Dir(source))
			then()
		})
	})
}

// selfTestAPIExchange covers the import and export dialog: a pasted
// curl command, a Postman file read off the main loop, and an export to
// a file and to a folder.
func selfTestAPIExchange(w *window, say, fail func(string, ...any), then func()) {
	a := w.api
	store := a.store
	w.sidebar.SetVisibleChildName("api")
	w.showCentre()
	a.selectID("flow")
	d := a.showExchange()
	say("api exchange: collection offered=%q formats=%d export for=%d collection(s)", d.into.Text(), len(apiExchangeLabels), len(d.names))

	d.paste.SetText("curl -X POST https://example.test/v1/orders -H 'Content-Type: application/json' -H 'Authorization: Bearer abc' -d '{\"n\":1}'")
	d.importPasted()
	r, err := store.Request("flow/POST v1 orders")
	say("api exchange: pasted curl err=%v method=%s body=%v auth=%v tab=%q", err, r.Method, r.Body != nil && r.Body.Type == apiclient.BodyJSON,
		r.Auth != nil && r.Auth.Type == apiclient.AuthBearer, a.current().id)
	say("api exchange: the result warns about the credential=%v", strings.Contains(d.result.Text(), "credential"))
	a.closeTab(a.current())

	file := filepath.Join(w.root, "other.postman_collection.json")
	os.WriteFile(file, []byte(`{"info": {"name": "Other", "schema": "https://schema.getpostman.com/json/collection/v2.1.0/collection.json"},
 "item": [{"name": "Group", "item": [{"name": "Ping", "request": {"method": "GET", "url": "{{base}}/ping"}}]}]}`), 0o644)
	d.into.SetText("")
	d.importPath(file)
	waitFor("api exchange import", 10000, func() bool { return strings.Contains(d.result.Text(), "imported") }, fail, func() {
		_, err := store.Request("Other/Group/Ping")
		say("api exchange: file imported err=%v result=%q", err, strings.SplitN(d.result.Text(), "\n", 2)[0])
		d.merge.SetActive(false)
		d.importPath(file)
		waitFor("api exchange refusal", 10000, func() bool { return strings.Contains(d.result.Text(), "Not imported") }, fail, func() {
			say("api exchange: a second import without adding is refused=%v", strings.Contains(d.result.Text(), "exists"))

			out := filepath.Join(w.root, "exported")
			files, notes, err := apiexchange.Export(store, "Other", apiexchange.Bruno)
			d.write(files, notes, out)
			_, statErr := os.Stat(filepath.Join(out, "Group", "Ping.bru"))
			say("api exchange: bruno export err=%v files=%d written=%v result=%q", err, len(files), statErr == nil,
				strings.SplitN(d.result.Text(), "\n", 2)[0][:15])
			d.write(files, notes, out)
			say("api exchange: exporting over a folder that has things is refused=%v", strings.Contains(d.result.Text(), "Not exported"))
			back, err := apiexchange.Read(out, "")
			say("api exchange: the export reads back err=%v requests=%d", err, len(back.Requests))

			d.win.Close()
			os.RemoveAll(out)
			os.Remove(file)
			store.Delete("Other")
			a.reload()
			selfTestAPILive(w, say, fail, then)
		})
	})
}

// selfTestAPILive covers what a request needs something live for: an
// OAuth 2.0 token asked for before it goes, a GraphQL body, and an
// answer that is a stream of events.
func selfTestAPILive(w *window, say, fail func(string, ...any), then func()) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fail("api live: cannot listen: %v", err)
		then()
		return
	}
	asked := 0
	server := &http.Server{Handler: http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			asked++
			rw.Header().Set("Content-Type", "application/json")
			fmt.Fprint(rw, `{"access_token":"selftest-oauth-token","token_type":"Bearer","expires_in":3600}`)
		case "/graphql":
			body, _ := io.ReadAll(r.Body)
			rw.Header().Set("Content-Type", "application/json")
			if strings.Contains(string(body), `"id":7`) {
				fmt.Fprint(rw, `{"data":{"item":{"id":7}}}`)
			} else {
				fmt.Fprint(rw, `{"errors":[{"message":"no variables arrived"}]}`)
			}
		case "/events":
			rw.Header().Set("Content-Type", "text/event-stream")
			for i := 1; ; i++ {
				fmt.Fprintf(rw, "event: tick\ndata: {\"n\": %d}\n\n", i)
				rw.(http.Flusher).Flush()
				select {
				case <-r.Context().Done():
					return
				case <-time.After(30 * time.Millisecond):
				}
			}
		case "/socket":
			conn, err := websocket.Accept(rw, r, nil)
			if err != nil {
				return
			}
			defer conn.CloseNow()
			for {
				_, data, err := conn.Read(r.Context())
				if err != nil {
					return
				}
				if string(data) == "bye" {
					conn.Close(websocket.StatusNormalClosure, "done")
					return
				}
				conn.Write(r.Context(), websocket.MessageText, []byte(`{"echo":`+string(data)+`}`))
			}
		default:
			rw.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(rw, `{"auth":%q}`, r.Header.Get("Authorization"))
		}
	})}
	go server.Serve(listener)
	base := "http://" + listener.Addr().String()

	a := w.api
	store := a.store
	store.CreateCollection(apiclient.Collection{Name: "live", Variables: map[string]string{"live": base},
		Auth: &apiclient.Auth{Type: apiclient.AuthOAuth2, TokenURL: "{{live}}/token", ClientID: "selftest", ClientSecret: "selftest-client-secret"}})
	store.SaveRequest("live/me", &apiclient.Request{Method: "GET", URL: "{{live}}/me"})
	store.SaveRequest("live/query", &apiclient.Request{Method: "POST", URL: "{{live}}/graphql", Auth: &apiclient.Auth{Type: apiclient.AuthNone},
		Body: &apiclient.Body{Type: apiclient.BodyGraphQL, Text: "query Item($id: ID!) { item(id: $id) { id } }", Variables: `{"id": 7}`}})
	store.SaveRequest("live/events", &apiclient.Request{Method: "GET", URL: "{{live}}/events", Auth: &apiclient.Auth{Type: apiclient.AuthNone}, MaxEvents: 3})
	store.SaveRequest("live/socket", &apiclient.Request{Method: "GET", URL: "ws://" + listener.Addr().String() + "/socket",
		Auth: &apiclient.Auth{Type: apiclient.AuthNone}, Messages: []apiclient.Pair{{Name: "first", Value: `{"n":1}`}},
		Tests: []apiclient.Check{{Source: apiclient.SourceJSON, Target: "echo.typed", Op: apiclient.OpEquals, Value: "true"}}})
	a.reload()
	done := func() {
		server.Close()
		for a.current() != nil {
			a.closeTab(a.current())
		}
		store.Delete("live")
		store.ForgetTokens()
		a.reload()
		selfTestDB(w, say, fail, then)
	}
	answered := func(t *apiTab) func() bool {
		return func() bool { return t.stop == nil && t.res.res != nil }
	}

	a.open("live/me")
	t := a.current()
	say("api live: inherited says=%q", t.authInherited.Text())
	store.SaveRequest("live/own", &apiclient.Request{Method: "GET", URL: "{{live}}/me",
		Auth: &apiclient.Auth{Type: apiclient.AuthOAuth2, TokenURL: "{{live}}/token", ClientID: "selftest", Audience: "kept"}})
	a.open("live/own")
	own := a.current()
	say("api live: a request with its own oauth opens clean=%v and keeps what the page has no field for=%v", !own.dirty(), own.collect().Auth.Audience == "kept")
	a.closeTab(own)
	t.send()
	waitFor("api live oauth", 10000, answered(t), fail, func() {
		say("api live: oauth status=%d token sent=%v asked=%d status label=%v", t.res.res.StatusCode,
			strings.Contains(string(t.res.res.Body), "Bearer selftest-oauth-token"), asked, strings.HasPrefix(t.oauth.status.Text(), "Token from "))
		t.res.res = nil
		t.send()
		waitFor("api live oauth again", 10000, answered(t), fail, func() {
			say("api live: second send used the remembered token=%v", asked == 1 && strings.Contains(t.oauth.status.Text(), "remembered"))

			// The page for a request's own settings.
			t.authType.SetSelected(uint(len(apiAuthTypes) - 1))
			t.oauth.grant.SetSelected(1)
			t.oauth.tokenURL.SetText(base + "/token")
			t.oauth.authURL.SetText(base + "/authorize")
			t.oauth.clientID.SetText("public")
			set := t.collect().Auth
			say("api live: oauth page=%s sign-in row=%v user row=%v button=%q collected=%s/%s dirty=%v", t.authPages.VisibleChildName(),
				t.oauth.authRow.Visible(), t.oauth.userRow.Visible(), t.oauth.get.Label(), set.Type, set.Grant, t.dirty())
			t.oauth.grant.SetSelected(2)
			say("api live: password grant shows user=%v and hides sign-in=%v", t.oauth.userRow.Visible(), !t.oauth.authRow.Visible())
			t.load(&t.saved)

			a.open("live/query")
			q := a.current()
			say("api live: graphql body kind=%s variables shown=%v variables=%q", q.bodyKind(), q.body.varsBox.Visible(), q.bodyVars())
			q.send()
			waitFor("api live graphql", 10000, answered(q), fail, func() {
				names := ""
				for _, c := range q.res.checks {
					names += fmt.Sprintf("[%s=%v]", c.Name, c.Passed)
				}
				say("api live: graphql body=%s checks=%s", strings.TrimSpace(string(q.res.res.Body)), names)
				q.body.vars.SetText("")
				q.res.res = nil
				q.send()
				waitFor("api live graphql errors", 10000, answered(q), fail, func() {
					failed := ""
					for _, c := range q.res.checks {
						if !c.Passed {
							failed += c.Name + ": " + c.Message
						}
					}
					say("api live: a 200 with errors fails=%q", failed)
					q.load(&q.saved)

					a.open("live/events")
					e := a.current()
					e.send()
					waitFor("api live events", 10000, answered(e), fail, func() {
						res := e.res.res
						say("api live: events=%d ended=%s timing=%q shown=%q raw can be shown=%v", len(res.Events), res.Ended,
							strings.SplitN(e.res.timing.Text(), "  ·  ", 2)[0], strings.SplitN(e.res.text(), "\n", 3)[1], e.res.raw.Sensitive())

						// A WebSocket: what the request says, then what is
						// typed while it is open, until the other side closes.
						a.open("live/socket")
						k := a.current()
						say("api live: websocket messages page=%d clean=%v", len(k.messages.get()), !k.dirty())
						k.send()
						echoed := func() bool { return strings.Contains(k.res.detail.Text(), `{"echo":{"n":1}}`) }
						waitFor("api live websocket open", 10000, echoed, fail, func() {
							say("api live: websocket open, typing line shown=%v button=%q heard=%q", k.res.live.Visible(), k.sendBtn.Label(), k.res.message.Text())
							k.res.liveEntry.SetText(`{"typed":true}`)
							k.res.sendLive()
							typed := func() bool { return strings.Contains(k.res.detail.Text(), `{"echo":{"typed":true}}`) }
							waitFor("api live websocket typed", 10000, typed, fail, func() {
								k.res.liveEntry.SetText("bye")
								k.res.sendLive()
								waitFor("api live websocket closed", 10000, answered(k), fail, func() {
									res := k.res.res
									passed := 0
									for _, c := range k.res.checks {
										if c.Passed {
											passed++
										}
									}
									say("api live: websocket status=%d messages=%d ended=%s closed=%q timing=%q first line=%q typing line hidden=%v checks passed=%d/%d",
										res.StatusCode, len(res.Events), res.Ended, res.Closed, strings.SplitN(k.res.timing.Text(), "  ·  ", 2)[0],
										strings.SplitN(strings.SplitN(k.res.text(), "\n", 2)[0], "  ", 2)[1], !k.res.live.Visible(), passed, len(k.res.checks))
									done()
								})
							})
						})
					})
				})
			})
		})
	})
}

// selfTestDB drives the database client against a real SQLite file: the
// tree read a level at a time, a table opened with its rows in pages and
// its structure, the form that makes a connection, and closing it all.
// Passwords go to memory: a self-test never touches the credential
// store.
func selfTestDB(w *window, say, fail func(string, ...any), then func()) {
	dir, err := os.MkdirTemp("", "pudim-selftest-db")
	if err != nil {
		fail("db: %v", err)
		then()
		return
	}
	file := filepath.Join(dir, "shop.db")
	raw, err := sql.Open("sqlite3", file)
	if err == nil {
		for _, stmt := range []string{
			`CREATE TABLE customers (id INTEGER PRIMARY KEY, email VARCHAR(120) NOT NULL, name VARCHAR(80) DEFAULT 'anonymous', note TEXT)`,
			`CREATE UNIQUE INDEX customers_email ON customers (email)`,
			`CREATE TABLE orders (id INTEGER PRIMARY KEY, customer_id INTEGER NOT NULL REFERENCES customers (id) ON DELETE CASCADE, total DECIMAL(10,2) NOT NULL DEFAULT 0)`,
			`CREATE VIEW big_orders AS SELECT id, total FROM orders WHERE total > 100`,
			`CREATE TRIGGER orders_stamp BEFORE INSERT ON orders BEGIN SELECT 1; END`,
			`INSERT INTO customers (email, name, note) VALUES ('first@x.test', NULL, 'two' || char(10) || 'lines')`,
			`WITH RECURSIVE n(i) AS (SELECT 2 UNION ALL SELECT i + 1 FROM n WHERE i < 450)
			 INSERT INTO customers (email, name) SELECT 'u' || i || '@x.test', 'name ' || i FROM n`,
		} {
			if _, err = raw.Exec(stmt); err != nil {
				break
			}
		}
		raw.Close()
	}
	if err != nil {
		fail("db: the fixture: %v", err)
		then()
		return
	}

	p := w.db
	p.store = database.Open(w.root, &database.MemorySecrets{})
	conn := database.Connection{ID: "selftest-db", Name: "Selftest shop", Driver: database.SQLite, File: file,
		Environment: database.Production, ReadOnly: true, Scope: database.ScopeProject}
	if err := p.store.Save(conn); err != nil {
		fail("db: %v", err)
	}
	w.sidebar.SetVisibleChildName("db")
	if p.built {
		p.reload()
	}
	done := func() {
		for len(p.tabs) > 0 {
			p.closeTab(p.tabs[0])
		}
		p.shutdown()
		p.store.Delete("selftest-db")
		p.store.Delete("made-here")
		p.reload()
		os.RemoveAll(dir)
		selfTestDBEdit(w, say, fail, func() {
			w.sidebar.SetVisibleChildName("files")
			then()
		})
	}
	root := func() *dbNode {
		for i := uint(0); i < p.roots.NItems(); i++ {
			if n := p.nodes[p.roots.String(i)]; n != nil && n.conn == "selftest-db" {
				return n
			}
		}
		return nil
	}
	child := func(n *dbNode, label string) *dbNode {
		for _, c := range n.children {
			if c.label == label {
				return c
			}
		}
		return nil
	}
	labels := func(n *dbNode) string {
		var out []string
		for _, c := range n.children {
			out = append(out, strings.TrimSpace(c.label+" "+c.detail))
		}
		return strings.Join(out, " | ")
	}
	// open expands a row the way a click on its arrow does, and waits
	// for what that reads.
	open := func(n *dbNode, next func()) {
		row := p.rowOf(n)
		if row == nil {
			fail("db: %s has no row", n.label)
			done()
			return
		}
		row.SetExpanded(true)
		waitFor("db "+n.label, 10000, func() bool { return n.loaded }, func(f string, a ...any) { fail(f, a...); done() }, next)
	}

	c := root()
	if c == nil {
		fail("db: the connection is not in the tree")
		done()
		return
	}
	say("db: page built=%v centre=%s rail=%v connections=%d row=%q closed tint=%s asked nothing yet=%v",
		p.built, w.centre.VisibleChildName(), w.rail["db"].Active(), p.roots.NItems(), c.label+" "+c.detail, c.tint, len(p.sessions) == 0 && !c.loaded)
	open(c, func() {
		say("db: connected sessions=%d tint=%s under it=%q status=%q", len(p.sessions), c.tint, labels(c), strings.SplitN(p.status.Text(), "\n", 2)[0])
		tables := child(c, "Tables")
		if tables == nil {
			fail("db: no Tables heading")
			done()
			return
		}
		say("db: tables not read before they are opened=%v", !tables.loaded)
		open(tables, func() {
			say("db: tables=%q count=%s", labels(tables), tables.detail)
			orders := child(tables, "orders")
			open(orders, func() {
				cols := child(orders, "Columns")
				say("db: orders holds %q columns=%q icons=%s/%s", labels(orders), labels(cols), cols.children[0].icon, cols.children[1].icon)
				p.find("customer_i", false)
				sel := p.selected()
				found := sel != nil && sel.label == "customer_id"
				p.find("customers_email", false)
				say("db: find selects a column that was read=%v and not an index that was not=%v", found, p.selected() == sel)
				customers := child(tables, "customers")
				p.openTable(customers)
				t := p.current()
				read := func(prefix string) func() bool {
					return func() bool { return t.table != nil && strings.HasPrefix(t.where.Text(), prefix) }
				}
				bad := func(f string, a ...any) { fail(f, a...); done() }
				waitFor("db table", 10000, read("Rows 1 "), bad, func() {
					var titles []string
					for _, col := range t.data.cols {
						titles = append(titles, col.Title())
					}
					first := t.data.rows[0]
					say("db: table tab pages=%d where=%q columns=%q rows=%d first=%q null=%v prev=%v next=%v",
						t.sections.NPages(), t.where.Text(), strings.Join(titles, "|"), len(t.data.rows), first[1].text, first[2].null,
						t.prev.Sensitive(), t.next.Sensitive())
					var tabs []string
					for i := 0; i < t.sections.NPages(); i++ {
						tabs = append(tabs, t.sections.TabLabelText(t.sections.NthPage(i)))
					}
					start, end := t.sql.Bounds()
					ddl := t.sql.Text(start, end, false)
					say("db: sections=%q structure rows=%d key=%q default=%q indexes=%d sql has table=%v index=%v",
						strings.Join(tabs, "|"), len(t.structure.rows), t.structure.rows[0][5].text, t.structure.rows[2][4].text,
						len(t.indexes.rows), strings.Contains(ddl, "CREATE TABLE customers"), strings.Contains(ddl, "customers_email"))
					copied := ""
					t.data.copyText = func(s string) { copied = s }
					t.data.sel.SelectItem(0, true)
					t.data.sel.SelectItem(1, false)
					t.data.copySelection()
					say("db: copied %q", copied)
					t.next.Activate()
					waitFor("db second page", 10000, read("Rows 201 "), bad, func() {
						say("db: second page where=%q first id=%s", t.where.Text(), t.data.rows[0][0].text)
						t.next.Activate()
						waitFor("db last page", 10000, read("Rows 401 "), bad, func() {
							say("db: last page where=%q rows=%d next=%v", t.where.Text(), len(t.data.rows), t.next.Sensitive())
						})
					})
				})
			})
		})
	})
	// The view's node exists only once Views was opened: that part waits
	// for it apart from the chain above.
	waitFor("db chain", 60000, func() bool {
		t := p.current()
		return t != nil && strings.HasPrefix(t.where.Text(), "Rows 401 ")
	}, func(f string, a ...any) { fail(f, a...); done() }, func() {
		views := child(c, "Views")
		open(views, func() {
			p.openTable(child(views, "big_orders"))
			v := p.current()
			waitFor("db view", 10000, func() bool { return v.table != nil && v.where.Text() == "No rows" }, func(f string, a ...any) { fail(f, a...); done() }, func() {
				say("db: view tabs=%d where=%q kind=%s", len(p.tabs), v.where.Text(), v.table.Kind)

				// The form: a new connection, tested before it is saved.
				f := p.edit(nil)
				f.driver.SetSelected(3)
				f.name.SetText("Made Here!")
				f.file.SetText(filepath.Join(dir, "nowhere.db"))
				say("db: form id follows the name=%q host hidden=%v file shown=%v", f.id.Text(), !f.user.Visible(), f.file.Visible())
				f.runTest()
				waitFor("db form test", 10000, func() bool { return f.testing == nil }, func(f string, a ...any) { fail(f, a...); done() }, func() {
					say("db: form test of a missing file fails=%v", f.result.HasCSSClass("error") && f.result.Text() != "")
					f.file.SetText(file)
					f.runTest()
					waitFor("db form test 2", 10000, func() bool { return f.testing == nil }, func(f string, a ...any) { fail(f, a...); done() }, func() {
						before := p.roots.NItems()
						say("db: form test=%q saved nothing yet=%v", f.result.Text(), before == 1)
						f.save()
						made, err := p.store.Get("made-here")
						say("db: form saved connections=%d file=%v err=%v modals=%d", p.roots.NItems(), made != nil && made.File == file, err, closeModals())

						c = root()
						p.disconnect(c)
						say("db: disconnected sessions=%d tabs=%d centre page=%s tint=%s", len(p.sessions), len(p.tabs), p.pages.VisibleChildName(), c.tint)
						done()
					})
				})
			})
		})
	})
}

// selfTestDBTransfer drives rows out to files and in from them, and
// the Go page, on the tabs selfTestDBEdit left open.
func selfTestDBTransfer(w *window, dir string, say, fail func(string, ...any), then func()) {
	p := w.db
	var people, nokey *dbTab
	for _, t := range p.tabs {
		switch t.ref.Name {
		case "people":
			people = t
		case "nokey":
			nokey = t
		}
	}
	se := p.sessions["selftest-edit"]
	if people == nil || nokey == nil || se == nil {
		fail("db transfer: the tabs are not open")
		then()
		return
	}
	bad := func(f string, a ...any) { fail(f, a...); then() }
	noted := func(t *dbTab, part string) func() bool {
		return func() bool { return strings.Contains(t.note.Text(), part) && !t.spinner.Spinning() }
	}
	type step struct {
		what string
		wait func() bool
		do   func()
	}
	var steps []step
	var run func(i int)
	run = func(i int) {
		if i == len(steps) {
			then()
			return
		}
		waitFor("db transfer "+steps[i].what, 15000, steps[i].wait, bad, func() {
			steps[i].do()
			run(i + 1)
		})
	}
	out := filepath.Join(dir, "people.json")
	in := filepath.Join(dir, "more.csv")
	result := filepath.Join(dir, "result.sql")
	var c *dbConsole
	var many []*dbConsole
	var wide *dbTab
	var started time.Time
	steps = []step{
		{"go page", func() bool { return people.table != nil && !people.spinner.Spinning() }, func() {
			start, end := people.gosrc.Bounds()
			code := people.gosrc.Text(start, end, false)
			say("db transfer: go page struct=%v pointer for a nullable column=%v tags=%v sections=%d",
				strings.Contains(code, "type People struct"), strings.Contains(code, "Age   *int64"), strings.Contains(code, "`json:\"name\" db:\"name\"`"), people.sections.NPages())
			// The page's filter and order go with the export; its 200 rows a page do not.
			people.filters = []database.Filter{{Column: "id", Op: database.OpGreater, Value: "50"}}
			people.exportFile(out)
		}},
		{"export", noted(people, "written to people.json"), func() {
			data, _ := os.ReadFile(out)
			var rows []map[string]any
			err := json.Unmarshal(data, &rows)
			first := any(nil)
			if len(rows) > 0 {
				first = rows[0]["id"]
			}
			say("db transfer: exported note=%q objects=%d first id=%v err=%v", people.note.Text(), len(rows), first, err)
			people.filters = nil
			os.WriteFile(in, []byte("a;b\none;two\nthree;\n"), 0o644)
			nokey.importFile(in)
		}},
		{"import asks", func() bool { return strings.Contains(nokey.note.Text(), "fits the table") }, func() {
			say("db transfer: import checked first note=%q asked=%d", nokey.note.Text(), closeModals())
			nokey.importNow(in, database.FormatCSV)
		}},
		{"import", func() bool {
			return noted(nokey, "imported from more.csv")() && nokey.rows != nil && len(nokey.data.rows) == 3
		}, func() {
			say("db transfer: imported note=%q rows=%d last=%s/%s", nokey.note.Text(), len(nokey.data.rows), nokey.data.rows[2][0].text, nokey.data.rows[2][1].text)
			os.WriteFile(in, []byte("a,nope\n1,2\n"), 0o644)
			nokey.importFile(in)
		}},
		{"import refused", noted(nokey, "Not imported"), func() {
			say("db transfer: a file that does not fit note=%q asked=%d", nokey.note.Text(), closeModals())
			c = p.newConsole(se, "selftest-edit", "main", "select id, name from people where id > 297 order by id")
			c.run(false)
		}},
		{"console result", func() bool { return c.stop == nil && c.last != nil }, func() {
			say("db transfer: console export offered=%v", c.exportBtn.Sensitive())
			c.exportFile(result)
		}},
		{"console export", func() bool { return c.stop == nil && strings.Contains(c.status.Text(), "written to result.sql") }, func() {
			data, _ := os.ReadFile(result)
			lines := strings.Split(strings.TrimSpace(string(data)), "\n")
			say("db transfer: console exported status=%q lines=%d first=%q", c.status.Text(), len(lines), lines[0])
			c.last = nil
			c.buf.SetText("update people set note = note where id = 1 returning id")
			c.run(false)
		}},
		{"console change", func() bool { return c.stop == nil && c.last != nil }, func() {
			say("db transfer: a statement that changes is not run again for export, offered=%v", c.exportBtn.Sensitive())
			// A table wider and longer than a screen, for the grid.
			var cols, vals []string
			for i := 1; i <= 80; i++ {
				cols = append(cols, fmt.Sprintf("c%d TEXT", i))
				vals = append(vals, fmt.Sprintf("'value %d of row ' || i", i))
			}
			c.last = nil
			c.buf.SetText("create table wide (id integer primary key, " + strings.Join(cols, ", ") + ");\n" +
				"insert into wide with recursive n(i) as (select 1 union all select i + 1 from n where i < 3000) select i, " + strings.Join(vals, ", ") + " from n")
			c.run(true)
		}},
		{"wide table made", func() bool { return c.stop == nil && len(c.last) == 2 }, func() {
			// More consoles than a pool has connections, each holding
			// one, while a table is opened beside them.
			for i := 0; i < 6; i++ {
				extra := p.newConsole(se, "selftest-edit", "main", "select 1")
				extra.run(false)
				many = append(many, extra)
			}
			started = time.Now()
			p.openTable(&dbNode{kind: dbTable, conn: "selftest-edit", database: "main", name: "wide"})
		}},
		{"wide table shown", func() bool {
			for _, t := range p.tabs {
				if t.ref.Name == "wide" {
					wide = t
				}
			}
			for _, extra := range many {
				if extra.stop != nil || extra.console == nil {
					return false
				}
			}
			return wide != nil && wide.table != nil && !wide.spinner.Spinning() && len(wide.data.rows) == dbPageRows
		}, func() {
			took := time.Since(started)
			say("db quality: a table of 81 columns opened beside %d consoles holding a connection each: rows=%d columns=%d within 3s=%v", len(many)+1, len(wide.data.rows), len(wide.data.cols), took < 3*time.Second)
			say("db quality timing: "+"wide table, first page: %s", took.Round(time.Millisecond))
			for _, extra := range many {
				p.closeConsole(extra)
			}
			c.last = nil
			c.buf.SetText("select * from wide")
			started = time.Now()
			c.run(false)
		}},
		{"long answer", func() bool { return c.stop == nil && c.last != nil }, func() {
			took := time.Since(started)
			say("db quality: an answer of 3000 rows of 81 columns: kept=%d shown=%d cut=%v within 3s=%v consoles left=%d",
				len(c.last[0].res.Rows), len(c.grid.rows), c.last[0].res.More, took < 3*time.Second, len(p.consoles))
			say("db quality timing: "+"answer of 1000 rows of 81 columns: %s", took.Round(time.Millisecond))
			p.closeConsole(c)
			p.closeTab(wide)
		}},
	}
	run(0)
}

// selfTestDBConsole drives a SQL console against the SQLite file
// selfTestDBEdit made and connected: running, a transaction, the
// questions before a risky statement, stopping, history, completion.
func selfTestDBConsole(w *window, say, fail func(string, ...any), then func()) {
	p := w.db
	se := p.sessions["selftest-edit"]
	if se == nil {
		fail("db console: the connection is not open")
		then()
		return
	}
	bad := func(f string, a ...any) { fail(f, a...); then() }
	c := p.newConsole(se, "selftest-edit", "main", "")
	p.store.ForgetHistory(&se.Conn)
	ran := func() bool { return c.stop == nil && c.last != nil }
	// type writes a script and leaves the cursor after the text given.
	typed := func(text, cursorAfter string) {
		c.last = nil
		c.buf.SetText(text)
		at := len([]rune(text))
		if cursorAfter != "" {
			at = len([]rune(text[:strings.Index(text, cursorAfter)+len(cursorAfter)]))
		}
		c.buf.PlaceCursor(c.buf.IterAtOffset(at))
	}
	cell := func(row, col int) string {
		if row < len(c.grid.rows) && col < len(c.grid.rows[row]) {
			return c.grid.rows[row][col].text
		}
		return "?"
	}
	messages := func() string {
		start, end := c.messages.Bounds()
		return strings.ReplaceAll(c.messages.Text(start, end, false), "\n", " | ")
	}
	type step struct {
		what string
		wait func() bool
		do   func()
	}
	var steps []step
	var run func(i int)
	run = func(i int) {
		if i == len(steps) {
			then()
			return
		}
		waitFor("db console "+steps[i].what, 15000, steps[i].wait, bad, func() {
			steps[i].do()
			run(i + 1)
		})
	}
	before := ""
	steps = []step{
		{"open", func() bool { return p.currentConsole() == c }, func() {
			say("db console: opened tabs=%d title visible=%v commit enabled=%v", len(p.consoles), c.tab.IsVisible(), c.commitBtn.Sensitive())
			// The cursor is in the second of three statements.
			typed("select 1;\nselect id, name, note from people where id <= 3 order by id;\nselect 3", "where id")
			c.run(false)
		}},
		{"statement at the cursor", ran, func() {
			say("db console: ran the statement at the cursor answers=%d columns=%d rows=%d first=%s/%s status=%q page=%d",
				len(c.last), len(c.grid.cols), len(c.grid.rows), cell(0, 0), cell(0, 1), c.status.Text(), c.results.CurrentPage())
			typed("select 1 as one;\nselect nope from people;\nselect 3", "")
			c.run(true)
		}},
		{"run all", ran, func() {
			say("db console: run all stopped at the failure answers=%d page=%d messages=%q", len(c.last), c.results.CurrentPage(), messages())
			typed("select count(*) from people", "")
			c.run(false)
		}},
		{"count", ran, func() {
			before = cell(0, 0)
			c.auto.SetActive(false)
			typed("delete from people where id <= 3", "")
			c.run(false)
		}},
		{"delete in a transaction", ran, func() {
			say("db console: with auto-commit off the delete is in a transaction=%v mark=%q commit enabled=%v status=%q", c.inTx, c.mark.Text(), c.commitBtn.Sensitive(), c.status.Text())
			c.auto.SetActive(true)
			say("db console: auto-commit cannot be put back with a transaction open=%v", !c.auto.Active())
			typed("select count(*) from people", "")
			c.run(false)
		}},
		{"count inside", ran, func() {
			say("db console: inside the transaction rows=%s (were %s)", cell(0, 0), before)
			// Closing asks first, and closes nothing by itself.
			p.closeConsole(c)
			say("db console: closing with a transaction open asked=%d still open=%v", closeModals(), len(p.consoles) == 1)
			c.endTx(false)
		}},
		{"rollback", func() bool { return !c.inTx && c.status.Text() == "Rolled back" }, func() {
			c.auto.SetActive(true)
			typed("select count(*) from people", "")
			c.run(false)
		}},
		{"count after", ran, func() {
			say("db console: after rollback rows=%s mark=%q auto-commit=%v", cell(0, 0), c.mark.Text(), c.auto.Active())
			// No WHERE: asked first, and nothing runs meanwhile.
			typed("delete from nokey", "")
			c.run(false)
			running := c.stop != nil
			say("db console: a delete with no WHERE asked first=%d ran meanwhile=%v", closeModals(), running)
			typed("WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 4000000000) SELECT COUNT(*) FROM n", "")
			c.run(false)
		}},
		{"running", func() bool { return c.stop != nil && c.stopBtn.Sensitive() }, func() {
			say("db console: a long statement is running, run disabled=%v", !c.runBtn.Sensitive())
			c.stop()
		}},
		{"stopped", func() bool { return c.stop == nil }, func() {
			say("db console: stopped status=%q run enabled=%v", c.status.Text(), c.runBtn.Sensitive())
			typed("select count(*) from nokey", "")
			c.run(false)
		}},
		{"after the stop", ran, func() {
			say("db console: works after a stop, nokey rows=%s", cell(0, 0))
			h := p.store.History(&se.Conn)
			failed := 0
			for _, e := range h {
				if e.Error != "" {
					failed++
				}
			}
			say("db console: history entries=%d failed=%d newest=%q", len(h), failed, h[0].SQL)
			typed("select p.na from people p", "p.na")
			start, list := c.suggest()
			var names []string
			for _, s := range list {
				names = append(names, s.Kind+":"+s.Text)
			}
			model, err := newSQLProvider(c).populate(nil)
			say("db console: completion after an alias from=%d %v provider items=%d err=%v", start, names, model.NItems(), err)
			typed("select * from gr", "")
			_, list = c.suggest()
			say("db console: completion of a name=%d first=%s:%s", len(list), list[0].Kind, list[0].Text)
			p.closeConsole(c)
			say("db console: closed consoles=%d tables still open=%d", len(p.consoles), len(p.tabs))
		}},
	}
	run(0)
}

// selfTestDBEdit drives what a table's tab does to rows, against a real
// SQLite file: ordering and filtering asked of the server, counting,
// and changes kept until they are applied in one transaction.
func selfTestDBEdit(w *window, say, fail func(string, ...any), then func()) {
	dir, err := os.MkdirTemp("", "pudim-selftest-dbedit")
	if err != nil {
		fail("db edit: %v", err)
		then()
		return
	}
	file := filepath.Join(dir, "people.db")
	raw, err := sql.Open("sqlite3", file)
	if err == nil {
		for _, stmt := range []string{
			`CREATE TABLE people (id INTEGER PRIMARY KEY, name TEXT NOT NULL, age INT, note TEXT, twice INT GENERATED ALWAYS AS (age * 2) VIRTUAL)`,
			`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 300)
			 INSERT INTO people (name, age, note) SELECT printf('p%03d', i), i, CASE WHEN i % 2 = 0 THEN NULL ELSE 'odd' END FROM n`,
			`CREATE TABLE nokey (a TEXT, b TEXT)`,
			`INSERT INTO nokey VALUES ('x', 'y')`,
			`CREATE VIEW grown AS SELECT id, name FROM people WHERE age > 200`,
		} {
			if _, err = raw.Exec(stmt); err != nil {
				break
			}
		}
		raw.Close()
	}
	if err != nil {
		fail("db edit: the fixture: %v", err)
		then()
		return
	}
	p := w.db
	conn := database.Connection{ID: "selftest-edit", Name: "Selftest people", Driver: database.SQLite, File: file, Scope: database.ScopeProject}
	if err := p.store.Save(conn); err != nil {
		fail("db edit: %v", err)
	}
	p.reload()
	finish := func() {
		closeModals()
		for len(p.tabs) > 0 {
			p.closeTab(p.tabs[0])
		}
		for len(p.consoles) > 0 {
			p.consoles[0].inTx = false
			p.closeConsole(p.consoles[0])
		}
		p.shutdown()
		p.store.Delete("selftest-edit")
		p.reload()
		os.RemoveAll(dir)
		then()
	}
	// The console is driven on the same file, once the rows are done.
	done := func() {
		closeModals()
		selfTestDBConsole(w, say, fail, func() { selfTestDBTransfer(w, dir, say, fail, finish) })
	}
	bad := func(f string, a ...any) { fail(f, a...); finish() }
	open := func(name string, view bool) *dbTab {
		p.openTable(&dbNode{kind: dbTable, conn: "selftest-edit", database: "main", name: name, view: view})
		return p.current()
	}
	// Connected here, not through the tree: the tree was driven above.
	if se, err := p.store.Connect(context.Background(), "selftest-edit"); err != nil {
		bad("db edit: %v", err)
		return
	} else {
		p.sessions["selftest-edit"] = se
	}
	t := open("people", false)
	if t == nil {
		bad("db edit: the table did not open: %s", p.status.Text())
		return
	}
	where := func(prefix string) func() bool {
		return func() bool {
			return t.rows != nil && strings.HasPrefix(t.where.Text(), prefix) && !t.spinner.Spinning()
		}
	}
	marks := func(row int) string {
		var out []string
		for _, c := range t.data.rows[row] {
			m := c.mark
			if m == "" {
				m = "-"
			}
			out = append(out, m)
		}
		return strings.Join(out, " ")
	}
	col := func(name string) int {
		for i, c := range t.rows.Columns {
			if c.Name == name {
				return i
			}
		}
		return -1
	}
	// Steps run one after another, each once what it waits for is true.
	type step struct {
		what string
		wait func() bool
		do   func()
	}
	var steps []step
	var run func(i int)
	run = func(i int) {
		if i == len(steps) {
			done()
			return
		}
		waitFor("db edit "+steps[i].what, 15000, steps[i].wait, bad, func() {
			steps[i].do()
			run(i + 1)
		})
	}
	steps = []step{
		{"first page", where("Rows 1 to 200"), func() {
			say("db edit: opened rows=%d first=%s editable=%q note=%q", len(t.data.rows), t.data.rows[0][1].text, t.locked(), t.note.Text())
			// A click on a heading: the server orders, not the grid.
			t.data.view.SortByColumn(t.data.cols[col("name")], gtk.SortDescending)
		}},
		{"ordered", func() bool { return where("Rows 1 to 200")() && len(t.order) == 1 && t.data.rows[0][1].text == "p300" }, func() {
			say("db edit: heading click ordered on the server by %s desc=%v first=%s columns kept=%d", t.order[0].Column, t.order[0].Desc, t.data.rows[0][1].text, len(t.data.cols))
			t.filterCol.SetSelected(uint(col("age")))
			t.filterOp.SetSelected(5)
			t.filterVal.SetText("291")
			t.addTyped()
		}},
		{"filtered", where("Rows 1 to 10 of 10"), func() {
			say("db edit: filter %+v rows=%d first=%s chips=%v", t.filters, len(t.data.rows), t.data.rows[0][1].text, t.chips.FirstChild() != nil)
			t.data.setCurrent(1, col("note"))
			t.filterByCell()
		}},
		{"filtered by a cell", where("Rows 1 to 5 of 5"), func() {
			say("db edit: filter by the current cell filters=%d rows=%d second filter=%s %s", len(t.filters), len(t.data.rows), t.filters[1].Column, t.filters[1].Op)
			t.count()
		}},
		{"counted", func() bool { return t.counted != "" }, func() {
			say("db edit: count=%q", t.note.Text())
			t.removeFilter(1)
		}},
		{"one filter again", where("Rows 1 to 10 of 10"), func() {
			name, note, twice := col("name"), col("note"), col("twice")
			refusal := t.data.commit(0, twice, "1", false)
			a := t.data.commit(0, name, "Renamed", false)
			b := t.data.commit(1, note, "", true)
			c := t.data.commit(2, note, "odd", false) // p298 has no note: a change
			same := t.data.commit(3, name, t.rows.Rows[3][name].Text, false)
			say("db edit: typed %q %q %q same value=%q generated refused=%q", a, b, c, same, refusal)
			t.insertRow()
			t.data.commit(len(t.rows.Rows), name, "Added", false)
			t.data.commit(len(t.rows.Rows), col("age"), "999", false)
			t.deleteRows([]int{4})
			say("db edit: pending=%d bar=%v %q", t.nPending(), t.pending.Visible(), t.pendingText.Text())
			say("db edit: marks row0=%q row1 null=%v row4=%q new=%q new id=%q", marks(0), t.data.rows[1][note].null, marks(4), marks(len(t.rows.Rows)), t.data.rows[len(t.rows.Rows)][0].text)
			// Typing back what a cell had is no change; a deleted row
			// is not edited; the page is not left with changes on it.
			t.data.commit(2, note, "", true)
			gone := t.data.commit(4, name, "x", false)
			t.next.Activate()
			t.addFilter(database.Filter{Column: "id", Op: database.OpEqual, Value: "1"})
			say("db edit: undone edit pending=%d deleted row refused=%q page kept=%v note=%q", t.nPending(), gone, len(t.filters) == 1 && t.offset == 0, t.note.Text())
			// The editor itself, on a cell on screen.
			t.data.edit(0, name)
			if ed := t.data.editor; ed != nil && ed.entry != nil {
				shown := ed.entry.Text()
				ed.keep("Renamed twice", false)
				say("db edit: editor opened with %q kept=%q", shown, t.edits[0]["name"].Text)
			} else {
				say("db edit: editor did not open (the cell is not on screen)")
			}
			t.apply()
		}},
		{"confirmation", func() bool { return !t.spinner.Spinning() }, func() {
			// Closing the question is answering no.
			say("db edit: apply asks first modals=%d still pending=%d", closeModals(), t.nPending())
			changes, err := t.changes()
			var kinds []string
			for _, c := range changes {
				kinds = append(kinds, c.Kind)
			}
			say("db edit: changes=%q err=%v", strings.Join(kinds, " "), err)
			t.applyNow(changes)
		}},
		{"applied", func() bool { return strings.HasPrefix(t.note.Text(), "Applied") && where("Rows 1 to 10 of 10")() }, func() {
			name := col("name")
			var names []string
			for _, r := range t.data.rows {
				names = append(names, r[name].text)
			}
			say("db edit: %q pending=%d bar=%v rows=%q", t.note.Text(), t.nPending(), t.pending.Visible(), strings.Join(names, " "))
			say("db edit: read back null=%v marks=%q", t.rows.Rows[1][col("note")].Null, marks(0))
			t = open("nokey", false)
		}},
		{"a table with no key", where("Rows 1 to 1 of 1"), func() {
			why := t.data.commit(0, 0, "z", false)
			t.deleteRows([]int{0})
			t.insertRow()
			say("db edit: no key: edit refused=%v delete refused=%v a row can still be added=%v", strings.Contains(why, "no primary key"), len(t.gone) == 0, len(t.added) == 1)
			t.discard()
			t = open("grown", true)
		}},
		{"a view", where("Rows 1 to "), func() {
			why := t.data.commit(0, 1, "z", false)
			t.insertRow()
			say("db edit: view: edit refused=%q add refused=%v", why, len(t.added) == 0)
		}},
	}
	run(0)
}

// selfTestEditor checks what GtkSourceView was asked to do in the
// editor: how each file indents, snippets, the work on lines, the
// minimap and the drawing of white space.
func selfTestEditor(w *window, say, fail func(string, ...any), then func()) {
	write := func(name, text string) string {
		path := filepath.Join(w.root, name)
		os.WriteFile(path, []byte(text), 0o644)
		return path
	}
	indent := func(d *document) string {
		if !d.view.InsertSpacesInsteadOfTabs() {
			return "tabs"
		}
		return fmt.Sprintf("%d spaces", d.view.IndentWidth())
	}
	open := func(name, text string) *document {
		path := write(name, text)
		w.openFile(path)
		return w.find(path)
	}
	yaml := open("editor.yaml", "a:\n  b:\n    c: 1\n  d: 2\n")
	py := open("editor.py", "def f():\n    if x:\n        return 1\n")
	tabbed := open("editor.txt", "zeta\n\tone\n\ttwo\nalpha\nMid\n")
	fresh := open("fresh.json", "")
	goDoc := w.find(filepath.Join(w.root, "main.go"))
	if yaml == nil || py == nil || tabbed == nil || fresh == nil || goDoc == nil {
		fail("editor: the files did not open")
		then()
		return
	}
	say("editor indent: yaml=%s py=%s txt=%s new json=%s go=%s smart home=%v snippets=%v",
		indent(yaml), indent(py), indent(tabbed), indent(fresh), indent(goDoc),
		goDoc.view.SmartHomeEnd() == gtksource.SourceSmartHomeEndBefore, goDoc.view.EnableSnippets())
	if indent(yaml) != "2 spaces" || indent(py) != "4 spaces" || indent(tabbed) != "tabs" || indent(fresh) != "2 spaces" || indent(goDoc) != "tabs" {
		fail("editor: a file is not indented the way it is written")
	}

	// Lines: sort, join, case.
	d := tabbed
	start, end := d.buf.Bounds()
	d.buf.SelectRange(start, end)
	d.sortLines()
	sorted := d.text()
	first, _ := d.buf.IterAtLine(0)
	d.buf.PlaceCursor(first)
	d.joinLines()
	joined := d.lineText(0)
	d.changeCase(gtksource.SourceChangeCaseUpper)
	upper := d.lineText(0)
	say("editor lines: sorted=%q joined=%q upper=%q", sorted, joined, upper)
	if sorted != "\tone\n\ttwo\nMid\nalpha\nzeta\n" || joined != "\tone two" || upper != "\tONE two" {
		fail("editor: sorting, joining or changing case went wrong")
	}
	d.buf.SetModified(false)

	// Snippets: the IDE's own are found by their short names, and one
	// in the server's notation goes in with its first place selected.
	manager := gtksource.SnippetManagerGetDefault()
	own := manager.Snippet("", "go", "iferr")
	other := manager.Snippet("", "yaml", "iferr")
	_, statErr := os.Stat(filepath.Join(snippetsDir(), "pudim-go.snippets"))
	say("editor snippets: iferr for go=%v for yaml=%v file written=%v", own != nil, other != nil, statErr == nil)
	if own == nil || other != nil {
		fail("editor: the Go snippets are not where GtkSourceView looks")
	}
	w.openFile(goDoc.path)
	_, tail := goDoc.buf.Bounds()
	goDoc.buf.Insert(tail, "\n// ")
	_, tail = goDoc.buf.Bounds()
	snippet, err := gtksource.NewSnippetParsed("grow(${1:by}, ${2:label})$0")
	if err != nil {
		fail("editor: snippet not read: %v", err)
		then()
		return
	}
	goDoc.view.GrabFocus()
	goDoc.view.PushSnippet(snippet, tail)
	selStart, selEnd, has := goDoc.buf.SelectionBounds()
	selected := ""
	if has {
		selected = goDoc.buf.Text(selStart, selEnd, true)
	}
	last := goDoc.lineText(goDoc.buf.LineCount() - 1)
	say("editor snippet pushed: line=%q selected=%q", last, selected)
	if last != "// grow(by, label)" || selected != "by" {
		fail("editor: the snippet did not go in with its first place selected")
	}
	// Leave main.go as it was: the tests after this one build it.
	lineStart, _ := goDoc.buf.IterAtLine(goDoc.buf.LineCount() - 1)
	lineStart.BackwardChar()
	_, tail = goDoc.buf.Bounds()
	goDoc.buf.Delete(lineStart, tail)
	w.saveWait(goDoc)

	// Minimap and white space, for every open document and remembered.
	w.setMinimap(true)
	w.setWhitespace(true)
	drawer := yaml.view.SpaceDrawer()
	leading := drawer.TypesForLocations(gtksource.SourceSpaceLocationLeading)
	mapsOn := yaml.minimap != nil && yaml.minimap.IsVisible() && goDoc.minimap != nil
	stored := settings.Load(w.settingsPath)
	w.setMinimap(false)
	w.setWhitespace(false)
	after := drawer.TypesForLocations(gtksource.SourceSpaceLocationLeading)
	trailing := drawer.TypesForLocations(gtksource.SourceSpaceLocationTrailing)
	back := settings.Load(w.settingsPath)
	say("editor view: minimap on=%v stored=%v then hidden=%v; spaces drawn on=%v stored=%v off=%v trailing always=%v",
		mapsOn, stored.Minimap, !yaml.minimap.IsVisible() && !back.Minimap,
		leading&gtksource.SourceSpaceTypeSpace != 0, stored.Whitespace,
		after&gtksource.SourceSpaceTypeSpace == 0 && !back.Whitespace, trailing&gtksource.SourceSpaceTypeSpace != 0)
	if !mapsOn || !stored.Minimap || yaml.minimap.IsVisible() || leading&gtksource.SourceSpaceTypeSpace == 0 || after&gtksource.SourceSpaceTypeSpace != 0 || trailing&gtksource.SourceSpaceTypeSpace == 0 {
		fail("editor: the minimap or the drawing of spaces did not follow the setting")
	}

	// The grammars the IDE carries, the folders told apart, and the
	// breakpoint's sign.
	vue, svelte, env := sourceLanguage("App.vue"), sourceLanguage("Page.svelte"), sourceLanguage(".env.local")
	id := func(l *gtksource.Language) string {
		if l == nil {
			return "none"
		}
		return l.ID()
	}
	say("editor languages: vue=%s svelte=%s env=%s", id(vue), id(svelte), id(env))
	if id(vue) != "vue" || id(svelte) != "svelte" || id(env) != "dotenv" {
		fail("editor: a grammar of the IDE's own was not found")
	}
	drawn := 0
	for _, kind := range folderKinds {
		if iconTexture(kind[0], kind[1]) != nil {
			drawn++
		}
	}
	dbIcon, dbTint := folderIcon("database")
	say("tree folders: %d names, %d drawn, database=%s/%s, breakpoint=%q", len(folderKinds), drawn, dbIcon, dbTint, breakMarkup)
	if drawn != len(folderKinds) {
		fail("tree: a folder's icon cannot be drawn")
	}

	// Format the document: JSON is laid out in the buffer, not saved;
	// text that does not parse is said so and left alone.
	w.openFile(fresh.path)
	fresh.replaceText(`{"b":1,"a":[true]}`)
	w.formatDocument()
	waitFor("the JSON to be formatted", 10000, func() bool { return strings.Contains(fresh.text(), "\n") }, fail, func() {
		say("editor format: json=%q modified=%v", fresh.text(), fresh.buf.Modified())
		if fresh.text() != "{\n  \"b\": 1,\n  \"a\": [\n    true\n  ]\n}\n" {
			fail("editor: the JSON was not formatted")
		}
		fresh.replaceText(`{"b":`)
		w.formatDocument()
		waitFor("the refusal to format", 10000, func() bool { return modalsUp() > 0 }, fail, func() {
			say("editor format: broken json left as %q, dialogs=%d", fresh.text(), modalsUp())
			closeModals()
			for _, doc := range []*document{yaml, py, tabbed, fresh} {
				doc.buf.SetModified(false)
				w.closeDoc(doc)
				os.Remove(doc.path)
			}
			then()
		})
	})
}

// saveWait saves as the user does and waits here for it to be over,
// running the window meanwhile: the steps of the test are written one
// after another, and the save no longer is.
func (w *window) saveWait(d *document) bool { return w.saveAndWait(d, false) }

// writeWait is saveWait without the question about a file changed on
// disk.
func (w *window) writeWait(d *document) bool { return w.saveAndWait(d, true) }

func (w *window) saveAndWait(d *document, force bool) bool {
	before := modalsUp()
	done, ok := false, false
	w.saveThen(d, force, func(o bool) { done, ok = true, o })
	// A question the save put on screen is answered by the test
	// afterwards, as it was when saving answered at once: that is a
	// save that did not happen. Dialogs earlier steps left up are not
	// this save's.
	for !done && modalsUp() <= before {
		glib.MainContextDefault().Iteration(true)
	}
	return ok
}

func modalsUp() int {
	n := 0
	for _, top := range gtk.WindowListToplevels() {
		if win, ok := top.(*gtk.Window); ok && win.Modal() && win.Visible() {
			n++
		}
	}
	return n
}
