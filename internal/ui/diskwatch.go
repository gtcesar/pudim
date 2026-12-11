package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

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
// was read from or written to. A file that is gone counts as unchanged:
// saving will simply create it again.
func (d *document) diskChanged() bool {
	info, err := os.Stat(d.path)
	if err != nil || d.disk.time.IsZero() {
		return false
	}
	return !info.ModTime().Equal(d.disk.time) || info.Size() != d.disk.size
}

// checkDisk brings open documents in line with files another program
// changed: git in a terminal, a code generator, another editor. A tab
// without unsaved edits is reloaded; one with unsaved edits keeps them,
// and the user is told, once, that saving will overwrite the other
// version. It runs when the window becomes the active one.
//
// Known limitation: there is no file watcher, so a change is noticed on
// returning to the window, not while it is in front; and files created
// or removed outside show in the project tree only after Reload.
func (w *window) checkDisk() (reloaded, conflicts int) {
	for _, d := range w.docs {
		if d.readOnly || !d.diskChanged() {
			continue
		}
		if d.buf.Modified() {
			conflicts++
			if !d.disk.stale {
				d.disk.stale = true
				w.run.setNotice(filepath.Base(d.path) + " changed on disk; your unsaved edits are kept")
			}
			continue
		}
		text, err := workspace.ReadTextFile(d.path)
		if err != nil {
			continue
		}
		if text != d.text() {
			d.replaceText(text)
			d.buf.SetModified(false)
			w.refreshChangeMarks(d)
			reloaded++
		}
		d.stamp()
	}
	if reloaded > 0 {
		w.run.setNotice(fmt.Sprintf("Reloaded %d file(s) changed on disk", reloaded))
		if w.git.loaded {
			w.git.load()
		}
	}
	return reloaded, conflicts
}
