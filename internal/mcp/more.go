package mcp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/gtcesar/pudim/internal/database"
	"github.com/gtcesar/pudim/internal/format"
	"github.com/gtcesar/pudim/internal/git"
	"github.com/gtcesar/pudim/internal/lsp"
	"github.com/gtcesar/pudim/internal/modules"
	"github.com/gtcesar/pudim/internal/permissions"
	"github.com/gtcesar/pudim/internal/search"
	"github.com/gtcesar/pudim/internal/toolchain"
	"github.com/gtcesar/pudim/internal/watch"
	"github.com/gtcesar/pudim/internal/workspace"
)

// registerMore adds the tools that make every module of the IDE
// reachable: what the window and the command line can do with the
// editor, Git, the modules and the databases, an agent can ask for too.
// What changes the project sits in two classes of its own, both asked
// about by default: "edit" writes source files, "git" changes the local
// repository. What stays out, on purpose: anything that reaches a Git
// remote, throwing work away, a shell, and everything that would show
// or take a credential.
func (s *Server) registerMore(readOnly func(string) *sdk.ToolAnnotations) {
	register(s, &sdk.Tool{
		Name: "go_definition",
		Description: "Where the Go symbol at a place in a file is declared, resolved by gopls. Declarations " +
			"outside the workspace (the standard library, dependencies) are counted, not listed.",
		Annotations: readOnly("Go to definition"),
	}, permissions.Read, func(in placeInput) request {
		return request{Summary: "find where a symbol is declared",
			Params: map[string]any{"path": in.Path, "line": in.Line, "column": in.Column}}
	}, func(ctx context.Context, in placeInput) (outcome[*referencesOutput], error) {
		return s.goPlaces(ctx, in, lsp.FindDefinition)
	})

	register(s, &sdk.Tool{
		Name: "go_hover",
		Description: "What gopls says about the Go symbol at a place in a file: its declaration and its " +
			"documentation, as plain text. Works for the standard library and dependencies too.",
		Annotations: readOnly("Describe a symbol"),
	}, permissions.Read, func(in placeInput) request {
		return request{Summary: "read the documentation of a symbol",
			Params: map[string]any{"path": in.Path, "line": in.Line, "column": in.Column}}
	}, s.goHover)

	register(s, &sdk.Tool{
		Name: "go_actions",
		Description: "The fixes and rewrites gopls offers at a place in a Go file (add a missing import, " +
			"fill a struct, extract a function...), by title. Lists only; go_action_apply applies one.",
		Annotations: readOnly("List fixes and rewrites"),
	}, permissions.Read, func(in placeInput) request {
		return request{Summary: "list the fixes offered at a place",
			Params: map[string]any{"path": in.Path, "line": in.Line, "column": in.Column}}
	}, s.goActions)

	register(s, &sdk.Tool{
		Name: "go_action_apply",
		Description: "Apply one of the fixes or rewrites go_actions lists, by its exact title. Rewrites " +
			"source files inside the workspace. Needs the 'edit' permission.",
		Annotations: &sdk.ToolAnnotations{Title: "Apply a fix or rewrite"},
	}, permissions.Edit, func(in actionApplyInput) request {
		return request{Summary: fmt.Sprintf("apply %q at %s:%d", in.Title, in.Path, in.Line),
			Params: map[string]any{"path": in.Path, "line": in.Line, "column": in.Column, "title": in.Title}}
	}, s.goActionApply)

	register(s, &sdk.Tool{
		Name: "go_rename",
		Description: "Rename the Go symbol at a place in a file everywhere it is used, through gopls. " +
			"With dryRun, only lists the files it would change. Refuses to touch files outside the " +
			"workspace. Needs the 'edit' permission.",
		Annotations: &sdk.ToolAnnotations{Title: "Rename a symbol"},
	}, permissions.Edit, func(in renameInput) request {
		what := "rename"
		if in.DryRun {
			what = "plan the rename of"
		}
		return request{Summary: fmt.Sprintf("%s the symbol at %s:%d to %q", what, in.Path, in.Line, in.NewName),
			Params: map[string]any{"path": in.Path, "line": in.Line, "column": in.Column, "newName": in.NewName, "dryRun": in.DryRun}}
	}, s.goRename)

	register(s, &sdk.Tool{
		Name: "text_replace",
		Description: "Replace every match of a text or regular expression in the project's text files, " +
			"as search_text finds them. With regexp, the replacement may use $1. With dryRun, only counts " +
			"what would change. Needs the 'edit' permission.",
		Annotations: &sdk.ToolAnnotations{Title: "Replace in files"},
	}, permissions.Edit, func(in replaceInput) request {
		what := "replace"
		if in.DryRun {
			what = "count the replacements of"
		}
		// The query is not recorded, as search_text does not record it.
		return request{Summary: fmt.Sprintf("%s a text across the project's files", what),
			Params: map[string]any{"regexp": in.Regexp, "caseSensitive": in.CaseSensitive, "dryRun": in.DryRun}}
	}, s.textReplace)

	register(s, &sdk.Tool{
		Name: "file_format",
		Description: "Lay a file out the way its language's tool does and write it: a Go file as gofmt, a JSON " +
			"file indented with two spaces. changed says whether anything was written. A file that does not " +
			"parse is an error and is left as it is. Other kinds of file are refused here: the project's " +
			"Prettier is a program of the project, and this tool runs none. Needs the 'edit' permission.",
		Annotations: &sdk.ToolAnnotations{Title: "Format a file"},
	}, permissions.Edit, func(in formatInput) request {
		return request{Summary: "format " + in.Path, Params: map[string]any{"path": in.Path}}
	}, s.fileFormat)

	register(s, &sdk.Tool{
		Name: "files_changed",
		Description: "The files of the project that somebody else created, wrote or removed since you last asked: " +
			"the user in the editor, git, another agent. Pass the cursor the previous call returned; the first " +
			"call, without one, returns what changed since this server started. Call it before writing a file " +
			"you read a while ago. A change you made yourself is listed too. kind is created, written, removed, " +
			"or repository for a commit, a stage or a checkout. Hidden files and the folders vendor and " +
			"node_modules are not watched.",
		Annotations: readOnly("List files changed on disk"),
	}, permissions.Read, func(changedInput) request {
		return request{Summary: "list the files that changed on disk"}
	}, s.filesChanged)

	register(s, &sdk.Tool{
		Name:        "git_branches",
		Description: "The local branches of the repository, the current one first, each with its upstream.",
		Annotations: readOnly("List branches"),
	}, permissions.Read, func(struct{}) request {
		return request{Summary: "list the branches"}
	}, func(ctx context.Context, _ struct{}) (outcome[*branchesOutput], error) {
		branches, err := git.Branches(ctx, s.root)
		if err != nil {
			return outcome[*branchesOutput]{}, err
		}
		if branches == nil {
			branches = []git.Branch{}
		}
		return outcome[*branchesOutput]{Result: &branchesOutput{Branches: branches}}, nil
	})

	register(s, &sdk.Tool{
		Name: "git_show",
		Description: "A commit's message and its changes as a diff. commit is a commit id, full or " +
			"abbreviated, from git_log; names such as branches are not accepted.",
		Annotations: readOnly("Show a commit"),
	}, permissions.Read, func(in showInput) request {
		return request{Summary: "read commit " + in.Commit, Params: map[string]any{"commit": in.Commit}}
	}, func(ctx context.Context, in showInput) (outcome[*showOutput], error) {
		text, err := git.Show(ctx, s.root, in.Commit)
		if err != nil {
			return outcome[*showOutput]{}, err
		}
		return outcome[*showOutput]{Result: &showOutput{Text: text}}, nil
	})

	register(s, &sdk.Tool{
		Name: "git_stage",
		Description: "Stage files for the next commit, or with unstage take them out of it. Paths are " +
			"relative to the workspace root. Needs the 'git' permission.",
		Annotations: &sdk.ToolAnnotations{Title: "Stage or unstage files", IdempotentHint: true},
	}, permissions.Git, func(in stageInput) request {
		what := "stage"
		if in.Unstage {
			what = "unstage"
		}
		return request{Summary: fmt.Sprintf("%s %s", what, strings.Join(in.Paths, ", ")),
			Params: map[string]any{"paths": in.Paths, "unstage": in.Unstage}}
	}, s.gitStage)

	register(s, &sdk.Tool{
		Name: "git_commit",
		Description: "Commit what is staged, with a message. Local only: nothing is pushed, and no tool " +
			"here pushes. Needs the 'git' permission.",
		Annotations: &sdk.ToolAnnotations{Title: "Commit"},
	}, permissions.Git, func(in commitInput) request {
		first, _, _ := strings.Cut(strings.TrimSpace(in.Message), "\n")
		return request{Summary: fmt.Sprintf("commit the staged changes as %q", first), Params: map[string]any{"subject": first}}
	}, func(ctx context.Context, in commitInput) (outcome[*commitOutput], error) {
		if strings.TrimSpace(in.Message) == "" {
			return outcome[*commitOutput]{}, errors.New("the commit needs a message")
		}
		hash, err := git.Commit(ctx, s.root, in.Message)
		if err != nil {
			return outcome[*commitOutput]{}, err
		}
		return outcome[*commitOutput]{Result: &commitOutput{Commit: hash}}, nil
	})

	register(s, &sdk.Tool{
		Name: "git_switch",
		Description: "Check out a local branch, or with create make a new one at the current commit and " +
			"switch to it. Never forces: if uncommitted changes would be overwritten it is refused. " +
			"Needs the 'git' permission.",
		Annotations: &sdk.ToolAnnotations{Title: "Switch or create a branch"},
	}, permissions.Git, func(in switchInput) request {
		what := "switch to branch"
		if in.Create {
			what = "create branch"
		}
		return request{Summary: fmt.Sprintf("%s %q", what, in.Branch), Params: map[string]any{"branch": in.Branch, "create": in.Create}}
	}, func(ctx context.Context, in switchInput) (outcome[*statusOnly], error) {
		do := git.Switch
		if in.Create {
			do = git.CreateBranch
		}
		if err := do(ctx, s.root, in.Branch); err != nil {
			return outcome[*statusOnly]{}, err
		}
		return outcome[*statusOnly]{Result: &statusOnly{Done: "now on " + in.Branch}}, nil
	})

	register(s, &sdk.Tool{
		Name: "git_merge",
		Description: "Merge a local branch into the current one, or act on a merge that stopped: action " +
			"\"continue\" commits it once no file is in conflict, \"abort\" gives it up and puts the files " +
			"back. A merge that meets conflicts stops and lists the files; it is not an error. " +
			"Needs the 'git' permission.",
		Annotations: &sdk.ToolAnnotations{Title: "Merge a branch"},
	}, permissions.Git, func(in mergeInput) request {
		summary := fmt.Sprintf("merge branch %q into the current one", in.Branch)
		switch in.Action {
		case "continue":
			summary = "commit the merge in progress"
		case "abort":
			summary = "abort the merge in progress"
		}
		return request{Summary: summary, Params: map[string]any{"branch": in.Branch, "action": in.Action}}
	}, s.gitMerge)

	register(s, &sdk.Tool{
		Name: "git_resolve",
		Description: "Resolve conflicts a merge left in a file by keeping one side: \"ours\" (the current " +
			"branch), \"theirs\" (the one merged in) or \"both\". conflict is the number of one conflict as " +
			"git_conflicts lists them, from 1; without it, every conflict of the file. The file is staged " +
			"when none is left. To write a resolution that is neither side, edit the file and use git_stage. " +
			"Needs the 'git' permission.",
		Annotations: &sdk.ToolAnnotations{Title: "Resolve conflicts"},
	}, permissions.Git, func(in resolveInput) request {
		return request{Summary: fmt.Sprintf("resolve conflicts of %s keeping %s", in.Path, in.Side),
			Params: map[string]any{"path": in.Path, "side": in.Side, "conflict": in.Conflict}}
	}, s.gitResolve)

	register(s, &sdk.Tool{
		Name: "module_updates",
		Description: "The project's dependencies that have a newer version, asking the module proxy. " +
			"Reads only; module_get changes a version.",
		Annotations: readOnly("List available updates"),
	}, permissions.Read, func(in dirInput) request {
		return request{Summary: "look for newer versions of the dependencies", Params: map[string]any{"dir": in.Dir}}
	}, func(ctx context.Context, in dirInput) (outcome[*updatesOutput], error) {
		dir, err := s.resolve(in.Dir)
		if err != nil {
			return outcome[*updatesOutput]{}, err
		}
		ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
		defer cancel()
		mods, err := modules.Updates(ctx, dir)
		if err != nil {
			return outcome[*updatesOutput]{}, err
		}
		if mods == nil {
			mods = []modules.Module{}
		}
		return outcome[*updatesOutput]{Result: &updatesOutput{Modules: mods}}, nil
	})

	register(s, &sdk.Tool{
		Name: "go_tool_install",
		Description: "Install or update one of the Go tools the IDE uses (gopls, dlv, govulncheck) with " +
			"go install, into the user's Go bin directory. Downloads code. Needs the 'dependencies' permission.",
		Annotations: &sdk.ToolAnnotations{Title: "Install a Go tool"},
	}, permissions.Dependencies, func(in toolInstallInput) request {
		return request{Summary: "install the Go tool " + in.Name, Params: map[string]any{"name": in.Name, "version": in.Version}}
	}, s.goToolInstall)

	register(s, &sdk.Tool{
		Name: "db_ddl",
		Description: "The CREATE statement of a table or view of a saved connection, as the server gives " +
			"it or as rebuilt from its columns. Needs the 'database' permission.",
		Annotations: readOnly("Read a table's DDL"),
	}, permissions.Database, func(in dbTableInput) request {
		return request{Summary: "read the definition of " + in.Table + " on " + in.Connection,
			Params: map[string]any{"connection": in.Connection, "database": in.Database, "schema": in.Schema, "table": in.Table}}
	}, func(ctx context.Context, in dbTableInput) (outcome[*dbDDLOutput], error) {
		ctx, cancel := context.WithTimeout(ctx, dbTimeout)
		defer cancel()
		se, err := s.dbSession(ctx, in.Connection, true)
		if err != nil {
			return outcome[*dbDDLOutput]{}, err
		}
		sql, err := se.DDL(ctx, database.Ref{Database: in.Database, Schema: in.Schema, Name: in.Table})
		if err != nil {
			return outcome[*dbDDLOutput]{}, err
		}
		return outcome[*dbDDLOutput]{Result: &dbDDLOutput{SQL: sql}}, nil
	})

	register(s, &sdk.Tool{
		Name: "db_count",
		Description: "How many rows of a table meet some conditions, or how many it has. This is the one " +
			"place a count is made: nothing else counts on its own, because on a large table it is slow. " +
			"Needs the 'database' permission.",
		Annotations: readOnly("Count rows"),
	}, permissions.Database, func(in dbCountInput) request {
		return request{Summary: "count rows of " + in.Table + " on " + in.Connection,
			Params: map[string]any{"connection": in.Connection, "database": in.Database, "schema": in.Schema, "table": in.Table}}
	}, func(ctx context.Context, in dbCountInput) (outcome[*dbCountOutput], error) {
		ctx, cancel := context.WithTimeout(ctx, dbTimeout)
		defer cancel()
		se, err := s.dbSession(ctx, in.Connection, true)
		if err != nil {
			return outcome[*dbCountOutput]{}, err
		}
		var filters []database.Filter
		for _, f := range in.Filters {
			filters = append(filters, database.Filter{Column: f.Column, Op: f.Op, Value: f.Value})
		}
		n, err := se.Count(ctx, database.Ref{Database: in.Database, Schema: in.Schema, Name: in.Table}, filters)
		if err != nil {
			return outcome[*dbCountOutput]{}, err
		}
		return outcome[*dbCountOutput]{Result: &dbCountOutput{Rows: n}}, nil
	})
}

