package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// MergeOutcome is how a merge ended.
type MergeOutcome string

const (
	// UpToDate: the other branch had nothing this one lacked.
	UpToDate MergeOutcome = "up-to-date"
	// FastForward: this branch moved to the other's commit.
	FastForward MergeOutcome = "fast-forward"
	// Merged: a merge commit was made.
	Merged MergeOutcome = "merged"
	// Conflicted: the merge stopped for conflicts to be resolved; nothing
	// was committed.
	Conflicted MergeOutcome = "conflicts"
)

// MergeResult is what a merge did.
type MergeResult struct {
	Outcome MergeOutcome `json:"outcome"`
	// Conflicts are the files left to resolve, relative to the root.
	Conflicts []string `json:"conflicts,omitempty"`
	// Commit is the short hash HEAD is at afterwards.
	Commit string `json:"commit,omitempty"`
}

// MergeState is a merge that stopped half way.
type MergeState struct {
	InProgress bool `json:"inProgress"`
	// Other is what is being merged in: the branch's name when Git kept
	// it, else the commit.
	Other string `json:"other,omitempty"`
	// Conflicts are the files still unmerged.
	Conflicts []string `json:"conflicts"`
}

// ErrMerging means a merge is already half way and must be finished or
// aborted first; ErrNotMerging, that there is none to finish or abort.
var (
	ErrMerging    = errors.New("git: a merge is in progress; finish or abort it first")
	ErrNotMerging = errors.New("git: no merge is in progress")
	// ErrUnresolved means files are still in conflict.
	ErrUnresolved = errors.New("git: there are still files in conflict")
)

// gitDir is the repository's own directory, absolute.
func gitDir(ctx context.Context, root string) (string, error) {
	out, err := run(ctx, root, "rev-parse", "--absolute-git-dir")
	return strings.TrimSpace(out), err
}

func conflicts(st Status) []string {
	out := []string{}
	for _, f := range st.Files {
		if f.Conflict {
			out = append(out, f.Path)
		}
	}
	return out
}

// GetMergeState says whether a merge is half way, and what is left.
func GetMergeState(ctx context.Context, dir string) (MergeState, error) {
	st, err := GetStatus(ctx, dir)
	if err != nil {
		return MergeState{}, err
	}
	state := MergeState{Conflicts: conflicts(st)}
	gd, err := gitDir(ctx, st.Root)
	if err != nil {
		return state, err
	}
	head, err := os.ReadFile(filepath.Join(gd, "MERGE_HEAD"))
	if err != nil {
		return state, nil
	}
	state.InProgress = true
	state.Other = strings.TrimSpace(string(head))
	if len(state.Other) > 8 {
		state.Other = state.Other[:8]
	}
	// "Merge branch 'x'" or "Merge branch 'x' into y".
	if msg, err := os.ReadFile(filepath.Join(gd, "MERGE_MSG")); err == nil {
		if _, rest, ok := strings.Cut(string(msg), "'"); ok {
			if name, _, ok := strings.Cut(rest, "'"); ok && name != "" {
				state.Other = name
			}
		}
	}
	return state, nil
}

