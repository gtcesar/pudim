// Package ui is the GTK4 front end. It holds no business logic: everything
// it does goes through the same internal packages the CLI and the MCP server
// use.
package ui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	gtksource "github.com/diamondburned/gotk4-sourceview/pkg/gtksource/v5"
	"github.com/diamondburned/gotk4/pkg/gdk/v4"
	"github.com/diamondburned/gotk4/pkg/gio/v2"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"

	"github.com/gtcesar/pudim/internal/debug"
	"github.com/gtcesar/pudim/internal/lsp"
	"github.com/gtcesar/pudim/internal/product"
	"github.com/gtcesar/pudim/internal/session"
	"github.com/gtcesar/pudim/internal/settings"
	"github.com/gtcesar/pudim/internal/watch"
	"github.com/gtcesar/pudim/internal/workspace"
)

// Run opens a project window and blocks until the application quits. path
// may be a directory, or a file, which is then opened in its project. It
// returns the process exit code.
func Run(path string) int {
	if path == "" {
		return start("", "")
	}
	path, err := filepath.Abs(path)
	if err == nil {
		// Resolve symlinks so the paths we hand to gopls match the ones it
		// reports back.
		path, err = filepath.EvalSymlinks(path)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, product.Command+":", err)
		return 1
	}
	root, err := workspace.FindRoot(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, product.Command+":", err)
		return 1
	}
	initial := ""
	if path != root {
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			initial = path
		}
	}

	return start(root, initial)
}

// RunLast starts the IDE without being told what to open, which is what
// clicking its icon does: on the project opened last if its folder is
// still there, and otherwise on a dialog that asks for one.
func RunLast() int {
	if path, err := settings.Path(); err == nil {
		last := settings.Load(path).LastProject
		if info, err := os.Stat(last); last != "" && err == nil && info.IsDir() {
			return Run(last)
		}
	}
	return Run("")
}

// rememberProject notes root as the project RunLast opens.
func rememberProject(root string) {
	path, err := settings.Path()
	if err != nil {
		return
	}
	s := settings.Load(path)
	if s.LastProject == root {
		return
	}
	s.LastProject = root
	// Failing to remember a preference is not worth a dialog.
	_ = settings.Save(path, s)
}

// chooseProject asks for a folder before there is any window, and
// opens it. Closing the dialog without choosing ends the program:
// there is nothing else on the screen to go back to.
func chooseProject(app *gtk.Application) {
	// Without a window the application would end at once.
	app.Hold()
	dialog := gtk.NewFileDialog()
	dialog.SetTitle("Open a Go project")
	dialog.SelectFolder(context.Background(), nil, func(res gio.AsyncResulter) {
		defer app.Release()
		file, err := dialog.SelectFolderFinish(res)
		if err != nil || file == nil {
			return
		}
		path, err := filepath.EvalSymlinks(file.Path())
		if err != nil {
			fmt.Fprintln(os.Stderr, product.Command+":", err)
			return
		}
		root, err := workspace.FindRoot(path)
		if err != nil {
			fmt.Fprintln(os.Stderr, product.Command+":", err)
			return
		}
		openProject(app, root, "")
	})
}

// start runs the application on a project, or, when root is empty, on
// the dialog that asks for one.
func start(root, initial string) int {
	installLogFilter()
	began := time.Now()
	app := gtk.NewApplication(product.AppID, gio.ApplicationNonUnique)
	app.ConnectActivate(func() {
		gtksource.Init()
		installStyle()
		if root == "" {
			chooseProject(app)
			return
		}
		// The picture goes up first and the window is built behind it;
		// the self-test wants neither the picture nor the wait.
		if !selfTesting && product.Getenv("NO_SPLASH") == "" {
			splash := showSplash(app, root)
			hold := uint(splashMillis)
			if product.Getenv("DEBUG_SPLASH") != "" {
				hold = 20000 // long enough to look at it
			}
			glib.TimeoutAdd(60, func() bool {
				openProject(app, root, initial)
				if product.Getenv("DEBUG_STARTUP") != "" {
					glib.IdleAdd(func() {
						fmt.Printf("startup: %s (60ms of it is the splash going up first)\n", time.Since(began).Round(time.Millisecond))
					})
				}
				glib.TimeoutAdd(hold, func() bool {
					splash.Destroy()
					return false
				})
				return false
			})
			return
		}
		w := openProject(app, root, initial)
		// PUDIM_DEBUG_STARTUP prints the time to the first idle after the
		// window is presented, which approximates time-to-first-frame.
		if product.Getenv("DEBUG_STARTUP") != "" {
			glib.IdleAdd(func() {
				fmt.Printf("startup: %s\n", time.Since(began).Round(time.Millisecond))
			})
		}
		if selfTesting {
			glib.IdleAdd(func() { selfTest(w) })
		} else if tourDir != "" {
			glib.IdleAdd(func() { tour(w) })
		}
	})
	// Pass no arguments to GTK: the command line is ours.
	return app.Run(nil)
}

