// Package watch tells when files of a project change on disk, whoever
// changed them: an agent, git in a terminal, a code generator. It has no
// user interface; the window, the command line and the MCP server each
// listen to it.
package watch

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
)

// Kind is what happened to a path.
type Kind string

const (
	Created Kind = "created"
	Written Kind = "written"
	Removed Kind = "removed"
	// Repository means Git's own files changed: a commit, a checkout or
	// a stage made outside. It comes once per batch, with the project's
	// root as the path, however many files Git touched.
	Repository Kind = "repository"
)

// Change is one path and what happened to it.
type Change struct {
	Path string // absolute
	Kind Kind
	Dir  bool // the path is, or was, a directory
}

const (
	// quiet is how long the disk must be still before a batch is
	// delivered: a save is several events, a checkout is thousands.
	quiet = 150 * time.Millisecond
	// longest is how long a batch is held while changes keep coming.
	longest = time.Second
	// maxDirs bounds what is watched. On macOS and the BSDs each watched
	// directory and each file in it costs an open file, and a project
	// is not the only thing the program has open.
	maxDirs = 4000
)

// skipDirs are directories whose contents are never the user's own
// source; hidden directories are skipped as well. The same rule as a
// search, so what is watched is what is searched.
var skipDirs = map[string]bool{"vendor": true, "node_modules": true}

// Watcher watches one project.
type Watcher struct {
	root     string
	fs       *fsnotify.Watcher
	onChange func([]Change)

	mu   sync.Mutex
	dirs map[string]bool
	// files is every file in the watched directories. The systems tell
	// a save through a rename in different ways (Linux says the file
	// was created, macOS that it was removed and created): whether a
	// file was there before is what tells a write from a creation.
	files   map[string]bool
	partial bool

	done chan struct{}
	once sync.Once
}

// Start watches root and everything under it, except hidden directories,
// vendor and node_modules. onChange receives the changes in batches, on
// a goroutine of the watcher's, one call at a time.
//
// A file written through a temporary one and a rename, as most editors
// and this program do, comes as Written. A file created and removed
// within one batch does not come at all.
//
// Known limitations: symbolic links are not followed. A project with
// more than 4000 directories is watched in part, which Partial reports.
// On a network file system the events may never come.
func Start(root string, onChange func([]Change)) (*Watcher, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}
	fw, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	w := &Watcher{root: root, fs: fw, onChange: onChange, dirs: map[string]bool{}, files: map[string]bool{}, done: make(chan struct{})}
	w.add(root, func(path string, isDir bool) {
		if !isDir {
			w.files[path] = true
		}
	})
	if !w.dirs[root] {
		fw.Close()
		return nil, errors.New("watch: " + root + " cannot be watched")
	}
	// Git's own folder is watched by itself, not what is under it: the
	// index and HEAD are in it, and they are what a commit, a stage or
	// a checkout writes.
	if git := filepath.Join(root, ".git"); isDir(git) {
		if fw.Add(git) == nil {
			w.dirs[git] = true
		}
	}
	go w.loop()
	return w, nil
}

// Root is the folder watched, with symbolic links resolved: the paths of
// changes start with it.
func (w *Watcher) Root() string { return w.root }

// Partial reports that the project has more directories than are
// watched: changes in the rest are not seen.
func (w *Watcher) Partial() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.partial
}

// Close stops watching. onChange is not called after it returns.
func (w *Watcher) Close() error {
	var err error
	w.once.Do(func() {
		err = w.fs.Close()
		<-w.done
	})
	return err
}

func isDir(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.IsDir()
}

// add watches dir and the directories under it. found, if not nil,
// receives the files already in them: a folder that appears with files
// in it had them before anybody was watching.
func (w *Watcher) add(dir string, found func(path string, isDir bool)) {
	filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if !d.IsDir() {
			if found != nil {
				found(path, false)
			}
			return nil
		}
		if path != w.root && (strings.HasPrefix(d.Name(), ".") || skipDirs[d.Name()]) {
			return fs.SkipDir
		}
		w.mu.Lock()
		defer w.mu.Unlock()
		if w.dirs[path] {
			return nil
		}
		if len(w.dirs) >= maxDirs {
			w.partial = true
			return fs.SkipAll
		}
		if w.fs.Add(path) != nil {
			return fs.SkipDir
		}
		w.dirs[path] = true
		if found != nil && path != dir {
			found(path, true)
		}
		return nil
	})
}

