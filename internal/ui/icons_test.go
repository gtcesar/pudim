package ui

import "testing"

func TestFoldersAreToldApartByName(t *testing.T) {
	for name, want := range map[string]string{
		"database": "folder-data", "Public": "folder-web", "tests": "folder-check",
		"internal": "folder-lock", "node_modules": "folder-dots", "whatever": "folder",
	} {
		if got, _ := folderIcon(name); got != want {
			t.Errorf("folderIcon(%q) = %q, want %q", name, got, want)
		}
	}
}

// Every icon a folder can get must be among the embedded files, and
// every tint among the colours: a missing one draws nothing.
func TestEveryFolderKindCanBeDrawn(t *testing.T) {
	for name, kind := range folderKinds {
		if _, err := iconFiles.ReadFile("icons/" + kind[0] + ".svg"); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if _, ok := iconColours[kind[1]]; !ok {
			t.Errorf("%s: no colour called %q", name, kind[1])
		}
	}
}
