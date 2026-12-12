package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	gtksource "github.com/diamondburned/gotk4-sourceview/pkg/gtksource/v5"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
	"github.com/diamondburned/gotk4/pkg/pango"

	"github.com/gtcesar/pudim/internal/git"
)

// diffPage is the position of the Diff tab in the bottom notebook.
const diffPage = 4

// gitPanel is the sidebar page for the everyday Git loop: see what changed,
// stage, commit. internal/git does the work. Nothing here pushes, pulls or
// discards changes, and a commit happens only when the user presses Commit.
type gitPanel struct {
	w       *window
	widget  *gtk.Box
	branch  *gtk.Label
	message *gtk.TextView
	commit  *gtk.Button
	status  *gtk.Label
	list    *gtk.ListBox
	rows    []gitRow
	state   git.Status
	// branches and commits are what the branch menu and the History
	// list show; both are read together with the status.
	branches  []git.Branch
	commits   []git.CommitInfo
	history   *gtk.ListBox
	branchBtn *gtk.Button
	mergeBtn  *gtk.Button
	// merge is the merge that stopped half way, if any, read with the
	// status; mergeBar says so and offers to finish or abort it.
	merge       git.MergeState
	mergeBar    *gtk.Box
	mergeLabel  *gtk.Label
	mergeFinish *gtk.Button
	// remote holds Fetch, Pull and Push; pushing is set while the push
	// plan is being worked out or its confirmation is open.
	remote                     *gtk.Box
	fetchBtn, pullBtn, pushBtn *gtk.Button
	pushing                    bool
	// loaded is set once the page has been shown; busy while a git command
	// started here is running.
	loaded bool
	busy   bool
	// again is set when a reading was asked for while one was running.
	again bool
	// result says the status line holds what the last operation said
	// ("Committed 1a2b3c4"), not the counts a reading leaves there.
	result bool
	// waiting is what was asked for while something was running, in
	// the order it was asked.
	waiting []func()

	diffView *gtksource.View
	diffBuf  *gtksource.Buffer
	diffPage *gtk.ScrolledWindow
}

// gitRow is what a list row stands for: a section header or one file in
// the staged or the unstaged section.
type gitRow struct {
	header bool
	file   git.File
	staged bool
}

