// Package git reads and changes the state of a Git repository through the
// git command. It covers the everyday loop only: see what changed, stage,
// commit. Nothing here pushes, pulls, rewrites history or discards work.
package git

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/gtcesar/pudim/internal/process"
)

// ErrNotRepo means the directory is not inside a Git working tree.
var ErrNotRepo = errors.New("git: not a Git repository")

// ErrBadPath means a path argument is not a file inside the repository.
var ErrBadPath = errors.New("git: path is not inside the repository")

// File is one changed path.
type File struct {
	// Path is relative to the repository root, with forward slashes.
	Path string `json:"path"`
	// Orig is the previous path of a renamed or copied file.
	Orig string `json:"orig,omitempty"`
	// Index and Worktree are Git's status letters for the staged and the
	// unstaged change: M modified, A added, D deleted, R renamed,
	// C copied, T type changed, U unmerged, or "." for none.
	Index     string `json:"index"`
	Worktree  string `json:"worktree"`
	Untracked bool   `json:"untracked,omitempty"`
	Conflict  bool   `json:"conflict,omitempty"`
}

// Staged reports whether the file has changes that the next commit takes.
func (f File) Staged() bool { return !f.Untracked && !f.Conflict && f.Index != "." }

// Unstaged reports whether the file has changes the next commit leaves out.
func (f File) Unstaged() bool { return f.Untracked || f.Conflict || f.Worktree != "." }

// Status is the state of a working tree.
type Status struct {
	// Root is the absolute path of the repository's top directory.
	Root string `json:"root"`
	// Branch is the current branch, or "" on a detached HEAD.
	Branch   string `json:"branch"`
	Upstream string `json:"upstream,omitempty"`
	Ahead    int    `json:"ahead"`
	Behind   int    `json:"behind"`
	Files    []File `json:"files"`
}

// run executes git in dir. Prompts are disabled: a command that wants a
// password must fail, not hang where nobody can answer.
func run(ctx context.Context, dir string, args ...string) (string, error) {
	spec := process.Spec{Name: "git", Args: append([]string{"-c", "core.quotePath=false"}, args...), Dir: dir}
	out, err := process.Output(ctx, withEnv(spec))
	return string(out), err
}

// Root returns the top directory of the repository containing dir.
func Root(ctx context.Context, dir string) (string, error) {
	out, err := run(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", fmt.Errorf("%w: %s", ErrNotRepo, dir)
	}
	return filepath.FromSlash(strings.TrimRight(out, "\r\n")), nil
}

// GetStatus reports the branch and every changed or untracked file.
func GetStatus(ctx context.Context, dir string) (Status, error) {
	root, err := Root(ctx, dir)
	if err != nil {
		return Status{}, err
	}
	out, err := run(ctx, root, "status", "--porcelain=v2", "--branch", "--untracked-files=all")
	if err != nil {
		return Status{}, err
	}
	st := parseStatus(out)
	st.Root = root
	return st, nil
}

// parseStatus reads "git status --porcelain=v2 --branch" output.
func parseStatus(out string) Status {
	st := Status{Files: []File{}}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		switch {
		case strings.HasPrefix(line, "# branch.head "):
			if head := strings.TrimPrefix(line, "# branch.head "); head != "(detached)" {
				st.Branch = head
			}
		case strings.HasPrefix(line, "# branch.upstream "):
			st.Upstream = strings.TrimPrefix(line, "# branch.upstream ")
		case strings.HasPrefix(line, "# branch.ab "):
			fmt.Sscanf(strings.TrimPrefix(line, "# branch.ab "), "+%d -%d", &st.Ahead, &st.Behind)
		case strings.HasPrefix(line, "1 "):
			// 1 XY sub mH mI mW hH hI path
			if f := strings.SplitN(line, " ", 9); len(f) == 9 {
				st.Files = append(st.Files, File{Path: unquote(f[8]), Index: f[1][:1], Worktree: f[1][1:]})
			}
		case strings.HasPrefix(line, "2 "):
			// 2 XY sub mH mI mW hH hI Xscore path<TAB>origPath
			if f := strings.SplitN(line, " ", 10); len(f) == 10 {
				path, orig, _ := strings.Cut(f[9], "\t")
				st.Files = append(st.Files, File{Path: unquote(path), Orig: unquote(orig), Index: f[1][:1], Worktree: f[1][1:]})
			}
		case strings.HasPrefix(line, "u "):
			// u XY sub m1 m2 m3 mW h1 h2 h3 path
			if f := strings.SplitN(line, " ", 11); len(f) == 11 {
				st.Files = append(st.Files, File{Path: unquote(f[10]), Index: "U", Worktree: "U", Conflict: true})
			}
		case strings.HasPrefix(line, "? "):
			st.Files = append(st.Files, File{Path: unquote(line[2:]), Index: ".", Worktree: ".", Untracked: true})
		}
	}
	return st
}

