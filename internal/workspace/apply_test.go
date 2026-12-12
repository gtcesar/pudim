package workspace

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestApplyRefusesWhenAFileChangedMeanwhile(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.txt"), filepath.Join(dir, "b.txt")
	os.WriteFile(a, []byte("one\n"), 0o644)
	os.WriteFile(b, []byte("two\n"), 0o644)
	plan := []Change{{Path: a, Old: "one\n", New: "ONE\n"}, {Path: b, Old: "two\n", New: "TWO\n"}}

	// Somebody else writes the second file after the plan was made.
	os.WriteFile(b, []byte("two, and an agent's line\n"), 0o644)
	err := Apply(plan)
	if !errors.Is(err, ErrChanged) || !strings.Contains(err.Error(), "b.txt") {
		t.Fatalf("Apply = %v, want ErrChanged naming b.txt", err)
	}
	if data, _ := os.ReadFile(a); string(data) != "one\n" {
		t.Errorf("the first file was written all the same: %q", data)
	}
	if data, _ := os.ReadFile(b); string(data) != "two, and an agent's line\n" {
		t.Errorf("the other program's change was lost: %q", data)
	}

	// A file that is gone is not what the plan was made from either.
	os.Remove(b)
	if err := Apply(plan); err == nil {
		t.Error("Apply wrote over a file that was removed")
	}
	if data, _ := os.ReadFile(a); string(data) != "one\n" {
		t.Errorf("the first file was written: %q", data)
	}

	os.WriteFile(b, []byte("two\n"), 0o644)
	if err := Apply(plan); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(a); string(data) != "ONE\n" {
		t.Errorf("a = %q", data)
	}
	if data, _ := os.ReadFile(b); string(data) != "TWO\n" {
		t.Errorf("b = %q", data)
	}
}

func TestApplyPutsBackWhatItWroteWhenAWriteFails(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("needs a folder that cannot be written to")
	}
	dir := t.TempDir()
	locked := filepath.Join(dir, "locked")
	os.Mkdir(locked, 0o755)
	a, b := filepath.Join(dir, "a.txt"), filepath.Join(locked, "b.txt")
	os.WriteFile(a, []byte("one\n"), 0o644)
	os.WriteFile(b, []byte("two\n"), 0o644)
	// The file can be read, but nothing can be created beside it.
	os.Chmod(locked, 0o555)
	t.Cleanup(func() { os.Chmod(locked, 0o755) })

	err := Apply([]Change{{Path: a, Old: "one\n", New: "ONE\n"}, {Path: b, Old: "two\n", New: "TWO\n"}})
	if err == nil || !strings.Contains(err.Error(), "put back") {
		t.Fatalf("Apply = %v, want a failure that says the files were put back", err)
	}
	if data, _ := os.ReadFile(a); string(data) != "one\n" {
		t.Errorf("the first file stayed changed: %q", data)
	}
	if data, _ := os.ReadFile(b); string(data) != "two\n" {
		t.Errorf("b = %q", data)
	}
}

func TestWriteThroughKeepsTheOldFileWhenTheWriterFails(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "rows.csv")
	os.WriteFile(path, []byte("last week's export\n"), 0o600)

	err := WriteThrough(path, func(w io.Writer) error {
		io.WriteString(w, "id,name\n1,half a")
		return errors.New("the connection dropped")
	})
	if err == nil {
		t.Fatal("the writer's error was lost")
	}
	if data, _ := os.ReadFile(path); string(data) != "last week's export\n" {
		t.Errorf("the file that was there is now %q", data)
	}
	if left, _ := os.ReadDir(dir); len(left) != 1 {
		t.Errorf("left behind: %v", left)
	}

	if err := WriteThrough(path, func(w io.Writer) error { _, err := io.WriteString(w, "id\n1\n"); return err }); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); string(data) != "id\n1\n" {
		t.Errorf("after a whole export: %q", data)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want the file's own 0600", info.Mode().Perm())
	}

	// A failed export to a new name leaves no file at all.
	fresh := filepath.Join(dir, "new.csv")
	WriteThrough(fresh, func(io.Writer) error { return errors.New("no") })
	if _, err := os.Stat(fresh); err == nil {
		t.Error("half a new file was left")
	}
}

func TestWriteFileModeSetsTheMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private.json")
	os.WriteFile(path, []byte("{}"), 0o644)
	if err := WriteFileMode(path, []byte("{\"a\":1}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", info.Mode().Perm())
	}
}