func newGitPanel(w *window) *gitPanel {
	g := &gitPanel{w: w}

	g.branch = gtk.NewLabel("")
	g.branch.SetXAlign(0)
	g.branch.SetHExpand(true)
	g.branch.SetEllipsize(pango.EllipsizeEnd)
	g.branch.AddCSSClass("heading")
	top := gtk.NewBox(gtk.OrientationHorizontal, 4)
	top.Append(g.branch)
	g.branchBtn = iconButton("chevron-down", "Switch branch or create one", g.showBranches)
	top.Append(g.branchBtn)
	g.mergeBtn = iconButton("git-merge", "Merge another branch into this one", g.showMerge)
	top.Append(g.mergeBtn)

	g.mergeLabel = gtk.NewLabel("")
	g.mergeLabel.SetXAlign(0)
	g.mergeLabel.SetWrap(true)
	g.mergeFinish = gtk.NewButtonWithLabel("Finish merge")
	g.mergeFinish.AddCSSClass("suggested-action")
	g.mergeFinish.SetTooltipText("Commit the merge, once no file is in conflict")
	g.mergeFinish.ConnectClicked(g.finishMerge)
	abort := gtk.NewButtonWithLabel("Abort")
	abort.SetTooltipText("Give the merge up and put the files back as they were before it")
	abort.ConnectClicked(g.abortMerge)
	mergeButtons := gtk.NewBox(gtk.OrientationHorizontal, 6)
	mergeButtons.Append(g.mergeFinish)
	mergeButtons.Append(abort)
	g.mergeBar = gtk.NewBox(gtk.OrientationVertical, 4)
	g.mergeBar.Append(g.mergeLabel)
	g.mergeBar.Append(mergeButtons)
	g.mergeBar.SetVisible(false)
	top.Append(iconButton("refresh-cw", "Reload", g.load))

	// The remote: what Fetch learns is shown as counts on Pull and Push.
	remoteBtn := func(label, tip string, run func()) *gtk.Button {
		b := gtk.NewButtonWithLabel(label)
		b.AddCSSClass("pudim-compact")
		b.SetTooltipText(tip)
		b.SetHExpand(true)
		b.ConnectClicked(run)
		return b
	}
	g.fetchBtn = remoteBtn("Fetch", "See what the remote has; changes no file", g.fetch)
	g.pullBtn = remoteBtn("Pull", "Bring the remote's commits into this branch (fast-forward only)", g.pull)
	g.pushBtn = remoteBtn("Push", "Send this branch's commits to the remote; asks first, never forces", g.push)
	g.remote = gtk.NewBox(gtk.OrientationHorizontal, 4)
	g.remote.SetHomogeneous(true)
	g.remote.Append(g.fetchBtn)
	g.remote.Append(g.pullBtn)
	g.remote.Append(g.pushBtn)

	g.message = gtk.NewTextView()
	g.message.SetWrapMode(gtk.WrapWordChar)
	g.message.SetAcceptsTab(false)
	g.message.SetTopMargin(4)
	g.message.SetBottomMargin(4)
	g.message.SetLeftMargin(6)
	g.message.SetRightMargin(6)
	msgScroll := gtk.NewScrolledWindow()
	msgScroll.SetMinContentHeight(64)
	msgScroll.SetChild(g.message)
	// A text view has no placeholder of its own: a label over it, shown
	// while the message is empty, says what the box is for.
	hint := gtk.NewLabel("Commit message")
	hint.AddCSSClass("pudim-hint")
	hint.SetHAlign(gtk.AlignStart)
	hint.SetVAlign(gtk.AlignStart)
	hint.SetMarginStart(7)
	hint.SetMarginTop(5)
	hint.SetCanTarget(false)
	g.message.Buffer().ConnectChanged(func() { hint.SetVisible(g.message.Buffer().CharCount() == 0) })
	msgOver := gtk.NewOverlay()
	msgOver.SetChild(msgScroll)
	msgOver.AddOverlay(hint)
	msgFrame := gtk.NewFrame("")
	msgFrame.SetLabelWidget(nil)
	msgFrame.SetChild(msgOver)
	msgFrame.SetTooltipText("Commit message")

	g.commit = gtk.NewButtonWithLabel("Commit")
	g.commit.AddCSSClass("suggested-action")
	g.commit.SetTooltipText("Commit the staged changes")
	g.commit.ConnectClicked(g.doCommit)
	stageAll := gtk.NewButtonWithLabel("Stage all")
	stageAll.SetTooltipText("Stage every change, including new files")
	stageAll.ConnectClicked(g.stageAll)
	buttons := gtk.NewBox(gtk.OrientationHorizontal, 6)
	buttons.Append(g.commit)
	buttons.Append(stageAll)

	g.status = gtk.NewLabel("")
	g.status.SetXAlign(0)
	g.status.SetEllipsize(pango.EllipsizeEnd)
	g.status.AddCSSClass("dim-label")

	g.list = gtk.NewListBox()
	g.list.AddCSSClass("pudim-list")
	g.list.SetSelectionMode(gtk.SelectionSingle)
	g.list.ConnectRowActivated(func(row *gtk.ListBoxRow) {
		if i := row.Index(); i >= 0 && i < len(g.rows) && !g.rows[i].header {
			// A file in conflict is resolved in the editor.
			if r := g.rows[i]; r.file.Conflict {
				g.w.openFile(filepath.Join(g.state.Root, filepath.FromSlash(r.file.Path)))
				return
			}
			g.showDiff(g.rows[i])
		}
	})
	g.history = gtk.NewListBox()
	g.history.AddCSSClass("pudim-list")
	g.history.SetSelectionMode(gtk.SelectionSingle)
	g.history.ConnectRowActivated(func(row *gtk.ListBoxRow) {
		if i := row.Index(); i >= 0 && i < len(g.commits) {
			g.showCommit(g.commits[i].Hash)
		}
	})
	historyHead := gtk.NewLabel("History")
	historyHead.SetXAlign(0)
	historyHead.SetMarginTop(14)
	historyHead.SetMarginStart(2)
	historyHead.SetMarginBottom(2)
	historyHead.AddCSSClass("caption-heading")
	lists := gtk.NewBox(gtk.OrientationVertical, 0)
	lists.Append(g.list)
	lists.Append(historyHead)
	lists.Append(g.history)
	scroll := gtk.NewScrolledWindow()
	scroll.SetPolicy(gtk.PolicyNever, gtk.PolicyAutomatic)
	scroll.SetVExpand(true)
	scroll.SetChild(lists)

	g.widget = gtk.NewBox(gtk.OrientationVertical, 6)
	g.widget.SetMarginTop(2)
	g.widget.SetMarginStart(12)
	g.widget.SetMarginEnd(8)
	g.widget.Append(top)
	g.widget.Append(g.remote)
	g.widget.Append(g.mergeBar)
	g.widget.Append(msgFrame)
	g.widget.Append(buttons)
	g.widget.Append(g.status)
	g.widget.Append(scroll)

	g.diffBuf = gtksource.NewBuffer(nil)
	if lang := gtksource.LanguageManagerGetDefault().Language("diff"); lang != nil {
		g.diffBuf.SetLanguage(lang)
	}
	g.diffBuf.SetText(diffHint)
	g.diffView = gtksource.NewViewWithBuffer(g.diffBuf)
	g.diffView.SetLeftMargin(10)
	g.diffView.SetTopMargin(6)
	g.diffView.SetEditable(false)
	g.diffView.SetMonospace(true)
	g.diffView.SetCursorVisible(false)
	g.diffPage = gtk.NewScrolledWindow()
	g.diffPage.SetChild(g.diffView)
	return g
}

