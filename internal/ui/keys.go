package ui

import (
	"runtime"
	"strings"
)

// macKeys are the signs a Mac's keyboard carries, and what the same
// keys are called everywhere else.
var macKeys = strings.NewReplacer("⌘", "Ctrl+", "⇧", "Shift+", "⌥", "Alt+", "↵", "Enter", "↩", "Enter")

// shortcut writes a shortcut the way the system's keyboards show it. In the
// code shortcuts are spelled as on a Mac ("⌘⇧F"); elsewhere that reads
// "Ctrl+Shift+F". The actions themselves are bound to both Meta and
// Control.
func shortcut(text string) string { return keysFor(runtime.GOOS, text) }

func keysFor(goos, text string) string {
	if goos == "darwin" {
		return text
	}
	return macKeys.Replace(text)
}