type hoverOutput struct {
	Text string `json:"text" jsonschema:"empty when there is nothing to say about that place"`
}

func (s *Server) goFile(path string) (string, error) {
	real, err := s.resolve(path)
	if err != nil {
		return "", err
	}
	if filepath.Ext(real) != ".go" {
		return "", errors.New("path must be a .go file")
	}
	return real, nil
}

func (s *Server) goHover(ctx context.Context, in placeInput) (outcome[*hoverOutput], error) {
	var none outcome[*hoverOutput]
	path, err := s.goFile(in.Path)
	if err != nil {
		return none, err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	text, err := lsp.HoverAt(ctx, s.root, path, in.Line, in.Column)
	if err != nil {
		return none, err
	}
	// A doc comment can be a page long.
	const max = 16000
	if len(text) > max {
		text = strings.ToValidUTF8(text[:max], "") + "\n…"
	}
	return outcome[*hoverOutput]{Result: &hoverOutput{Text: text}}, nil
}

type actionsOutput struct {
	Actions []lsp.CodeAction `json:"actions" jsonschema:"fixes first; title is what go_action_apply takes"`
}

func (s *Server) goActions(ctx context.Context, in placeInput) (outcome[*actionsOutput], error) {
	var none outcome[*actionsOutput]
	path, err := s.goFile(in.Path)
	if err != nil {
		return none, err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	actions, _, err := lsp.PlanActions(ctx, s.root, path, in.Line, in.Column, "")
	if err != nil {
		return none, err
	}
	if actions == nil {
		actions = []lsp.CodeAction{}
	}
	return outcome[*actionsOutput]{Result: &actionsOutput{Actions: actions}}, nil
}

type actionApplyInput struct {
	Path   string `json:"path" jsonschema:"Go file, absolute or relative to the workspace root"`
	Line   int    `json:"line" jsonschema:"1-based line"`
	Column int    `json:"column" jsonschema:"1-based byte column"`
	Title  string `json:"title" jsonschema:"the action's title, exactly as go_actions gave it"`
}

type rewrittenFile struct {
	File  string `json:"file" jsonschema:"relative to the workspace root"`
	Edits int    `json:"edits"`
}

type rewriteOutput struct {
	Files   []rewrittenFile `json:"files"`
	Written bool            `json:"written" jsonschema:"false for a dry run: nothing was changed"`
}

// rewrite writes a plan, or only describes it. Every file of the plan
// is checked against the workspace before the first is written.
func (s *Server) rewrite(plan []lsp.Rewrite, dry bool) (*rewriteOutput, error) {
	out := &rewriteOutput{Files: []rewrittenFile{}}
	for _, r := range plan {
		real, err := s.resolve(r.Path)
		if err != nil {
			return nil, err
		}
		rel, err := filepath.Rel(s.root, real)
		if err != nil {
			return nil, err
		}
		out.Files = append(out.Files, rewrittenFile{File: filepath.ToSlash(rel), Edits: r.Edits})
	}
	if dry {
		return out, nil
	}
	if err := lsp.WriteRewrites(plan); err != nil {
		return nil, err
	}
	out.Written = true
	return out, nil
}

func (s *Server) goActionApply(ctx context.Context, in actionApplyInput) (outcome[*rewriteOutput], error) {
	var none outcome[*rewriteOutput]
	path, err := s.goFile(in.Path)
	if err != nil {
		return none, err
	}
	if in.Title == "" {
		return none, errors.New("title is the action to apply, as go_actions lists it")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	_, plan, err := lsp.PlanActions(ctx, s.root, path, in.Line, in.Column, in.Title)
	if err != nil {
		return none, err
	}
	out, err := s.rewrite(plan, false)
	if err != nil {
		return none, err
	}
	return outcome[*rewriteOutput]{Result: out}, nil
}

type renameInput struct {
	Path    string `json:"path" jsonschema:"Go file, absolute or relative to the workspace root"`
	Line    int    `json:"line" jsonschema:"1-based line of the symbol"`
	Column  int    `json:"column" jsonschema:"1-based byte column of the symbol"`
	NewName string `json:"newName"`
	DryRun  bool   `json:"dryRun,omitempty" jsonschema:"list what would change and change nothing"`
}

func (s *Server) goRename(ctx context.Context, in renameInput) (outcome[*rewriteOutput], error) {
	var none outcome[*rewriteOutput]
	path, err := s.goFile(in.Path)
	if err != nil {
		return none, err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	plan, err := lsp.PlanRename(ctx, s.root, path, in.Line, in.Column, in.NewName)
	if err != nil {
		return none, err
	}
	out, err := s.rewrite(plan, in.DryRun)
	if err != nil {
		return none, err
	}
	return outcome[*rewriteOutput]{Result: out}, nil
}

type replaceInput struct {
	Query         string `json:"query" jsonschema:"what to find: a text, or a Go regular expression with regexp"`
	Replacement   string `json:"replacement" jsonschema:"one line; with regexp it may refer to groups as $1"`
	Regexp        bool   `json:"regexp,omitempty"`
	CaseSensitive bool   `json:"caseSensitive,omitempty"`
	DryRun        bool   `json:"dryRun,omitempty" jsonschema:"count what would change and change nothing"`
}

type formatInput struct {
	Path string `json:"path" jsonschema:"the file, relative to the project"`
}

type formatOutput struct {
	File    string `json:"file"`
	Changed bool   `json:"changed"`
}

func (s *Server) fileFormat(ctx context.Context, in formatInput) (outcome[*formatOutput], error) {
	var none outcome[*formatOutput]
	path, err := s.resolve(in.Path)
	if err != nil {
		return none, err
	}
	// Go and JSON are formatted in this process. Anything else would
	// start the project's Prettier, and no tool of the 'edit' class
	// runs a program.
	if kind := format.Kind(path); kind != "go" && kind != "json" {
		return none, format.ErrUnsupported
	}
	before, err := os.ReadFile(path)
	if err != nil {
		return none, err
	}
	after, err := format.Source(ctx, s.root, path, before)
	if err != nil {
		return none, err
	}
	rel, _ := filepath.Rel(s.root, path)
	out := &formatOutput{File: filepath.ToSlash(rel)}
	if string(after) != string(before) {
		if err := workspace.Apply([]workspace.Change{{Path: path, Old: string(before), New: string(after)}}); err != nil {
			return none, err
		}
		out.Changed = true
	}
	return outcome[*formatOutput]{Result: out}, nil
}

type changedInput struct {
	Cursor int `json:"cursor,omitempty" jsonschema:"the cursor the previous call returned"`
}

type changedFile struct {
	File string `json:"file" jsonschema:"relative to the project; empty for kind repository"`
	Kind string `json:"kind"`
	Dir  bool   `json:"dir,omitempty"`
}

type changedOutput struct {
	Changes []changedFile `json:"changes" jsonschema:"oldest first"`
	Cursor  int           `json:"cursor" jsonschema:"pass it to the next call"`
	Missed  bool          `json:"missed,omitempty" jsonschema:"more changed than is listed: read again any file you rely on"`
	Partial bool          `json:"partial,omitempty" jsonschema:"the project is too large to watch whole: a file not listed may have changed all the same"`
}

func (s *Server) filesChanged(_ context.Context, in changedInput) (outcome[*changedOutput], error) {
	if s.watcher == nil {
		return outcome[*changedOutput]{}, errors.New("the project's files could not be watched on this system")
	}
	changes, next, missed := s.changes.Since(in.Cursor)
	out := &changedOutput{Changes: []changedFile{}, Cursor: next, Missed: missed, Partial: s.watcher.Partial()}
	for _, c := range changes {
		if c.Kind == watch.Repository {
			out.Changes = append(out.Changes, changedFile{Kind: string(c.Kind)})
			continue
		}
		rel, err := filepath.Rel(s.root, c.Path)
		// Hidden files are left out, as a search leaves them out: an
		// .env is not a client's business, by name either.
		if err != nil || strings.HasPrefix(filepath.Base(rel), ".") {
			continue
		}
		out.Changes = append(out.Changes, changedFile{File: filepath.ToSlash(rel), Kind: string(c.Kind), Dir: c.Dir})
	}
	return outcome[*changedOutput]{Result: out}, nil
}

type replaceOutput struct {
	Files     []rewrittenFile `json:"files" jsonschema:"edits is how many occurrences were replaced in the file"`
	Total     int             `json:"total"`
	Written   bool            `json:"written"`
	Truncated bool            `json:"truncated,omitempty" jsonschema:"more files changed than are listed"`
}

func (s *Server) textReplace(ctx context.Context, in replaceInput) (outcome[*replaceOutput], error) {
	var none outcome[*replaceOutput]
	q := search.Query{Text: in.Query, Regexp: in.Regexp, CaseSensitive: in.CaseSensitive}
	changes, err := search.PlanReplace(ctx, s.root, q, in.Replacement, nil)
	if err != nil {
		return none, err
	}
	out := &replaceOutput{Files: []rewrittenFile{}}
	for _, c := range changes {
		// The walk does not follow links, so this holds; checked all
		// the same before anything is written.
		real, err := s.resolve(c.Path)
		if err != nil {
			return none, err
		}
		rel, _ := filepath.Rel(s.root, real)
		out.Total += c.Count
		if len(out.Files) < 500 {
			out.Files = append(out.Files, rewrittenFile{File: filepath.ToSlash(rel), Edits: c.Count})
		} else {
			out.Truncated = true
		}
	}
	if in.DryRun {
		return outcome[*replaceOutput]{Result: out}, nil
	}
	if err := search.WriteChanges(changes); err != nil {
		return none, err
	}
	out.Written = true
	return outcome[*replaceOutput]{Result: out}, nil
}

type branchesOutput struct {
	Branches []git.Branch `json:"branches"`
}

type showInput struct {
	Commit string `json:"commit" jsonschema:"a commit id, full or abbreviated"`
}

type showOutput struct {
	Text string `json:"text" jsonschema:"the message, the files changed and the diff; cut when very long"`
}

type stageInput struct {
	Paths   []string `json:"paths" jsonschema:"files, absolute or relative to the workspace root"`
	Unstage bool     `json:"unstage,omitempty"`
}

type statusOnly struct {
	Done string `json:"done"`
}

func (s *Server) gitStage(ctx context.Context, in stageInput) (outcome[*statusOnly], error) {
	var none outcome[*statusOnly]
	if len(in.Paths) == 0 {
		return none, errors.New("paths lists the files to stage")
	}
	paths := make([]string, 0, len(in.Paths))
	for _, p := range in.Paths {
		// A deleted file is staged too, and has nothing to resolve to:
		// it is checked by its place, not by what is there.
		full := p
		if !filepath.IsAbs(full) {
			full = filepath.Join(s.root, full)
		}
		rel, err := filepath.Rel(s.root, filepath.Clean(full))
		if err != nil || !filepath.IsLocal(rel) {
			return none, fmt.Errorf("path %q is outside the authorized workspace %s", p, s.root)
		}
		if real, err := s.resolve(full); err == nil {
			full = real
		}
		paths = append(paths, full)
	}
	do, verb := git.Stage, "staged"
	if in.Unstage {
		do, verb = git.Unstage, "unstaged"
	}
	if err := do(ctx, s.root, paths...); err != nil {
		return none, err
	}
	return outcome[*statusOnly]{Result: &statusOnly{Done: fmt.Sprintf("%s %d", verb, len(paths))}}, nil
}

type commitInput struct {
	Message string `json:"message"`
}

type commitOutput struct {
	Commit string `json:"commit" jsonschema:"the new commit's short id"`
}

type switchInput struct {
	Branch string `json:"branch"`
	Create bool   `json:"create,omitempty" jsonschema:"make the branch at the current commit instead of looking for it"`
}

type mergeInput struct {
	Branch string `json:"branch,omitempty" jsonschema:"the local branch to merge into the current one"`
	Action string `json:"action,omitempty" jsonschema:"for a merge that stopped: continue or abort; leave out to start one"`
}

type mergeOutput struct {
	Outcome   string   `json:"outcome" jsonschema:"up-to-date, fast-forward, merged, conflicts, aborted"`
	Conflicts []string `json:"conflicts,omitempty" jsonschema:"files to resolve, relative to the repository root"`
	Commit    string   `json:"commit,omitempty"`
}

func (s *Server) gitMerge(ctx context.Context, in mergeInput) (outcome[*mergeOutput], error) {
	var none outcome[*mergeOutput]
	switch {
	case in.Action == "" && in.Branch == "":
		return none, errors.New("branch is the branch to merge; or action is continue or abort")
	case in.Action != "" && in.Branch != "":
		return none, errors.New("give a branch to start a merge, or an action for one that stopped, not both")
	case in.Action == "abort":
		if err := git.AbortMerge(ctx, s.root); err != nil {
			return none, err
		}
		return outcome[*mergeOutput]{Result: &mergeOutput{Outcome: "aborted"}}, nil
	case in.Action == "continue":
		hash, err := git.FinishMerge(ctx, s.root)
		if err != nil {
			return none, err
		}
		return outcome[*mergeOutput]{Result: &mergeOutput{Outcome: string(git.Merged), Commit: hash}}, nil
	case in.Action != "":
		return none, fmt.Errorf("action must be continue or abort, not %q", in.Action)
	}
	res, err := git.Merge(ctx, s.root, in.Branch)
	if err != nil {
		return none, err
	}
	return outcome[*mergeOutput]{Result: &mergeOutput{Outcome: string(res.Outcome), Conflicts: res.Conflicts, Commit: res.Commit}}, nil
}

type resolveInput struct {
	Path     string `json:"path" jsonschema:"the file in conflict, absolute or relative to the workspace root"`
	Side     string `json:"side" jsonschema:"ours, theirs or both"`
	Conflict int    `json:"conflict,omitempty" jsonschema:"one conflict, counted from 1 as git_conflicts lists them; all of them when left out"`
}

type resolveOutput struct {
	Left   int  `json:"left" jsonschema:"conflicts still in the file"`
	Staged bool `json:"staged" jsonschema:"the file had none left and was staged"`
}

func (s *Server) gitResolve(ctx context.Context, in resolveInput) (outcome[*resolveOutput], error) {
	var none outcome[*resolveOutput]
	path, err := s.resolve(in.Path)
	if err != nil {
		return none, err
	}
	if in.Path == "" || in.Conflict < 0 {
		return none, errors.New("path is the file; conflict, when given, counts from 1")
	}
	left, err := git.ResolveFile(ctx, s.root, path, in.Conflict-1, git.Side(in.Side))
	if err != nil {
		return none, err
	}
	return outcome[*resolveOutput]{Result: &resolveOutput{Left: left, Staged: left == 0}}, nil
}

type updatesOutput struct {
	Modules []modules.Module `json:"modules" jsonschema:"only those with a newer version"`
}

type toolInstallInput struct {
	Name    string `json:"name" jsonschema:"gopls, dlv or govulncheck"`
	Version string `json:"version,omitempty" jsonschema:"a version such as v0.18.1; latest by default"`
}

type toolInstallOutput struct {
	Name      string `json:"name"`
	Installed bool   `json:"installed"`
	Version   string `json:"version,omitempty"`
}

func (s *Server) goToolInstall(ctx context.Context, in toolInstallInput) (outcome[*toolInstallOutput], error) {
	var none outcome[*toolInstallOutput]
	tool, ok := toolchain.Lookup(in.Name)
	if !ok {
		return none, fmt.Errorf("%q is not a tool the IDE uses: gopls, dlv or govulncheck", in.Name)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	st, err := toolchain.Install(ctx, tool, in.Version, nil)
	if err != nil {
		return none, err
	}
	// The path of the binary says where the user's home is: left out, as
	// go_tools leaves it out.
	return outcome[*toolInstallOutput]{Result: &toolInstallOutput{Name: tool.Name, Installed: st.Path != "", Version: st.Version}}, nil
}

type dbTableInput struct {
	Connection string `json:"connection" jsonschema:"id of a saved connection, from db_connections"`
	Table      string `json:"table"`
	Database   string `json:"database,omitempty"`
	Schema     string `json:"schema,omitempty"`
}

type dbDDLOutput struct {
	SQL string `json:"sql"`
}

type dbCountInput struct {
	Connection string     `json:"connection" jsonschema:"id of a saved connection, from db_connections"`
	Table      string     `json:"table"`
	Database   string     `json:"database,omitempty"`
	Schema     string     `json:"schema,omitempty"`
	Filters    []dbFilter `json:"filters,omitempty" jsonschema:"conditions a row must meet, all of them"`
}

type dbCountOutput struct {
	Rows int64 `json:"rows"`
}
