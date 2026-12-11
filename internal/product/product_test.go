package product

import (
	"os"
	"path/filepath"
	"testing"
)

func TestProjectPathAdoptsTheLegacyFolder(t *testing.T) {
	root := t.TempDir()
	old := filepath.Join(root, LegacyProjectDir, "local")
	if err := os.MkdirAll(old, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(old, "session.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := ProjectPath(root, "local", "session.json")
	if want := filepath.Join(root, ProjectDir, "local", "session.json"); got != want {
		t.Fatalf("ProjectPath = %s, want %s", got, want)
	}
	if _, err := os.Stat(got); err != nil {
		t.Fatalf("the file did not carry over: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, LegacyProjectDir)); !os.IsNotExist(err) {
		t.Fatalf("the legacy folder is still there: %v", err)
	}
}

func TestProjectPathLeavesAFreshProjectAlone(t *testing.T) {
	root := t.TempDir()
	ProjectPath(root, "run.json")
	if entries, _ := os.ReadDir(root); len(entries) != 0 {
		t.Fatalf("asking for a path created %v", entries)
	}
}

func TestAdoptNeverOverwrites(t *testing.T) {
	root := t.TempDir()
	old, cur := filepath.Join(root, "old"), filepath.Join(root, "cur")
	for _, d := range []string{old, cur} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(cur, "keep"), []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	if adopt(old, cur) {
		t.Fatal("adopt replaced an existing folder")
	}
	if _, err := os.Stat(old); err != nil {
		t.Fatalf("the old folder was touched: %v", err)
	}
	if data, _ := os.ReadFile(filepath.Join(cur, "keep")); string(data) != "new" {
		t.Fatalf("the current folder changed: %q", data)
	}
}

func TestAdoptIgnoresAFileWithTheLegacyName(t *testing.T) {
	root := t.TempDir()
	old, cur := filepath.Join(root, "old"), filepath.Join(root, "cur")
	if err := os.WriteFile(old, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if adopt(old, cur) {
		t.Fatal("adopt moved something that is not a folder")
	}
}

func TestEnv(t *testing.T) {
	t.Setenv(EnvName("PRODUCT_TEST"), "yes")
	if Getenv("PRODUCT_TEST") != "yes" {
		t.Fatal("Getenv did not read the prefixed variable")
	}
}
