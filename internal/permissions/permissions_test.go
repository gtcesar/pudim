package permissions

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestDefaultPolicyOnlyAllowsReading(t *testing.T) {
	p := Default()
	if p.For(Read) != Allow {
		t.Errorf("read = %s, want allow", p.For(Read))
	}
	for _, c := range []Class{Build, Execute, Dependencies, Network, Database} {
		if p.For(c) != Ask {
			t.Errorf("%s = %s, want ask", c, p.For(c))
		}
	}
	// Changing a database is off until the user turns it on.
	if p.For(DatabaseWrite) != Deny {
		t.Errorf("database-write = %s, want deny", p.For(DatabaseWrite))
	}
	if len(p) != len(Classes) {
		t.Errorf("the default says nothing of some class: %v", p)
	}
}

func TestPolicyFailsClosed(t *testing.T) {
	p := Policy{Execute: "yes please", Build: ""}
	for _, c := range []Class{Execute, Build, Dependencies, "made-up"} {
		if got := p.For(c); got != Deny {
			t.Errorf("For(%q) = %s, want deny for a missing or malformed rule", c, got)
		}
	}
}

func TestStoreRoundTripIsPerWorkspace(t *testing.T) {
	s := NewStore(filepath.Join(t.TempDir(), "sub", "permissions.json"))

	// No file yet: defaults.
	p, err := s.Load("/work/a")
	if err != nil {
		t.Fatal(err)
	}
	if p.For(Execute) != Ask {
		t.Fatalf("fresh store: execute = %s, want ask", p.For(Execute))
	}

	if err := s.Set("/work/a", Execute, Allow); err != nil {
		t.Fatal(err)
	}
	if err := s.Set("/work/a", Read, Deny); err != nil {
		t.Fatal(err)
	}

	a, _ := s.Load("/work/a")
	if a.For(Execute) != Allow || a.For(Read) != Deny || a.For(Build) != Ask {
		t.Errorf("workspace a = %v", a)
	}
	// Another workspace must be untouched, including one whose path merely
	// extends the first.
	for _, other := range []string{"/work/b", "/work/a/nested", "/work/a-evil"} {
		p, _ := s.Load(other)
		if p.For(Execute) != Ask || p.For(Read) != Allow {
			t.Errorf("workspace %s inherited settings: %v", other, p)
		}
	}

	info, err := os.Stat(s.path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("store mode = %v, want 0600", info.Mode().Perm())
	}
	if roots, _ := s.Workspaces(); len(roots) != 1 || roots[0] != "/work/a" {
		t.Errorf("Workspaces = %v", roots)
	}
}

func TestStoreRejectsUnknownValues(t *testing.T) {
	s := NewStore(filepath.Join(t.TempDir(), "p.json"))
	if err := s.Set("/w", "root-access", Allow); err == nil {
		t.Error("unknown class accepted")
	}
	if err := s.Set("/w", Execute, "always"); err == nil {
		t.Error("unknown decision accepted")
	}
	if _, err := os.Stat(s.path); err == nil {
		t.Error("a rejected Set still wrote the store")
	}
}

// A corrupt store must surface as an error so the server refuses, rather
// than quietly falling back to defaults or, worse, to allow.
func TestCorruptStoreIsAnError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "p.json")
	if err := os.WriteFile(path, []byte("{ not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := NewStore(path)
	if p, err := s.Load("/w"); err == nil {
		t.Errorf("Load of a corrupt store = %v, want an error", p)
	}
	if err := s.Set("/w", Execute, Allow); err == nil {
		t.Error("Set over a corrupt store succeeded; it would have discarded other workspaces")
	}
}

func TestStoreIgnoresMalformedRuleInFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "p.json")
	body := `{"workspaces":{"/w":{"execute":"ALLOW","build":"allow"}}}`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := NewStore(path).Load("/w")
	if err != nil {
		t.Fatal(err)
	}
	if p.For(Execute) != Deny {
		t.Errorf("execute with a malformed value = %s, want deny", p.For(Execute))
	}
	if p.For(Build) != Allow {
		t.Errorf("build = %s, want allow", p.For(Build))
	}
}

func TestLogAppendAndTail(t *testing.T) {
	l := NewLog(filepath.Join(t.TempDir(), "logs", "audit.jsonl"))
	if entries, err := l.Tail(10, ""); err != nil || len(entries) != 0 {
		t.Fatalf("Tail of a missing log = %v, %v", entries, err)
	}

	base := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for i := 0; i < 5; i++ {
		ws := "/a"
		if i%2 == 1 {
			ws = "/b"
		}
		err := l.Append(Entry{
			Time: base.Add(time.Duration(i) * time.Second), Workspace: ws, Tool: fmt.Sprintf("tool%d", i),
			Class: Read, Outcome: Allowed, Status: "ok", Params: map[string]any{"dir": "."},
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	// A damaged line in the middle of the file.
	f, _ := os.OpenFile(l.path, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString("{truncated\n")
	f.Close()
	l.Append(Entry{Time: base.Add(time.Minute), Workspace: "/a", Tool: "last", Outcome: Denied})

	all, err := l.Tail(0, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 6 || all[0].Tool != "tool0" || all[5].Tool != "last" {
		t.Fatalf("Tail(all) returned %d entries: %+v", len(all), all)
	}
	if all[0].Params["dir"] != "." || !all[0].Time.Equal(base) {
		t.Errorf("entry did not round-trip: %+v", all[0])
	}

	last2, _ := l.Tail(2, "")
	if len(last2) != 2 || last2[0].Tool != "tool4" || last2[1].Tool != "last" {
		t.Errorf("Tail(2) = %+v", last2)
	}
	onlyB, _ := l.Tail(10, "/b")
	if len(onlyB) != 2 || onlyB[0].Tool != "tool1" || onlyB[1].Tool != "tool3" {
		t.Errorf("Tail for /b = %+v", onlyB)
	}

	if info, _ := os.Stat(l.path); info.Mode().Perm() != 0o600 {
		t.Errorf("log mode = %v, want 0600", info.Mode().Perm())
	}
}

func TestLogConcurrentAppendsStayWhole(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	// Two Log values on one file, as two server processes would have.
	logs := []*Log{NewLog(path), NewLog(path)}
	var wg sync.WaitGroup
	for w := 0; w < 8; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				logs[w%2].Append(Entry{Tool: fmt.Sprintf("w%d-%d", w, i), Outcome: Allowed})
			}
		}(w)
	}
	wg.Wait()
	entries, err := NewLog(path).Tail(0, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 400 {
		t.Errorf("read back %d whole entries, want 400", len(entries))
	}
}

func TestLogRotates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	if err := os.WriteFile(path, make([]byte, maxLogSize+1), 0o600); err != nil {
		t.Fatal(err)
	}
	l := NewLog(path)
	if err := l.Append(Entry{Tool: "after-rotation", Outcome: Allowed}); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(path + ".1"); err != nil || info.Size() <= maxLogSize {
		t.Errorf("old log was not kept as .1: %v", err)
	}
	entries, _ := l.Tail(0, "")
	if len(entries) != 1 || entries[0].Tool != "after-rotation" {
		t.Errorf("new log = %+v", entries)
	}
}
