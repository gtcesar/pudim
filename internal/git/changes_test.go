package git

import (
	"errors"
	"fmt"
	"path/filepath"
	"testing"
)

func TestChanges(t *testing.T) {
	root, ctx := repo(t)
	put(t, root, "f.txt", "1\n2\n3\n4\n5\n6\n")
	Stage(ctx, root, "f.txt")
	Commit(ctx, root, "numbers")
	file := filepath.Join(root, "f.txt")

	cases := []struct{ text, want string }{
		{"1\n2\n3\n4\n5\n6\n", "[]"},
		{"1\n2\nnew\nnewer\n3\n4\n5\n6\n", "[{added 3 4}]"},
		{"1\nTWO\n3\n4\n5\n6\n", "[{modified 2 2}]"},
		{"1\n2\n3\n6\n", "[{deleted 3 3}]"},
		{"2\n3\n4\n5\n6\n", "[{deleted 0 0}]"},
		{"0\n1\n2\n3\nFOUR\n5\n", "[{added 1 1} {modified 5 5} {deleted 6 6}]"},
		{"", "[{deleted 0 0}]"},
		{"1\nTWO\nand more\n3\n4\n5\n6\n", "[{modified 2 2} {added 3 3}]"},
	}
	for _, c := range cases {
		// The text is what is compared, not the file on disk.
		got, err := Changes(ctx, root, file, c.text)
		if s := fmt.Sprint(got); err != nil || s != c.want {
			t.Errorf("Changes(%q) = %s, %v; want %s", c.text, s, err, c.want)
		}
	}

	// A staged change still counts: the comparison is with the commit.
	put(t, root, "f.txt", "1\n2\n3\n4\n5\n6\n7\n")
	Stage(ctx, root, "f.txt")
	if got, _ := Changes(ctx, root, file, "1\n2\n3\n4\n5\n6\n7\n"); fmt.Sprint(got) != "[{added 7 7}]" {
		t.Errorf("staged change: %v", got)
	}
	// A file the commit does not have has nothing to mark.
	put(t, root, "fresh.txt", "x\n")
	if got, err := Changes(ctx, root, filepath.Join(root, "fresh.txt"), "x\ny\n"); err != nil || got != nil {
		t.Errorf("untracked file: %v, %v", got, err)
	}
	if _, err := Changes(ctx, root, "/etc/passwd", "x"); !errors.Is(err, ErrBadPath) {
		t.Errorf("outside path: %v", err)
	}
	if _, err := Changes(ctx, t.TempDir(), "a.txt", "x"); !errors.Is(err, ErrNotRepo) {
		t.Errorf("outside a repository: %v", err)
	}
	// Nothing is left in the project.
	if st, _ := GetStatus(ctx, root); len(st.Files) != 2 {
		t.Errorf("status after Changes: %+v", st.Files)
	}
}
