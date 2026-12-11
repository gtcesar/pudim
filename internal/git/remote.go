package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"

	"github.com/gtcesar/pudim/internal/process"
)

// Errors of the operations that talk to a remote.
var (
	ErrNoRemote   = errors.New("git: this repository has no remote")
	ErrNoUpstream = errors.New("git: this branch does not track a remote branch yet; push it first")
	ErrDetached   = errors.New("git: not on a branch (detached HEAD)")
	// ErrDiverged means the branch and its upstream each have commits the
	// other lacks. Pull only fast-forwards, so this needs a merge or a
	// rebase, which Pudim leaves to the user.
	ErrDiverged = errors.New("git: the branch and its remote have diverged; merge or rebase in a terminal")
	// ErrRejected means the remote has commits this branch lacks.
	ErrRejected = errors.New("git: the remote has changes you do not have; pull first")
)

// credentials matches the user part of a URL, where tokens hide.
var credentials = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://)[^/@\s]+@`)

// Redact removes credentials from URLs in text. Everything a remote
// operation returns or reports goes through it.
func Redact(text string) string { return credentials.ReplaceAllString(text, "${1}***@") }

// remoteRun runs a git command that talks to a remote and returns
// everything it printed, redacted. Git cannot ask for a password here
// (see withEnv) and neither can ssh: with nobody to answer, a prompt
// would hang until the timeout. Credential helpers and ssh agents work.
func remoteRun(ctx context.Context, root string, args ...string) (string, error) {
	spec := withEnv(process.Spec{Name: "git", Args: args, Dir: root})
	// Left alone when the user chose their own ssh command.
	custom, _ := run(ctx, root, "config", "--get", "core.sshCommand")
	if os.Getenv("GIT_SSH_COMMAND") == "" && os.Getenv("GIT_SSH") == "" && strings.TrimSpace(custom) == "" {
		spec.Env = append(spec.Env, "GIT_SSH_COMMAND=ssh -o BatchMode=yes")
	}
	var text strings.Builder
	res, err := process.Run(ctx, spec, func(l process.Line) {
		text.WriteString(l.Text)
		text.WriteByte('\n')
	})
	out := strings.TrimSpace(Redact(text.String()))
	if err != nil {
		return out, err
	}
	if res.ExitCode != 0 {
		if out == "" {
			out = fmt.Sprintf("git %s: exit status %d", args[0], res.ExitCode)
		}
		return out, errors.New(out)
	}
	return out, nil
}

// Remote is a configured remote. URL has any credentials removed.
type Remote struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

// Remotes lists the repository's remotes.
func Remotes(ctx context.Context, dir string) ([]Remote, error) {
	root, err := Root(ctx, dir)
	if err != nil {
		return nil, err
	}
	out, err := run(ctx, root, "remote")
	if err != nil {
		return nil, err
	}
	remotes := []Remote{}
	for _, name := range strings.Fields(out) {
		url, _ := run(ctx, root, "remote", "get-url", name)
		remotes = append(remotes, Remote{Name: name, URL: Redact(strings.TrimSpace(url))})
	}
	return remotes, nil
}

// Fetch downloads what every remote has. It changes no file and no local
// branch, only what Git knows about the remotes.
func Fetch(ctx context.Context, dir string) (string, error) {
	root, err := Root(ctx, dir)
	if err != nil {
		return "", err
	}
	if remotes, err := Remotes(ctx, root); err != nil {
		return "", err
	} else if len(remotes) == 0 {
		return "", ErrNoRemote
	}
	return remoteRun(ctx, root, "fetch", "--all")
}

// Pull brings the branch up to its upstream, by fast-forward only: it
// never creates a merge commit and never rewrites commits. Git refuses,
// and that is the error, if uncommitted changes would be overwritten.
func Pull(ctx context.Context, dir string) (string, error) {
	root, err := Root(ctx, dir)
	if err != nil {
		return "", err
	}
	st, err := GetStatus(ctx, root)
	if err != nil {
		return "", err
	}
	switch {
	case st.Branch == "":
		return "", ErrDetached
	case st.Upstream == "":
		return "", ErrNoUpstream
	}
	out, err := remoteRun(ctx, root, "pull", "--ff-only")
	if err != nil && (strings.Contains(out, "Not possible to fast-forward") || strings.Contains(out, "Diverging branches")) {
		return out, ErrDiverged
	}
	return out, err
}