// openProject opens a window on a project as it was left, and initial,
// if not empty, in a tab. The first use creates the project's .pudim
// folder, where the IDE keeps what it knows about the project.
func openProject(app *gtk.Application, root, initial string) *window {
	w := newWindow(app, root)
	// The self-test needs the same window every time.
	var last session.State
	if !selfTesting {
		last = session.Load(root)
	}
	w.restoreLayout(last)
	w.win.Present()
	w.restoreFiles(last)
	if initial != "" {
		w.openFile(initial)
	}
	if !selfTesting {
		w.saveSession()
	}
	if !selfTesting && tourDir == "" {
		rememberProject(root)
	}
	return w
}

// window is one project window: a file tree, a notebook of open documents
// and the gopls client they share.
type window struct {
	// header is the top bar; wide are the words in it that a narrow
	// window hides, compact whether they are hidden now.
	header   *gtk.HeaderBar
	wide     []*gtk.Widget
	compact  bool
	fitted   bool
	app      *gtk.Application
	win      *gtk.ApplicationWindow
	root     string
	tree     *fileTree
	notebook *gtk.Notebook
	docs     []*document
	// cover is the last coverage run, nil when none is shown.
	cover   *coverage
	run     *runPanel
	modules *modulesPanel
	api     *apiPanel
	db      *dbPanel
	search  *searchPanel
	git     *gitPanel
	refs    *refsPanel
	env     *envPanel
	outline *outlinePanel
	goTo    *gotoDialog // nil unless the prompt is open
	// actionMenu is the Alt+Enter menu while it is up, with how many
	// actions it lists.
	actionMenu  *gtk.Popover
	actionCount int
	findBar     *findBar
	conflicts   *conflictBar
	sidebar     *gtk.Stack
	// sideTitle names the sidebar page shown; rail holds the buttons
	// that choose it, by page name.
	sideTitle *gtk.Label
	rail      map[string]*gtk.ToggleButton
	// centre shows the welcome page or the editor tabs.
	centre *gtk.Stack
	term   terminalTab
	// dark is whether the current colour scheme is a dark one.
	dark bool
	// accels remembers each action's shortcuts, to give them back after
	// the terminal borrowed the Control ones.
	accels map[string][]string
	dbg    *debugPanel
	dialog *gtk.FileDialog
	// The status line's facts about where the user is.
	statusBranch, statusCursor, statusGo *gtk.Label
	tools                                *toolPanel
	toolsPane                            *gtk.Paned
	// toolsToggle is the header button that shows or hides the panel.
	toolsToggle *gtk.ToggleButton
	// sidePane divides sidebar and editor, split the editor and the
	// bottom panel; their positions are part of the session.
	sidePane *gtk.Paned
	split    *gtk.Paned
	// splitBeforeAPI is where split was before the API client folded
	// the bottom panel down; 0 when it did not.
	splitBeforeAPI int
	// restoring is set while a session is being reopened, so the partial
	// state is not saved over the one being restored.
	restoring bool

	// theme is the editor colour scheme in use; settingsPath is where the
	// choice is remembered, empty if that location is unavailable.
	theme        string
	settingsPath string
	// noHints is the user's choice not to see types and parameter names
	// beside the lines.
	noHints bool
	// minimap and whitespace are the editor preferences of the same
	// names, for every document.
	minimap, whitespace bool
	// noNumbers hides the line numbers.
	noNumbers bool
	// sideToggle is the header button that shows or hides the sidebar.
	sideToggle *gtk.ToggleButton

	client      *lsp.Client
	lspStarting bool

	// diags holds gopls's latest diagnostics per file, so a file opened
	// later can be underlined at once; problems is what the list shows.
	diags    map[string][]lsp.Diagnostic
	problems problemSet

	// closing is set once the user has settled unsaved changes, so the next
	// close request goes through.
	closing bool
	// watcher follows the project's files; nil if it could not start.
	watcher *watch.Watcher
}

