package ui

import (
	"testing"

	"github.com/gtcesar/pudim/internal/lsp"
)

func TestFoldSelection(t *testing.T) {
	ranges := []lsp.FoldingRange{
		{StartLine: 2, EndLine: 4},   // imports
		{StartLine: 7, EndLine: 20},  // func
		{StartLine: 7, EndLine: 8},   // its parameter list, same first line
		{StartLine: 10, EndLine: 15}, // if
		{StartLine: 11, EndLine: 12}, // nested
	}
	if r, ok := foldAt(ranges, 7); !ok || r.EndLine != 20 {
		t.Errorf("foldAt(7) = %+v, %v; want the widest block on the line", r, ok)
	}
	if _, ok := foldAt(ranges, 8); ok {
		t.Error("foldAt(8) found a block; no block starts there")
	}
	for line, wantStart := range map[int]int{11: 11, 12: 11, 13: 10, 16: 7, 7: 7, 3: 2} {
		if r, ok := foldAround(ranges, line); !ok || r.StartLine != wantStart {
			t.Errorf("foldAround(%d) = %+v, %v; want the block starting at %d", line, r, ok, wantStart)
		}
	}
	// Line 7 is in both blocks that start there; the innermost wins.
	if r, _ := foldAround(ranges, 8); r.EndLine != 8 {
		t.Errorf("foldAround(8) = %+v; want the innermost block", r)
	}
	if _, ok := foldAround(ranges, 5); ok {
		t.Error("foldAround(5) found a block; line 5 is in none")
	}
}
