package settings

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadSave(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "settings.json")
	if got := Load(path); got.EditorTheme != DefaultTheme {
		t.Errorf("missing file: theme = %q, want the default", got.EditorTheme)
	}
	if err := Save(path, Settings{EditorTheme: "solarized-light"}); err != nil {
		t.Fatal(err)
	}
	if got := Load(path); got.EditorTheme != "solarized-light" {
		t.Errorf("theme = %q after saving solarized-light", got.EditorTheme)
	}
	if _, err := os.Stat(path + ".tmp"); err == nil {
		t.Error("temporary file left behind")
	}
	os.WriteFile(path, []byte("{nope"), 0o600)
	if got := Load(path); got.EditorTheme != DefaultTheme {
		t.Errorf("damaged file: theme = %q, want the default", got.EditorTheme)
	}
}