func newWindow(app *gtk.Application, root string) *window {
	w := &window{app: app, root: root, diags: map[string][]lsp.Diagnostic{}}

	w.theme = settings.DefaultTheme
	if path, err := settings.Path(); err == nil {
		w.settingsPath = path
		stored, chosen := settings.Stored(path)
		w.theme = stored.EditorTheme
		w.noHints = stored.NoHints
		w.minimap = stored.Minimap
		w.whitespace = stored.Whitespace
		w.noNumbers = stored.NoLineNumbers
		// Until the user picks a theme, follow the system's appearance.
		// The self-test needs the same theme every time.
		if !chosen && !selfTesting && !systemPrefersDark() {
			w.theme = lightTheme
		}
	}
	w.setTheme(w.theme, false)

	w.notebook = gtk.NewNotebook()
	w.notebook.SetScrollable(true)
	w.notebook.SetShowBorder(false)

	w.tree = newFileTree(w)
	// After the switch, when current() already answers with the new tab.
	w.notebook.ConnectSwitchPage(func(gtk.Widgetter, uint) {
		glib.IdleAdd(func() {
			w.outline.refresh()
			w.showCursor()
			if w.conflicts != nil {
				w.conflicts.refresh()
			}
		})
	})

	// The sidebar switches between tools; each page other than the file
	// tree loads its data only when first shown.
	w.modules = newModulesPanel(w)
	w.sidebar = gtk.NewStack()
	w.sidebar.SetVExpand(true)
	w.sidebar.AddTitled(w.tree.widget, "files", "Files")
	w.search = newSearchPanel(w)
	w.sidebar.AddTitled(w.search.widget, "search", "Search")
	w.git = newGitPanel(w)
	w.sidebar.AddTitled(w.git.widget, "git", "Git")
	w.outline = newOutlinePanel(w)
	w.sidebar.AddTitled(w.outline.widget, "outline", "Outline")
	w.sidebar.AddTitled(w.modules.widget, "modules", "Modules")
	w.api = newAPIPanel(w)
	w.sidebar.AddTitled(w.api.widget, "api", "API")
	w.db = newDBPanel(w)
	w.sidebar.AddTitled(w.db.widget, "db", "Databases")
	w.sidebar.NotifyProperty("visible-child", func() {
		w.showSidePage()
		switch w.sidebar.VisibleChildName() {
		case "modules":
			w.modules.shown()
		case "git":
			w.git.shown()
		case "outline":
			w.outline.refresh()
		case "api":
			w.api.shown()
		case "db":
			w.db.shown()
		}
		w.showCentre()
	})
	w.sideTitle = gtk.NewLabel("")
	w.sideTitle.SetXAlign(0)
	w.sideTitle.AddCSSClass("pudim-side-title")
	side := gtk.NewBox(gtk.OrientationVertical, 0)
	side.SetSizeRequest(200, -1)
	side.Append(w.sideTitle)
	side.Append(w.sidebar)
	rail := w.newRail()

	// With no file open the editor area says what can be done, instead
	// of being an empty rectangle.
	w.findBar = newFindBar(w)
	w.notebook.SetVExpand(true)
	editor := gtk.NewBox(gtk.OrientationVertical, 0)
	editor.Append(w.findBar.widget)
	w.conflicts = newConflictBar(w)
	editor.Append(w.conflicts.widget)
	editor.Append(w.notebook)
	w.centre = gtk.NewStack()
	w.centre.AddNamed(w.newWelcome(), "welcome")
	w.centre.AddNamed(editor, "editor")
	w.centre.AddNamed(w.api.centre, "api")
	w.centre.AddNamed(w.db.centre, "db")
	w.notebook.ConnectPageAdded(func(gtk.Widgetter, uint) { w.showCentre() })
	w.notebook.ConnectPageRemoved(func(gtk.Widgetter, uint) { w.showCentre() })

	// Every divider is wide enough to see and grab.
	paned := gtk.NewPaned(gtk.OrientationHorizontal)
	paned.SetWideHandle(true)
	paned.SetStartChild(side)
	paned.SetEndChild(w.centre)
	// Wide enough for the widest page, the API client with its row of
	// buttons: narrower, the divider would jump when that page is shown.
	paned.SetPosition(310)
	paned.SetResizeStartChild(false)
	paned.SetShrinkStartChild(false)
	paned.SetShrinkEndChild(false)
	w.sidePane = paned

	w.win = gtk.NewApplicationWindow(app)
	w.win.SetTitle(product.Name + " — " + filepath.Base(root))
	w.win.SetDefaultSize(1280, 800)

	// Before the run panel: its toolbar holds the Debug button.
	w.dbg = newDebugPanel(w)
	w.run = newRunPanel(w)
	w.run.bottom.AppendPage(w.git.diffPage, tabLabel("file-diff", gtk.NewLabel("Diff")))
	w.refs = newRefsPanel(w)
	w.run.bottom.AppendPage(w.refs.widget, tabLabel("link", gtk.NewLabel("References")))
	w.tools = newToolPanel(w)
	w.env = newEnvPanel(w)
	w.run.bottom.AppendPage(w.env.widget, tabLabel("wrench", gtk.NewLabel("Environment")))
	w.term = newTerminalTab(w)
	// The theme may have been applied before the tab existed.
	w.term.retheme(w.dark)
	w.run.bottom.AppendPage(w.term.root(), tabLabel("terminal", gtk.NewLabel("Terminal")))
	w.run.bottom.AppendPage(w.dbg.widget, tabLabel("debug-bug", gtk.NewLabel("Debug")))
	w.run.bottom.ConnectSwitchPage(func(_ gtk.Widgetter, page uint) {
		switch page {
		case envPage:
			w.env.shown()
		case diffPage:
			w.git.diffForCurrent()
		case termPage:
			glib.IdleAdd(w.term.focus)
		}
	})
	split := gtk.NewPaned(gtk.OrientationVertical)
	split.SetWideHandle(true)
	split.SetStartChild(paned)
	split.SetEndChild(w.run.bottom)
	split.SetPosition(460)
	split.SetResizeEndChild(false)
	split.SetShrinkStartChild(false)
	split.SetShrinkEndChild(false)
	w.split = split
	split.SetVExpand(true)

	// The Go summary sits on the right and keeps its width when the
	// window is resized.
	w.toolsPane = gtk.NewPaned(gtk.OrientationHorizontal)
	w.toolsPane.SetWideHandle(true)
	w.toolsPane.SetStartChild(split)
	w.toolsPane.SetEndChild(w.tools.widget)
	w.toolsPane.SetResizeEndChild(false)
	w.toolsPane.SetShrinkStartChild(false)
	w.toolsPane.SetShrinkEndChild(false)
	w.toolsPane.SetHExpand(true)
	w.placeTools(1280, defaultToolsWidth)

	body := gtk.NewBox(gtk.OrientationHorizontal, 0)
	body.Append(rail)
	body.Append(gtk.NewSeparator(gtk.OrientationVertical))
	body.Append(w.toolsPane)
	body.SetVExpand(true)

	content := gtk.NewBox(gtk.OrientationVertical, 0)
	content.Append(body)
	content.Append(gtk.NewSeparator(gtk.OrientationHorizontal))
	w.addStatusItems()
	content.Append(w.run.statusBar)
	w.win.SetChild(content)
	w.win.SetTitlebar(w.newHeader())
	w.fitHeader(1280)
	// The surface tells every change of size, also of a window that is
	// maximized or tiled, which the window's own properties do not.
	w.win.ConnectRealize(func() {
		if surface := w.win.Surface(); surface != nil {
			gdk.BaseSurface(surface).ConnectLayout(func(width, _ int) { w.fitHeader(width) })
		}
	})
	w.showSidePage()
	// The summary needs the same facts as the Environment tab.
	glib.IdleAdd(func() {
		w.env.shown()
		w.tools.loadModule()
		w.git.shown()
	})
	w.addAction("open-file", w.openFileDialog, "<Meta>o", "<Control>o")
	w.addAction("open-project", w.openProjectDialog, "<Meta><Shift>o", "<Control><Shift>o")
	w.addAction("debug-start", w.dbg.start, "F5")
	w.addAction("debug-over", func() { w.dbg.step((*debug.Session).Next) }, "F10")
	w.addAction("debug-into", func() { w.dbg.step((*debug.Session).StepIn) }, "F11")
	w.addAction("debug-out", func() { w.dbg.step((*debug.Session).StepOut) }, "<Shift>F11")
	w.addAction("show-terminal", func() { w.run.bottom.SetCurrentPage(termPage) }, "<Control>grave")

	// Save, close and find act on what the middle of the window shows:
	// a file, or a request of the API client.
	w.addAction("save", func() {
		if w.apiFront() {
			if t := w.api.current(); t != nil {
				t.save()
			}
		} else if d := w.current(); d != nil {
			w.saveThen(d, false, nil)
		}
	}, "<Meta>s", "<Control>s")
	w.addAction("close-tab", func() {
		if w.centre.VisibleChildName() == "db" {
			w.db.closeCurrent()
		} else if w.apiFront() {
			w.api.closeCurrent()
		} else if d := w.current(); d != nil {
			w.closeDoc(d)
		}
	}, "<Meta>w", "<Control>w")
	w.addAction("api-send", func() {
		if w.apiFront() {
			if t := w.api.current(); t != nil {
				t.send()
			}
		}
	}, "<Meta>Return", "<Control>Return")

	w.addAction("toggle-comment", func() {
		if d := w.current(); d != nil {
			d.toggleComment()
		}
	}, "<Meta>slash", "<Control>slash")
	w.addAction("duplicate-line", func() {
		if d := w.current(); d != nil {
			d.duplicateLines()
		}
	}, "<Meta>d", "<Control>d")
	w.addLineActions()
	// Coming back to the window is when another program may have
	// changed the files.
	w.win.NotifyProperty("is-active", func() {
		if w.win.IsActive() && !w.closing {
			w.checkDisk()
		}
	})
	w.startWatching()
	w.addAction("goto-definition", w.gotoDefinition, "F12")
	w.addAction("find-references", w.findReferences, "<Shift>F12")
	w.addAction("goto-implementation", w.gotoImplementation, "<Meta>F12", "<Control>F12")
	w.addAction("goto-anything", w.showGoto, "<Meta>p", "<Control>p")
	w.addAction("show-outline", func() { w.sidebar.SetVisibleChildName("outline") }, "<Meta><Shift>l", "<Control><Shift>l")
	w.addAction("rename-symbol", w.renameSymbol, "F2")
	w.addAction("code-actions", w.showActions, "<Alt>Return")
	w.addAction("find", func() {
		if w.apiFront() {
			if t := w.api.current(); t != nil {
				t.res.find.GrabFocus()
			}
			return
		}
		w.findBar.show()
	}, "<Meta>f", "<Control>f")
	w.addAction("find-next", func() { w.findBar.step(true) }, "<Meta>g", "<Control>g")
	w.addAction("find-previous", func() { w.findBar.step(false) }, "<Meta><Shift>g", "<Control><Shift>g")
	w.addAction("search-project", func() {
		w.sidebar.SetVisibleChildName("search")
		w.search.entry.GrabFocus()
	}, "<Meta><Shift>f", "<Control><Shift>f")
	w.addAction("test", func() { w.run.tests.start() }, "<Meta>t", "<Control>t")
	w.addAction("test-here", func() { w.run.tests.startHere() }, "<Meta><Shift>t", "<Control><Shift>t")
	w.addAction("debug-test-here", func() { w.run.tests.debugHere() }, "<Meta><Shift>d", "<Control><Shift>d")
	w.addAction("test-cover", func() { w.run.tests.startCover() })
	w.addAction("clear-coverage", func() { w.showCoverage(nil) })
	w.addAction("toggle-fold", func() {
		if d := w.current(); d != nil {
			d.toggleFoldAtCursor()
		}
	}, "<Meta>period", "<Control>period")
	w.addAction("run", func() { w.run.start(true) }, "<Meta>r", "<Control>r")
	w.addAction("build", func() { w.run.start(false) }, "<Meta>b", "<Control>b")

	// Coming back from another program is when the disk is most likely to
	// have changed under the IDE.
	w.win.NotifyProperty("is-active", func() {
		if w.win.IsActive() {
			w.syncWithDisk()
		}
	})
	w.win.ConnectCloseRequest(w.onCloseRequest)
	app.ConnectShutdown(func() {
		w.dbg.shutdown()
		w.run.shutdown()
		w.term.shutdown()
		w.db.shutdown()
		if w.client != nil {
			w.client.Close()
		}
	})
	return w
}