// shown is called when the page becomes visible.
func (g *gitPanel) shown() {
	g.loaded = true
	g.load()
}

// call runs a git operation off the main thread and then reloads the
// status. One at a time: a second request while busy is dropped.
func (g *gitPanel) call(what string, op func(context.Context) error, after func(error)) {
	if g.busy {
		// The page reads by itself when files change, so something may
		// be running when the user asks for this: it waits its turn
		// instead of being dropped.
		g.waiting = append(g.waiting, func() { g.call(what, op, after) })
		return
	}
	g.busy = true
	g.status.SetText(what + "…")
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		var st git.Status
		err := op(ctx)
		var statusErr error
		st, statusErr = git.GetStatus(ctx, g.w.root)
		var branches []git.Branch
		var commits []git.CommitInfo
		var merge git.MergeState
		if statusErr == nil {
			merge, _ = git.GetMergeState(ctx, g.w.root)
			branches, _ = git.Branches(ctx, g.w.root)
			commits, _ = git.Log(ctx, g.w.root, historyRows, "")
		}
		glib.IdleAdd(func() {
			g.busy = false
			g.merge = merge
			g.show(st, statusErr)
			g.showMergeState()
			g.w.conflicts.refresh()
			g.showHistory(branches, commits)
			if statusErr == nil {
				g.w.showBranch(st.Branch)
			} else {
				g.w.showBranch("")
			}
			g.w.refreshAllChangeMarks()
			g.result = after != nil
			if after != nil {
				after(err)
			} else if err != nil {
				showError(&g.w.win.Window, what+" failed", err)
			}
			switch {
			case len(g.waiting) > 0:
				// It ends by reading, which is what again asked for.
				next := g.waiting[0]
				g.waiting, g.again = g.waiting[1:], false
				next()
			case g.again:
				g.again = false
				g.quietLoad()
			}
		})
	}()
}

// quietLoad reads again because files changed, not because the user
// asked: the lists follow, and what the last operation said stays on
// the status line instead of giving way to counts a moment later.
func (g *gitPanel) quietLoad() {
	if g.busy {
		g.again = true
		return
	}
	said := ""
	if g.result {
		said = g.status.Text()
	}
	g.call("Reading", func(context.Context) error { return nil }, func(error) {
		if said != "" {
			g.status.SetText(said)
		} else {
			g.result = false
		}
	})
}

func (g *gitPanel) load() {
	if g.busy {
		// Read again when this is over: what is being read may already
		// be out of date.
		g.again = true
		return
	}
	g.call("Reading", func(context.Context) error { return nil }, nil)
}

