package watch

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// listener collects batches and waits for a change to show up.
type listener struct {
	mu  sync.Mutex
	all []Change
}

func (l *listener) add(changes []Change) {
	l.mu.Lock()
	l.all = append(l.all, changes...)
	l.mu.Unlock()
}

func (l *listener) take() []Change {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := l.all
	l.all = nil
	return out
}

// wait returns what came, once want has, or fails after a few seconds.
func (l *listener) wait(t *testing.T, root string, want ...string) map[string]bool {
	t.Helper()
	got := map[string]bool{}
	deadline := time.Now().Add(5 * time.Second)
	for {
		for _, c := range l.take() {
			rel, _ := filepath.Rel(root, c.Path)
			got[string(c.Kind)+" "+filepath.ToSlash(rel)] = true
		}
		missing := ""
		for _, w := range want {
			if !got[w] {
				missing = w
			}
		}
		if missing == "" {
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("no %q; got %v", missing, got)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func start(t *testing.T) (string, *listener) {
	t.Helper()
	root := t.TempDir()
	for name, body := range map[string]string{
		"main.go": "package main\n", "pkg/a.go": "package pkg\n", "node_modules/x/y.js": "y", ".cache/z": "z", ".git/HEAD": "ref\n",
	} {
		path := filepath.Join(root, filepath.FromSlash(name))
		os.MkdirAll(filepath.Dir(path), 0o755)
		os.WriteFile(path, []byte(body), 0o644)
	}
	l := &listener{}
	w, err := Start(root, l.add)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { w.Close() })
	return w.Root(), l
}

func TestChangesAreSeen(t *testing.T) {
	root, l := start(t)
	write := func(name, body string) {
		os.WriteFile(filepath.Join(root, filepath.FromSlash(name)), []byte(body), 0o644)
	}

	write("main.go", "package main\n\n// an agent was here\n")
	write("pkg/new.go", "package pkg\n")
	l.wait(t, root, "written main.go", "created pkg/new.go")

	os.Remove(filepath.Join(root, "pkg", "a.go"))
	l.wait(t, root, "removed pkg/a.go")

	// What is not searched is not watched.
	write("node_modules/x/y.js", "changed")
	write(".cache/z", "changed")
	// A file that comes and goes within a batch is nobody's business.
	write("scratch.tmp", "x")
	os.Remove(filepath.Join(root, "scratch.tmp"))
	write("main.go", "package main\n")
	got := l.wait(t, root, "written main.go")
	time.Sleep(2 * quiet)
	for _, c := range l.take() {
		rel, _ := filepath.Rel(root, c.Path)
		got[string(c.Kind)+" "+filepath.ToSlash(rel)] = true
	}
	for key := range got {
		if strings.Contains(key, "node_modules") || strings.Contains(key, ".cache") || strings.Contains(key, "scratch") {
			t.Errorf("reported %q", key)
		}
	}
}

// Most programs, this one included, save through a temporary file and a
// rename. That is the file being written, not removed and created.
func TestAtomicSaveIsAWrite(t *testing.T) {
	root, l := start(t)
	target := filepath.Join(root, "main.go")
	tmp := filepath.Join(root, ".main.go.tmp-1")
	os.WriteFile(tmp, []byte("package main\n\nfunc main() {}\n"), 0o644)
	if err := os.Rename(tmp, target); err != nil {
		t.Fatal(err)
	}
	got := l.wait(t, root, "written main.go")
	if got["removed main.go"] || got["created main.go"] || got["created .main.go.tmp-1"] {
		t.Errorf("got %v", got)
	}
	// And it is still watched afterwards: the rename replaced the file
	// the watch was on.
	os.WriteFile(target, []byte("package main\n"), 0o644)
	l.wait(t, root, "written main.go")
}

func TestNewFoldersAreWatchedWithWhatIsInThem(t *testing.T) {
	root, l := start(t)
	// As a checkout or an unpacking does it: the folder and its files
	// appear faster than anybody can start watching the folder.
	deep := filepath.Join(root, "internal", "deep")
	os.MkdirAll(deep, 0o755)
	os.WriteFile(filepath.Join(deep, "d.go"), []byte("package deep\n"), 0o644)
	l.wait(t, root, "created internal", "created internal/deep/d.go")

	os.WriteFile(filepath.Join(deep, "later.go"), []byte("package deep\n"), 0o644)
	l.wait(t, root, "created internal/deep/later.go")

	os.RemoveAll(filepath.Join(root, "internal"))
	l.wait(t, root, "removed internal")
}

func TestGitWorkComesAsOneChange(t *testing.T) {
	root, l := start(t)
	os.WriteFile(filepath.Join(root, ".git", "index.lock"), []byte("x"), 0o644)
	os.Rename(filepath.Join(root, ".git", "index.lock"), filepath.Join(root, ".git", "index"))
	os.WriteFile(filepath.Join(root, ".git", "HEAD"), []byte("ref: other\n"), 0o644)
	got := l.wait(t, root, "repository .")
	for key := range got {
		if strings.Contains(key, ".git") {
			t.Errorf("Git's own file reported: %q", key)
		}
	}
}

func TestCloseStopsTheCalls(t *testing.T) {
	root := t.TempDir()
	calls := 0
	var mu sync.Mutex
	w, err := Start(root, func([]Change) { mu.Lock(); calls++; mu.Unlock() })
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	w.Close() // twice is fine
	os.WriteFile(filepath.Join(root, "late.go"), []byte("x"), 0o644)
	time.Sleep(3 * quiet)
	mu.Lock()
	defer mu.Unlock()
	if calls != 0 {
		t.Errorf("%d calls after Close", calls)
	}
}

func TestJournal(t *testing.T) {
	var j Journal
	if got, next, missed := j.Since(0); len(got) != 0 || next != 0 || missed {
		t.Errorf("empty: %v %d %v", got, next, missed)
	}
	j.Add([]Change{{Path: "a", Kind: Written}, {Path: "b", Kind: Created}})
	got, next, missed := j.Since(0)
	if len(got) != 2 || next != 2 || missed {
		t.Fatalf("%v %d %v", got, next, missed)
	}
	j.Add([]Change{{Path: "c", Kind: Removed}})
	if got, next, missed := j.Since(next); len(got) != 1 || got[0].Path != "c" || next != 3 || missed {
		t.Errorf("since 2: %v %d %v", got, next, missed)
	}
	if got, _, missed := j.Since(3); len(got) != 0 || missed {
		t.Errorf("nothing new: %v %v", got, missed)
	}
	// A cursor from another run of the program.
	if got, next, missed := j.Since(900); len(got) != 3 || next != 3 || !missed {
		t.Errorf("a cursor from elsewhere: %d %d %v", len(got), next, missed)
	}
	// More than is kept: the reader is told.
	many := make([]Change, journalKeep+10)
	for i := range many {
		many[i] = Change{Path: "m", Kind: Written}
	}
	j.Add(many)
	if got, next, missed := j.Since(3); len(got) != journalKeep || next != 3+len(many) || !missed {
		t.Errorf("overflow: %d %d %v", len(got), next, missed)
	}
	if got, _, missed := j.Since(3 + len(many) - 5); len(got) != 5 || missed {
		t.Errorf("recent: %d %v", len(got), missed)
	}
}