func (w *window) addAction(name string, run func(), accels ...string) {
	action := gio.NewSimpleAction(name, nil)
	action.ConnectActivate(func(*glib.Variant) { run() })
	w.win.AddAction(action)
	w.app.SetAccelsForAction("win."+name, accels)
	if w.accels == nil {
		w.accels = map[string][]string{}
	}
	w.accels[name] = accels
}

// setTerminalKeys hands the Control shortcuts to the terminal while it
// has the keyboard (Ctrl+R searches the shell's history, Ctrl+D ends its
// input) and gives them back afterwards. Shortcuts with other modifiers,
// function keys and Ctrl+` stay with the window.
func (w *window) setTerminalKeys(terminal bool) {
	for name, accels := range w.accels {
		keep := accels
		if terminal {
			keep = nil
			for _, a := range accels {
				if !strings.HasPrefix(a, "<Control>") || a == "<Control>grave" {
					keep = append(keep, a)
				}
			}
		}
		w.app.SetAccelsForAction("win."+name, keep)
	}
}

// apiFront reports whether the middle of the window shows the API client
// rather than the editor.
func (w *window) apiFront() bool { return w.centre.VisibleChildName() == "api" }

// showCentre picks what the middle of the window shows: the API client
// while its sidebar page is up, else the editor tabs, or the welcome
// page when no file is open.
func (w *window) showCentre() {
	name := "welcome"
	switch {
	case w.sidebar.VisibleChildName() == "api":
		name = "api"
	case w.sidebar.VisibleChildName() == "db":
		name = "db"
	case w.notebook.NPages() > 0:
		name = "editor"
	}
	was := w.centre.VisibleChildName()
	w.centre.SetVisibleChildName(name)
	// A request and its response need the height the bottom panel
	// usually has: it is pushed down as far as it goes while the API
	// client is up, and put back where it was afterwards.
	// The API client and the database client are tools that take the
	// centre; rows of a table want the height as much as a response.
	tool := func(n string) bool { return n == "api" || n == "db" }
	if w.split == nil || tool(name) == tool(was) {
		return
	}
	if tool(name) {
		w.splitBeforeAPI = w.split.Position()
		if h := w.split.Height(); h > 0 {
			w.split.SetPosition(h - 38)
		}
	} else if w.splitBeforeAPI > 0 {
		w.split.SetPosition(w.splitBeforeAPI)
		w.splitBeforeAPI = 0
	}
}

