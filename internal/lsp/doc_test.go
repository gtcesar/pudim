package lsp

import (
	"strings"
	"testing"
)

func TestDocAboveReadsTheCommentOfADeclaration(t *testing.T) {
	src := strings.Split(`package p

// New builds the services.
// It reads the environment.
func New() {}

// About something else.

func Bare() {}

/*
Block explains
in two lines.
*/
func Block() {}

//go:noinline
func Directive() {}
`, "\n")
	for line, want := range map[int]string{
		4:  "New builds the services.\nIt reads the environment.",
		8:  "",
		14: "Block explains\nin two lines.",
		17: "",
		0:  "",
	} {
		if got := docAbove(src, line); got != want {
			t.Errorf("docAbove(line %d) = %q, want %q", line, got, want)
		}
	}
}