// unquote undoes Git's C-style quoting of unusual path names.
func unquote(path string) string {
	if strings.HasPrefix(path, `"`) {
		if s, err := strconv.Unquote(path); err == nil {
			return s
		}
	}
	return path
}

// inside turns path, absolute or relative to root, into a path relative to
// root, refusing anything that is outside it or could be read as an option.
func inside(root, path string) (string, error) {
	if path == "" {
		return "", fmt.Errorf("%w: it is empty", ErrBadPath)
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(root, path)
	}
	rel, err := filepath.Rel(root, filepath.Clean(path))
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: %s", ErrBadPath, path)
	}
	return filepath.ToSlash(rel), nil
}

func pathArgs(root string, paths []string) ([]string, error) {
	if len(paths) == 0 {
		return nil, fmt.Errorf("%w: no path given", ErrBadPath)
	}
	// ":(literal)" stops Git from treating * or [ in a name as a pattern,
	// and "--" from treating a name as an option.
	args := []string{"--"}
	for _, p := range paths {
		rel, err := inside(root, p)
		if err != nil {
			return nil, err
		}
		args = append(args, ":(literal)"+rel)
	}
	return args, nil
}

// maxDiff bounds what Diff returns.
const maxDiff = 1 << 20

// Diff returns the change to one file as a unified diff: the staged change
// if staged is set, otherwise the unstaged one. An untracked file is shown
// as entirely new.
func Diff(ctx context.Context, dir, path string, staged bool) (string, error) {
	root, err := Root(ctx, dir)
	if err != nil {
		return "", err
	}
	rel, err := inside(root, path)
	if err != nil {
		return "", err
	}
	args := []string{"diff", "--no-color", "--no-ext-diff"}
	if staged {
		args = append(args, "--cached")
	}
	out, err := run(ctx, root, append(args, "--", ":(literal)"+rel)...)
	if err != nil {
		return "", err
	}
	if out == "" && !staged {
		// Nothing against the index: perhaps the file is untracked.
		// --no-index exits 1 when the files differ, which is the point.
		spec := process.Spec{Name: "git", Dir: root, Args: []string{"-c", "core.quotePath=false",
			"diff", "--no-color", "--no-ext-diff", "--no-index", "--", "/dev/null", rel}}
		var b strings.Builder
		if _, runErr := process.Run(ctx, withEnv(spec), func(l process.Line) {
			if l.Stream == process.Stdout && b.Len() < maxDiff {
				b.WriteString(l.Text + "\n")
			}
		}); runErr == nil && !tracked(ctx, root, rel) {
			out = b.String()
		}
	}
	if len(out) > maxDiff {
		out = out[:maxDiff] + "\n… diff truncated\n"
	}
	return out, nil
}

func tracked(ctx context.Context, root, rel string) bool {
	_, err := run(ctx, root, "ls-files", "--error-unmatch", "--", ":(literal)"+rel)
	return err == nil
}

// Stage adds the current contents of paths to the next commit.
func Stage(ctx context.Context, dir string, paths ...string) error {
	root, err := Root(ctx, dir)
	if err != nil {
		return err
	}
	args, err := pathArgs(root, paths)
	if err != nil {
		return err
	}
	_, err = run(ctx, root, append([]string{"add", "--all"}, args...)...)
	return err
}

// Unstage takes paths out of the next commit. The files themselves are
// not touched.
func Unstage(ctx context.Context, dir string, paths ...string) error {
	root, err := Root(ctx, dir)
	if err != nil {
		return err
	}
	args, err := pathArgs(root, paths)
	if err != nil {
		return err
	}
	if _, err = run(ctx, root, append([]string{"restore", "--staged"}, args...)...); err != nil {
		// A repository with no commit yet has nothing to restore from.
		_, err = run(ctx, root, append([]string{"rm", "--cached", "-r", "-q"}, args...)...)
	}
	return err
}

// Commit records the staged changes with message and returns the new
// commit's short hash. It runs the repository's hooks and never amends.
func Commit(ctx context.Context, dir, message string) (string, error) {
	if strings.TrimSpace(message) == "" {
		return "", errors.New("git: the commit message is empty")
	}
	root, err := Root(ctx, dir)
	if err != nil {
		return "", err
	}
	// --message=value keeps a message that starts with a dash from being
	// read as an option.
	if _, err := run(ctx, root, "commit", "--quiet", "--message="+message); err != nil {
		return "", err
	}
	out, err := run(ctx, root, "rev-parse", "--short", "HEAD")
	return strings.TrimSpace(out), err
}