// current returns the document in the selected tab, or nil.
func (w *window) current() *document {
	n := w.notebook.CurrentPage()
	for _, d := range w.docs {
		if n >= 0 && w.notebook.PageNum(d.page) == n {
			return d
		}
	}
	return nil
}

func (w *window) find(path string) *document {
	for _, d := range w.docs {
		if d.path == path {
			return d
		}
	}
	return nil
}

// openFile shows path in a tab, reusing the tab if it is already open.
func (w *window) openFile(path string) {
	// A file asked for while the API client is up: the editor comes back.
	if name := w.sidebar.VisibleChildName(); name == "api" || name == "db" {
		w.sidebar.SetVisibleChildName("files")
	}
	if d := w.find(path); d != nil {
		w.notebook.SetCurrentPage(w.notebook.PageNum(d.page))
		d.view.GrabFocus()
		return
	}
	text, err := workspace.ReadTextFile(path)
	if err != nil {
		showError(&w.win.Window, "Cannot open "+filepath.Base(path), err)
		return
	}

	d := newDocument(w, path, text)
	w.docs = append(w.docs, d)
	n := w.notebook.AppendPage(d.page, d.tab)
	w.notebook.SetTabReorderable(d.page, true)
	w.notebook.SetCurrentPage(n)
	d.view.GrabFocus()
	w.saveSession()

	if d.isGo() {
		d.showDiagnostics(w.diags[path])
		if w.client != nil {
			d.attachLSP(w.client)
			d.scheduleHints(w)
		} else {
			w.startLSP()
		}
	}
}

