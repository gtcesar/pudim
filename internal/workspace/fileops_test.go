package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func realTemp(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestCreateFileAndDir(t *testing.T) {
	root := realTemp(t)
	path, err := CreateFile(root, root, "main.go")
	if err != nil || path != filepath.Join(root, "main.go") {
		t.Fatalf("CreateFile = %q, %v", path, err)
	}
	if info, err := os.Stat(path); err != nil || info.Size() != 0 || info.Mode().Perm() != 0o644 {
		t.Errorf("created file: %v, %v", info, err)
	}
	// Never replace: the second attempt must fail and leave the file alone.
	os.WriteFile(path, []byte("keep"), 0o644)
	if _, err := CreateFile(root, root, "main.go"); !errors.Is(err, ErrExists) {
		t.Errorf("creating over an existing file: %v", err)
	}
	if data, _ := os.ReadFile(path); string(data) != "keep" {
		t.Error("existing file was overwritten")
	}
	if _, err := CreateDir(root, root, "main.go"); !errors.Is(err, ErrExists) {
		t.Errorf("directory over a file: %v", err)
	}

	// A slash creates the missing directories.
	nested, err := CreateFile(root, root, "internal/store/store.go")
	if err != nil || nested != filepath.Join(root, "internal", "store", "store.go") {
		t.Fatalf("nested CreateFile = %q, %v", nested, err)
	}
	dir, err := CreateDir(root, filepath.Join(root, "internal"), "api")
	if info, statErr := os.Stat(dir); err != nil || statErr != nil || !info.IsDir() {
		t.Errorf("CreateDir = %q, %v", dir, err)
	}
}

func TestNamesAreValidated(t *testing.T) {
	root := realTemp(t)
	for _, name := range []string{"", ".", "..", "../x", "a/../../x", "/abs", "a//b", " lead", "trail ", "a\x00b", "a\nb", `a\b`, "a:b"} {
		if _, err := CreateFile(root, root, name); !errors.Is(err, ErrBadName) {
			t.Errorf("CreateFile(%q) = %v, want ErrBadName", name, err)
		}
		if _, err := CreateDir(root, root, name); !errors.Is(err, ErrBadName) {
			t.Errorf("CreateDir(%q) = %v, want ErrBadName", name, err)
		}
	}
	os.WriteFile(filepath.Join(root, "f.go"), nil, 0o644)
	// A rename stays in its directory: no separators at all.
	for _, name := range []string{"sub/f.go", "../f.go", "", ".."} {
		if _, err := Rename(root, filepath.Join(root, "f.go"), name); !errors.Is(err, ErrBadName) {
			t.Errorf("Rename to %q = %v, want ErrBadName", name, err)
		}
	}
	// Dotfiles and names with spaces inside are ordinary names.
	for _, name := range []string{".gitignore", "my file.txt", "ação.go"} {
		if _, err := CreateFile(root, root, name); err != nil {
			t.Errorf("CreateFile(%q) = %v", name, err)
		}
	}
}

func TestOperationsStayInsideTheProject(t *testing.T) {
	base := realTemp(t)
	root := filepath.Join(base, "proj")
	outside := filepath.Join(base, "outside")
	os.MkdirAll(root, 0o755)
	os.MkdirAll(outside, 0o755)
	victim := filepath.Join(outside, "victim.txt")
	os.WriteFile(victim, []byte("mine"), 0o644)
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Skip("cannot create symlinks here")
	}

	if _, err := CreateFile(root, outside, "x.go"); !errors.Is(err, ErrOutside) {
		t.Errorf("create in a directory outside: %v", err)
	}
	if _, err := CreateFile(root, filepath.Join(root, "link"), "x.go"); !errors.Is(err, ErrOutside) {
		t.Errorf("create through a link leading outside: %v", err)
	}
	if _, err := CreateDir(root, root, "link/deep/dir"); !errors.Is(err, ErrOutside) {
		t.Errorf("create a directory through the link: %v", err)
	}
	if _, err := Rename(root, victim, "gone.txt"); !errors.Is(err, ErrOutside) {
		t.Errorf("rename a file outside: %v", err)
	}
	if _, err := Rename(root, filepath.Join(root, "link", "victim.txt"), "gone.txt"); !errors.Is(err, ErrOutside) {
		t.Errorf("rename through the link: %v", err)
	}
	for _, p := range []string{victim, outside, filepath.Join(root, "link", "victim.txt"), root, base} {
		if err := Remove(root, p); !errors.Is(err, ErrOutside) {
			t.Errorf("Remove(%s) = %v, want ErrOutside", p, err)
		}
	}
	if data, err := os.ReadFile(victim); err != nil || string(data) != "mine" {
		t.Fatalf("the file outside the project was touched: %q, %v", data, err)
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 1 {
		t.Errorf("something was created outside the project: %v", entries)
	}

	// Removing the link itself is fine and must not follow it.
	if err := Remove(root, filepath.Join(root, "link")); err == nil {
		// within() resolves the link, so this is refused; either
		// outcome is safe as long as the target survives.
		if _, err := os.Stat(victim); err != nil {
			t.Fatal("removing the link deleted its target")
		}
	}
}

func TestRenameAndRemove(t *testing.T) {
	root := realTemp(t)
	os.MkdirAll(filepath.Join(root, "pkg", "sub"), 0o755)
	os.WriteFile(filepath.Join(root, "pkg", "a.go"), []byte("a"), 0o644)
	os.WriteFile(filepath.Join(root, "pkg", "b.go"), []byte("b"), 0o644)
	os.WriteFile(filepath.Join(root, "pkg", "sub", "c.go"), []byte("c"), 0o644)

	got, err := Rename(root, filepath.Join(root, "pkg", "a.go"), "renamed.go")
	if err != nil || got != filepath.Join(root, "pkg", "renamed.go") {
		t.Fatalf("Rename = %q, %v", got, err)
	}
	if _, err := Rename(root, got, "b.go"); !errors.Is(err, ErrExists) {
		t.Errorf("rename onto another file: %v", err)
	}
	if data, _ := os.ReadFile(filepath.Join(root, "pkg", "b.go")); string(data) != "b" {
		t.Error("rename replaced another file")
	}
	// Changing only the case must work, also where names ignore case.
	if upper, err := Rename(root, got, "Renamed.go"); err != nil {
		t.Errorf("case-only rename: %v", err)
	} else if entries, _ := os.ReadDir(filepath.Join(root, "pkg")); !hasEntry(entries, "Renamed.go") {
		t.Errorf("after case-only rename to %s the directory holds %v", upper, entries)
	}

	dir, err := Rename(root, filepath.Join(root, "pkg"), "lib")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "sub", "c.go")); err != nil {
		t.Errorf("directory rename lost its contents: %v", err)
	}
	if err := Remove(root, dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("directory still there after Remove: %v", err)
	}
	if _, err := Rename(root, filepath.Join(root, "missing.go"), "x.go"); err == nil {
		t.Error("renaming a missing file succeeded")
	}
}

func hasEntry(entries []os.DirEntry, name string) bool {
	for _, e := range entries {
		if e.Name() == name {
			return true
		}
	}
	return false
}