func (g *gitPanel) show(st git.Status, err error) {
	g.rows = g.rows[:0]
	g.list.RemoveAll()
	usable := err == nil
	g.commit.SetSensitive(usable)
	g.message.SetSensitive(usable)
	g.remote.SetSensitive(false)
	switch {
	case errors.Is(err, git.ErrNotRepo):
		g.branch.SetText("No repository")
		g.status.SetText("This project is not in a Git repository")
		return
	case err != nil:
		g.branch.SetText("Git")
		g.status.SetText(err.Error())
		g.status.SetTooltipText(err.Error())
		return
	}
	g.state = st
	g.status.SetTooltipText("")

	name := st.Branch
	if name == "" {
		name = "detached HEAD"
	}
	g.branch.SetText(name)
	g.branch.SetTooltipText("")
	if st.Upstream != "" {
		g.branch.SetTooltipText("Tracks " + st.Upstream)
	}
	// The counts are as of the last fetch.
	count := func(label, arrow string, n int) string {
		if n > 0 {
			return fmt.Sprintf("%s %s%d", label, arrow, n)
		}
		return label
	}
	g.pullBtn.SetLabel(count("Pull", "↓", st.Behind))
	g.pushBtn.SetLabel(count("Push", "↑", st.Ahead))
	g.remote.SetSensitive(st.Branch != "")

	var staged, changes []git.File
	for _, f := range st.Files {
		if f.Staged() {
			staged = append(staged, f)
		}
		if f.Unstaged() {
			changes = append(changes, f)
		}
	}
	section := func(title string, files []git.File, isStaged bool) {
		if len(files) == 0 {
			return
		}
		head := gtk.NewLabel(fmt.Sprintf("%s (%d)", title, len(files)))
		head.SetXAlign(0)
		head.AddCSSClass("caption-heading")
		head.SetMarginTop(6)
		g.rows = append(g.rows, gitRow{header: true})
		g.list.Append(head)
		for _, f := range files {
			row := gitRow{file: f, staged: isStaged}
			g.rows = append(g.rows, row)
			g.list.Append(g.fileRow(row))
		}
	}
	section("Staged", staged, true)
	section("Changes", changes, false)
	switch {
	case len(st.Files) == 0:
		g.status.SetText("Nothing to commit")
	default:
		g.status.SetText(fmt.Sprintf("%d staged, %d not staged", len(staged), len(changes)))
	}
}

func (g *gitPanel) fileRow(r gitRow) gtk.Widgetter {
	letter := r.file.Worktree
	switch {
	case r.staged:
		letter = r.file.Index
	case r.file.Untracked:
		letter = "?"
	case r.file.Conflict:
		letter = "!"
	}
	mark := gtk.NewLabel(letter)
	mark.AddCSSClass("monospace")
	mark.SetWidthChars(2)
	name := gtk.NewLabel(r.file.Path)
	name.SetXAlign(0)
	name.SetHExpand(true)
	name.SetEllipsize(pango.EllipsizeStart)
	name.SetTooltipText(r.file.Path)

	row := gtk.NewBox(gtk.OrientationHorizontal, 4)
	row.Append(mark)
	row.Append(name)
	// Only what Git can put back: a tracked file's unstaged change.
	if !r.staged && !r.file.Untracked && !r.file.Conflict {
		undo := iconButton("undo-2", "Discard this change…", func() { g.discard(r.file.Path) })
		undo.SetHasFrame(false)
		row.Append(undo)
	}
	var btn *gtk.Button
	if r.staged {
		btn = iconButton("minus", "Unstage", func() { g.unstage(r.file.Path) })
	} else {
		btn = iconButton("plus", "Stage", func() { g.stage(r.file.Path) })
	}
	btn.SetHasFrame(false)
	row.Append(btn)
	return row
}

func (g *gitPanel) stage(path string) {
	do := func() {
		g.call("Staging", func(ctx context.Context) error { return git.Stage(ctx, g.state.Root, path) }, nil)
	}
	// Staging is how Git is told a conflict is resolved: not by accident
	// while the markers are still in the file.
	full := filepath.Join(g.state.Root, filepath.FromSlash(path))
	if data, err := os.ReadFile(full); err == nil && len(git.Conflicts(string(data))) > 0 {
		choose(&g.w.win.Window, filepath.Base(path)+" still has conflict markers",
			"Staging it tells Git the conflict is resolved, and the markers would be committed as they are.",
			[]string{"Cancel", "Open the file", "Stage anyway"}, func(choice int) {
				switch choice {
				case 1:
					g.w.openFile(full)
				case 2:
					do()
				}
			})
		return
	}
	do()
}

func (g *gitPanel) unstage(path string) {
	g.call("Unstaging", func(ctx context.Context) error { return git.Unstage(ctx, g.state.Root, path) }, nil)
}

func (g *gitPanel) stageAll() {
	var paths []string
	for _, f := range g.state.Files {
		if f.Unstaged() {
			paths = append(paths, f.Path)
		}
	}
	if len(paths) == 0 {
		return
	}
	g.call("Staging", func(ctx context.Context) error { return git.Stage(ctx, g.state.Root, paths...) }, nil)
}