// onDiagnostics records what gopls published for a file and updates the
// editor underlines and the Problems list. Main thread only.
func (w *window) onDiagnostics(path string, diags []lsp.Diagnostic) {
	if len(diags) == 0 {
		delete(w.diags, path)
	} else {
		w.diags[path] = diags
	}
	if d := w.find(path); d != nil {
		d.showDiagnostics(diags)
	}
	w.problems.setLive(path, diags)
	w.run.showProblems(w.problems.list())
}

// gotoDefinition jumps to the definition of the symbol under the cursor.
func (w *window) gotoDefinition() {
	d := w.current()
	if d == nil || d.client == nil {
		return
	}
	client, path := d.client, d.path
	pos := d.lspPosition(d.buf.IterAtMark(d.buf.GetInsert()))
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		locs, err := client.Definition(ctx, path, pos)
		if err != nil || len(locs) == 0 {
			return
		}
		glib.IdleAdd(func() {
			start := locs[0].Range.Start
			w.openFileAt(locs[0].Path(), start.Line+1, start.Character+1, true)
		})
	}()
}

// openFileAt opens path and puts the cursor at a 1-based line and column.
// Compilers count columns in bytes and gopls in UTF-16 units; utf16 says
// which this is. A column of 0 means the line start.
func (w *window) openFileAt(path string, line, column int, utf16 bool) {
	w.openFile(path)
	d := w.find(path)
	if d == nil {
		return
	}
	byteCol := max(column-1, 0)
	if utf16 {
		byteCol = lsp.UTF16ToByte(d.lineText(line-1), byteCol)
	}
	iter, ok := d.buf.IterAtLineIndex(line-1, byteCol)
	if !ok {
		// The column is past the end of the line, or the line is gone:
		// fall back to the nearest valid place GTK offers.
		if iter, ok = d.buf.IterAtLine(line - 1); !ok {
			return
		}
	}
	d.reveal(iter)
	d.buf.PlaceCursor(iter)
	// Scroll once the view has a size. A new tab has none yet, and a tab
	// that is not in front has none until it is shown; scrolling a view
	// without a size leaves it a line down and a column across. A file
	// opened at its start needs no scrolling at all.
	if (line > 1 || byteCol > 0) && !d.scrollPending {
		d.scrollPending = true
		glib.TimeoutAdd(40, func() bool {
			if w.find(d.path) != d {
				return false // closed meanwhile
			}
			if !d.view.Mapped() || d.view.Height() <= 1 {
				return true
			}
			d.scrollPending = false
			d.view.ScrollToMark(d.buf.GetInsert(), 0.25, false, 0, 0)
			return false
		})
	}
	d.view.GrabFocus()
}

