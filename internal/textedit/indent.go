package textedit

import "strings"

// Indent is how a file indents its lines.
type Indent struct {
	// Tabs says the file indents with tab characters.
	Tabs bool
	// Width is how many spaces one level takes when Tabs is false.
	Width int
}

// detectLines is how much of a file is read to tell how it indents:
// enough to be sure, little enough to cost nothing on a large file.
const detectLines = 2000

// DetectIndent tells how text indents, from the lines that begin with
// white space. It reports false when the text does not say: no indented
// line, or as many of one kind as of the other.
//
// The width of a file indented with spaces is the smallest step by
// which the indentation grows from one line to the next that is seen
// more than once, or the only one seen. Lines that continue a comment
// with a single space (" * text") are not counted.
func DetectIndent(text string) (Indent, bool) {
	tabs, spaces := 0, 0
	steps := map[int]int{}
	previous := 0
	for n := 0; n < detectLines && text != ""; n++ {
		line := text
		if i := strings.IndexByte(text, '\n'); i >= 0 {
			line, text = text[:i], text[i+1:]
		} else {
			text = ""
		}
		if strings.TrimSpace(line) == "" {
			continue
		}
		if line[0] == '\t' {
			tabs++
			previous = 0
			continue
		}
		width := len(line) - len(strings.TrimLeft(line, " "))
		if width == 1 {
			continue
		}
		if width > 0 {
			spaces++
		}
		if step := width - previous; step > 1 {
			steps[step]++
		}
		previous = width
	}
	switch {
	case tabs > spaces:
		return Indent{Tabs: true}, true
	case spaces > tabs:
		best, seen := 0, 0
		for step, count := range steps {
			if count > seen || count == seen && step < best {
				best, seen = step, count
			}
		}
		if best == 0 {
			return Indent{}, false
		}
		return Indent{Width: best}, true
	}
	return Indent{}, false
}
