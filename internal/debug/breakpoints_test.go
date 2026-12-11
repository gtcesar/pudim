package debug

import (
	"os"
	"reflect"
	"testing"

	"github.com/gtcesar/pudim/internal/product"
)

func TestBreakpointsRoundTripAndCleaning(t *testing.T) {
	root := t.TempDir()
	if got := LoadBreakpoints(root); len(got) != 0 {
		t.Fatalf("nothing saved yet: %v", got)
	}
	in := map[string][]int{"main.go": {9, 3, 9, 0, -1}, "cmd/x/main.go": {1}, "empty.go": nil}
	if err := SaveBreakpoints(root, in); err != nil {
		t.Fatal(err)
	}
	want := map[string][]int{"main.go": {3, 9}, "cmd/x/main.go": {1}}
	if got := LoadBreakpoints(root); !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	// A path that leaves the project is not accepted from the file.
	path := breakpointsPath(root)
	os.WriteFile(path, []byte(`{"../outside.go":[1],"ok.go":[2]}`), 0o644)
	if got := LoadBreakpoints(root); !reflect.DeepEqual(got, map[string][]int{"ok.go": {2}}) {
		t.Errorf("escaping path kept: %v", got)
	}
	os.WriteFile(path, []byte(`not json`), 0o644)
	if got := LoadBreakpoints(root); len(got) != 0 {
		t.Errorf("a broken file is no breakpoints: %v", got)
	}
	if err := SaveBreakpoints(root, map[string][]int{"a.go": nil}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(product.ProjectPath(root, "local", "breakpoints.json")); !os.IsNotExist(err) {
		t.Errorf("with no breakpoints the file should be gone: %v", err)
	}
}

func TestToggle(t *testing.T) {
	lines := Toggle(nil, 5)
	lines = Toggle(lines, 2)
	if !reflect.DeepEqual(lines, []int{2, 5}) {
		t.Fatalf("added: %v", lines)
	}
	if lines = Toggle(lines, 5); !reflect.DeepEqual(lines, []int{2}) {
		t.Errorf("removed: %v", lines)
	}
}
