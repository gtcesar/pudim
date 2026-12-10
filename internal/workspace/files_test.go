package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadDirOrdersAndHides(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"zeta.go", "Alpha.go", "beta.go", ".env", ".DS_Store"} {
		writeFile(t, filepath.Join(dir, f), "")
	}
	for _, d := range []string{"internal", "Cmd", ".git"} {
		if err := os.Mkdir(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(dir, "internal"), filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "missing"), filepath.Join(dir, "broken")); err != nil {
		t.Fatal(err)
	}

	entries, err := ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		n := e.Name
		if e.IsDir {
			n += "/"
		}
		names = append(names, n)
		if e.Path != filepath.Join(dir, e.Name) {
			t.Errorf("Path = %q", e.Path)
		}
	}
	got := strings.Join(names, " ")
	want := "Cmd/ internal/ link/ .env Alpha.go beta.go broken zeta.go"
	if got != want {
		t.Errorf("listing =\n  %s\nwant\n  %s", got, want)
	}
}

func TestReadTextFileRefusesWhatItWouldCorrupt(t *testing.T) {
	dir := t.TempDir()
	text := filepath.Join(dir, "a.go")
	writeFile(t, text, "package a // ação\n")
	if got, err := ReadTextFile(text); err != nil || got != "package a // ação\n" {
		t.Fatalf("ReadTextFile = %q, %v", got, err)
	}

	bin := filepath.Join(dir, "a.bin")
	if err := os.WriteFile(bin, []byte{0xff, 0xfe, 0x00, 0x80}, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadTextFile(bin); !errors.Is(err, ErrNotText) {
		t.Errorf("binary: err = %v, want ErrNotText", err)
	}

	big := filepath.Join(dir, "big.txt")
	f, err := os.Create(big)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(MaxTextFileSize + 1); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if _, err := ReadTextFile(big); !errors.Is(err, ErrNotText) {
		t.Errorf("oversized: err = %v, want ErrNotText", err)
	}

	if _, err := ReadTextFile(dir); !errors.Is(err, ErrNotText) {
		t.Errorf("directory: err = %v, want ErrNotText", err)
	}
}

func TestWriteFileKeepsModeAndLeavesNoTemp(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "run.sh")
	if err := os.WriteFile(path, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := WriteFile(path, []byte("new")); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	info, _ := os.Stat(path)
	if string(data) != "new" || info.Mode().Perm() != 0o755 {
		t.Errorf("content = %q, mode = %v; want new, 0755", data, info.Mode().Perm())
	}
	des, _ := os.ReadDir(dir)
	if len(des) != 1 {
		t.Errorf("directory has %d entries after save, want only the file", len(des))
	}
}

func TestWriteFileCreatesNewFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new.go")
	if err := WriteFile(path, []byte("package x\n")); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); string(data) != "package x\n" {
		t.Errorf("content = %q", data)
	}
}

func TestWriteFileWritesThroughSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target.txt")
	link := filepath.Join(dir, "link.txt")
	writeFile(t, target, "old")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if err := WriteFile(link, []byte("new")); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("saving replaced the symlink with a regular file")
	}
	if data, _ := os.ReadFile(target); string(data) != "new" {
		t.Errorf("target content = %q, want new", data)
	}
}

func TestWriteFileFailureKeepsOriginal(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "keep.txt")
	writeFile(t, path, "original")
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0o755)

	if err := WriteFile(path, []byte("lost")); err == nil {
		t.Fatal("want an error writing into a read-only directory")
	}
	if data, _ := os.ReadFile(path); string(data) != "original" {
		t.Errorf("content = %q after failed save, want original", data)
	}
}

func TestFindRoot(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(base, "ws", "go.work"), "go 1.21\n")
	writeFile(t, filepath.Join(base, "ws", "svc", "go.mod"), "module x\n")
	writeFile(t, filepath.Join(base, "ws", "svc", "pkg", "a.go"), "package pkg\n")
	writeFile(t, filepath.Join(base, "mod", "go.mod"), "module y\n")
	writeFile(t, filepath.Join(base, "mod", "cmd", "main.go"), "package main\n")
	writeFile(t, filepath.Join(base, "plain", "notes.txt"), "")

	for in, want := range map[string]string{
		"ws/svc/pkg/a.go": "ws",    // go.work wins over the nearer go.mod
		"mod/cmd/main.go": "mod",   // file inside a module
		"mod/cmd":         "mod",   // directory inside a module
		"plain/notes.txt": "plain", // no Go project: the file's directory
		"plain":           "plain",
	} {
		got, err := FindRoot(filepath.Join(base, in))
		if err != nil {
			t.Fatal(err)
		}
		if got != filepath.Join(base, want) {
			t.Errorf("FindRoot(%s) = %s, want %s", in, got, filepath.Join(base, want))
		}
	}
}
