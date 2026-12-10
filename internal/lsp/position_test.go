package lsp

import "testing"

func TestColumnConversion(t *testing.T) {
	// "é" is 2 bytes and 1 UTF-16 unit; "😀" is 4 bytes and 2 units.
	line := "aé😀b"
	cases := []struct{ utf16, bytes int }{
		{0, 0}, {1, 1}, {2, 3}, {4, 7}, {5, 8},
	}
	for _, c := range cases {
		if got := UTF16ToByte(line, c.utf16); got != c.bytes {
			t.Errorf("UTF16ToByte(%d) = %d, want %d", c.utf16, got, c.bytes)
		}
		if got := ByteToUTF16(line, c.bytes); got != c.utf16 {
			t.Errorf("ByteToUTF16(%d) = %d, want %d", c.bytes, got, c.utf16)
		}
	}
	if got := UTF16ToByte(line, 99); got != len(line) {
		t.Errorf("UTF16ToByte past the end = %d, want %d", got, len(line))
	}
	if got := ByteToUTF16(line, 99); got != 5 {
		t.Errorf("ByteToUTF16 past the end = %d, want 5", got)
	}
}

func edit(sl, sc, el, ec int, text string) TextEdit {
	return TextEdit{Range{Position{sl, sc}, Position{el, ec}}, text}
}

func TestApplyEdits(t *testing.T) {
	cases := []struct {
		name  string
		text  string
		edits []TextEdit
		want  string
	}{
		{"none", "abc\n", nil, "abc\n"},
		{"replace", "hello world\n", []TextEdit{edit(0, 6, 0, 11, "there")}, "hello there\n"},
		{"insert and delete on other lines, given out of order",
			"one\ntwo\nthree\n",
			[]TextEdit{edit(2, 0, 3, 0, ""), edit(0, 0, 0, 0, "zero\n")},
			"zero\none\ntwo\n"},
		{"same position keeps array order", "x", []TextEdit{edit(0, 0, 0, 0, "a"), edit(0, 0, 0, 0, "b")}, "abx"},
		{"columns are UTF-16", "é😀b\n", []TextEdit{edit(0, 3, 0, 4, "B")}, "é😀B\n"},
		{"append at end without trailing newline", "a", []TextEdit{edit(0, 1, 0, 1, "\n")}, "a\n"},
		{"line just past the end means end of text", "a\n", []TextEdit{edit(1, 0, 1, 0, "b\n")}, "a\nb\n"},
		{"multi-line replace", "a\nb\nc\n", []TextEdit{edit(0, 1, 2, 0, "-")}, "a-c\n"},
	}
	for _, c := range cases {
		got, err := ApplyEdits(c.text, c.edits)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
		} else if got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestApplyEditsRejectsBadInput(t *testing.T) {
	for name, edits := range map[string][]TextEdit{
		"overlap":       {edit(0, 0, 0, 3, "x"), edit(0, 2, 0, 4, "y")},
		"line past end": {edit(9, 0, 9, 0, "x")},
		"reversed":      {edit(0, 3, 0, 1, "x")},
	} {
		if got, err := ApplyEdits("abcdef\n", edits); err == nil {
			t.Errorf("%s: want an error, got %q", name, got)
		}
	}
}