// Merge merges a local branch into the current one. It never forces: if
// uncommitted changes would be overwritten Git refuses, and that is the
// error. Conflicts are not an error: the merge stops, nothing is
// committed, and the result lists the files to resolve.
func Merge(ctx context.Context, dir, branch string) (MergeResult, error) {
	root, err := Root(ctx, dir)
	if err != nil {
		return MergeResult{}, err
	}
	if err := checkBranch(ctx, root, branch); err != nil {
		return MergeResult{}, err
	}
	if _, err := run(ctx, root, "show-ref", "--verify", "--quiet", "refs/heads/"+branch); err != nil {
		return MergeResult{}, fmt.Errorf("git: there is no local branch called %q", branch)
	}
	if state, err := GetMergeState(ctx, root); err != nil {
		return MergeResult{}, err
	} else if state.InProgress {
		return MergeResult{}, ErrMerging
	}
	before, _ := run(ctx, root, "rev-parse", "HEAD")
	// The branch by its name, which is what Git then writes in the
	// message and beside the conflict markers; by its full ref only when
	// a tag of the same name would be taken instead. --no-edit: there is
	// no editor to write the message in.
	what := branch
	if _, err := run(ctx, root, "show-ref", "--verify", "--quiet", "refs/tags/"+branch); err == nil {
		what = "refs/heads/" + branch
	}
	_, mergeErr := run(ctx, root, "merge", "--no-edit", what)
	state, err := GetMergeState(ctx, root)
	if err != nil {
		return MergeResult{}, err
	}
	if state.InProgress {
		return MergeResult{Outcome: Conflicted, Conflicts: state.Conflicts}, nil
	}
	if mergeErr != nil {
		return MergeResult{}, mergeErr
	}
	after, _ := run(ctx, root, "rev-parse", "HEAD")
	res := MergeResult{Outcome: Merged}
	if short, err := run(ctx, root, "rev-parse", "--short", "HEAD"); err == nil {
		res.Commit = strings.TrimSpace(short)
	}
	switch {
	case before == after:
		res.Outcome = UpToDate
	default:
		// A merge commit has two parents; a fast-forward did not make one.
		if parents, err := run(ctx, root, "rev-list", "--parents", "-n", "1", "HEAD"); err == nil && len(strings.Fields(parents)) < 3 {
			res.Outcome = FastForward
		}
	}
	return res, nil
}

// AbortMerge gives up a merge that stopped for conflicts and puts the
// files back as they were before it.
func AbortMerge(ctx context.Context, dir string) error {
	root, err := Root(ctx, dir)
	if err != nil {
		return err
	}
	if state, err := GetMergeState(ctx, root); err != nil {
		return err
	} else if !state.InProgress {
		return ErrNotMerging
	}
	_, err = run(ctx, root, "merge", "--abort")
	return err
}

// FinishMerge commits a merge whose conflicts are all resolved, with
// Git's own message, and returns the short hash.
func FinishMerge(ctx context.Context, dir string) (string, error) {
	root, err := Root(ctx, dir)
	if err != nil {
		return "", err
	}
	state, err := GetMergeState(ctx, root)
	switch {
	case err != nil:
		return "", err
	case !state.InProgress:
		return "", ErrNotMerging
	case len(state.Conflicts) > 0:
		return "", fmt.Errorf("%w: %s", ErrUnresolved, strings.Join(state.Conflicts, ", "))
	}
	if _, err := run(ctx, root, "commit", "--no-edit"); err != nil {
		return "", err
	}
	short, err := run(ctx, root, "rev-parse", "--short", "HEAD")
	return strings.TrimSpace(short), err
}

// Side is whose lines to keep where two branches changed the same ones.
type Side string

const (
	Ours   Side = "ours"   // the current branch's
	Theirs Side = "theirs" // the branch being merged in
	Both   Side = "both"   // ours, then theirs
)

// Conflict is one place in a file where the merge left both versions,
// between Git's markers.
type Conflict struct {
	// Start and End are the 1-based lines of the <<<<<<< and >>>>>>>
	// markers; Middle, of the =======.
	Start  int `json:"start"`
	Middle int `json:"middle"`
	End    int `json:"end"`
	// OursLabel and TheirsLabel are what follows the markers: usually
	// HEAD and the other branch's name.
	OursLabel   string `json:"oursLabel,omitempty"`
	TheirsLabel string `json:"theirsLabel,omitempty"`
	Ours        string `json:"ours"`
	Theirs      string `json:"theirs"`
}

