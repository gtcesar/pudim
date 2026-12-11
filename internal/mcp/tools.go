package mcp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/gtcesar/pudim/internal/debug"
	"github.com/gtcesar/pudim/internal/git"
	"github.com/gtcesar/pudim/internal/gotest"
	"github.com/gtcesar/pudim/internal/lsp"
	"github.com/gtcesar/pudim/internal/modules"
	"github.com/gtcesar/pudim/internal/permissions"
	"github.com/gtcesar/pudim/internal/process"
	"github.com/gtcesar/pudim/internal/runconfig"
	"github.com/gtcesar/pudim/internal/runner"
	"github.com/gtcesar/pudim/internal/search"
	"github.com/gtcesar/pudim/internal/toolchain"
	"github.com/gtcesar/pudim/internal/workspace"
)

func (s *Server) registerTools() {
	readOnly := func(title string) *sdk.ToolAnnotations {
		return &sdk.ToolAnnotations{Title: title, ReadOnlyHint: true, IdempotentHint: true}
	}

	register(s, &sdk.Tool{
		Name: "project_inspect",
		Description: "Describe the Go project in the workspace: its modules, their go directives, " +
			"the Go toolchain that would build it, and the relevant go env values.",
		Annotations: readOnly("Inspect Go project"),
	}, permissions.Read, func(in dirInput) request {
		return request{Summary: "inspect the project", Params: map[string]any{"dir": in.Dir}}
	}, s.projectInspect)

	register(s, &sdk.Tool{
		Name: "module_list",
		Description: "List the Go modules the project depends on, with versions, whether each is a direct " +
			"or indirect dependency, and any replace directive. With updates=true it also reports newer " +
			"versions and retractions, which contacts the module proxy and is slower.",
		Annotations: readOnly("List Go module dependencies"),
	}, permissions.Read, func(in moduleListInput) request {
		return request{Summary: "list the project's dependencies", Params: map[string]any{"dir": in.Dir, "updates": in.Updates}}
	}, s.moduleList)

	register(s, &sdk.Tool{
		Name: "search_text",
		Description: "Find text in the project's files. Returns the file, line, column and line text of " +
			"each match (first match per line). Hidden files and directories such as .git and .env, " +
			"vendor, node_modules, binary files and files over 2 MB are never searched.",
		Annotations: readOnly("Search project text"),
	}, permissions.Read, func(in searchInput) request {
		// The query is not logged: people search for the secret they
		// are trying to find.
		return request{Summary: "search the project's files", Params: map[string]any{"dir": in.Dir, "regexp": in.Regexp}}
	}, s.searchText)

	register(s, &sdk.Tool{
		Name: "git_status",
		Description: "Report the Git branch, how far it is ahead of or behind its upstream, and every " +
			"changed or untracked file with its staged and unstaged status letters.",
		Annotations: readOnly("Git status"),
	}, permissions.Read, func(in dirInput) request {
		return request{Summary: "read the Git status", Params: map[string]any{"dir": in.Dir}}
	}, s.gitStatus)

	register(s, &sdk.Tool{
		Name: "git_diff",
		Description: "Return the uncommitted change to one file as a unified diff: the unstaged change, " +
			"or with staged=true the staged one. Hidden files such as .env are refused.",
		Annotations: readOnly("Git diff of a file"),
	}, permissions.Read, func(in gitDiffInput) request {
		return request{Summary: "read the Git diff of a file", Params: map[string]any{"path": in.Path, "staged": in.Staged}}
	}, s.gitDiff)

	register(s, &sdk.Tool{
		Name: "run_config_list",
		Description: "List the project's saved run configurations: name, main package, arguments, working " +
			"directory and the names of the environment variables each one sets. Values are never returned.",
		Annotations: readOnly("List run configurations"),
	}, permissions.Read, func(struct{}) request {
		return request{Summary: "list the run configurations"}
	}, s.runConfigList)

	register(s, &sdk.Tool{
		Name: "go_references",
		Description: "List every use of the Go symbol at a place in a file, its declaration included, " +
			"resolved by gopls (so it follows types and scopes, unlike a text search). " +
			"Reads files as they are on disk. Starting gopls makes each call take a few seconds.",
		Annotations: readOnly("Find references"),
	}, permissions.Read, func(in placeInput) request {
		return request{Summary: "find the references to a symbol",
			Params: map[string]any{"path": in.Path, "line": in.Line, "column": in.Column}}
	}, s.goReferences)

	register(s, &sdk.Tool{
		Name: "go_implementations",
		Description: "For the interface or interface method at a place in a Go file, list the types or methods " +
			"that implement it; for a concrete type or method, the interfaces it satisfies. Resolved by gopls. " +
			"A symbol that cannot have implementations, such as a plain function, is an error saying so. " +
			"Reads files as they are on disk. Starting gopls makes each call take a few seconds.",
		Annotations: readOnly("Find implementations"),
	}, permissions.Read, func(in placeInput) request {
		return request{Summary: "find the implementations of a symbol",
			Params: map[string]any{"path": in.Path, "line": in.Line, "column": in.Column}}
	}, s.goImplementations)

	register(s, &sdk.Tool{
		Name: "go_hints",
		Description: "What a Go file leaves unsaid, from gopls: the type of each variable declared with := or " +
			"range, the parameter name each argument of a call goes to, and the value of constants. " +
			"Give a range of lines for a long file. Reads the file as it is on disk; each call takes a few seconds.",
		Annotations: readOnly("Types and parameter names"),
	}, permissions.Read, func(in hintsInput) request {
		return request{Summary: "read the types and parameter names of " + in.Path,
			Params: map[string]any{"path": in.Path, "fromLine": in.FromLine, "toLine": in.ToLine}}
	}, s.goHints)

	register(s, &sdk.Tool{
		Name: "go_tools",
		Description: "Report which Go tools the IDE relies on (gopls, dlv, govulncheck) are installed " +
			"on this machine, and their versions. Installing them is not available here.",
		Annotations: readOnly("Go tools status"),
	}, permissions.Read, func(struct{}) request {
		return request{Summary: "check which Go tools are installed"}
	}, s.goTools)

	register(s, &sdk.Tool{
		Name: "find_files",
		Description: "Find files in the project by name. The query's letters must appear in the path in " +
			"order; a query that is part of the file name ranks first. Hidden files, vendor and " +
			"node_modules are left out.",
		Annotations: readOnly("Find files by name"),
	}, permissions.Read, func(in findFilesInput) request {
		return request{Summary: "find files by name", Params: map[string]any{"query": in.Query}}
	}, s.findFiles)

	register(s, &sdk.Tool{
		Name: "go_symbols",
		Description: "List Go declarations, resolved by gopls. With path: the outline of that file " +
			"(functions, types with their fields and methods, variables, constants). With query: " +
			"declarations anywhere in the project whose name matches. Give exactly one of the two. " +
			"Starting gopls makes each call take a few seconds.",
		Annotations: readOnly("Go symbols"),
	}, permissions.Read, func(in symbolsInput) request {
		return request{Summary: "list Go declarations", Params: map[string]any{"path": in.Path, "query": in.Query}}
	}, s.goSymbols)

	register(s, &sdk.Tool{
		Name: "git_conflicts",
		Description: "Whether a Git merge stopped half way, which files are still in conflict and, with path, " +
			"the conflicts marked in that file: the lines of each side and where the markers are. Read-only.",
		Annotations: readOnly("Merge conflicts"),
	}, permissions.Read, func(in conflictsInput) request {
		return request{Summary: "read the state of the merge", Params: map[string]any{"path": in.Path}}
	}, s.gitConflicts)

	register(s, &sdk.Tool{
		Name: "git_log",
		Description: "List recent commits reachable from HEAD, newest first: id, author, date and subject " +
			"line. With path, only commits that changed that file.",
		Annotations: readOnly("Git history"),
	}, permissions.Read, func(in gitLogInput) request {
		return request{Summary: "read the Git history", Params: map[string]any{"path": in.Path, "limit": in.Limit}}
	}, s.gitLog)

	register(s, &sdk.Tool{
		Name: "build_execute",
		Description: "Compile a package of the project to check that it builds, without keeping the binary. " +
			"Returns the compiler's diagnostics as structured problems. Needs the 'build' permission.",
		Annotations: &sdk.ToolAnnotations{Title: "Build a package", IdempotentHint: true},
	}, permissions.Build, func(in buildInput) request {
		return request{Summary: "compile " + pkgLabel(in.Package), Params: map[string]any{"dir": in.Dir, "package": in.Package}}
	}, s.buildExecute)

	register(s, &sdk.Tool{
		Name: "app_run",
		Description: "Build a main package of the project and run it to completion, returning its exit code " +
			"and output. The run is stopped when the timeout expires. Not for long-lived servers. " +
			"Needs the 'execute' permission.",
		Annotations: &sdk.ToolAnnotations{Title: "Run a program"},
	}, permissions.Execute, func(in runInput) request {
		summary := "run " + pkgLabel(in.Package)
		if in.Config != "" {
			summary = fmt.Sprintf("run the configuration %q, with its environment variables,", in.Config)
		}
		if len(in.Args) > 0 {
			// The user sees the arguments before approving; the log keeps
			// only how many there were, since arguments can carry secrets.
			summary += fmt.Sprintf(" with arguments %q", in.Args)
		}
		return request{Summary: summary, Params: map[string]any{"dir": in.Dir, "package": in.Package, "config": in.Config, "argCount": len(in.Args)}}
	}, s.appRun)

	register(s, &sdk.Tool{
		Name: "debug_breakpoints",
		Description: "List the breakpoints saved for this project (the ones shown in the IDE's margin). " +
			"With 'file' also replace that file's breakpoints with 'lines'; an empty list clears the file. " +
			"'conditions' gives some of those lines a Go expression that must be true for the stop. " +
			"Needs the 'execute' permission.",
		Annotations: &sdk.ToolAnnotations{Title: "Breakpoints"},
	}, permissions.Execute, func(in breakpointsInput) request {
		summary := "list the debugger's breakpoints"
		if in.File != "" {
			summary = fmt.Sprintf("set the breakpoints of %s to lines %v", in.File, in.Lines)
		}
		return request{Summary: summary, Params: map[string]any{"file": in.File, "lines": in.Lines}}
	}, s.debugBreakpoints)

	register(s, &sdk.Tool{
		Name: "debug_run_to_breakpoint",
		Description: "Build a main package and run it under the Delve debugger until it first stops, at a " +
			"breakpoint or an unrecovered panic, then return the call stack, the local variables of the " +
			"innermost frame and the goroutines, and end the program. With 'test', the package's tests " +
			"run instead of its main function. Breakpoints are the saved ones plus any given here; one " +
			"with a 'condition' stops only when that Go expression is true (it cannot call functions). " +
			"Variable values come from the running program and may include its secrets. Expressions " +
			"cannot be evaluated. Needs the 'execute' permission and dlv.",
		Annotations: &sdk.ToolAnnotations{Title: "Debug to the first stop"},
	}, permissions.Execute, func(in debugRunInput) request {
		summary := "debug " + pkgLabel(in.Package)
		if in.Test != "" {
			summary = fmt.Sprintf("debug the tests matching %q of %s", in.Test, pkgLabel(in.Package))
		}
		if in.Config != "" {
			summary = fmt.Sprintf("debug the configuration %q, with its environment variables,", in.Config)
		}
		if len(in.Args) > 0 {
			summary += fmt.Sprintf(" with arguments %q", in.Args)
		}
		summary += " and read its variables where it stops"
		return request{Summary: summary, Params: map[string]any{"dir": in.Dir, "package": in.Package,
			"config": in.Config, "argCount": len(in.Args), "breakpoints": len(in.Breakpoints)}}
	}, s.debugRun)

	register(s, &sdk.Tool{
		Name: "test_run",
		Description: "Run the project's tests with go test and return a structured report: counts, each " +
			"package's status, and for every failed test its output and the file and line of the first " +
			"failure. With cover, also which statements the tests executed: a percentage and, per file, the " +
			"lines no test ran. With file and line, only the test function that line of a _test.go file is in. " +
			"Tests run project code, so this needs the 'execute' permission.",
		Annotations: &sdk.ToolAnnotations{Title: "Run tests"},
	}, permissions.Execute, func(in testInput) request {
		summary := "run the tests of " + pkgLabel(in.Package)
		if in.Package == "" {
			summary = "run all the project's tests"
		}
		if in.Run != "" {
			summary += fmt.Sprintf(" matching %q", in.Run)
		}
		if in.File != "" {
			summary = fmt.Sprintf("run the test at %s:%d", in.File, in.Line)
		}
		if in.Cover {
			summary += ", measuring coverage"
		}
		return request{Summary: summary, Params: map[string]any{"dir": in.Dir, "package": in.Package, "run": in.Run, "race": in.Race,
			"cover": in.Cover, "file": in.File, "line": in.Line}}
	}, s.testRun)

	register(s, &sdk.Tool{
		Name: "module_get",
		Description: "Add a dependency, or change its version, with go get. Use path@version to pin a " +
			"version and path@none to remove the dependency. Needs the 'dependencies' permission.",
		Annotations: &sdk.ToolAnnotations{Title: "Add or update a dependency"},
	}, permissions.Dependencies, func(in moduleGetInput) request {
		return request{Summary: fmt.Sprintf("run go get %q", in.Module), Params: map[string]any{"dir": in.Dir, "module": in.Module}}
	}, s.moduleGet)

	register(s, &sdk.Tool{
		Name: "module_tidy",
		Description: "Run go mod tidy: add the requirements the code needs and drop unused ones. " +
			"Needs the 'dependencies' permission.",
		Annotations: &sdk.ToolAnnotations{Title: "Tidy go.mod", IdempotentHint: true},
	}, permissions.Dependencies, func(in dirInput) request {
		return request{Summary: "run go mod tidy", Params: map[string]any{"dir": in.Dir}}
	}, s.moduleTidy)

	s.registerAPITools(readOnly)
	s.registerDBTools(readOnly)
	s.registerMore(readOnly)
}

