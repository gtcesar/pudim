package git

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// diverge makes a branch "feature" that changes a.txt one way and
// leaves main having changed it another, so that merging conflicts;
// b.txt is changed only on feature.
func diverge(t *testing.T) (string, context.Context) {
	t.Helper()
	root, ctx := repo(t)
	put(t, root, "a.txt", "one\ntwo\nthree\n")
	put(t, root, "b.txt", "b\n")
	Stage(ctx, root, "a.txt", "b.txt")
	Commit(ctx, root, "base")
	if err := CreateBranch(ctx, root, "feature"); err != nil {
		t.Fatal(err)
	}
	put(t, root, "a.txt", "one\nTWO from feature\nthree\n")
	put(t, root, "b.txt", "b\nmore\n")
	Stage(ctx, root, "a.txt", "b.txt")
	Commit(ctx, root, "feature work")
	Switch(ctx, root, "main")
	put(t, root, "a.txt", "one\ntwo from main\nthree\n")
	Stage(ctx, root, "a.txt")
	Commit(ctx, root, "main work")
	return root, ctx
}

func read(t *testing.T, root, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestMergeWithoutConflicts(t *testing.T) {
	root, ctx := repo(t)
	CreateBranch(ctx, root, "feature")
	put(t, root, "new.txt", "new\n")
	Stage(ctx, root, "new.txt")
	Commit(ctx, root, "add a file")
	Switch(ctx, root, "main")

	res, err := Merge(ctx, root, "feature")
	if err != nil || res.Outcome != FastForward || res.Commit == "" {
		t.Fatalf("fast-forward: %+v %v", res, err)
	}
	if read(t, root, "new.txt") != "new\n" {
		t.Error("the file did not come")
	}
	if res, err = Merge(ctx, root, "feature"); err != nil || res.Outcome != UpToDate {
		t.Fatalf("again: %+v %v", res, err)
	}

	// Both sides moved, in different files: a merge commit.
	CreateBranch(ctx, root, "other")
	put(t, root, "o.txt", "o\n")
	Stage(ctx, root, "o.txt")
	Commit(ctx, root, "other work")
	Switch(ctx, root, "main")
	put(t, root, "m.txt", "m\n")
	Stage(ctx, root, "m.txt")
	Commit(ctx, root, "main work")
	if res, err = Merge(ctx, root, "other"); err != nil || res.Outcome != Merged {
		t.Fatalf("merge commit: %+v %v", res, err)
	}
	if st, _ := GetMergeState(ctx, root); st.InProgress {
		t.Error("a finished merge is still in progress")
	}

	for _, bad := range []string{"", "-X", "nope", "a b"} {
		if _, err := Merge(ctx, root, bad); err == nil {
			t.Errorf("merging %q succeeded", bad)
		}
	}
	if err := AbortMerge(ctx, root); !errors.Is(err, ErrNotMerging) {
		t.Errorf("abort with no merge: %v", err)
	}
	if _, err := FinishMerge(ctx, root); !errors.Is(err, ErrNotMerging) {
		t.Errorf("finish with no merge: %v", err)
	}
}

func TestMergeConflictAbort(t *testing.T) {
	root, ctx := diverge(t)
	res, err := Merge(ctx, root, "feature")
	if err != nil || res.Outcome != Conflicted || !reflect.DeepEqual(res.Conflicts, []string{"a.txt"}) {
		t.Fatalf("merge: %+v %v", res, err)
	}
	st, err := GetMergeState(ctx, root)
	if err != nil || !st.InProgress || st.Other != "feature" || len(st.Conflicts) != 1 {
		t.Fatalf("state: %+v %v", st, err)
	}
	if _, err := Merge(ctx, root, "feature"); !errors.Is(err, ErrMerging) {
		t.Errorf("a second merge: %v", err)
	}
	if _, err := FinishMerge(ctx, root); !errors.Is(err, ErrUnresolved) {
		t.Errorf("finishing with a conflict: %v", err)
	}
	if err := AbortMerge(ctx, root); err != nil {
		t.Fatal(err)
	}
	if got := read(t, root, "a.txt"); got != "one\ntwo from main\nthree\n" {
		t.Errorf("after abort a.txt = %q", got)
	}
	if st, _ := GetMergeState(ctx, root); st.InProgress || len(st.Conflicts) != 0 {
		t.Errorf("after abort: %+v", st)
	}
}

func TestMergeConflictResolveAndFinish(t *testing.T) {
	for side, want := range map[Side]string{
		Ours:   "one\ntwo from main\nthree\n",
		Theirs: "one\nTWO from feature\nthree\n",
		Both:   "one\ntwo from main\nTWO from feature\nthree\n",
	} {
		root, ctx := diverge(t)
		if res, err := Merge(ctx, root, "feature"); err != nil || res.Outcome != Conflicted {
			t.Fatalf("%s: merge: %+v %v", side, res, err)
		}
		cs, err := FileConflicts(ctx, root, "a.txt")
		if err != nil || len(cs) != 1 {
			t.Fatalf("%s: conflicts: %+v %v", side, cs, err)
		}
		c := cs[0]
		if c.Start != 2 || c.Middle != 4 || c.End != 6 || c.Ours != "two from main\n" || c.Theirs != "TWO from feature\n" || c.OursLabel != "HEAD" || c.TheirsLabel != "feature" {
			t.Fatalf("%s: conflict = %+v", side, c)
		}
		left, err := ResolveFile(ctx, root, "a.txt", 0, side)
		if err != nil || left != 0 {
			t.Fatalf("%s: resolve: %d %v", side, left, err)
		}
		if got := read(t, root, "a.txt"); got != want {
			t.Errorf("%s: a.txt = %q, want %q", side, got, want)
		}
		// Resolving the last conflict staged the file.
		if st, _ := GetMergeState(ctx, root); !st.InProgress || len(st.Conflicts) != 0 {
			t.Fatalf("%s: state after resolving: %+v", side, st)
		}
		hash, err := FinishMerge(ctx, root)
		if err != nil || hash == "" {
			t.Fatalf("%s: finish: %q %v", side, hash, err)
		}
		// The change that did not conflict came too.
		if read(t, root, "b.txt") != "b\nmore\n" {
			t.Errorf("%s: b.txt was not merged", side)
		}
		log, _ := Log(ctx, root, 1, "")
		if len(log) != 1 || log[0].Subject != "Merge branch 'feature'" {
			t.Errorf("%s: last commit = %+v", side, log)
		}
		if _, err := ResolveFile(ctx, root, "../outside.txt", 0, Ours); !errors.Is(err, ErrBadPath) {
			t.Errorf("%s: a path outside: %v", side, err)
		}
	}
}

func TestConflictsInText(t *testing.T) {
	text := "a\n<<<<<<< HEAD\nmine 1\nmine 2\n=======\ntheirs\n>>>>>>> topic\nb\n" +
		"<<<<<<< HEAD\nx\n||||||| base\nold\n=======\n>>>>>>> topic\nc\n" +
		// Not conflicts: a start with no end, and a lone separator.
		"=======\n<<<<<<< loose\nd\n"
	cs := Conflicts(text)
	if len(cs) != 2 {
		t.Fatalf("found %d: %+v", len(cs), cs)
	}
	if cs[0].Ours != "mine 1\nmine 2\n" || cs[0].Theirs != "theirs\n" || cs[0].Start != 2 || cs[0].End != 7 {
		t.Errorf("first = %+v", cs[0])
	}
	// The ancestor's lines belong to neither side; theirs deleted it all.
	if cs[1].Ours != "x\n" || cs[1].Theirs != "" || cs[1].Start != 9 || cs[1].End != 14 {
		t.Errorf("second = %+v", cs[1])
	}
	got, err := Resolve(text, 1, Theirs)
	if err != nil || len(Conflicts(got)) != 1 {
		t.Fatalf("resolve second: %q %v", got, err)
	}
	all, err := ResolveAll(text, Ours)
	if err != nil || all != "a\nmine 1\nmine 2\nb\nx\nc\n=======\n<<<<<<< loose\nd\n" {
		t.Fatalf("resolve all: %q %v", all, err)
	}
	if _, err := Resolve(text, 5, Ours); !errors.Is(err, ErrNoConflict) {
		t.Errorf("a conflict that is not there: %v", err)
	}
	if _, err := Resolve(text, 0, "mine"); err == nil {
		t.Error("an unknown side was accepted")
	}
	// Windows line ends are kept as they are.
	crlf := "<<<<<<< HEAD\r\nm\r\n=======\r\nt\r\n>>>>>>> x\r\nend\r\n"
	if got, _ := Resolve(crlf, 0, Both); got != "m\r\nt\r\nend\r\n" {
		t.Errorf("crlf: %q", got)
	}
}