// Conflicts finds the conflicts Git marked in a file's text. A marker
// without its pair is not a conflict: text that merely looks like one
// is left alone. With the diff3 style, the common ancestor's lines
// (after |||||||) belong to neither side and are dropped by Resolve.
func Conflicts(text string) []Conflict {
	lines := strings.SplitAfter(text, "\n")
	var out []Conflict
	for i := 0; i < len(lines); i++ {
		if !strings.HasPrefix(lines[i], "<<<<<<< ") {
			continue
		}
		c := Conflict{Start: i + 1, OursLabel: strings.TrimSpace(lines[i][8:])}
		base := -1
		for j := i + 1; j < len(lines); j++ {
			l := lines[j]
			switch {
			case strings.HasPrefix(l, "<<<<<<< "):
				// A new start before the end: the first was not one.
				j = len(lines)
			case strings.HasPrefix(l, "||||||| ") && c.Middle == 0 && base < 0:
				base = j
			case strings.TrimRight(l, "\r\n") == "=======" && c.Middle == 0:
				c.Middle = j + 1
			case strings.HasPrefix(l, ">>>>>>> ") && c.Middle != 0:
				c.End = j + 1
				c.TheirsLabel = strings.TrimSpace(l[8:])
				oursEnd := c.Middle - 1
				if base >= 0 {
					oursEnd = base
				}
				c.Ours = strings.Join(lines[i+1:oursEnd], "")
				c.Theirs = strings.Join(lines[c.Middle:j], "")
				j = len(lines)
			}
		}
		if c.End != 0 {
			out = append(out, c)
			i = c.End - 1
		}
	}
	return out
}

// ErrNoConflict means the text has no conflict with that number.
var ErrNoConflict = errors.New("git: there is no such conflict in the file")

// Resolve replaces the index-th conflict (0-based) of a file's text by
// one side's lines, or by both, and returns the new text.
func Resolve(text string, index int, side Side) (string, error) {
	all := Conflicts(text)
	if index < 0 || index >= len(all) {
		return "", ErrNoConflict
	}
	c := all[index]
	var keep string
	switch side {
	case Ours:
		keep = c.Ours
	case Theirs:
		keep = c.Theirs
	case Both:
		keep = c.Ours + c.Theirs
	default:
		return "", fmt.Errorf("git: side must be ours, theirs or both, not %q", side)
	}
	lines := strings.SplitAfter(text, "\n")
	return strings.Join(lines[:c.Start-1], "") + keep + strings.Join(lines[c.End:], ""), nil
}

// ResolveAll resolves every conflict of a file's text the same way.
func ResolveAll(text string, side Side) (string, error) {
	for len(Conflicts(text)) > 0 {
		var err error
		if text, err = Resolve(text, 0, side); err != nil {
			return "", err
		}
	}
	return text, nil
}

// FileConflicts reads a file of the working tree and returns the
// conflicts marked in it.
func FileConflicts(ctx context.Context, dir, path string) ([]Conflict, error) {
	root, err := Root(ctx, dir)
	if err != nil {
		return nil, err
	}
	rel, err := inside(root, path)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		return nil, err
	}
	return Conflicts(string(data)), nil
}

// ResolveFile resolves conflicts of a file on disk: the index-th, or
// all of them when index is negative. When none is left the file is
// staged, which is how Git is told a conflict is resolved. It returns
// how many conflicts remain.
func ResolveFile(ctx context.Context, dir, path string, index int, side Side) (int, error) {
	root, err := Root(ctx, dir)
	if err != nil {
		return 0, err
	}
	rel, err := inside(root, path)
	if err != nil {
		return 0, err
	}
	full := filepath.Join(root, filepath.FromSlash(rel))
	info, err := os.Stat(full)
	if err != nil {
		return 0, err
	}
	data, err := os.ReadFile(full)
	if err != nil {
		return 0, err
	}
	var text string
	if index < 0 {
		if len(Conflicts(string(data))) == 0 {
			return 0, ErrNoConflict
		}
		text, err = ResolveAll(string(data), side)
	} else {
		text, err = Resolve(string(data), index, side)
	}
	if err != nil {
		return 0, err
	}
	if err := os.WriteFile(full, []byte(text), info.Mode().Perm()); err != nil {
		return 0, err
	}
	left := len(Conflicts(text))
	if left == 0 {
		err = Stage(ctx, root, full)
	}
	return left, err
}
