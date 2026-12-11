package session

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/gtcesar/pudim/internal/product"
)

func TestSaveAndLoad(t *testing.T) {
	root := t.TempDir()
	if st := Load(root); len(st.Files) != 0 || st.Width != 0 {
		t.Errorf("Load without a session = %+v", st)
	}
	want := State{
		Files:  []File{{"main.go", 12, 5}, {"internal/ui/window.go", 1, 1}},
		Active: "internal/ui/window.go", Sidebar: "git",
		Width: 1400, Height: 900, SidebarWidth: 300, EditorHeight: 600,
	}
	if err := Save(root, want); err != nil {
		t.Fatal(err)
	}
	if got := Load(root); !reflect.DeepEqual(got, want) {
		t.Errorf("Load = %+v, want %+v", got, want)
	}
	if info, _ := os.Stat(path(root)); info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", info.Mode().Perm())
	}
	if ignore, _ := os.ReadFile(product.ProjectPath(root, "local", ".gitignore")); string(ignore) != "*\n" {
		t.Errorf(".gitignore = %q", ignore)
	}
	// Saving again replaces, and an empty session is a valid one.
	if err := Save(root, State{}); err != nil {
		t.Fatal(err)
	}
	if got := Load(root); len(got.Files) != 0 || got.Active != "" {
		t.Errorf("after saving an empty session: %+v", got)
	}
}

func TestLoadDistrustsTheFile(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(product.ProjectPath(root, "local"), 0o755)
	write := func(body string) { os.WriteFile(path(root), []byte(body), 0o644) }

	write(`{"files":[
		{"path":"ok.go","line":3,"column":2},
		{"path":"/etc/passwd","line":1,"column":1},
		{"path":"../outside.go","line":1,"column":1},
		{"path":"a/../../outside.go","line":1,"column":1},
		{"path":"a/./b/../ok2.go","line":-4,"column":0},
		{"path":"ok.go","line":9,"column":9},
		{"path":"","line":1,"column":1}],
		"active":"../outside.go","sidebar":"../x","width":50,"height":900,"sidebarWidth":99999,"editorHeight":-1}`)
	got := Load(root)
	want := State{Files: []File{{"ok.go", 3, 2}, {"a/ok2.go", 1, 1}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Load = %+v, want %+v", got, want)
	}

	for _, damaged := range []string{"", "{not json", `[1,2]`, `{"files":"x"}`} {
		write(damaged)
		if st := Load(root); len(st.Files) != 0 {
			t.Errorf("Load of %q = %+v", damaged, st)
		}
	}

	var many State
	for i := 0; i < MaxFiles+20; i++ {
		many.Files = append(many.Files, File{Path: filepath.Join("d", string(rune('a'+i%26)), string(rune('a'+i/26))+".go"), Line: 1, Column: 1})
	}
	Save(root, many)
	if st := Load(root); len(st.Files) != MaxFiles {
		t.Errorf("kept %d files, want %d", len(st.Files), MaxFiles)
	}
}

func TestRel(t *testing.T) {
	root := filepath.FromSlash("/work/proj")
	if p, ok := Rel(root, filepath.Join(root, "a", "b.go")); !ok || p != "a/b.go" {
		t.Errorf("Rel inside = %q, %v", p, ok)
	}
	for _, outside := range []string{"/work/other/x.go", "/usr/lib/go/src/fmt/print.go", root} {
		if p, ok := Rel(root, filepath.FromSlash(outside)); ok {
			t.Errorf("Rel(%s) = %q, accepted", outside, p)
		}
	}
}