// startLSP launches gopls for the project off the main thread, once, and
// attaches every open Go document when it is ready.
func (w *window) startLSP() {
	if w.lspStarting {
		return
	}
	w.lspStarting = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		client, err := lsp.Start(ctx, w.root, lsp.Options{
			// Called on the client's reader goroutine: hop to the main one.
			OnDiagnostics: func(path string, diags []lsp.Diagnostic) {
				glib.IdleAdd(func() { w.onDiagnostics(path, diags) })
			},
		})
		glib.IdleAdd(func() {
			if err != nil {
				// Editing still works without gopls, but silently losing
				// completion and diagnostics would look like a bug: say so
				// in the window, not only on stderr.
				fmt.Fprintln(os.Stderr, product.Command+":", err)
				w.run.setNotice("Code intelligence is off: " + strings.TrimPrefix(err.Error(), "lsp: "))
				return
			}
			w.client = client
			for _, d := range w.docs {
				if d.isGo() {
					d.attachLSP(client)
					d.scheduleHints(w)
				}
			}
			w.outline.refresh()
		})
	}()
}

// saveThen formats a Go document through gopls and writes it to disk,
// then calls then, if not nil, on the window's thread, saying whether the
// file was written. The window is not held while gopls formats: the
// user can go on typing, and what is written is the text as it is when
// the answer comes. With nothing to wait for (not Go, no gopls) all of
// it happens before this returns. A read-only document is left alone.
//
// With force it does not stop to ask when the file was changed on disk
// by something else since it was read.
func (w *window) saveThen(d *document, force bool, then func(ok bool)) {
	done := func(ok bool) {
		if then != nil {
			then(ok)
		}
	}
	if d.readOnly {
		done(true)
		return
	}
	if !force && d.diskChanged() {
		name := filepath.Base(d.path)
		choose(&w.win.Window, "Overwrite "+name+"?",
			"The file was changed on disk by another program after you opened it. Saving replaces that version with yours.",
			[]string{"Cancel", "Overwrite"}, func(choice int) {
				if choice == 1 {
					w.saveThen(d, true, then)
				} else {
					done(false)
				}
			})
		return
	}
	// A second save while the first waits for gopls joins it: two of
	// them would format the same text twice and write it twice.
	d.saveWaiters = append(d.saveWaiters, done)
	if len(d.saveWaiters) > 1 {
		return
	}
	d.formatThen(func() {
		ok := w.writeNow(d)
		waiters := d.saveWaiters
		d.saveWaiters = nil
		for _, tell := range waiters {
			tell(ok)
		}
	})
}

// savedOr reports that no document has unsaved edits, which is when
// something that reads the files may go ahead. Otherwise it saves them
// and calls again, the caller itself as a rule, once they are all
// written: it then finds its own conditions as they are by then.
func (w *window) savedOr(again func()) bool {
	for _, d := range w.docs {
		if d.buf.Modified() && !d.readOnly {
			w.saveAllThen(again)
			return false
		}
	}
	return true
}

