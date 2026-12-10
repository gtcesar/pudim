package lsp

import (
	"fmt"
	"sort"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// LSP columns count UTF-16 code units; Go strings and GTK's line indexes
// count bytes. These helpers convert within a single line of text.

// UTF16ToByte converts a UTF-16 column to a byte offset in line. A column
// past the end is clamped to the line length.
func UTF16ToByte(line string, col int) int {
	units := 0
	for i, r := range line {
		if units >= col {
			return i
		}
		units += utf16Len(r)
	}
	return len(line)
}

// ByteToUTF16 converts a byte offset in line to a UTF-16 column. An offset
// past the end is clamped to the line length.
func ByteToUTF16(line string, byteCol int) int {
	if byteCol > len(line) {
		byteCol = len(line)
	}
	units := 0
	for _, r := range line[:byteCol] {
		units += utf16Len(r)
	}
	return units
}

func utf16Len(r rune) int {
	if r == utf8.RuneError {
		return 1
	}
	return utf16.RuneLen(r)
}

// Range is a span between two positions; End is exclusive.
type Range struct {
	Start Position `json:"start"`
	End   Position `json:"end"`
}

// TextEdit replaces Range with NewText.
type TextEdit struct {
	Range   Range  `json:"range"`
	NewText string `json:"newText"`
}

// byteOffset converts pos to a byte offset in text. A line past the end of
// the text is an error; a column past the end of its line is clamped.
func byteOffset(text string, pos Position) (int, error) {
	start := 0
	for line := 0; line < pos.Line; line++ {
		nl := strings.IndexByte(text[start:], '\n')
		if nl < 0 {
			// Position one line past the last is the end of the text.
			if line == pos.Line-1 && pos.Character == 0 {
				return len(text), nil
			}
			return 0, fmt.Errorf("lsp: line %d is past the end of the document", pos.Line)
		}
		start += nl + 1
	}
	end := strings.IndexByte(text[start:], '\n')
	if end < 0 {
		end = len(text) - start
	}
	return start + UTF16ToByte(text[start:start+end], pos.Character), nil
}

// ApplyEdits returns text with edits applied. All ranges refer to the
// original text, as the protocol specifies; overlapping edits are an error.
func ApplyEdits(text string, edits []TextEdit) (string, error) {
	type span struct {
		start, end, order int
		newText           string
	}
	spans := make([]span, len(edits))
	for i, e := range edits {
		s, err := byteOffset(text, e.Range.Start)
		if err != nil {
			return "", err
		}
		en, err := byteOffset(text, e.Range.End)
		if err != nil {
			return "", err
		}
		if en < s {
			return "", fmt.Errorf("lsp: edit %d has its end before its start", i)
		}
		spans[i] = span{s, en, i, e.NewText}
	}
	// Edits at the same position keep their array order.
	sort.SliceStable(spans, func(i, j int) bool {
		if spans[i].start != spans[j].start {
			return spans[i].start < spans[j].start
		}
		return spans[i].order < spans[j].order
	})

	var out strings.Builder
	last := 0
	for _, sp := range spans {
		if sp.start < last {
			return "", fmt.Errorf("lsp: overlapping edits at byte %d", sp.start)
		}
		out.WriteString(text[last:sp.start])
		out.WriteString(sp.newText)
		last = sp.end
	}
	out.WriteString(text[last:])
	return out.String(), nil
}
