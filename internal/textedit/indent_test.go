package textedit

import "testing"

func TestDetectIndent(t *testing.T) {
	for _, c := range []struct {
		name, text string
		want       Indent
		ok         bool
	}{
		{"go", "package a\n\nfunc f() {\n\tif x {\n\t\treturn\n\t}\n}\n", Indent{Tabs: true}, true},
		{"yaml", "a:\n  b:\n    c: 1\n  d: 2\n", Indent{Width: 2}, true},
		{"four", "def f():\n    if x:\n        return 1\n    return 2\n", Indent{Width: 4}, true},
		{"json", "{\n  \"a\": [\n    1,\n    2\n  ]\n}\n", Indent{Width: 2}, true},
		{"flat", "one\ntwo\n", Indent{}, false},
		{"empty", "", Indent{}, false},
		{"tie", "a\n\tb\nc\n  d\n", Indent{}, false},
		{"comment", "/*\n * text\n * more\n */\nint f() {\n    return 1;\n}\n", Indent{Width: 4}, true},
		{"mostly tabs", "a\n\tb\n\tc\n  d\n", Indent{Tabs: true}, true},
		{"no trailing newline", "a:\n   b: 1", Indent{Width: 3}, true},
		// Arguments aligned under a bracket do not make the width.
		{"aligned", "f(a,\n      b)\nif x {\n    y()\n    z()\n}\nif w {\n    v()\n}\n", Indent{Width: 4}, true},
	} {
		got, ok := DetectIndent(c.text)
		if got != c.want || ok != c.ok {
			t.Errorf("%s: DetectIndent = %+v, %v; want %+v, %v", c.name, got, ok, c.want, c.ok)
		}
	}
}
