package ui

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/diamondburned/gotk4/pkg/glib/v2"

	"github.com/gtcesar/pudim/internal/watch"
	"github.com/gtcesar/pudim/internal/workspace"
)

// diskStamp is what the file looked like when the document last agreed
// with it: after opening, saving or reloading.
type diskStamp struct {
	time time.Time
	size int64
	// stale is set once the user has been told the file changed on disk
	// under unsaved edits, so they are told once.
	stale bool
}

// stamp records the file as it is now.
func (d *document) stamp() {
	d.disk = diskStamp{}
	if info, err := os.Stat(d.path); err == nil {
		d.disk.time, d.disk.size = info.ModTime(), info.Size()
	}
}

// diskChanged reports whether the file is no longer what the document
// was read from or written to. A file that is gone is told apart by
// diskGone: saving will simply create it again.
func (d *document) diskChanged() bool {
	info, err := os.Stat(d.path)
	if err != nil || d.disk.time.IsZero() {
		return false
	}
	return !info.ModTime().Equal(d.disk.time) || info.Size() != d.disk.size
}

// diskGone reports that the file the document was read from is not
// there any more.
func (d *document) diskGone() bool {
	if d.disk.time.IsZero() {
		return false
	}
	_, err := os.Stat(d.path)
	return errors.Is(err, fs.ErrNotExist)
}

// syncDoc brings one open document in line with its file. A tab without
// unsaved edits is reloaded; one with unsaved edits keeps them, and the
// user is told, once, that saving will overwrite the other version. A
// tab whose file was removed keeps its text and the user is told. It is
// not marked as unsaved: running or testing saves what is unsaved, and
// that would quietly put back a file a checkout had just taken away.
//
// sure means the watcher said this very file was written: its contents
// are compared whatever its time and size say, because two writes in
// the same instant can leave both as they were.
func (w *window) syncDoc(d *document, sure bool) (reloaded, conflict bool) {
	if d.readOnly {
		return false, false
	}
	if d.diskGone() {
		if !d.disk.stale {
			d.disk.stale = true
			w.run.setNotice(filepath.Base(d.path) + " was removed on disk; the tab keeps its text, and saving it puts the file back")
		}
		return false, false
	}
	if d.buf.Modified() {
		// The text in the tab differs from the file by the user's own
		// edits: only the file's time and size can say it moved.
		if !d.diskChanged() {
			return false, false
		}
		if !d.disk.stale {
			d.disk.stale = true
			w.run.setNotice(filepath.Base(d.path) + " changed on disk; your unsaved edits are kept")
		}
		return false, true
	}
	if !sure && !d.diskChanged() {
		return false, false
	}
	text, err := workspace.ReadTextFile(d.path)
	if err != nil {
		return false, false
	}
	if text != d.text() {
		d.replaceText(text)
		d.buf.SetModified(false)
		w.refreshChangeMarks(d)
		reloaded = true
	}
	d.stamp()
	return reloaded, false
}

// checkDisk looks at every open document. It runs when the window
// becomes the active one, which is what there was before the watcher
// and still covers what the watcher cannot see: a project too large to
// watch whole, a network disk, events the system dropped.
func (w *window) checkDisk() (reloaded, conflicts int) {
	for _, d := range w.docs {
		r, c := w.syncDoc(d, false)
		if r {
			reloaded++
		}
		if c {
			conflicts++
		}
	}
	w.afterReload(reloaded)
	return reloaded, conflicts
}

func (w *window) afterReload(reloaded int) {
	if reloaded == 0 {
		return
	}
	w.run.setNotice(fmt.Sprintf("Reloaded %d file(s) changed on disk", reloaded))
	if w.git.loaded {
		w.git.quietLoad()
	}
}

// startWatching has the window follow the project's files as other
// programs change them: an agent, git in a terminal, a generator.
func (w *window) startWatching() {
	watcher, err := watch.Start(w.root, func(changes []watch.Change) {
		glib.IdleAdd(func() {
			if !w.closing {
				w.diskChanges(changes)
			}
		})
	})
	if err != nil {
		// The window still looks at its open files when it becomes
		// the active one.
		glib.IdleAdd(func() {
			w.run.setNotice("Changes made outside are noticed only on coming back to the window: " + err.Error())
		})
		return
	}
	w.watcher = watcher
	w.win.ConnectDestroy(func() { watcher.Close() })
}

// goWatched says gopls wants to hear about a file: it reads from disk
// everything that is not open in a tab.
func goWatched(path string) bool {
	switch filepath.Base(path) {
	case "go.mod", "go.sum", "go.work", "go.work.sum":
		return true
	}
	return filepath.Ext(path) == ".go"
}

// diskChanges is one batch from the watcher, on the window's thread:
// open tabs follow their files, the project tree shows what came and
// went, gopls and the Git page are told. Changes this program made
// itself come here too, and find everything already in step.
func (w *window) diskChanges(changes []watch.Change) {
	reloaded := 0
	dirs := map[string]bool{}
	var created, written, removed []string
	repo := false
	for _, c := range changes {
		switch c.Kind {
		case watch.Repository:
			repo = true
			continue
		case watch.Created:
			dirs[filepath.Dir(c.Path)] = true
			if !c.Dir && goWatched(c.Path) {
				created = append(created, c.Path)
			}
		case watch.Removed:
			dirs[filepath.Dir(c.Path)] = true
			if c.Dir || goWatched(c.Path) {
				removed = append(removed, c.Path)
			}
		case watch.Written:
			if goWatched(c.Path) {
				written = append(written, c.Path)
			}
		}
		if c.Dir {
			// A folder that went took its files with it.
			for _, d := range w.docs {
				if strings.HasPrefix(d.path, c.Path+string(filepath.Separator)) {
					w.syncDoc(d, false)
				}
			}
			continue
		}
		if d := w.find(c.Path); d != nil {
			if r, _ := w.syncDoc(d, true); r {
				reloaded++
			}
		}
	}
	for dir := range dirs {
		w.tree.refreshDir(dir)
	}
	if w.client != nil {
		w.client.FilesChanged(created, written, removed)
	}
	if reloaded > 0 {
		w.run.setNotice(fmt.Sprintf("Reloaded %d file(s) changed on disk", reloaded))
	}
	switch {
	case w.git.loaded:
		w.git.quietLoad()
	case repo:
		// A commit or a checkout made outside moves what the marks
		// beside the lines compare with.
		w.refreshAllChangeMarks()
	}
}