func pkgLabel(pkg string) string {
	if pkg == "" || pkg == "." {
		return "the main package"
	}
	// Quoted: the text comes from the client and is shown to the user.
	return fmt.Sprintf("package %q", pkg)
}

type dirInput struct {
	Dir string `json:"dir,omitempty" jsonschema:"directory, absolute or relative to the workspace root; defaults to the root"`
}

func (s *Server) projectInspect(ctx context.Context, in dirInput) (outcome[*workspace.Project], error) {
	dir, err := s.resolve(in.Dir)
	if err != nil {
		return outcome[*workspace.Project]{}, err
	}
	p, err := workspace.Inspect(ctx, dir)
	return outcome[*workspace.Project]{Result: p}, err
}

type moduleListInput struct {
	Dir     string `json:"dir,omitempty" jsonschema:"module directory, absolute or relative to the workspace root; defaults to the root"`
	Updates bool   `json:"updates,omitempty" jsonschema:"also check the module proxy for newer versions and retractions"`
}

type moduleListOutput struct {
	Modules []modules.Module `json:"modules"`
}

func (s *Server) moduleList(ctx context.Context, in moduleListInput) (outcome[*moduleListOutput], error) {
	var none outcome[*moduleListOutput]
	dir, err := s.resolve(in.Dir)
	if err != nil {
		return none, err
	}
	list := modules.List
	if in.Updates {
		list = modules.Updates
	}
	mods, err := list(ctx, dir)
	if err != nil {
		return none, err
	}
	return outcome[*moduleListOutput]{Result: &moduleListOutput{Modules: mods}}, nil
}

