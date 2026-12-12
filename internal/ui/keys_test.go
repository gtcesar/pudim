package ui

import "testing"

func TestKeysAreNamedForTheSystem(t *testing.T) {
	for _, c := range []struct{ goos, in, want string }{
		{"darwin", "Search in the project (⌘⇧F)", "Search in the project (⌘⇧F)"},
		{"linux", "Search in the project (⌘⇧F)", "Search in the project (Ctrl+Shift+F)"},
		{"linux", "⌘P", "Ctrl+P"},
		{"linux", "⌥↩", "Alt+Enter"},
		{"windows", "Run the statement (⌘↵)", "Run the statement (Ctrl+Enter)"},
		{"linux", "Send the request (⌘Enter)", "Send the request (Ctrl+Enter)"},
		{"linux", "no shortcut here", "no shortcut here"},
	} {
		if got := keysFor(c.goos, c.in); got != c.want {
			t.Errorf("keysFor(%q, %q) = %q, want %q", c.goos, c.in, got, c.want)
		}
	}
}