func (g *gitPanel) messageText() string {
	buf := g.message.Buffer()
	return buf.Text(buf.StartIter(), buf.EndIter(), false)
}

// doCommit commits what is staged. Unsaved editor changes are not part of
// it, which the status line says rather than saving behind the user's back.
func (g *gitPanel) doCommit() {
	message := g.messageText()
	staged := 0
	for _, f := range g.state.Files {
		if f.Staged() {
			staged++
		}
	}
	switch {
	case staged == 0:
		g.status.SetText("Nothing is staged: use + on a file first")
		return
	case strings.TrimSpace(message) == "":
		g.status.SetText("Write a commit message first")
		g.message.GrabFocus()
		return
	}
	var hash string
	g.call("Committing", func(ctx context.Context) (err error) {
		hash, err = git.Commit(ctx, g.state.Root, message)
		return err
	}, func(err error) {
		if err != nil {
			showError(&g.w.win.Window, "The commit was not made", err)
			return
		}
		g.message.Buffer().SetText("")
		g.status.SetText("Committed " + hash)
	})
}

// showDiff puts one file's change in the Diff tab.
func (g *gitPanel) showDiff(r gitRow) {
	root, path, staged := g.state.Root, r.file.Path, r.staged
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		diff, err := git.Diff(ctx, root, path, staged)
		glib.IdleAdd(func() {
			switch {
			case err != nil:
				diff = err.Error()
			case diff == "":
				diff = "No textual change to show for " + path + " (binary file, or mode change only).\n"
			}
			if scheme := gtksource.StyleSchemeManagerGetDefault().Scheme(g.w.theme); scheme != nil {
				g.diffBuf.SetStyleScheme(scheme)
			}
			g.diffBuf.SetText(diff)
			g.w.run.bottom.SetCurrentPage(diffPage)
		})
	}()
}

func (g *gitPanel) diffText() string {
	return g.diffBuf.Text(g.diffBuf.StartIter(), g.diffBuf.EndIter(), false)
}

// historyRows is how many commits the History list shows.
const historyRows = 60

func (g *gitPanel) showHistory(branches []git.Branch, commits []git.CommitInfo) {
	g.branches, g.commits = branches, commits
	g.branchBtn.SetSensitive(len(branches) > 0)
	g.history.RemoveAll()
	for _, c := range commits {
		short := gtk.NewLabel(c.Short)
		short.AddCSSClass("monospace")
		short.AddCSSClass("dim-label")
		subject := gtk.NewLabel(c.Subject)
		subject.SetXAlign(0)
		subject.SetHExpand(true)
		subject.SetEllipsize(pango.EllipsizeEnd)
		row := gtk.NewBox(gtk.OrientationHorizontal, 8)
		row.SetMarginTop(3)
		row.SetMarginBottom(3)
		row.SetMarginStart(2)
		row.Append(short)
		row.Append(subject)
		date := c.Date
		if len(date) >= 16 {
			date = date[:10] + " " + date[11:16]
		}
		row.SetTooltipText(c.Subject + "\n" + c.Author + ", " + date)
		g.history.Append(row)
	}
}

// showCommit puts a commit's message and changes in the Diff tab.
func (g *gitPanel) showCommit(hash string) {
	root := g.state.Root
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		text, err := git.Show(ctx, root, hash)
		glib.IdleAdd(func() {
			if err != nil {
				text = err.Error()
			}
			if scheme := gtksource.StyleSchemeManagerGetDefault().Scheme(g.w.theme); scheme != nil {
				g.diffBuf.SetStyleScheme(scheme)
			}
			g.diffBuf.SetText(text)
			g.w.run.bottom.SetCurrentPage(diffPage)
		})
	}()
}

// filesChanged brings the rest of the window in line after Git rewrote
// files in the working tree: the tree and every tab without unsaved edits.
// Tabs with unsaved edits keep the user's text.
func (g *gitPanel) filesChanged() {
	g.w.tree.refreshAll()
	for _, d := range g.w.docs {
		if !d.readOnly {
			g.w.reloadIfUnmodified(d.path)
		}
	}
}

