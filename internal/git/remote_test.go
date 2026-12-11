package git

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// withRemote gives the test repository a bare remote called origin, in a
// folder of its own, and returns the remote's path.
func withRemote(t *testing.T, root string) string {
	t.Helper()
	ctx := t.Context()
	bare, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := run(ctx, bare, "init", "-q", "--bare", "-b", "main"); err != nil {
		t.Fatal(err)
	}
	if _, err := run(ctx, root, "remote", "add", "origin", bare); err != nil {
		t.Fatal(err)
	}
	return bare
}

// clone makes a second working copy of the remote, for the "someone else
// pushed" half of a test.
func clone(t *testing.T, bare string) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := run(t.Context(), dir, "clone", "-q", bare, "."); err != nil {
		t.Fatal(err)
	}
	return dir
}

func commitFile(t *testing.T, root, name, body, message string) {
	t.Helper()
	put(t, root, name, body)
	if err := Stage(t.Context(), root, name); err != nil {
		t.Fatal(err)
	}
	if _, err := Commit(t.Context(), root, message); err != nil {
		t.Fatal(err)
	}
}

func TestRedact(t *testing.T) {
	for in, want := range map[string]string{
		"https://user:ghp_secret@github.com/a/b.git":      "https://***@github.com/a/b.git",
		"To https://x-token:abc@host/r\n ! [rejected]":    "To https://***@host/r\n ! [rejected]",
		"git@github.com:a/b.git":                          "git@github.com:a/b.git",
		"https://github.com/a/b.git":                      "https://github.com/a/b.git",
		"ssh://deploy:pw@host:22/r and http://k@h/x done": "ssh://***@host:22/r and http://***@h/x done",
	} {
		if got := Redact(in); got != want {
			t.Errorf("Redact(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestWithoutARemote(t *testing.T) {
	root, ctx := repo(t)
	if _, err := Fetch(ctx, root); !errors.Is(err, ErrNoRemote) {
		t.Errorf("fetch: %v", err)
	}
	if _, err := Push(ctx, root); !errors.Is(err, ErrNoRemote) {
		t.Errorf("push: %v", err)
	}
	if _, err := Pull(ctx, root); !errors.Is(err, ErrNoUpstream) {
		t.Errorf("pull: %v", err)
	}
	if remotes, err := Remotes(ctx, root); err != nil || len(remotes) != 0 {
		t.Errorf("remotes: %v %v", remotes, err)
	}
	if _, err := Fetch(ctx, t.TempDir()); !errors.Is(err, ErrNotRepo) {
		t.Errorf("outside a repository: %v", err)
	}
}

func TestFirstPushSetsUpstreamThenPushAndPull(t *testing.T) {
	root, ctx := repo(t)
	bare := withRemote(t, root)

	plan, err := PlanPush(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if !plan.SetUpstream || plan.Remote != "origin" || plan.Branch != "main" || plan.Target != "main" || plan.Count != 1 || len(plan.Commits) != 1 || plan.URL != bare {
		t.Fatalf("first plan: %+v", plan)
	}
	if _, err := Push(ctx, root); err != nil {
		t.Fatal(err)
	}
	st, _ := GetStatus(ctx, root)
	if st.Upstream != "origin/main" || st.Ahead != 0 || st.Behind != 0 {
		t.Fatalf("after the first push: %+v", st)
	}

	// A second commit: one ahead, and the plan no longer sets upstream.
	commitFile(t, root, "a.txt", "two\n", "second")
	plan, _ = PlanPush(ctx, root)
	if plan.SetUpstream || plan.Count != 1 || plan.Commits[0].Subject != "second" {
		t.Errorf("second plan: %+v", plan)
	}
	if st, _ = GetStatus(ctx, root); st.Ahead != 1 {
		t.Errorf("ahead: %+v", st)
	}
	if _, err := Push(ctx, root); err != nil {
		t.Fatal(err)
	}

	// Someone else pushes; fetch shows it, pull brings it.
	other := clone(t, bare)
	commitFile(t, other, "c.txt", "sea\n", "theirs")
	if _, err := run(ctx, other, "push", "-q", "origin", "main"); err != nil {
		t.Fatal(err)
	}
	if st, _ = GetStatus(ctx, root); st.Behind != 0 {
		t.Errorf("before fetching nothing is known: %+v", st)
	}
	if _, err := Fetch(ctx, root); err != nil {
		t.Fatal(err)
	}
	if st, _ = GetStatus(ctx, root); st.Behind != 1 || st.Ahead != 0 {
		t.Errorf("after fetch: %+v", st)
	}
	if _, err := os.Stat(filepath.Join(root, "c.txt")); err == nil {
		t.Error("fetch must not change files")
	}
	if _, err := Pull(ctx, root); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(root, "c.txt")); string(data) != "sea\n" {
		t.Errorf("pull did not bring the file: %q", data)
	}
	if st, _ = GetStatus(ctx, root); st.Behind != 0 {
		t.Errorf("after pull: %+v", st)
	}
}

func TestPushIsRefusedWhenBehindAndPullWhenDiverged(t *testing.T) {
	root, ctx := repo(t)
	bare := withRemote(t, root)
	if _, err := Push(ctx, root); err != nil {
		t.Fatal(err)
	}
	other := clone(t, bare)
	commitFile(t, other, "c.txt", "sea\n", "theirs")
	if _, err := run(ctx, other, "push", "-q", "origin", "main"); err != nil {
		t.Fatal(err)
	}
	commitFile(t, root, "a.txt", "mine\n", "mine")
	before, _ := run(ctx, bare, "rev-parse", "refs/heads/main")

	if _, err := Push(ctx, root); !errors.Is(err, ErrRejected) {
		t.Errorf("push over someone's commit: %v", err)
	}
	if after, _ := run(ctx, bare, "rev-parse", "refs/heads/main"); after != before {
		t.Error("the remote changed: the push was forced")
	}
	head, _ := run(ctx, root, "rev-parse", "HEAD")
	if _, err := Pull(ctx, root); !errors.Is(err, ErrDiverged) {
		t.Errorf("pull on diverged history: %v", err)
	}
	if now, _ := run(ctx, root, "rev-parse", "HEAD"); now != head {
		t.Error("a refused pull moved the branch")
	}
	if st, _ := GetStatus(ctx, root); len(st.Files) != 0 {
		t.Errorf("a refused pull left the tree changed: %+v", st.Files)
	}
}

func TestPullKeepsUncommittedWorkOrRefuses(t *testing.T) {
	root, ctx := repo(t)
	bare := withRemote(t, root)
	if _, err := Push(ctx, root); err != nil {
		t.Fatal(err)
	}
	other := clone(t, bare)
	commitFile(t, other, "a.txt", "theirs\n", "theirs")
	if _, err := run(ctx, other, "push", "-q", "origin", "main"); err != nil {
		t.Fatal(err)
	}
	// The same file has an uncommitted edit here: Git must refuse.
	put(t, root, "a.txt", "my unsaved work\n")
	if _, err := Pull(ctx, root); err == nil {
		t.Error("pull overwrote an uncommitted change")
	}
	if data, _ := os.ReadFile(filepath.Join(root, "a.txt")); string(data) != "my unsaved work\n" {
		t.Errorf("the uncommitted change is gone: %q", data)
	}
}

func TestRemoteURLIsRedactedEverywhere(t *testing.T) {
	root, ctx := repo(t)
	// Nothing listens here: the push fails, which is the point.
	url := "http://user:s3cret-token@127.0.0.1:1/repo.git"
	if _, err := run(ctx, root, "remote", "add", "origin", url); err != nil {
		t.Fatal(err)
	}
	remotes, _ := Remotes(ctx, root)
	plan, _ := PlanPush(ctx, root)
	out, err := Push(ctx, root)
	if err == nil {
		t.Fatal("a push to nowhere succeeded")
	}
	_, fetchErr := Fetch(ctx, root)
	for what, text := range map[string]string{
		"remotes": remotes[0].URL, "plan": plan.URL, "push output": out, "push error": err.Error(), "fetch error": fetchErr.Error(),
	} {
		if strings.Contains(text, "s3cret") {
			t.Errorf("%s shows the credential: %q", what, text)
		}
	}
}

func TestDetachedHeadCannotPushOrPull(t *testing.T) {
	root, ctx := repo(t)
	withRemote(t, root)
	if _, err := run(ctx, root, "switch", "-q", "--detach"); err != nil {
		t.Fatal(err)
	}
	if _, err := Push(ctx, root); !errors.Is(err, ErrDetached) {
		t.Errorf("push: %v", err)
	}
	if _, err := Pull(ctx, root); !errors.Is(err, ErrDetached) {
		t.Errorf("pull: %v", err)
	}
}