// PushPlan says what Push would do, for the person to confirm.
type PushPlan struct {
	Branch string `json:"branch"`
	Remote string `json:"remote"`
	// Target is the branch on the remote.
	Target string `json:"target"`
	// URL is where the remote points, without credentials.
	URL string `json:"url"`
	// SetUpstream is true for a first push: the branch will start
	// tracking Remote/Target.
	SetUpstream bool `json:"setUpstream"`
	// Commits are the ones the remote does not have, newest first, at
	// most pushPreview of them; Count is how many there are in all.
	Commits []CommitInfo `json:"commits"`
	Count   int          `json:"count"`
}

const pushPreview = 20

// PlanPush works out where the current branch would be pushed and what
// would go. It does not contact the remote: the commits are counted
// against what the last fetch saw.
func PlanPush(ctx context.Context, dir string) (PushPlan, error) {
	root, err := Root(ctx, dir)
	if err != nil {
		return PushPlan{}, err
	}
	st, err := GetStatus(ctx, root)
	if err != nil {
		return PushPlan{}, err
	}
	if st.Branch == "" {
		return PushPlan{}, ErrDetached
	}
	plan := PushPlan{Branch: st.Branch, Target: st.Branch}
	config := func(key string) string {
		out, _ := run(ctx, root, "config", "--get", "branch."+st.Branch+"."+key)
		return strings.TrimSpace(out)
	}
	if remote, merge := config("remote"), config("merge"); st.Upstream != "" && remote != "" && remote != "." && strings.HasPrefix(merge, "refs/heads/") {
		plan.Remote, plan.Target = remote, strings.TrimPrefix(merge, "refs/heads/")
	} else {
		remotes, err := Remotes(ctx, root)
		if err != nil {
			return PushPlan{}, err
		}
		switch {
		case len(remotes) == 0:
			return PushPlan{}, ErrNoRemote
		case len(remotes) == 1:
			plan.Remote = remotes[0].Name
		default:
			for _, r := range remotes {
				if r.Name == "origin" {
					plan.Remote = "origin"
				}
			}
			if plan.Remote == "" {
				return PushPlan{}, errors.New("git: several remotes and none is called origin; push once from a terminal to choose")
			}
		}
		plan.SetUpstream = true
	}
	url, _ := run(ctx, root, "remote", "get-url", "--push", plan.Remote)
	plan.URL = Redact(strings.TrimSpace(url))

	// Against the remote branch as last fetched; if the remote has no
	// such branch yet, against everything any remote branch has.
	rng := "refs/remotes/" + plan.Remote + "/" + plan.Target + "..HEAD"
	args := []string{rng}
	if _, err := run(ctx, root, "show-ref", "--verify", "--quiet", "refs/remotes/"+plan.Remote+"/"+plan.Target); err != nil {
		args = []string{"HEAD", "--not", "--remotes=" + plan.Remote}
	}
	if out, err := run(ctx, root, append([]string{"rev-list", "--count"}, args...)...); err == nil {
		fmt.Sscan(strings.TrimSpace(out), &plan.Count)
	}
	out, err := run(ctx, root, append([]string{"log", "-n", fmt.Sprint(pushPreview), "--format=" + logFormat}, args...)...)
	if err == nil {
		plan.Commits = parseLog(out)
	}
	if plan.Commits == nil {
		plan.Commits = []CommitInfo{}
	}
	return plan, nil
}

// Push sends the current branch to its upstream, or on a first push to
// the remote PlanPush names, and makes it track that. It never forces:
// if the remote has commits this branch lacks the push is refused.
func Push(ctx context.Context, dir string) (string, error) {
	root, err := Root(ctx, dir)
	if err != nil {
		return "", err
	}
	plan, err := PlanPush(ctx, root)
	if err != nil {
		return "", err
	}
	args := []string{"push"}
	if plan.SetUpstream {
		args = append(args, "--set-upstream")
	}
	// Full refs on both sides: a bare name could also match a tag.
	args = append(args, plan.Remote, "refs/heads/"+plan.Branch+":refs/heads/"+plan.Target)
	out, err := remoteRun(ctx, root, args...)
	if err != nil && (strings.Contains(out, "[rejected]") || strings.Contains(out, "non-fast-forward") || strings.Contains(out, "fetch first")) {
		return out, ErrRejected
	}
	return out, err
}