func (s *Server) gitStatus(ctx context.Context, in dirInput) (outcome[*git.Status], error) {
	dir, err := s.resolve(in.Dir)
	if err != nil {
		return outcome[*git.Status]{}, err
	}
	st, err := git.GetStatus(ctx, dir)
	if err != nil {
		return outcome[*git.Status]{}, err
	}
	// The repository may start above the workspace; its location is not
	// the client's business beyond the workspace it was given.
	if _, err := s.resolve(st.Root); err != nil {
		st.Root = ""
	}
	return outcome[*git.Status]{Result: &st}, nil
}

type findFilesInput struct {
	Query string `json:"query" jsonschema:"part of a file name or path"`
}

type findFilesOutput struct {
	Files     []string `json:"files" jsonschema:"paths relative to the workspace root, best match first"`
	Truncated bool     `json:"truncated,omitempty"`
}

func (s *Server) findFiles(ctx context.Context, in findFilesInput) (outcome[*findFilesOutput], error) {
	files, truncated, err := search.Files(ctx, s.root, in.Query, 100)
	if err != nil {
		return outcome[*findFilesOutput]{}, err
	}
	if files == nil {
		files = []string{}
	}
	return outcome[*findFilesOutput]{Result: &findFilesOutput{Files: files, Truncated: truncated}}, nil
}

type symbolsInput struct {
	Path  string `json:"path,omitempty" jsonschema:"Go file whose declarations to list, absolute or relative to the workspace root"`
	Query string `json:"query,omitempty" jsonschema:"name, or part of one, to look for across the project"`
}

type symbolsOutput struct {
	Symbols   []lsp.Symbol `json:"symbols" jsonschema:"file is relative to the workspace root"`
	Truncated bool         `json:"truncated,omitempty"`
}

