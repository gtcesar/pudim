package git

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// Branch is a local branch.
type Branch struct {
	Name     string `json:"name"`
	Current  bool   `json:"current"`
	Upstream string `json:"upstream,omitempty"`
}

// ErrBadRef means a branch name or commit id is not acceptable.
var ErrBadRef = errors.New("git: invalid name")

// Branches lists the local branches, the current one first and the rest
// by name.
func Branches(ctx context.Context, dir string) ([]Branch, error) {
	root, err := Root(ctx, dir)
	if err != nil {
		return nil, err
	}
	out, err := run(ctx, root, "for-each-ref", "--sort=refname",
		"--format=%(HEAD)%09%(refname:short)%09%(upstream:short)", "refs/heads")
	if err != nil {
		return nil, err
	}
	var branches []Branch
	for _, line := range strings.Split(out, "\n") {
		parts := strings.SplitN(line, "\t", 3)
		if len(parts) != 3 || parts[1] == "" {
			continue
		}
		b := Branch{Name: parts[1], Current: parts[0] == "*", Upstream: parts[2]}
		if b.Current {
			branches = append([]Branch{b}, branches...)
		} else {
			branches = append(branches, b)
		}
	}
	return branches, nil
}

// checkBranch asks Git whether name is a valid branch name. Names starting
// with "-" are refused outright so they can never be read as options.
func checkBranch(ctx context.Context, root, name string) error {
	if name == "" || strings.HasPrefix(name, "-") || strings.ContainsAny(name, "\x00\n") {
		return fmt.Errorf("%w: %q", ErrBadRef, name)
	}
	if _, err := run(ctx, root, "check-ref-format", "--branch", name); err != nil {
		return fmt.Errorf("%w: %q", ErrBadRef, name)
	}
	return nil
}

// Switch checks out an existing local branch. It never forces: if
// uncommitted changes would be overwritten Git refuses, and that refusal
// is the error returned. Changes that do not conflict come along.
func Switch(ctx context.Context, dir, name string) error {
	root, err := Root(ctx, dir)
	if err != nil {
		return err
	}
	if err := checkBranch(ctx, root, name); err != nil {
		return err
	}
	// The full ref: a bare name could also match a tag or a remote branch.
	if _, err := run(ctx, root, "show-ref", "--verify", "--quiet", "refs/heads/"+name); err != nil {
		return fmt.Errorf("git: there is no local branch called %q", name)
	}
	_, err = run(ctx, root, "switch", "--no-guess", name)
	return err
}

// CreateBranch creates a branch at the current commit and switches to it.
// Uncommitted changes come along untouched.
func CreateBranch(ctx context.Context, dir, name string) error {
	root, err := Root(ctx, dir)
	if err != nil {
		return err
	}
	if err := checkBranch(ctx, root, name); err != nil {
		return err
	}
	_, err = run(ctx, root, "switch", "--create", name)
	return err
}

// Commit is one entry of the history.
type CommitInfo struct {
	Hash    string `json:"hash"`
	Short   string `json:"short"`
	Author  string `json:"author"`
	Date    string `json:"date"` // ISO 8601, the author's
	Subject string `json:"subject"`
}

// MaxLog bounds how many commits Log returns.
const MaxLog = 500

// Log returns the most recent commits reachable from HEAD, newest first.
// n defaults to 50. With path, only commits that touched that file. A
// repository without commits has an empty history, not an error.
func Log(ctx context.Context, dir string, n int, path string) ([]CommitInfo, error) {
	root, err := Root(ctx, dir)
	if err != nil {
		return nil, err
	}
	if n <= 0 {
		n = 50
	}
	n = min(n, MaxLog)
	if _, err := run(ctx, root, "rev-parse", "--verify", "--quiet", "HEAD"); err != nil {
		return nil, nil
	}
	args := []string{"log", fmt.Sprintf("--max-count=%d", n), "--format=" + logFormat}
	if path != "" {
		rel, err := inside(root, path)
		if err != nil {
			return nil, err
		}
		args = append(args, "--", ":(literal)"+rel)
	}
	out, err := run(ctx, root, args...)
	if err != nil {
		return nil, err
	}
	return parseLog(out), nil
}

// logFormat separates fields with %x1f, which cannot appear in a subject
// line by accident.
const logFormat = "%H%x1f%h%x1f%an%x1f%aI%x1f%s"

func parseLog(out string) []CommitInfo {
	var commits []CommitInfo
	for _, line := range strings.Split(out, "\n") {
		f := strings.SplitN(line, "\x1f", 5)
		if len(f) == 5 {
			commits = append(commits, CommitInfo{f[0], f[1], f[2], f[3], f[4]})
		}
	}
	return commits
}

var commitID = regexp.MustCompile(`^[0-9a-fA-F]{4,64}$`)

// Show returns a commit's message and its changes as a diff, bounded like
// Diff. hash must be a commit id, full or abbreviated: names such as
// branches are not accepted, so the argument can only ever name a commit.
func Show(ctx context.Context, dir, hash string) (string, error) {
	root, err := Root(ctx, dir)
	if err != nil {
		return "", err
	}
	if !commitID.MatchString(hash) {
		return "", fmt.Errorf("%w: %q is not a commit id", ErrBadRef, hash)
	}
	out, err := run(ctx, root, "show", "--no-color", "--no-ext-diff", "--stat", "--patch", "--format=fuller", hash+"^{commit}")
	if err != nil {
		return "", err
	}
	if len(out) > maxDiff {
		out = out[:maxDiff] + "\n… diff truncated\n"
	}
	return out, nil
}

// Discard throws away the unstaged changes to tracked files, putting back
// what the index has. Staged changes stay staged. This cannot be undone:
// callers must have asked the user first.
//
// Untracked files are refused rather than deleted: Git has no copy of
// them, and deleting a file is the file tree's business, which can use
// the trash.
func Discard(ctx context.Context, dir string, paths ...string) error {
	root, err := Root(ctx, dir)
	if err != nil {
		return err
	}
	args, err := pathArgs(root, paths)
	if err != nil {
		return err
	}
	for _, spec := range args[1:] {
		rel := strings.TrimPrefix(spec, ":(literal)")
		if !tracked(ctx, root, rel) {
			return fmt.Errorf("git: %s is not tracked, so there is nothing to restore it from", rel)
		}
	}
	_, err = run(ctx, root, append([]string{"restore", "--worktree"}, args...)...)
	return err
}