// writeNow puts the document's text on disk as it is.
func (w *window) writeNow(d *document) bool {
	if err := workspace.WriteFile(d.path, []byte(d.text())); err != nil {
		showError(&w.win.Window, "Cannot save "+filepath.Base(d.path), err)
		return false
	}
	d.buf.SetModified(false)
	d.stamp()
	if d.client != nil {
		d.client.DidSave(d.path)
	}
	return true
}

// saveAllThen saves every document with unsaved edits and calls then if
// all of them were written: what runs, is tested or is merged must be
// what is on screen. If one could not be saved, its error is on screen
// and then is not called. With nothing to save or to wait for, then is
// called before this returns.
//
// The caller's own conditions (nothing else running, say) may no longer
// hold when then is called, the window having been free meanwhile: then
// looks at them again.
func (w *window) saveAllThen(then func()) {
	var modified []*document
	for _, d := range w.docs {
		if d.buf.Modified() && !d.readOnly {
			modified = append(modified, d)
		}
	}
	left, failed := len(modified), false
	if left == 0 {
		then()
		return
	}
	// All at once: gopls formats them side by side, and the wait is the
	// slowest one's, not the sum.
	for _, d := range modified {
		w.saveThen(d, false, func(ok bool) {
			failed = failed || !ok
			if left--; left == 0 && !failed {
				then()
			}
		})
	}
}

// reloadIfUnmodified re-reads an open document after a tool rewrote its file
// on disk. A document with unsaved edits is left alone: the user's text wins
// until they decide otherwise.
func (w *window) reloadIfUnmodified(path string) {
	d := w.find(path)
	if d == nil || d.buf.Modified() {
		return
	}
	text, err := workspace.ReadTextFile(path)
	if err != nil {
		return
	}
	if text == d.text() {
		d.stamp()
		return
	}
	d.replaceText(text)
	d.buf.SetModified(false)
	d.stamp()
}

// closeDoc closes a tab, asking first if it has unsaved changes.
func (w *window) closeDoc(d *document) {
	if !d.buf.Modified() {
		w.removeDoc(d)
		return
	}
	choose(&w.win.Window,
		"Save changes to "+filepath.Base(d.path)+"?",
		"Your changes will be lost if you don't save them.",
		[]string{"Cancel", "Discard", "Save"},
		func(choice int) {
			switch choice {
			case 1:
				w.removeDoc(d)
			case 2:
				w.saveThen(d, false, func(ok bool) {
					if ok {
						w.removeDoc(d)
					}
				})
			}
		})
}

func (w *window) removeDoc(d *document) {
	// Closing the last tab switches to no page at all, which GTK does not
	// announce.
	defer glib.IdleAdd(func() { w.outline.refresh() })
	if n := w.notebook.PageNum(d.page); n >= 0 {
		w.notebook.RemovePage(n)
	}
	for i, other := range w.docs {
		if other == d {
			w.docs = append(w.docs[:i], w.docs[i+1:]...)
			break
		}
	}
	d.closeSignature()
	if d.client != nil {
		d.client.DidClose(d.path)
	}
	// While the window is closing the session was already saved, with
	// every tab still in it.
	if !w.closing {
		w.saveSession()
	}
}

// onCloseRequest keeps the window open while there are unsaved changes the
// user has not decided about. Returning true blocks the close.
func (w *window) onCloseRequest() bool {
	if w.closing {
		w.saveSession()
		return false
	}
	var modified []*document
	var names []string
	for _, d := range w.docs {
		if d.buf.Modified() {
			modified = append(modified, d)
			names = append(names, filepath.Base(d.path))
		}
	}
	requests := w.api.unsaved()
	for _, t := range requests {
		names = append(names, "request "+t.id)
	}
	if len(modified) == 0 && len(requests) == 0 {
		w.saveSession()
		return false
	}
	choose(&w.win.Window,
		fmt.Sprintf("Save changes to %d item(s) before closing?", len(names)),
		strings.Join(names, "\n"),
		[]string{"Cancel", "Discard All", "Save All"},
		func(choice int) {
			switch choice {
			case 1:
				w.closing = true
				w.win.Close()
			case 2:
				// If a file cannot be saved its error dialog is up
				// and the window stays.
				w.saveAllThen(func() {
					for _, t := range requests {
						if !t.save() {
							return
						}
					}
					w.closing = true
					w.win.Close()
				})
			}
		})
	return true
}
