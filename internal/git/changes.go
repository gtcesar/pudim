package git

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strconv"

	"github.com/gtcesar/pudim/internal/process"
	"github.com/gtcesar/pudim/internal/product"
)

// LineChange is a run of lines that differ from the last commit.
type LineChange struct {
	// Kind is "added", "modified" or "deleted".
	Kind string `json:"kind"`
	// Start and End are 1-based and inclusive. For "deleted" both are the
	// line after which lines were removed, 0 when that is the top of the
	// file.
	Start int `json:"start"`
	End   int `json:"end"`
}

// maxChangesFile bounds the text compared; beyond it no marks are worth
// the wait.
const maxChangesFile = 2 << 20

var hunkHeader = regexp.MustCompile(`^@@ -\d+(?:,(\d+))? \+(\d+)(?:,(\d+))? @@`)

// Changes compares text, the current content of path (which may be newer
// than what is on disk), with the file's version in the last commit.
//
// A file that is not in the last commit has no changes to mark: it is
// new as a whole, which the status list already says. The same goes for a
// repository without commits and a file too large to compare.
func Changes(ctx context.Context, dir, path, text string) ([]LineChange, error) {
	root, err := Root(ctx, dir)
	if err != nil {
		return nil, err
	}
	rel, err := inside(root, path)
	if err != nil {
		return nil, err
	}
	if len(text) > maxChangesFile {
		return nil, nil
	}
	// --filters gives the file as a checkout would write it, so line
	// ending conversion does not make every line look changed.
	old, err := run(ctx, root, "cat-file", "--filters", "HEAD:"+rel)
	if err != nil {
		return nil, nil
	}
	if old == text || len(old) > maxChangesFile {
		return nil, nil
	}
	// Git compares files, not strings: both sides go to a private
	// temporary directory, never into the project.
	tmp, err := os.MkdirTemp("", product.Command+"-changes-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	a, b := filepath.Join(tmp, "old"), filepath.Join(tmp, "new")
	if err := os.WriteFile(a, []byte(old), 0o600); err != nil {
		return nil, err
	}
	if err := os.WriteFile(b, []byte(text), 0o600); err != nil {
		return nil, err
	}
	spec := process.Spec{Name: "git", Dir: tmp, Args: []string{
		"diff", "--no-index", "--no-color", "--no-ext-diff", "--unified=0", "--", a, b}}
	var changes []LineChange
	// Exit status 1 only means the files differ.
	_, err = process.Run(ctx, withEnv(spec), func(l process.Line) {
		if l.Stream != process.Stdout {
			return
		}
		m := hunkHeader.FindStringSubmatch(l.Text)
		if m == nil {
			return
		}
		count := func(s string) int {
			if s == "" {
				return 1
			}
			n, _ := strconv.Atoi(s)
			return n
		}
		removed, start, added := count(m[1]), 0, count(m[3])
		start, _ = strconv.Atoi(m[2])
		switch {
		case added == 0:
			changes = append(changes, LineChange{"deleted", start, start})
		case removed == 0:
			changes = append(changes, LineChange{"added", start, start + added - 1})
		case added > removed:
			// More lines came than went: the surplus is new.
			changes = append(changes, LineChange{"modified", start, start + removed - 1},
				LineChange{"added", start + removed, start + added - 1})
		default:
			changes = append(changes, LineChange{"modified", start, start + added - 1})
		}
	})
	return changes, err
}