// showMergeState shows or hides the line about a merge that stopped.
func (g *gitPanel) showMergeState() {
	m := g.merge
	g.mergeBar.SetVisible(m.InProgress)
	g.mergeBtn.SetSensitive(!m.InProgress && g.state.Branch != "")
	if !m.InProgress {
		return
	}
	switch n := len(m.Conflicts); n {
	case 0:
		g.mergeLabel.SetText("Merging " + m.Other + ": every conflict is resolved")
	case 1:
		g.mergeLabel.SetText("Merging " + m.Other + ": 1 file in conflict. Open it (marked !) to resolve.")
	default:
		g.mergeLabel.SetText(fmt.Sprintf("Merging %s: %d files in conflict. Open them (marked !) to resolve.", m.Other, n))
	}
	g.mergeFinish.SetSensitive(len(m.Conflicts) == 0)
}

// showMerge lists the other branches; choosing one merges it into the
// current one.
func (g *gitPanel) showMerge() {
	pop := gtk.NewPopover()
	pop.SetParent(g.mergeBtn)
	pop.ConnectClosed(func() { glib.IdleAdd(pop.Unparent) })
	head := gtk.NewLabel("Merge into " + g.state.Branch + ":")
	head.SetXAlign(0)
	head.AddCSSClass("dim-label")
	list := gtk.NewListBox()
	list.SetSelectionMode(gtk.SelectionNone)
	var others []string
	for _, b := range g.branches {
		if b.Current {
			continue
		}
		others = append(others, b.Name)
		label := gtk.NewLabel(b.Name)
		label.SetXAlign(0)
		label.SetMarginTop(3)
		label.SetMarginBottom(3)
		list.Append(label)
	}
	list.ConnectRowActivated(func(row *gtk.ListBoxRow) {
		i := row.Index()
		pop.Popdown()
		if i >= 0 && i < len(others) {
			g.mergeBranch(others[i])
		}
	})
	box := gtk.NewBox(gtk.OrientationVertical, 6)
	box.Append(head)
	if len(others) == 0 {
		none := gtk.NewLabel("There is no other local branch")
		none.SetXAlign(0)
		box.Append(none)
	} else {
		box.Append(list)
	}
	pop.SetChild(box)
	pop.Popup()
}

// mergeBranch merges a branch into the current one. Unsaved edits are
// saved first: the merge rewrites files, and a buffer that differs from
// its file would be in the way of reading the result.
func (g *gitPanel) mergeBranch(name string) {
	if !g.w.savedOr(func() { g.mergeBranch(name) }) {
		return
	}
	var res git.MergeResult
	g.call("Merging "+name, func(ctx context.Context) (err error) {
		res, err = git.Merge(ctx, g.state.Root, name)
		return err
	}, func(err error) {
		g.filesChanged()
		switch {
		case err != nil:
			showError(&g.w.win.Window, "Could not merge "+name, err)
		case res.Outcome == git.Conflicted:
			g.status.SetText(conflictCount(len(res.Conflicts)))
			// The first one, so that the way on is in front.
			if len(res.Conflicts) > 0 {
				g.w.openFile(filepath.Join(g.state.Root, filepath.FromSlash(res.Conflicts[0])))
				g.w.conflicts.move(1)
			}
		case res.Outcome == git.UpToDate:
			g.status.SetText(name + " has nothing this branch lacks")
		case res.Outcome == git.FastForward:
			g.status.SetText("Moved forward to " + name + " (" + res.Commit + ")")
		default:
			g.status.SetText("Merged " + name + " (" + res.Commit + ")")
		}
	})
}

func (g *gitPanel) finishMerge() {
	hash := ""
	g.call("Finishing the merge", func(ctx context.Context) (err error) {
		hash, err = git.FinishMerge(ctx, g.state.Root)
		return err
	}, func(err error) {
		if err != nil {
			showError(&g.w.win.Window, "Could not finish the merge", err)
			return
		}
		g.status.SetText("Merge committed (" + hash + ")")
	})
}

// abortMerge asks first: resolutions made so far are lost with it.
func (g *gitPanel) abortMerge() {
	choose(&g.w.win.Window, "Abort the merge of "+g.merge.Other+"?",
		"The files go back to how they were before the merge. What you resolved so far is lost.",
		[]string{"Keep merging", "Abort the merge"}, func(choice int) {
			if choice == 1 {
				g.doAbortMerge()
			}
		})
}

