package textedit

import (
	"reflect"
	"testing"
)

func TestToggleLineComments(t *testing.T) {
	for _, c := range []struct {
		name     string
		in, want []string
	}{
		{"comment a block at its shallowest indent",
			[]string{"\tif x {", "\t\treturn", "", "\t}"},
			[]string{"\t// if x {", "\t// \treturn", "", "\t// }"}},
		{"uncomment",
			[]string{"\t// if x {", "\t// \treturn", "", "\t//}"},
			[]string{"\tif x {", "\t\treturn", "", "\t}"}},
		{"mixed is commented again, not half undone",
			[]string{"// a", "b"},
			[]string{"// // a", "// b"}},
		{"only blank lines", []string{"", "  "}, []string{"", "  "}},
		{"one line", []string{"x := 1"}, []string{"// x := 1"}},
	} {
		if got := ToggleLineComments(c.in, "//"); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
	if got := ToggleLineComments([]string{"a"}, ""); got[0] != "a" {
		t.Errorf("no marker must change nothing: %q", got)
	}
	if got := ToggleLineComments([]string{"key: 1"}, "#"); got[0] != "# key: 1" {
		t.Errorf("hash marker: %q", got)
	}
}

func TestCommentMarker(t *testing.T) {
	for name, want := range map[string]string{
		"main.go": "//", "a/b/app.ts": "//", "go.mod": "//", "Makefile": "#", "x.yaml": "#",
		".env.local": "#", "q.sql": "--", "page.html": "", "README.md": "", "x.vue": "",
	} {
		if got := CommentMarker(name); got != want {
			t.Errorf("CommentMarker(%q) = %q, want %q", name, got, want)
		}
	}
}