func (s *Server) goSymbols(ctx context.Context, in symbolsInput) (outcome[*symbolsOutput], error) {
	var none outcome[*symbolsOutput]
	if (in.Path == "") == (in.Query == "") {
		return none, errors.New("give exactly one of path and query")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	var syms []lsp.Symbol
	if in.Path != "" {
		path, err := s.resolve(in.Path)
		if err != nil {
			return none, err
		}
		if filepath.Ext(path) != ".go" {
			return none, errors.New("path must be a .go file")
		}
		if syms, err = lsp.FileSymbols(ctx, s.root, path); err != nil {
			return none, err
		}
	} else {
		var err error
		if syms, err = lsp.FindSymbols(ctx, s.root, in.Query); err != nil {
			return none, err
		}
	}
	out := &symbolsOutput{Symbols: []lsp.Symbol{}}
	for _, sym := range syms {
		if sym.File != "" {
			real, err := s.resolve(sym.File)
			if err != nil {
				continue
			}
			rel, err := filepath.Rel(s.root, real)
			if err != nil {
				continue
			}
			sym.File = filepath.ToSlash(rel)
		}
		if len(out.Symbols) == maxReferences {
			out.Truncated = true
			break
		}
		out.Symbols = append(out.Symbols, sym)
	}
	return outcome[*symbolsOutput]{Result: out}, nil
}

type toolInfo struct {
	Name      string `json:"name"`
	Purpose   string `json:"purpose"`
	Installed bool   `json:"installed"`
	Version   string `json:"version,omitempty"`
}

type goToolsOutput struct {
	Tools []toolInfo `json:"tools"`
}

func (s *Server) goTools(ctx context.Context, _ struct{}) (outcome[*goToolsOutput], error) {
	out := &goToolsOutput{Tools: []toolInfo{}}
	for _, st := range toolchain.Inspect(ctx) {
		// Not the path: it lies outside the workspace and names the
		// user's home directory.
		out.Tools = append(out.Tools, toolInfo{Name: st.Name, Purpose: st.Purpose, Installed: st.Installed, Version: st.Version})
	}
	return outcome[*goToolsOutput]{Result: out}, nil
}

type placeInput struct {
	Path   string `json:"path" jsonschema:"Go file, absolute or relative to the workspace root"`
	Line   int    `json:"line" jsonschema:"1-based line of the symbol"`
	Column int    `json:"column" jsonschema:"1-based byte column of the symbol, as compilers report it"`
}

type referencesOutput struct {
	References []lsp.Ref `json:"references" jsonschema:"file is relative to the workspace root"`
	Truncated  bool      `json:"truncated,omitempty"`
}

// maxReferences bounds a reply; a heavily used symbol can have thousands.
const maxReferences = 1000

type hintsInput struct {
	Path     string `json:"path" jsonschema:"Go file, absolute or relative to the workspace root"`
	FromLine int    `json:"fromLine,omitempty" jsonschema:"first line, 1-based; defaults to the first"`
	ToLine   int    `json:"toLine,omitempty" jsonschema:"last line, inclusive; defaults to the last"`
}

type hintsOutput struct {
	Hints     []lsp.Hint `json:"hints" jsonschema:"in file order; column counts bytes; of is the variable a type hint is about"`
	Truncated bool       `json:"truncated,omitempty"`
}

// maxHints bounds a reply: a long file has thousands.
const maxHints = 2000

func (s *Server) goHints(ctx context.Context, in hintsInput) (outcome[*hintsOutput], error) {
	var none outcome[*hintsOutput]
	path, err := s.resolve(in.Path)
	if err != nil {
		return none, err
	}
	if filepath.Ext(path) != ".go" {
		return none, errors.New("path must be a .go file")
	}
	if in.FromLine < 0 || in.ToLine < 0 || in.ToLine != 0 && in.ToLine < in.FromLine {
		return none, errors.New("fromLine and toLine are 1-based line numbers, fromLine first")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	hints, err := lsp.FileHints(ctx, s.root, path, in.FromLine, in.ToLine)
	if err != nil {
		return none, err
	}
	out := &hintsOutput{Hints: hints}
	if out.Truncated = len(hints) > maxHints; out.Truncated {
		out.Hints = hints[:maxHints]
	}
	return outcome[*hintsOutput]{Result: out}, nil
}

func (s *Server) goImplementations(ctx context.Context, in placeInput) (outcome[*referencesOutput], error) {
	return s.goPlaces(ctx, in, lsp.FindImplementations)
}

func (s *Server) goReferences(ctx context.Context, in placeInput) (outcome[*referencesOutput], error) {
	return s.goPlaces(ctx, in, lsp.FindReferences)
}

// goPlaces answers a question about the symbol at a place whose answer
// is a list of places: its references, its implementations.
func (s *Server) goPlaces(ctx context.Context, in placeInput, find func(ctx context.Context, root, file string, line, column int) ([]lsp.Ref, error)) (outcome[*referencesOutput], error) {
	var none outcome[*referencesOutput]
	path, err := s.resolve(in.Path)
	if err != nil {
		return none, err
	}
	if filepath.Ext(path) != ".go" {
		return none, errors.New("path must be a .go file")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	refs, err := find(ctx, s.root, path, in.Line, in.Column)
	if err != nil {
		return none, err
	}
	out := &referencesOutput{References: []lsp.Ref{}}
	for _, r := range refs {
		// Only what is in the workspace, named relative to it.
		real, err := s.resolve(r.File)
		if err != nil {
			continue
		}
		rel, err := filepath.Rel(s.root, real)
		if err != nil {
			continue
		}
		if len(out.References) == maxReferences {
			out.Truncated = true
			break
		}
		r.File = filepath.ToSlash(rel)
		out.References = append(out.References, r)
	}
	return outcome[*referencesOutput]{Result: out}, nil
}

type conflictsInput struct {
	Path string `json:"path,omitempty" jsonschema:"a file whose conflicts to list, absolute or relative to the workspace root"`
}

type conflictsOutput struct {
	Merging   bool           `json:"merging" jsonschema:"a merge stopped and waits to be finished or aborted"`
	Other     string         `json:"other,omitempty" jsonschema:"the branch being merged in"`
	Files     []string       `json:"files" jsonschema:"files still in conflict, relative to the repository root"`
	Conflicts []git.Conflict `json:"conflicts,omitempty" jsonschema:"the conflicts of path; ours is the current branch, theirs the one merged in"`
	Truncated bool           `json:"truncated,omitempty"`
}

// maxConflicts and maxConflictSide bound a reply about one file.
const (
	maxConflicts    = 100
	maxConflictSide = 8000
)

func (s *Server) gitConflicts(ctx context.Context, in conflictsInput) (outcome[*conflictsOutput], error) {
	var none outcome[*conflictsOutput]
	state, err := git.GetMergeState(ctx, s.root)
	if err != nil {
		return none, err
	}
	out := &conflictsOutput{Merging: state.InProgress, Other: state.Other, Files: state.Conflicts}
	if in.Path != "" {
		path, err := s.resolve(in.Path)
		if err != nil {
			return none, err
		}
		found, err := git.FileConflicts(ctx, s.root, path)
		if err != nil {
			return none, err
		}
		if out.Truncated = len(found) > maxConflicts; out.Truncated {
			found = found[:maxConflicts]
		}
		for i := range found {
			for _, side := range []*string{&found[i].Ours, &found[i].Theirs} {
				if len(*side) > maxConflictSide {
					*side = strings.ToValidUTF8((*side)[:maxConflictSide], "") + "\n…"
					out.Truncated = true
				}
			}
		}
		out.Conflicts = found
	}
	return outcome[*conflictsOutput]{Result: out}, nil
}

type gitLogInput struct {
	Path  string `json:"path,omitempty" jsonschema:"only commits that changed this file, absolute or relative to the workspace root"`
	Limit int    `json:"limit,omitempty" jsonschema:"how many commits, 30 by default and at most 200"`
}

type gitLogOutput struct {
	Commits []git.CommitInfo `json:"commits"`
}

func (s *Server) gitLog(ctx context.Context, in gitLogInput) (outcome[*gitLogOutput], error) {
	var none outcome[*gitLogOutput]
	limit := 30
	switch {
	case in.Limit < 0:
		return none, errors.New("limit must not be negative")
	case in.Limit > 0:
		limit = min(in.Limit, 200)
	}
	path := ""
	if in.Path != "" {
		// The file may no longer exist; its directory must be in the
		// workspace, as for git_diff.
		p := in.Path
		if !filepath.IsAbs(p) {
			p = filepath.Join(s.root, p)
		}
		dir, err := s.resolve(filepath.Dir(p))
		if err != nil {
			return none, err
		}
		path = filepath.Join(dir, filepath.Base(p))
	}
	commits, err := git.Log(ctx, s.root, limit, path)
	if err != nil {
		return none, err
	}
	if commits == nil {
		commits = []git.CommitInfo{}
	}
	return outcome[*gitLogOutput]{Result: &gitLogOutput{Commits: commits}}, nil
}

type gitDiffInput struct {
	Path   string `json:"path" jsonschema:"file, absolute or relative to the workspace root"`
	Staged bool   `json:"staged,omitempty" jsonschema:"show the staged change instead of the unstaged one"`
}

type gitDiffOutput struct {
	Diff string `json:"diff" jsonschema:"unified diff; empty when the file has no such change"`
}

func (s *Server) gitDiff(ctx context.Context, in gitDiffInput) (outcome[*gitDiffOutput], error) {
	var none outcome[*gitDiffOutput]
	if in.Path == "" {
		return none, errors.New("path is required")
	}
	// Join by hand: the file may have been deleted, and resolve needs
	// the path to exist. Its directory must, and must be in the workspace.
	path := in.Path
	if !filepath.IsAbs(path) {
		path = filepath.Join(s.root, path)
	}
	dir, err := s.resolve(filepath.Dir(path))
	if err != nil {
		return none, err
	}
	path = filepath.Join(dir, filepath.Base(path))
	// Same rule as search: hidden files are where secrets live, and a
	// diff would hand their contents to the client.
	rel, _ := filepath.Rel(s.root, path)
	for _, elem := range strings.Split(filepath.ToSlash(rel), "/") {
		if strings.HasPrefix(elem, ".") {
			return none, fmt.Errorf("path %q is a hidden file or inside a hidden directory; those are not exposed", in.Path)
		}
	}
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return none, fmt.Errorf("path %q is a symbolic link", in.Path)
	}
	diff, err := git.Diff(ctx, dir, path, in.Staged)
	if err != nil {
		return none, err
	}
	return outcome[*gitDiffOutput]{Result: &gitDiffOutput{Diff: diff}}, nil
}

type searchInput struct {
	Query         string `json:"query" jsonschema:"text to find; a Go regular expression when regexp is true"`
	Regexp        bool   `json:"regexp,omitempty" jsonschema:"treat query as a regular expression, matched per line"`
	CaseSensitive bool   `json:"caseSensitive,omitempty" jsonschema:"match case exactly; the default ignores case"`
	Dir           string `json:"dir,omitempty" jsonschema:"directory to search, absolute or relative to the workspace root; defaults to the root"`
	MaxResults    int    `json:"maxResults,omitempty" jsonschema:"stop after this many matches; default 100, maximum 500"`
}

type searchMatch struct {
	File   string `json:"file" jsonschema:"path relative to the workspace root"`
	Line   int    `json:"line"`
	Column int    `json:"column" jsonschema:"1-based byte offset in the line"`
	Text   string `json:"text"`
}

type searchOutput struct {
	Matches   []searchMatch `json:"matches"`
	Truncated bool          `json:"truncated" jsonschema:"maxResults was reached; there may be more matches"`
}

func (s *Server) searchText(ctx context.Context, in searchInput) (outcome[*searchOutput], error) {
	var none outcome[*searchOutput]
	dir, err := s.resolve(in.Dir)
	if err != nil {
		return none, err
	}
	limit := 100
	if in.MaxResults > 0 {
		limit = min(in.MaxResults, 500)
	}
	res, err := search.Text(ctx, dir, search.Query{Text: in.Query, Regexp: in.Regexp, CaseSensitive: in.CaseSensitive, MaxResults: limit})
	if err != nil {
		return none, err
	}
	out := &searchOutput{Matches: []searchMatch{}, Truncated: res.Truncated}
	for _, m := range res.Matches {
		rel, err := filepath.Rel(s.root, m.File)
		if err != nil {
			continue
		}
		out.Matches = append(out.Matches, searchMatch{filepath.ToSlash(rel), m.Line, m.Column, m.Text})
	}
	return outcome[*searchOutput]{Result: out}, nil
}

// problemOutput is a compiler diagnostic as tools report it.
type problemOutput struct {
	File    string `json:"file"`
	Line    int    `json:"line"`
	Column  int    `json:"column,omitempty"`
	Message string `json:"message"`
}

func problemsOf(ps []runner.Problem) []problemOutput {
	out := make([]problemOutput, len(ps))
	for i, p := range ps {
		out[i] = problemOutput{p.File, p.Line, p.Column, p.Message}
	}
	return out
}

type buildInput struct {
	Dir     string `json:"dir,omitempty" jsonschema:"module directory, absolute or relative to the workspace root; defaults to the root"`
	Package string `json:"package,omitempty" jsonschema:"package pattern relative to dir, such as . or ./cmd/server or ./...; defaults to ."`
}

type buildOutput struct {
	OK       bool            `json:"ok"`
	ExitCode int             `json:"exitCode"`
	Problems []problemOutput `json:"problems"`
	Output   string          `json:"output" jsonschema:"compiler output, truncated to its last lines when long"`
}

func (s *Server) buildExecute(ctx context.Context, in buildInput) (outcome[*buildOutput], error) {
	var none outcome[*buildOutput]
	dir, err := s.resolve(in.Dir)
	if err != nil {
		return none, err
	}
	if err := runner.CheckPackage(in.Package, true); err != nil {
		return none, err
	}
	var text tail
	res, err := runner.Build(ctx, runner.Config{Dir: dir, Package: in.Package}, "", func(o runner.Output) { text.add(o.Text) })
	if err != nil {
		return none, err
	}
	return outcome[*buildOutput]{
		Result: &buildOutput{OK: !res.BuildFailed, ExitCode: res.ExitCode, Problems: problemsOf(res.Problems), Output: text.String()},
		Failed: res.BuildFailed,
	}, nil
}

type runInput struct {
	Dir            string   `json:"dir,omitempty" jsonschema:"module directory, absolute or relative to the workspace root; defaults to the root"`
	Package        string   `json:"package,omitempty" jsonschema:"main package relative to dir, such as . or ./cmd/server; defaults to ."`
	Config         string   `json:"config,omitempty" jsonschema:"name of a saved run configuration (see run_config_list) to use instead of dir and package; args are appended to its own"`
	Args           []string `json:"args,omitempty" jsonschema:"command-line arguments for the program"`
	TimeoutSeconds int      `json:"timeoutSeconds,omitempty" jsonschema:"stop the program after this long; default 60, maximum 600"`
}

type runOutput struct {
	BuildFailed bool            `json:"buildFailed"`
	TimedOut    bool            `json:"timedOut" jsonschema:"the program was stopped because the timeout expired"`
	ExitCode    int             `json:"exitCode"`
	Problems    []problemOutput `json:"problems"`
	Output      string          `json:"output" jsonschema:"compiler and program output, truncated to its last lines when long"`
}

const (
	defaultRunTimeout = 60 * time.Second
	maxRunTimeout     = 600 * time.Second
)

func (s *Server) appRun(ctx context.Context, in runInput) (outcome[*runOutput], error) {
	var none outcome[*runOutput]
	var rc runner.Config
	if in.Config != "" {
		if in.Dir != "" || in.Package != "" {
			return none, errors.New("config cannot be combined with dir or package")
		}
		configs, err := runconfig.Load(s.root)
		if err != nil {
			return none, err
		}
		c, ok := runconfig.Find(configs, in.Config)
		if !ok {
			return none, fmt.Errorf("no run configuration called %q", in.Config)
		}
		if rc, err = c.Runner(s.root); err != nil {
			return none, err
		}
		rc.Args = append(rc.Args, in.Args...)
	} else {
		dir, err := s.resolve(in.Dir)
		if err != nil {
			return none, err
		}
		if err := runner.CheckPackage(in.Package, false); err != nil {
			return none, err
		}
		rc = runner.Config{Dir: dir, Package: in.Package, Args: in.Args}
	}
	timeout := defaultRunTimeout
	switch {
	case in.TimeoutSeconds < 0:
		return none, errors.New("timeoutSeconds must not be negative")
	case in.TimeoutSeconds > 0:
		timeout = min(time.Duration(in.TimeoutSeconds)*time.Second, maxRunTimeout)
	}

	// The client cancelling the call cancels ctx, which stops the program
	// and everything it started.
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var text tail
	res, err := runner.Run(runCtx, rc, func(o runner.Output) { text.add(o.Text) }, nil)

	timedOut := errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil
	if err != nil && !timedOut {
		return none, err
	}
	return outcome[*runOutput]{
		Result: &runOutput{
			BuildFailed: res.BuildFailed, TimedOut: timedOut, ExitCode: res.ExitCode,
			Problems: problemsOf(res.Problems), Output: text.String(),
		},
		Failed: res.BuildFailed || timedOut || res.ExitCode != 0,
	}, nil
}

type testInput struct {
	Dir            string `json:"dir,omitempty" jsonschema:"module directory, absolute or relative to the workspace root; defaults to the root"`
	Package        string `json:"package,omitempty" jsonschema:"package pattern relative to dir, such as ./internal/store or ./...; defaults to ./..."`
	Run            string `json:"run,omitempty" jsonschema:"only run tests whose name matches this regular expression, as go test -run does"`
	Race           bool   `json:"race,omitempty" jsonschema:"enable the race detector"`
	Cover          bool   `json:"cover,omitempty" jsonschema:"measure which statements the tests execute"`
	File           string `json:"file,omitempty" jsonschema:"a _test.go file, absolute or relative to the workspace root; with line, runs only the test function there, and dir, package and run must be left out"`
	Line           int    `json:"line,omitempty" jsonschema:"1-based line inside the test function to run; needs file"`
	TimeoutSeconds int    `json:"timeoutSeconds,omitempty" jsonschema:"stop the run after this long; default 300, maximum 1800"`
}

type testOutput struct {
	OK          bool             `json:"ok"`
	TimedOut    bool             `json:"timedOut"`
	Summary     string           `json:"summary"`
	Passed      int              `json:"passed"`
	Failed      int              `json:"failed"`
	Skipped     int              `json:"skipped"`
	BuildFailed bool             `json:"buildFailed"`
	BuildOutput string           `json:"buildOutput,omitempty"`
	Packages    []testPackageOut `json:"packages"`
	Failures    []gotest.Test    `json:"failures" jsonschema:"the failed tests with their output and location; passing tests are only counted"`
	Ran         string           `json:"ran,omitempty" jsonschema:"the test function chosen by file and line"`
	Coverage    *coverageOut     `json:"coverage,omitempty" jsonschema:"present when cover was asked for and the tests compiled"`
}

type coverageOut struct {
	Percent    float64           `json:"percent" jsonschema:"share of statements executed, of the files listed"`
	Covered    int               `json:"covered"`
	Statements int               `json:"statements"`
	Files      []coverageFileOut `json:"files" jsonschema:"least covered first"`
	Truncated  bool              `json:"truncated,omitempty" jsonschema:"more files were measured than are listed"`
}

type coverageFileOut struct {
	File       string   `json:"file" jsonschema:"relative to the workspace root when inside it"`
	Percent    float64  `json:"percent"`
	Covered    int      `json:"covered"`
	Statements int      `json:"statements"`
	NotRun     []string `json:"notRun,omitempty" jsonschema:"lines no test executed, as 12 or 12-18; at most 40 runs per file"`
}

type testPackageOut struct {
	Path    string        `json:"path"`
	Status  gotest.Status `json:"status"`
	Tests   int           `json:"tests"`
	Seconds float64       `json:"seconds"`
}

const (
	defaultTestTimeout = 300 * time.Second
	maxTestTimeout     = 1800 * time.Second
	// maxFailures bounds the result when a change breaks everything.
	maxFailures = 50
	// maxCoverFiles and maxCoverRanges bound the coverage of a large
	// project: the least covered files are the ones worth the room.
	maxCoverFiles  = 150
	maxCoverRanges = 40
)

func (s *Server) testRun(ctx context.Context, in testInput) (outcome[*testOutput], error) {
	var none outcome[*testOutput]
	dir, err := s.resolve(in.Dir)
	if err != nil {
		return none, err
	}
	timeout := defaultTestTimeout
	switch {
	case in.TimeoutSeconds < 0:
		return none, errors.New("timeoutSeconds must not be negative")
	case in.TimeoutSeconds > 0:
		timeout = min(time.Duration(in.TimeoutSeconds)*time.Second, maxTestTimeout)
	}
	cfg := gotest.Config{Dir: dir, Run: in.Run, Race: in.Race, Cover: in.Cover}
	if in.Package != "" {
		cfg.Packages = []string{in.Package}
	}
	ran := ""
	switch {
	case in.File == "" && in.Line != 0:
		return none, errors.New("line needs file")
	case in.File != "" && (in.Dir != "" || in.Package != "" || in.Run != ""):
		return none, errors.New("file and line choose the test and its package: leave out dir, package and run")
	case in.File != "":
		file, err := s.resolve(in.File)
		if err != nil {
			return none, err
		}
		one, fn, err := gotest.AtFile(file, in.Line)
		if err != nil {
			return none, err
		}
		one.Race, one.Cover = in.Race, in.Cover
		cfg, ran = one, fn.Name
	}

	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	report, err := gotest.Run(runCtx, cfg, nil)
	timedOut := errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil
	if err != nil && !timedOut {
		return none, err
	}

	out := &testOutput{
		OK: report.OK() && !timedOut, TimedOut: timedOut, Summary: report.Summary(),
		Passed: report.Passed, Failed: report.Failed, Skipped: report.Skipped,
		BuildFailed: report.BuildFailed, BuildOutput: report.BuildOutput,
		Packages: []testPackageOut{}, Failures: []gotest.Test{},
	}
	if timedOut {
		out.Summary = "Timed out"
	}
	out.Ran = ran
	if c := report.Coverage; c != nil {
		cov := &coverageOut{Percent: c.Percent, Covered: c.Covered, Statements: c.Statements, Files: []coverageFileOut{}}
		files := append([]gotest.FileCoverage{}, c.Files...)
		sort.SliceStable(files, func(i, j int) bool { return files[i].Percent < files[j].Percent })
		if cov.Truncated = len(files) > maxCoverFiles; cov.Truncated {
			files = files[:maxCoverFiles]
		}
		for _, f := range files {
			name := f.File
			if rel, err := filepath.Rel(s.root, name); err == nil && filepath.IsLocal(rel) {
				name = filepath.ToSlash(rel)
			}
			fo := coverageFileOut{File: name, Percent: f.Percent, Covered: f.Covered, Statements: f.Statements}
			for i, r := range f.MissedRanges() {
				if i == maxCoverRanges {
					break
				}
				if r[0] == r[1] {
					fo.NotRun = append(fo.NotRun, strconv.Itoa(r[0]))
				} else {
					fo.NotRun = append(fo.NotRun, fmt.Sprintf("%d-%d", r[0], r[1]))
				}
			}
			cov.Files = append(cov.Files, fo)
		}
		out.Coverage = cov
	}
	for _, p := range report.Packages {
		out.Packages = append(out.Packages, testPackageOut{p.Path, p.Status, len(p.Tests), p.Seconds})
	}
	if out.Failures = append(out.Failures, report.Failures()...); len(out.Failures) > maxFailures {
		out.Failures = out.Failures[:maxFailures]
	}
	return outcome[*testOutput]{Result: out, Failed: !out.OK}, nil
}

type runConfigInfo struct {
	Name    string   `json:"name"`
	Package string   `json:"package"`
	Args    []string `json:"args"`
	WorkDir string   `json:"workDir,omitempty"`
	Env     []string `json:"env" jsonschema:"names of the environment variables the configuration sets; values are not exposed"`
}

type runConfigListOutput struct {
	Configurations []runConfigInfo `json:"configurations"`
}

func (s *Server) runConfigList(context.Context, struct{}) (outcome[*runConfigListOutput], error) {
	// LoadShared: the file with the values is not even opened.
	configs, err := runconfig.LoadShared(s.root)
	if err != nil {
		return outcome[*runConfigListOutput]{}, err
	}
	out := &runConfigListOutput{Configurations: []runConfigInfo{}}
	for _, c := range configs {
		info := runConfigInfo{Name: c.Name, Package: c.Package, Args: append([]string{}, c.Args...), WorkDir: c.WorkDir, Env: []string{}}
		for k := range c.Env {
			info.Env = append(info.Env, k)
		}
		sort.Strings(info.Env)
		out.Configurations = append(out.Configurations, info)
	}
	return outcome[*runConfigListOutput]{Result: out}, nil
}

type moduleGetInput struct {
	Dir    string `json:"dir,omitempty" jsonschema:"module directory, absolute or relative to the workspace root; defaults to the root"`
	Module string `json:"module" jsonschema:"module path, optionally with @version; path@none removes the dependency"`
}

type commandOutput struct {
	OK       bool   `json:"ok"`
	ExitCode int    `json:"exitCode"`
	Output   string `json:"output" jsonschema:"what the go command printed, truncated to its last lines when long"`
}

func (s *Server) moduleGet(ctx context.Context, in moduleGetInput) (outcome[*commandOutput], error) {
	dir, err := s.resolve(in.Dir)
	if err != nil {
		return outcome[*commandOutput]{}, err
	}
	var text tail
	res, err := modules.Get(ctx, dir, in.Module, func(l process.Line) { text.add(l.Text) })
	return commandResult(res, err, &text)
}

func (s *Server) moduleTidy(ctx context.Context, in dirInput) (outcome[*commandOutput], error) {
	dir, err := s.resolve(in.Dir)
	if err != nil {
		return outcome[*commandOutput]{}, err
	}
	var text tail
	res, err := modules.Tidy(ctx, dir, func(l process.Line) { text.add(l.Text) })
	return commandResult(res, err, &text)
}

func commandResult(res process.Result, err error, text *tail) (outcome[*commandOutput], error) {
	if err != nil {
		return outcome[*commandOutput]{}, err
	}
	return outcome[*commandOutput]{
		Result: &commandOutput{OK: res.ExitCode == 0, ExitCode: res.ExitCode, Output: text.String()},
		Failed: res.ExitCode != 0,
	}, nil
}

// tail keeps the last lines of a command's output, bounded in both line
// count and bytes, so a chatty program cannot produce an unbounded result.
type tail struct {
	lines   []string
	bytes   int
	dropped int
}

const (
	tailMaxLines = 400
	tailMaxBytes = 64 * 1024
	tailMaxLine  = 4 * 1024
)

func (t *tail) add(line string) {
	if len(line) > tailMaxLine {
		line = line[:tailMaxLine] + " …"
	}
	t.lines = append(t.lines, line)
	t.bytes += len(line) + 1
	for len(t.lines) > tailMaxLines || t.bytes > tailMaxBytes {
		t.bytes -= len(t.lines[0]) + 1
		t.lines = t.lines[1:]
		t.dropped++
	}
}

func (t *tail) String() string {
	body := strings.Join(t.lines, "\n")
	if t.dropped > 0 {
		return fmt.Sprintf("[%d earlier lines omitted]\n%s", t.dropped, body)
	}
	return body
}

type breakpointsInput struct {
	File       string         `json:"file,omitempty" jsonschema:"Go file whose breakpoints to replace, absolute or relative to the workspace root; leave out to only list"`
	Lines      []int          `json:"lines,omitempty" jsonschema:"1-based lines for file; empty clears it"`
	Conditions []breakpointAt `json:"conditions,omitempty" jsonschema:"conditions for some of lines: line and condition; file is not read here"`
}

type breakpointsOutput struct {
	// Breakpoints maps a file, relative to the workspace root, to its lines.
	Breakpoints map[string][]int `json:"breakpoints"`
	// Conditions are the breakpoints that stop only when an expression
	// is true, by file and line.
	Conditions []breakpointAt `json:"conditions,omitempty"`
}

func (s *Server) debugBreakpoints(_ context.Context, in breakpointsInput) (outcome[*breakpointsOutput], error) {
	var none outcome[*breakpointsOutput]
	breaks := debug.LoadBreakpoints(s.root)
	conds := debug.LoadConditions(s.root)
	if in.File != "" {
		path, err := s.resolve(in.File)
		if err != nil {
			return none, err
		}
		if filepath.Ext(path) != ".go" {
			return none, fmt.Errorf("%s is not a Go file", in.File)
		}
		for _, l := range in.Lines {
			if l < 1 {
				return none, fmt.Errorf("line %d: lines start at 1", l)
			}
		}
		rel, err := filepath.Rel(s.root, path)
		if err != nil {
			return none, err
		}
		key := filepath.ToSlash(rel)
		breaks[key] = in.Lines
		// The file's conditions are replaced with its lines.
		conds[key] = map[int]string{}
		for _, c := range in.Conditions {
			if !slices.Contains(in.Lines, c.Line) {
				return none, fmt.Errorf("the condition of line %d has no breakpoint: add %d to lines", c.Line, c.Line)
			}
			conds[key][c.Line] = strings.TrimSpace(c.Condition)
		}
		if err := debug.SaveBreakpoints(s.root, breaks); err != nil {
			return none, err
		}
		breaks = debug.LoadBreakpoints(s.root)
		if err := debug.SaveConditions(s.root, breaks, conds); err != nil {
			return none, err
		}
		conds = debug.LoadConditions(s.root)
	} else if len(in.Lines) > 0 || len(in.Conditions) > 0 {
		return none, errors.New("lines and conditions need file")
	}
	out := &breakpointsOutput{Breakpoints: breaks}
	for file, lines := range conds {
		for line, cond := range lines {
			out.Conditions = append(out.Conditions, breakpointAt{File: file, Line: line, Condition: cond})
		}
	}
	sort.Slice(out.Conditions, func(i, j int) bool {
		a, b := out.Conditions[i], out.Conditions[j]
		return a.File < b.File || a.File == b.File && a.Line < b.Line
	})
	return outcome[*breakpointsOutput]{Result: out}, nil
}

type breakpointAt struct {
	File      string `json:"file,omitempty" jsonschema:"Go file, absolute or relative to the workspace root"`
	Line      int    `json:"line" jsonschema:"1-based line with a statement"`
	Condition string `json:"condition,omitempty" jsonschema:"Go expression in the line's scope, such as i == 10 or err != nil; the stop happens only when it is true"`
}

type debugRunInput struct {
	Dir            string         `json:"dir,omitempty" jsonschema:"module directory, absolute or relative to the workspace root; defaults to the root"`
	Package        string         `json:"package,omitempty" jsonschema:"main package relative to dir, such as . or ./cmd/server; defaults to ."`
	Config         string         `json:"config,omitempty" jsonschema:"name of a saved run configuration to use instead of dir and package; args are appended to its own"`
	Args           []string       `json:"args,omitempty" jsonschema:"command-line arguments for the program; with test, flags of the test binary such as -test.v"`
	Test           string         `json:"test,omitempty" jsonschema:"debug the package's tests instead of its program: a regular expression for the tests to run, such as ^TestLogin$, or . for all"`
	Breakpoints    []breakpointAt `json:"breakpoints,omitempty" jsonschema:"breakpoints for this run only, added to the saved ones; they are not saved"`
	TimeoutSeconds int            `json:"timeoutSeconds,omitempty" jsonschema:"give up after this long; default 60, maximum 600"`
}

type debugRunOutput struct {
	BuildFailed bool   `json:"buildFailed"`
	TimedOut    bool   `json:"timedOut" jsonschema:"the program neither stopped nor ended before the timeout"`
	Stopped     bool   `json:"stopped" jsonschema:"false when the program ran to its end without stopping"`
	Reason      string `json:"reason,omitempty" jsonschema:"why it stopped: breakpoint, exception, ..."`
	Detail      string `json:"detail,omitempty"`
	ExitCode    int    `json:"exitCode"`
	// Breakpoints says, per file relative to the workspace root, which
	// lines the debugger accepted.
	Breakpoints map[string][]debug.Breakpoint `json:"breakpoints"`
	Stack       []debug.Frame                 `json:"stack"`
	Locals      []debug.Variable              `json:"locals" jsonschema:"variables of the innermost frame; long values are cut"`
	Goroutines  []debug.Goroutine             `json:"goroutines,omitempty" jsonschema:"the program's goroutines at the stop, at most 100; current marks the one the stack is of"`
	Output      string                        `json:"output" jsonschema:"compiler and program output, truncated to its last lines when long"`
}

// Bounds on what one stop sends to the client.
const (
	maxDebugLocals = 100
	maxDebugValue  = 400
)

func (s *Server) debugRun(ctx context.Context, in debugRunInput) (outcome[*debugRunOutput], error) {
	var none outcome[*debugRunOutput]
	var rc runner.Config
	if in.Config != "" {
		if in.Dir != "" || in.Package != "" {
			return none, errors.New("config cannot be combined with dir or package")
		}
		configs, err := runconfig.Load(s.root)
		if err != nil {
			return none, err
		}
		c, ok := runconfig.Find(configs, in.Config)
		if !ok {
			return none, fmt.Errorf("no run configuration called %q", in.Config)
		}
		if rc, err = c.Runner(s.root); err != nil {
			return none, err
		}
		rc.Args = append(rc.Args, in.Args...)
	} else {
		dir, err := s.resolve(in.Dir)
		if err != nil {
			return none, err
		}
		if err := runner.CheckPackage(in.Package, false); err != nil {
			return none, err
		}
		rc = runner.Config{Dir: dir, Package: in.Package, Args: in.Args}
	}
	if in.Test != "" {
		if in.Config != "" {
			return none, errors.New("test cannot be combined with config: a run configuration is a program's")
		}
		if _, err := regexp.Compile(in.Test); err != nil {
			return none, fmt.Errorf("test is not a regular expression: %v", err)
		}
		rc.Args = append([]string{"-test.run", in.Test}, in.Args...)
	}
	timeout := defaultRunTimeout
	switch {
	case in.TimeoutSeconds < 0:
		return none, errors.New("timeoutSeconds must not be negative")
	case in.TimeoutSeconds > 0:
		timeout = min(time.Duration(in.TimeoutSeconds)*time.Second, maxRunTimeout)
	}

	// Every file is checked to be inside the workspace, the saved ones
	// too: the file that lists them can be edited by hand.
	breaks := map[string][]int{}
	conds := map[string]map[int]string{}
	saved := debug.LoadConditions(s.root)
	for rel, lines := range debug.LoadBreakpoints(s.root) {
		if path, err := s.resolve(filepath.FromSlash(rel)); err == nil {
			breaks[path] = lines
			conds[path] = map[int]string{}
			for l, c := range saved[rel] {
				conds[path][l] = c
			}
		}
	}
	for _, b := range in.Breakpoints {
		path, err := s.resolve(b.File)
		if err != nil {
			return none, err
		}
		if b.Line < 1 {
			return none, fmt.Errorf("%s: line %d: lines start at 1", b.File, b.Line)
		}
		breaks[path] = debug.Toggle(remove(breaks[path], b.Line), b.Line)
		if conds[path] == nil {
			conds[path] = map[int]string{}
		}
		// What is asked for this run replaces what was saved for the line.
		conds[path][b.Line] = strings.TrimSpace(b.Condition)
	}
	spots := map[string][]debug.Spot{}
	for path, lines := range breaks {
		spots[path] = debug.Spots(lines, conds[path])
	}

	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var text tail
	snap, err := debug.RunTo(runCtx, debug.Request{Config: rc, Test: in.Test != "", Breaks: spots}, func(out string, _ bool) {
		for _, line := range strings.Split(strings.TrimSuffix(out, "\n"), "\n") {
			text.add(line)
		}
	})
	res := &debugRunOutput{Breakpoints: map[string][]debug.Breakpoint{}, Stack: []debug.Frame{}, Locals: []debug.Variable{}}
	var build *debug.BuildError
	switch {
	case errors.As(err, &build):
		res.BuildFailed = true
		res.Output = build.Output
		return outcome[*debugRunOutput]{Result: res, Failed: true}, nil
	case errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil:
		res.TimedOut = true
	case err != nil:
		return none, err
	}
	res.Stopped, res.Reason, res.Detail, res.ExitCode = snap.Stopped, snap.Reason, snap.Detail, snap.ExitCode
	for file, bps := range snap.Breakpoints {
		if rel, err := filepath.Rel(s.root, file); err == nil {
			res.Breakpoints[filepath.ToSlash(rel)] = bps
		}
	}
	if snap.Stack != nil {
		res.Stack = snap.Stack
	}
	for i, v := range snap.Locals {
		if i == maxDebugLocals {
			break
		}
		if r := []rune(v.Value); len(r) > maxDebugValue {
			v.Value = string(r[:maxDebugValue]) + "…"
		}
		v.Ref = 0 // nothing here can open it
		res.Locals = append(res.Locals, v)
	}
	res.Goroutines = snap.Goroutines
	if len(res.Goroutines) > maxDebugLocals {
		res.Goroutines = res.Goroutines[:maxDebugLocals]
	}
	for i := range res.Goroutines {
		if r := []rune(res.Goroutines[i].Name); len(r) > maxDebugValue {
			res.Goroutines[i].Name = string(r[:maxDebugValue]) + "…"
		}
	}
	res.Output = text.String()
	return outcome[*debugRunOutput]{Result: res, Failed: res.TimedOut || (!res.Stopped && res.ExitCode != 0)}, nil
}

// remove returns lines without line.
func remove(lines []int, line int) []int {
	var out []int
	for _, l := range lines {
		if l != line {
			out = append(out, l)
		}
	}
	return out
}