func (g *gitPanel) doAbortMerge() {
	// The files that were in conflict when the merge stopped: what was
	// done to them in the editor since is part of what is given up.
	var conflicted []string
	for _, f := range g.merge.Conflicts {
		conflicted = append(conflicted, filepath.Join(g.state.Root, filepath.FromSlash(f)))
	}
	for _, d := range g.w.docs {
		if len(git.Conflicts(d.text())) > 0 || g.w.conflicts.inMerge(d) {
			conflicted = append(conflicted, d.path)
		}
	}
	g.call("Aborting the merge", func(ctx context.Context) error { return git.AbortMerge(ctx, g.state.Root) },
		func(err error) {
			if err == nil {
				for _, path := range conflicted {
					if d := g.w.find(path); d != nil {
						// Unsaved or not: the abort was asked for knowing it.
						d.buf.SetModified(false)
					}
				}
			}
			g.filesChanged()
			if err != nil {
				showError(&g.w.win.Window, "Could not abort the merge", err)
				return
			}
			g.status.SetText("Merge aborted")
		})
}

// switchTo checks out a branch. Git refuses if uncommitted changes would
// be overwritten; that refusal is shown as is.
func (g *gitPanel) switchTo(name string) {
	g.call("Switching to "+name, func(ctx context.Context) error { return git.Switch(ctx, g.state.Root, name) },
		func(err error) {
			if err != nil {
				showError(&g.w.win.Window, "Could not switch to "+name, err)
				return
			}
			g.filesChanged()
		})
}

func (g *gitPanel) createBranch(name string) {
	g.call("Creating "+name, func(ctx context.Context) error { return git.CreateBranch(ctx, g.state.Root, name) },
		func(err error) {
			if err != nil {
				showError(&g.w.win.Window, "Could not create the branch", err)
			}
		})
}

// showBranches opens the branch menu: the local branches, and a way to
// start a new one from where the work is now.
func (g *gitPanel) showBranches() {
	pop := gtk.NewPopover()
	pop.SetParent(g.branchBtn)
	pop.ConnectClosed(func() { glib.IdleAdd(pop.Unparent) })
	list := gtk.NewListBox()
	list.SetSelectionMode(gtk.SelectionNone)
	for _, b := range g.branches {
		text := "    " + b.Name
		if b.Current {
			text = "●  " + b.Name
		}
		label := gtk.NewLabel(text)
		label.SetXAlign(0)
		label.SetMarginTop(3)
		label.SetMarginBottom(3)
		list.Append(label)
	}
	list.ConnectRowActivated(func(row *gtk.ListBoxRow) {
		i := row.Index()
		pop.Popdown()
		if i >= 0 && i < len(g.branches) && !g.branches[i].Current {
			g.switchTo(g.branches[i].Name)
		}
	})
	create := gtk.NewButtonWithLabel("New branch…")
	create.ConnectClicked(func() {
		pop.Popdown()
		prompt(&g.w.win.Window, "New branch from "+g.state.Branch, "", "Create", g.createBranch)
	})
	box := gtk.NewBox(gtk.OrientationVertical, 6)
	box.Append(list)
	box.Append(create)
	pop.SetChild(box)
	pop.Popup()
}

// discard asks before throwing away a file's unstaged change: nothing
// keeps a copy of it.
func (g *gitPanel) discard(path string) {
	detail := "The unstaged changes to this file will be lost for good: Git has no copy of them and Undo cannot bring them back."
	if d := g.w.find(filepath.Join(g.state.Root, filepath.FromSlash(path))); d != nil && d.buf.Modified() {
		detail += "\n\nThe file is open with unsaved edits. Those stay in the tab; only what is on disk is restored."
	}
	choose(&g.w.win.Window, "Discard changes to "+path+"?", detail, []string{"Cancel", "Discard"}, func(choice int) {
		if choice == 1 {
			g.doDiscard(path)
		}
	})
}

// doDiscard restores a file from the index. Only discard and the
// self-test call it.
func (g *gitPanel) doDiscard(path string) {
	g.call("Discarding", func(ctx context.Context) error { return git.Discard(ctx, g.state.Root, path) },
		func(err error) {
			if err != nil {
				showError(&g.w.win.Window, "Could not discard the change", err)
				return
			}
			g.filesChanged()
		})
}

// diffHint is what the Diff tab says until there is a diff in it.
const diffHint = "Nothing to compare yet.\n\n" +
	"Click a changed file on the Git page to see its changes here,\n" +
	"or a commit under History to see what it did.\n"

// diffForCurrent fills an empty Diff tab with the changes of the file in
// front, so opening the tab is not met with a blank page.
func (g *gitPanel) diffForCurrent() {
	d := g.w.current()
	if d == nil || d.readOnly || g.diffText() != diffHint {
		return
	}
	root, path := g.w.root, d.path
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		diff, err := git.Diff(ctx, root, path, false)
		glib.IdleAdd(func() {
			if err == nil && diff != "" && g.diffText() == diffHint {
				g.diffBuf.SetText(diff)
			}
		})
	}()
}