// seen is what a batch knows about one path.
type seen struct {
	newDir bool // a directory that started being watched in this batch
	dir    bool
}

func (w *Watcher) loop() {
	defer close(w.done)
	batch := map[string]*seen{}
	repo := false
	var first time.Time
	timer := time.NewTimer(time.Hour)
	timer.Stop()
	gitDir := filepath.Join(w.root, ".git")

	note := func(path string, newDir, dir bool) {
		s := batch[path]
		if s == nil {
			s = &seen{}
			batch[path] = s
		}
		s.dir = s.dir || dir
		s.newDir = s.newDir || newDir
	}
	for {
		select {
		case ev, ok := <-w.fs.Events:
			if !ok {
				return
			}
			if ev.Op == fsnotify.Chmod {
				continue // permissions and times, not contents
			}
			if ev.Name == gitDir || strings.HasPrefix(ev.Name, gitDir+string(filepath.Separator)) {
				repo = true
			} else {
				w.mu.Lock()
				watched := w.dirs[ev.Name]
				w.mu.Unlock()
				fresh := !watched && ev.Op.Has(fsnotify.Create) && isDir(ev.Name)
				note(ev.Name, fresh, fresh || watched)
				if fresh {
					w.add(ev.Name, func(path string, isDir bool) { note(path, isDir, isDir) })
				}
			}
			if first.IsZero() {
				first = time.Now()
			}
			wait := quiet
			if left := longest - time.Since(first); left < wait {
				wait = max(left, 0)
			}
			timer.Reset(wait)
		case _, ok := <-w.fs.Errors:
			if !ok {
				return
			}
			// An overflow lost events. There is nothing to deliver for
			// what was lost; the window still looks at its open files
			// when it becomes the active one.
		case <-timer.C:
			changes := w.settle(batch, repo)
			batch, repo, first = map[string]*seen{}, false, time.Time{}
			if len(changes) > 0 && w.onChange != nil {
				w.onChange(changes)
			}
		}
	}
}

// settle turns what was seen into what is true now: the events say that
// something happened to a path, the disk says what.
func (w *Watcher) settle(batch map[string]*seen, repo bool) []Change {
	changes := make([]Change, 0, len(batch)+1)
	w.mu.Lock()
	for path, s := range batch {
		info, err := os.Lstat(path)
		known := w.files[path] || (w.dirs[path] && !s.newDir)
		switch {
		case err != nil && !known:
			// Came and went: a temporary file. A new folder that is
			// gone again is no longer watched either.
			delete(w.dirs, path)
		case err != nil:
			under := path + string(filepath.Separator)
			for dir := range w.dirs {
				if dir == path || strings.HasPrefix(dir, under) {
					delete(w.dirs, dir)
				}
			}
			for file := range w.files {
				if file == path || strings.HasPrefix(file, under) {
					delete(w.files, file)
				}
			}
			changes = append(changes, Change{Path: path, Kind: Removed, Dir: s.dir})
		case info.IsDir():
			// A directory's own event is its entries changing, and
			// those come by themselves: only a new one is news.
			if s.newDir {
				changes = append(changes, Change{Path: path, Kind: Created, Dir: true})
			}
		case !known:
			w.files[path] = true
			changes = append(changes, Change{Path: path, Kind: Created})
		default:
			changes = append(changes, Change{Path: path, Kind: Written})
		}
	}
	w.mu.Unlock()
	sort.Slice(changes, func(i, j int) bool { return changes[i].Path < changes[j].Path })
	if repo {
		changes = append(changes, Change{Path: w.root, Kind: Repository, Dir: true})
	}
	return changes
}