// fetch asks the remotes what they have. No file changes.
func (g *gitPanel) fetch() {
	g.call("Fetching", func(ctx context.Context) error {
		_, err := git.Fetch(ctx, g.state.Root)
		return err
	}, func(err error) {
		if err != nil {
			showError(&g.w.win.Window, "Fetch failed", err)
			return
		}
		g.status.SetText(remoteSummary(g.state))
	})
}

// remoteSummary says where the branch stands against its upstream.
func remoteSummary(st git.Status) string {
	switch {
	case st.Upstream == "":
		return "Fetched; this branch is not on the remote yet"
	case st.Ahead == 0 && st.Behind == 0:
		return "Up to date with " + st.Upstream
	}
	return fmt.Sprintf("%d to push, %d to pull (%s)", st.Ahead, st.Behind, st.Upstream)
}

// pull fast-forwards the branch. Git refuses when uncommitted changes
// would be overwritten or the histories have diverged; nothing is lost
// either way, and the refusal is shown.
func (g *gitPanel) pull() {
	g.call("Pulling", func(ctx context.Context) error {
		_, err := git.Pull(ctx, g.state.Root)
		return err
	}, func(err error) {
		// Files may have changed even on an error that came late.
		g.filesChanged()
		if err != nil {
			showError(&g.w.win.Window, "Pull failed", err)
			return
		}
		g.status.SetText(remoteSummary(g.state))
	})
}

// push shows what would be sent and where, and sends it only on a yes:
// a push leaves this computer and cannot be taken back from here.
func (g *gitPanel) push() {
	if g.busy || g.pushing {
		return
	}
	g.pushing = true
	g.status.SetText("Checking what to push…")
	root := g.state.Root
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		plan, err := git.PlanPush(ctx, root)
		glib.IdleAdd(func() {
			switch {
			case err != nil:
				g.pushing = false
				g.status.SetText("")
				showError(&g.w.win.Window, "Cannot push", err)
			case plan.Count == 0 && !plan.SetUpstream:
				g.pushing = false
				g.status.SetText("Nothing to push")
			default:
				message, detail := pushQuestion(plan)
				choose(&g.w.win.Window, message, detail, []string{"Cancel", "Push"}, func(choice int) {
					g.pushing = false
					if choice == 1 {
						g.doPush()
					} else {
						g.status.SetText("Push cancelled")
					}
				})
			}
		})
	}()
}

// pushQuestion words the confirmation for a push.
func pushQuestion(plan git.PushPlan) (message, detail string) {
	commits := fmt.Sprintf("%d commits", plan.Count)
	if plan.Count == 1 {
		commits = "1 commit"
	}
	message = fmt.Sprintf("Push %s to %s/%s?", commits, plan.Remote, plan.Target)
	var b strings.Builder
	b.WriteString(plan.URL + "\n")
	if plan.SetUpstream {
		fmt.Fprintf(&b, "\nFirst push of %s: it will be created on the remote and tracked from now on.\n", plan.Branch)
	}
	const shown = 8
	if len(plan.Commits) > 0 {
		b.WriteString("\n")
	}
	for i, c := range plan.Commits {
		if i == shown {
			break
		}
		fmt.Fprintf(&b, "%s  %s\n", c.Short, c.Subject)
	}
	if plan.Count > shown {
		fmt.Fprintf(&b, "… and %d more\n", plan.Count-min(shown, len(plan.Commits)))
	}
	b.WriteString("\nOthers will be able to see what you push. The push is never forced.")
	return message, b.String()
}

// doPush sends the branch. Only push, after the confirmation, and the
// self-test call it.
func (g *gitPanel) doPush() {
	g.call("Pushing", func(ctx context.Context) error {
		_, err := git.Push(ctx, g.state.Root)
		return err
	}, func(err error) {
		if err != nil {
			showError(&g.w.win.Window, "Push failed", err)
			return
		}
		g.status.SetText("Pushed to " + g.state.Upstream)
	})
}

// conflictCount says how many files a merge left in conflict.
func conflictCount(n int) string {
	if n == 1 {
		return "1 file in conflict"
	}
	return fmt.Sprintf("%d files in conflict", n)
}
