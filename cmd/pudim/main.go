// Command pudim is the Pudim: the desktop application, the CLI and
// the MCP server in one binary, all on the same internal packages.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"

	"github.com/gtcesar/pudim/internal/format"
	"github.com/gtcesar/pudim/internal/git"
	"github.com/gtcesar/pudim/internal/gotest"
	"github.com/gtcesar/pudim/internal/lsp"
	"github.com/gtcesar/pudim/internal/mcp"
	"github.com/gtcesar/pudim/internal/modules"
	"github.com/gtcesar/pudim/internal/permissions"
	"github.com/gtcesar/pudim/internal/process"
	"github.com/gtcesar/pudim/internal/product"
	"github.com/gtcesar/pudim/internal/runconfig"
	"github.com/gtcesar/pudim/internal/runner"
	"github.com/gtcesar/pudim/internal/search"
	"github.com/gtcesar/pudim/internal/toolchain"
	"github.com/gtcesar/pudim/internal/ui"
	"github.com/gtcesar/pudim/internal/watch"
	"github.com/gtcesar/pudim/internal/workspace"
)

// usageText names the command as {cmd} and the product as {name}; usage
// fills them in from the product metadata.
const usageText = `{name} — {slogan}

Usage:
  {cmd} open <path>            open a project directory, or a file in its project
  {cmd} open                   open the project opened last, or ask for one
  {cmd} run [pkg] [-- args]    build and run a main package of the project here
  {cmd} run -c <name> [-- args] run a saved configuration; extra args are appended
  {cmd} run --list             list saved run configurations (JSON, no env values)
  {cmd} build [pkg]            check that a package compiles
  {cmd} debug [pkg] [--test <regexp>] --break <file:line> [--if <condition>]... [-- args]
                                 run under dlv to the first stop; print stack and variables (JSON)
  {cmd} test [pkg] [-run re]   run tests (pkg defaults to ./...); -json for the full report
  {cmd} test -cover [pkg]      also say which statements the tests ran, file by file
  {cmd} test --at <file:line>  run only the test that line is in
  {cmd} search [-e] [-c] <text> find text in the project; -e regexp, -c case-sensitive
  {cmd} replace [-e] [-c] [-n] <text> <new>   replace in the project; -n only lists the files
  {cmd} format <file>...       lay files out: Go as gofmt, JSON, and the web's with the project's Prettier
  {cmd} files <name>           find files by name, best match first
  {cmd} watch [dir]            print each file as somebody creates, writes or removes it
  {cmd} symbols <file.go>      the declarations in a file (JSON)
  {cmd} symbols -w <name>      find declarations by name in the project (JSON)
  {cmd} references <file>:<line>:<col>   where the symbol there is used (JSON)
  {cmd} implementations <file>:<line>:<col>   what implements the interface or method there,
                             or the interfaces a type there satisfies (JSON)
  {cmd} hints <file> [from to]   what gopls can add to the lines: types of := variables,
                             parameter names, constant values (JSON)
  {cmd} actions <file>:<line>:<col>   fixes and rewrites gopls offers there
  {cmd} actions <file>:<line>:<col> --apply "<title>"   apply one of them
  {cmd} rename <file>:<line>:<col> <new> [-n]   rename it everywhere; -n only lists the files
  {cmd} git status             branch and changed files (JSON)
  {cmd} git diff [--staged] <file>
  {cmd} git changes <file>     lines that differ from the last commit (JSON)
  {cmd} git branches           local branches (JSON)
  {cmd} git switch <branch>    check out a branch; never forces
  {cmd} git branch <name>      create a branch here and switch to it
  {cmd} git merge <branch>     merge a local branch into this one; stops at conflicts (JSON)
  {cmd} git merge --status | --abort | --continue
                             a merge that stopped: what is left, give it up, commit it
  {cmd} git conflicts <file>   the conflicts marked in a file (JSON)
  {cmd} git resolve <file> ours|theirs|both [n]
                             keep one side, or both, of conflict n (all without n);
                             the file is staged when none is left
  {cmd} git log [-n N] [file]  recent commits (JSON)
  {cmd} git show <commit>      a commit's message and diff
  {cmd} git remotes            configured remotes, credentials removed (JSON)
  {cmd} git fetch              download what the remotes have; changes no file
  {cmd} git pull               fast-forward the branch to its upstream; never merges
  {cmd} git push [--plan]      push the branch, never forced; --plan only shows what would go (JSON)
  {cmd} modules list [-u]      list dependencies (JSON); -u also checks for updates
  {cmd} modules get <mod[@v]>  add a dependency or change its version (@none removes)
  {cmd} modules tidy           add missing and drop unused requirements
  {cmd} api list               collections, folders and requests of the API client (JSON)
  {cmd} api show <id>          a saved request (JSON); an id is collection/folder/request
  {cmd} api new collection <name>
  {cmd} api new request <id> <METHOD> <URL>
  {cmd} api send <id> [-e env] [-v name=value]... [-i] [-o file] [--json] [--yes]
                                 send it: body to stdout, status and checks to stderr; exit 1 if a check fails
                                 [--events N] [--listen seconds] say how long to listen to an event stream
                                 or a WebSocket (an address with ws:// or wss://); [-m text]... sends messages on one
  {cmd} api login <id> [-e env]   get the request's OAuth 2.0 token, in the browser if it takes one
  {cmd} api logout             forget the OAuth 2.0 tokens remembered on this machine
  {cmd} api run <id> [-e env] [-v name=value]... [--stop] [--json] [--junit file] [--yes]
                                 send every request of a collection or folder in order and check them
  {cmd} api routes [--json]    the HTTP routes the project's Go code registers, and their handlers
  {cmd} api routes import <collection>   add a request for each route the collection has none for
  {cmd} api handler <id>       where the Go function that answers a request is (file:line)
  {cmd} api code <id> [--lang go|gotest|curl] [-e env] [-o file]
                                 the request as code; gotest also takes a folder or a collection
  {cmd} api import <file|folder|-> [--format f] [--as name | --into collection] [--json]
                                 read a Postman, OpenAPI, Insomnia, Bruno or Pudim collection, or a curl command
  {cmd} api export <collection> [--format pudim|postman|openapi|insomnia|bruno|curl] [-o path]
                                 write a collection in that format; secrets go by name, never by value
  {cmd} api delete <id> [--yes]  a request; --yes for a folder or collection
  {cmd} api env list           environments; secrets by name only (JSON)
  {cmd} api env new <name> [--protected]
  {cmd} api env set <env> <name> <value>
  {cmd} api env secret <env> <name>   read a secret's value from standard input
  {cmd} api env unset <env> <name>
  {cmd} api history [-n N]     requests sent from this machine (JSON); "history clear" forgets them
  {cmd} db list                saved database connections (JSON, never a password)
  {cmd} db add <id> --driver mysql|mariadb|postgres|sqlite|sqlserver [--host h] [--port n] [--user u]
                                 [--database d] [--file f] [--name n] [--env development|staging|production]
                                 [--read-only] [--timeout seconds] [--global] [--password-stdin]
                                 [--tls require|verify-ca|verify-full] [--tls-ca f] [--tls-cert f --tls-key f] [--tls-name n]
                                 [--ssh user@host[:port]] [--ssh-key f]
                               save a connection, with the project or (--global) with your own
  {cmd} db password <id> [--ssh]   keep the password read from standard input in the system's credential store
  {cmd} db copy <id> <new>     duplicate a connection;  db remove <id>  deletes it and its password
  {cmd} db test <id>           connect and say what answered (JSON)
  {cmd} db import-env [--save] connections the project's .env describes; --save keeps them
  {cmd} db databases <id>      databases of the server (JSON)
  {cmd} db schemas|tables|routines|sequences <id> [-d database] [-s schema]
  {cmd} db describe <id> <table> [-d database] [-s schema]
  {cmd} db ddl <id> <table> [-d database] [-s schema]      the SQL that makes it (JSON)
  {cmd} db rows <id> <table> [--limit n] [--offset n] [--order column[:desc]]... [--where column op [value]]...
                                 a page of its rows; op is = != < <= > >= contains starts ends null notnull
  {cmd} db count <id> <table> [--where column op [value]]...   how many rows (reads the table)
  {cmd} db query <id> [-e sql] [-d database] [--max rows] [--yes] [--production]
                                 run SQL (from -e or standard input; several statements run in order on one
                                 connection); --yes for a DROP, a TRUNCATE, an ALTER or a change with no WHERE
  {cmd} db export <id> <table> [--format csv|json|jsonl|sql] [-o file] [--where col op [value]] [--order col[:desc]] [--limit n]
                                 write a table's rows, every one unless limited, to the file or to standard output
  {cmd} db export <id> -e sql [--format f] [-o file] [--name table]   write what a statement answers
  {cmd} db import <id> <table> <file|-> [--format csv|json|jsonl] [--yes] [--production]
                                 add a file's rows to a table, all or none; without --yes it only checks the file
  {cmd} db gen <id> [table...] [--package name] [--tags json,db,gorm|none] [-o file]
                                 Go structs for the tables named, or for all of them
  {cmd} db history <id> [--clear]   what was run on a connection, newest first (kept in your own directory)
  {cmd} db apply <id> <table> [--yes] [--production]   changes read from standard input as JSON:
                                 [{"kind":"update|insert|delete","key":{"id":{"text":"3"}},"set":{"name":{"null":true}}}]
                                 shows the SQL; --yes runs it, all or nothing; production wants --production too
                               columns, keys, indexes, constraints and triggers (JSON)
  {cmd} doctor                 show the Go installation and the tools the IDE uses
  {cmd} tools                  the same tools as JSON
  {cmd} tools install <name>[@version]   go install gopls, dlv or govulncheck
  {cmd} project inspect [dir]  describe the Go project in dir (JSON)
  {cmd} mcp serve [dir]        serve MCP over stdio, confined to dir
  {cmd} mcp permissions [dir]  show what MCP clients may do in dir
  {cmd} mcp permissions set <class> <allow|ask|deny> [dir]
                                 class: read, build, execute, dependencies, network, database or database-write
  {cmd} mcp log [-n N] [dir]   show the last N (default 30) MCP calls in dir
  {cmd} version

dir defaults to the current directory, pkg to ".".
`

var usage = strings.NewReplacer("{cmd}", product.Command, "{name}", product.Name, "{slogan}", product.Slogan).Replace(usageText)

func main() {
	// Settings saved under the product's earlier name carry over.
	product.MigrateUserConfig()
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	arg := func(i int, def string) string {
		if len(args) > i {
			return args[i]
		}
		return def
	}

	switch {
	case len(args) == 2 && args[0] == "open":
		// The window has no use for the context: with the signals back
		// to what they do by default, the system can end the program.
		stop()
		ui.Version = buildVersion()
		return ui.Run(args[1])

	case len(args) == 1 && args[0] == "open":
		// How the application's icon starts it: nobody said which project.
		stop()
		ui.Version = buildVersion()
		return ui.RunLast()

	case len(args) == 2 && args[0] == "run" && args[1] == "--list":
		configs, err := runconfig.LoadShared(".")
		if err != nil {
			return fail(err)
		}
		return printJSON(describeConfigs(configs))

	case len(args) >= 3 && args[0] == "run" && args[1] == "-c":
		if len(args) > 3 && args[3] != "--" {
			break
		}
		configs, err := runconfig.Load(".")
		if err != nil {
			return fail(err)
		}
		c, ok := runconfig.Find(configs, args[2])
		if !ok {
			return fail(fmt.Errorf("no run configuration called %q; see pudim run --list", args[2]))
		}
		root, err := filepath.Abs(".")
		if err != nil {
			return fail(err)
		}
		rc, err := c.Runner(root)
		if err != nil {
			return fail(err)
		}
		if len(args) > 4 {
			rc.Args = append(rc.Args, args[4:]...)
		}
		if unset := c.Unset(); len(unset) > 0 {
			fmt.Fprintf(os.Stderr, product.Command+": no value on this machine for: %s\n", strings.Join(unset, ", "))
		}
		res, err := runner.Run(ctx, rc, printOutput, nil)
		return exitCode(ctx, res, err)

	case len(args) >= 1 && args[0] == "run":
		pkg, progArgs, ok := splitRunArgs(args[1:])
		if !ok {
			break
		}
		res, err := runner.Run(ctx, runner.Config{Dir: ".", Package: pkg, Args: progArgs}, printOutput, nil)
		return exitCode(ctx, res, err)

	case len(args) >= 2 && args[0] == "api":
		if code, ok := runAPI(ctx, args[1:]); ok {
			return code
		}

	case len(args) >= 2 && args[0] == "db":
		if code, ok := runDB(ctx, args[1:]); ok {
			return code
		}

	case len(args) >= 1 && args[0] == "debug":
		if code, ok := runDebug(ctx, args[1:]); ok {
			return code
		}

	case (len(args) == 1 || len(args) == 2) && args[0] == "build":
		res, err := runner.Build(ctx, runner.Config{Dir: ".", Package: arg(1, "")}, "", printOutput)
		return exitCode(ctx, res, err)

	case len(args) >= 2 && args[0] == "search":
		q := search.Query{MaxResults: search.HardMax}
		rest := args[1:]
		for len(rest) > 1 && (rest[0] == "-e" || rest[0] == "-c") {
			q.Regexp = q.Regexp || rest[0] == "-e"
			q.CaseSensitive = q.CaseSensitive || rest[0] == "-c"
			rest = rest[1:]
		}
		if len(rest) != 1 {
			break
		}
		q.Text = rest[0]
		root, err := filepath.Abs(".")
		if err != nil {
			return fail(err)
		}
		res, err := search.Text(ctx, root, q)
		if err != nil {
			return fail(err)
		}
		for _, m := range res.Matches {
			rel, _ := filepath.Rel(root, m.File)
			fmt.Printf("%s:%d:%d: %s\n", rel, m.Line, m.Column, m.Text)
		}
		if res.Truncated {
			fmt.Fprintf(os.Stderr, product.Command+": stopped at %d matches\n", len(res.Matches))
		}
		if len(res.Matches) == 0 {
			return 1
		}
		return 0

	case len(args) == 1 && args[0] == "doctor":
		return doctor(ctx)

	case len(args) == 1 && args[0] == "tools":
		return printJSON(toolchain.Inspect(ctx))

	case len(args) == 3 && args[0] == "tools" && args[1] == "install":
		name, version, _ := strings.Cut(args[2], "@")
		tool, ok := toolchain.Lookup(name)
		if !ok {
			return fail(fmt.Errorf("unknown tool %q; known: gopls, dlv, govulncheck", name))
		}
		st, err := toolchain.Install(ctx, tool, version, func(line string) { fmt.Fprintln(os.Stderr, line) })
		if err != nil {
			return fail(err)
		}
		fmt.Printf("%s %s installed at %s\n", st.Name, st.Version, st.Path)
		return 0

	case (len(args) == 1 || len(args) == 2) && args[0] == "watch":
		// One line per change, as it happens, until interrupted: for a
		// script that rebuilds, or to see what an agent is touching.
		dir := "."
		if len(args) == 2 {
			dir = args[1]
		}
		var root string
		w, err := watch.Start(dir, func(changes []watch.Change) {
			for _, c := range changes {
				rel, err := filepath.Rel(root, c.Path)
				if err != nil {
					rel = c.Path
				}
				fmt.Printf("%s\t%s\n", c.Kind, filepath.ToSlash(rel))
			}
		})
		if err != nil {
			return fail(err)
		}
		root = w.Root()
		if w.Partial() {
			fmt.Fprintln(os.Stderr, "the project is too large to watch whole: some folders are not watched")
		}
		<-ctx.Done()
		w.Close()
		return 0

	case len(args) >= 2 && args[0] == "format":
		root, err := filepath.Abs(".")
		if err != nil {
			return fail(err)
		}
		failed := false
		for _, name := range args[1:] {
			path, err := filepath.Abs(name)
			if err != nil {
				return fail(err)
			}
			before, err := os.ReadFile(path)
			if err != nil {
				return fail(err)
			}
			after, err := format.Source(ctx, root, path, before)
			switch {
			case err != nil:
				fmt.Fprintf(os.Stderr, "%s: %v\n", name, err)
				failed = true
			case string(after) == string(before):
				fmt.Printf("%s\tunchanged\n", name)
			default:
				// Whole or not at all, and not over somebody's newer text.
				if err := workspace.Apply([]workspace.Change{{Path: path, Old: string(before), New: string(after)}}); err != nil {
					return fail(err)
				}
				fmt.Printf("%s\tformatted\n", name)
			}
		}
		if failed {
			return 1
		}
		return 0

	case len(args) >= 3 && args[0] == "replace":
		var q search.Query
		dry := false
		rest := args[1:]
		for len(rest) > 2 && (rest[0] == "-e" || rest[0] == "-c" || rest[0] == "-n") {
			q.Regexp = q.Regexp || rest[0] == "-e"
			q.CaseSensitive = q.CaseSensitive || rest[0] == "-c"
			dry = dry || rest[0] == "-n"
			rest = rest[1:]
		}
		if len(rest) != 2 {
			break
		}
		q.Text = rest[0]
		root, err := filepath.Abs(".")
		if err != nil {
			return fail(err)
		}
		changes, err := search.PlanReplace(ctx, root, q, rest[1], nil)
		if err != nil {
			return fail(err)
		}
		if !dry {
			if err := search.WriteChanges(changes); err != nil {
				return fail(err)
			}
		}
		total := 0
		for _, c := range changes {
			rel, _ := filepath.Rel(root, c.Path)
			fmt.Printf("%s\t%d\n", rel, c.Count)
			total += c.Count
		}
		verb := "replaced"
		if dry {
			verb = "would replace"
		}
		fmt.Fprintf(os.Stderr, "%s %d occurrence(s) in %d file(s)\n", verb, total, len(changes))
		if len(changes) == 0 {
			return 1
		}
		return 0

	case len(args) == 2 && args[0] == "files":
		files, _, err := search.Files(ctx, ".", args[1], 200)
		if err != nil {
			return fail(err)
		}
		for _, f := range files {
			fmt.Println(f)
		}
		if len(files) == 0 {
			return 1
		}
		return 0

	case len(args) == 2 && args[0] == "symbols":
		syms, err := lsp.FileSymbols(ctx, ".", args[1])
		if err != nil {
			return fail(err)
		}
		return printJSON(syms)

	case len(args) == 3 && args[0] == "symbols" && args[1] == "-w":
		syms, err := lsp.FindSymbols(ctx, ".", args[2])
		if err != nil {
			return fail(err)
		}
		return printJSON(syms)

	case (len(args) == 2 || len(args) == 4 && args[2] == "--apply") && args[0] == "actions":
		file, line, col, err := parsePlace(args[1])
		if err != nil {
			return fail(err)
		}
		title := ""
		if len(args) == 4 {
			title = args[3]
		}
		actions, plan, err := lsp.PlanActions(ctx, ".", file, line, col, title)
		if err != nil {
			return fail(err)
		}
		if title == "" {
			for _, a := range actions {
				fmt.Printf("%s\t%s\n", a.Kind, a.Title)
			}
			return 0
		}
		if err := lsp.WriteRewrites(plan); err != nil {
			return fail(err)
		}
		for _, r := range plan {
			fmt.Printf("%s\t%d\n", r.Path, r.Edits)
		}
		return 0

	case len(args) == 2 && args[0] == "references":
		file, line, col, err := parsePlace(args[1])
		if err != nil {
			return fail(err)
		}
		refs, err := lsp.FindReferences(ctx, ".", file, line, col)
		if err != nil {
			return fail(err)
		}
		return printJSON(refs)

	case len(args) == 2 && args[0] == "implementations":
		file, line, col, err := parsePlace(args[1])
		if err != nil {
			return fail(err)
		}
		refs, err := lsp.FindImplementations(ctx, ".", file, line, col)
		if err != nil {
			return fail(err)
		}
		return printJSON(refs)

	case (len(args) == 2 || len(args) == 4) && args[0] == "hints":
		from, to := 0, 0
		if len(args) == 4 {
			var err1, err2 error
			from, err1 = strconv.Atoi(args[2])
			to, err2 = strconv.Atoi(args[3])
			if err1 != nil || err2 != nil || from < 1 || to < from {
				return fail(errors.New("hints: from and to are line numbers, from first"))
			}
		}
		hints, err := lsp.FileHints(ctx, ".", args[1], from, to)
		if err != nil {
			return fail(err)
		}
		return printJSON(hints)

	case (len(args) == 3 || len(args) == 4 && args[3] == "-n") && args[0] == "rename":
		file, line, col, err := parsePlace(args[1])
		if err != nil {
			return fail(err)
		}
		plan, err := lsp.PlanRename(ctx, ".", file, line, col, args[2])
		if err != nil {
			return fail(err)
		}
		if len(args) == 3 {
			if err := lsp.WriteRewrites(plan); err != nil {
				return fail(err)
			}
		}
		for _, r := range plan {
			fmt.Printf("%s\t%d\n", r.Path, r.Edits)
		}
		return 0

	case len(args) == 3 && args[0] == "git" && args[1] == "changes":
		file, err := filepath.Abs(args[2])
		if err != nil {
			return fail(err)
		}
		data, err := os.ReadFile(file)
		if err != nil {
			return fail(err)
		}
		changes, err := git.Changes(ctx, ".", file, string(data))
		if err != nil {
			return fail(err)
		}
		if changes == nil {
			changes = []git.LineChange{}
		}
		return printJSON(changes)

	case len(args) == 2 && args[0] == "git" && args[1] == "branches":
		branches, err := git.Branches(ctx, ".")
		if err != nil {
			return fail(err)
		}
		return printJSON(branches)

	case len(args) == 3 && args[0] == "git" && (args[1] == "switch" || args[1] == "branch"):
		op := git.Switch
		if args[1] == "branch" {
			op = git.CreateBranch
		}
		if err := op(ctx, ".", args[2]); err != nil {
			return fail(err)
		}
		return 0

	case len(args) == 3 && args[0] == "git" && args[1] == "merge":
		switch args[2] {
		case "--status":
			state, err := git.GetMergeState(ctx, ".")
			if err != nil {
				return fail(err)
			}
			return printJSON(state)
		case "--abort":
			if err := git.AbortMerge(ctx, "."); err != nil {
				return fail(err)
			}
			return 0
		case "--continue":
			hash, err := git.FinishMerge(ctx, ".")
			if err != nil {
				return fail(err)
			}
			fmt.Println(hash)
			return 0
		}
		res, err := git.Merge(ctx, ".", args[2])
		if err != nil {
			return fail(err)
		}
		printJSON(res)
		if res.Outcome == git.Conflicted {
			return 1
		}
		return 0

	case len(args) == 3 && args[0] == "git" && args[1] == "conflicts":
		found, err := git.FileConflicts(ctx, ".", absPath(args[2]))
		if err != nil {
			return fail(err)
		}
		if found == nil {
			found = []git.Conflict{}
		}
		return printJSON(found)

	case (len(args) == 4 || len(args) == 5) && args[0] == "git" && args[1] == "resolve":
		index := -1
		if len(args) == 5 {
			n, err := strconv.Atoi(args[4])
			if err != nil || n < 1 {
				return fail(errors.New("git resolve: the conflict is a number, counted from 1"))
			}
			index = n - 1
		}
		left, err := git.ResolveFile(ctx, ".", absPath(args[2]), index, git.Side(args[3]))
		if err != nil {
			return fail(err)
		}
		fmt.Printf("%d conflicts left in %s\n", left, args[2])
		return 0

	case len(args) >= 2 && args[0] == "git" && args[1] == "log":
		rest, n := args[2:], 0
		if len(rest) >= 2 && rest[0] == "-n" {
			v, err := strconv.Atoi(rest[1])
			if err != nil || v <= 0 {
				break
			}
			n, rest = v, rest[2:]
		}
		path := ""
		switch len(rest) {
		case 0:
		case 1:
			if abs, err := filepath.Abs(rest[0]); err == nil {
				path = abs
			}
		default:
			fmt.Fprint(os.Stderr, usage)
			return 2
		}
		commits, err := git.Log(ctx, ".", n, path)
		if err != nil {
			return fail(err)
		}
		if commits == nil {
			commits = []git.CommitInfo{}
		}
		return printJSON(commits)

	case len(args) == 3 && args[0] == "git" && args[1] == "show":
		out, err := git.Show(ctx, ".", args[2])
		if err != nil {
			return fail(err)
		}
		fmt.Print(out)
		return 0

	case len(args) == 2 && args[0] == "git" && args[1] == "remotes":
		remotes, err := git.Remotes(ctx, ".")
		if err != nil {
			return fail(err)
		}
		return printJSON(remotes)

	case len(args) == 3 && args[0] == "git" && args[1] == "push" && args[2] == "--plan":
		plan, err := git.PlanPush(ctx, ".")
		if err != nil {
			return fail(err)
		}
		return printJSON(plan)

	case len(args) == 2 && args[0] == "git" && (args[1] == "fetch" || args[1] == "pull" || args[1] == "push"):
		op := map[string]func(context.Context, string) (string, error){"fetch": git.Fetch, "pull": git.Pull, "push": git.Push}[args[1]]
		out, err := op(ctx, ".")
		if out != "" {
			fmt.Fprintln(os.Stderr, out)
		}
		if err != nil {
			// The output above already says why, unless the error is
			// one of ours.
			if err.Error() != out {
				return fail(err)
			}
			return 1
		}
		return 0

	case len(args) == 2 && args[0] == "git" && args[1] == "status":
		st, err := git.GetStatus(ctx, ".")
		if err != nil {
			return fail(err)
		}
		return printJSON(st)

	case (len(args) == 3 || len(args) == 4 && args[2] == "--staged") && args[0] == "git" && args[1] == "diff":
		path := args[len(args)-1]
		if abs, err := filepath.Abs(path); err == nil {
			path = abs
		}
		diff, err := git.Diff(ctx, ".", path, len(args) == 4)
		if err != nil {
			return fail(err)
		}
		fmt.Print(diff)
		return 0

	case len(args) >= 1 && args[0] == "test":
		return runTests(ctx, args[1:])

	case len(args) >= 2 && args[0] == "modules":
		toStderr := func(l process.Line) { fmt.Fprintln(os.Stderr, l.Text) }
		switch {
		case args[1] == "list" && (len(args) == 2 || len(args) == 3 && args[2] == "-u"):
			list := modules.List
			if len(args) == 3 {
				list = modules.Updates
			}
			mods, err := list(ctx, ".")
			if err != nil {
				return fail(err)
			}
			return printJSON(mods)
		case args[1] == "get" && len(args) == 3:
			res, err := modules.Get(ctx, ".", args[2], toStderr)
			if err != nil {
				return fail(err)
			}
			return res.ExitCode
		case args[1] == "tidy" && len(args) == 2:
			res, err := modules.Tidy(ctx, ".", toStderr)
			if err != nil {
				return fail(err)
			}
			return res.ExitCode
		}

	case len(args) >= 2 && len(args) <= 3 && args[0] == "project" && args[1] == "inspect":
		p, err := workspace.Inspect(ctx, arg(2, "."))
		if err != nil {
			return fail(err)
		}
		return printJSON(p)

	case len(args) >= 2 && len(args) <= 3 && args[0] == "mcp" && args[1] == "serve":
		srv, err := mcp.NewServer(arg(2, "."), buildVersion(), mcp.Options{})
		if err != nil {
			return fail(err)
		}
		// stdout carries the protocol; nothing else may be written to it.
		if err := srv.Run(ctx); err != nil && ctx.Err() == nil {
			return fail(err)
		}
		return 0

	case len(args) >= 2 && len(args) <= 3 && args[0] == "mcp" && args[1] == "permissions":
		return showPermissions(arg(2, "."))

	case len(args) >= 5 && len(args) <= 6 && args[0] == "mcp" && args[1] == "permissions" && args[2] == "set":
		return setPermission(args[3], args[4], arg(5, "."))

	case len(args) >= 2 && args[0] == "mcp" && args[1] == "log":
		n, rest := 30, args[2:]
		if len(rest) >= 2 && rest[0] == "-n" {
			var err error
			if n, err = strconv.Atoi(rest[1]); err != nil || n < 1 {
				return fail(fmt.Errorf("-n wants a positive number, got %q", rest[1]))
			}
			rest = rest[2:]
		}
		if len(rest) > 1 {
			break
		}
		dir := "."
		if len(rest) == 1 {
			dir = rest[0]
		}
		return showLog(dir, n)

	case len(args) == 1 && args[0] == "version":
		fmt.Println(product.Command, buildVersion())
		return 0

	case len(args) == 1 && (args[0] == "help" || args[0] == "-h" || args[0] == "--help"):
		fmt.Print(usage)
		return 0
	}

	fmt.Fprint(os.Stderr, usage)
	return 2
}

func printJSON(v any) int {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return fail(err)
	}
	return 0
}

func fail(err error) int {
	fmt.Fprintln(os.Stderr, product.Command+":", err)
	return 1
}

// splitRunArgs parses "[pkg] [-- args...]".
func splitRunArgs(args []string) (pkg string, progArgs []string, ok bool) {
	for i, a := range args {
		if a == "--" {
			progArgs = args[i+1:]
			args = args[:i]
			break
		}
	}
	switch len(args) {
	case 0:
		return "", progArgs, true
	case 1:
		return args[0], progArgs, true
	}
	return "", nil, false
}

// printOutput sends compiler output and the program's stderr to our stderr,
// and the program's stdout to our stdout, so the command pipes like the
// program itself would.
func printOutput(o runner.Output) {
	if o.Stage == runner.StageRun && o.Stream == process.Stdout {
		fmt.Println(o.Text)
		return
	}
	fmt.Fprintln(os.Stderr, o.Text)
}

func exitCode(ctx context.Context, res runner.Result, err error) int {
	if ctx.Err() != nil {
		return 130 // interrupted
	}
	if err != nil {
		return fail(err)
	}
	return res.ExitCode
}

func showPermissions(dir string) int {
	root, err := permissions.WorkspaceKey(dir)
	if err != nil {
		return fail(err)
	}
	store, _, err := permissions.Open()
	if err != nil {
		return fail(err)
	}
	policy, err := store.Load(root)
	if err != nil {
		return fail(err)
	}
	fmt.Printf("MCP permissions for %s\n\n", root)
	for _, c := range permissions.Classes {
		fmt.Printf("  %-15s %-6s %s\n", c, policy.For(c), permissions.Describe(c))
	}
	fmt.Println("\nask: the MCP client must show you a prompt for each call; clients that cannot are refused.")
	return 0
}

func setPermission(class, decision, dir string) int {
	c, err := permissions.ParseClass(class)
	if err != nil {
		return fail(err)
	}
	d, err := permissions.ParseDecision(decision)
	if err != nil {
		return fail(err)
	}
	root, err := permissions.WorkspaceKey(dir)
	if err != nil {
		return fail(err)
	}
	store, _, err := permissions.Open()
	if err != nil {
		return fail(err)
	}
	if err := store.Set(root, c, d); err != nil {
		return fail(err)
	}
	fmt.Printf("%s: MCP clients may now %s: %s\n", root, permissions.Describe(c), d)
	return 0
}

func showLog(dir string, n int) int {
	root, err := permissions.WorkspaceKey(dir)
	if err != nil {
		return fail(err)
	}
	_, log, err := permissions.Open()
	if err != nil {
		return fail(err)
	}
	entries, err := log.Tail(n, root)
	if err != nil {
		return fail(err)
	}
	if len(entries) == 0 {
		fmt.Println("No MCP calls recorded for", root)
		return 0
	}
	for _, e := range entries {
		result := e.Status
		if result == "" {
			result = "-"
		}
		params, _ := json.Marshal(e.Params)
		fmt.Printf("%s  %-8s %-7s %-16s %-22s %s\n",
			e.Time.Local().Format("2006-01-02 15:04:05"), e.Outcome, result, e.Tool, e.Client, params)
		if e.Error != "" {
			fmt.Printf("    %s\n", e.Error)
		}
	}
	return 0
}

// absPath is a path given on the command line, from where the command
// was run and not from the repository's root.
func absPath(p string) string {
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return p
}

// cutLast cuts s around the last sep: a file name may hold one too.
func cutLast(s, sep string) (before, after string, found bool) {
	i := strings.LastIndex(s, sep)
	if i < 0 {
		return s, "", false
	}
	return s[:i], s[i+len(sep):], true
}

// missedText lists a file's lines no test ran, at most max runs of them.
func missedText(f gotest.FileCoverage, max int) string {
	ranges := f.MissedRanges()
	if len(ranges) == 0 {
		return ""
	}
	var parts []string
	for i, r := range ranges {
		if i == max {
			parts = append(parts, fmt.Sprintf("and %d more", len(ranges)-max))
			break
		}
		if r[0] == r[1] {
			parts = append(parts, strconv.Itoa(r[0]))
		} else {
			parts = append(parts, fmt.Sprintf("%d-%d", r[0], r[1]))
		}
	}
	return "  not run: " + strings.Join(parts, ", ")
}

func runTests(ctx context.Context, args []string) int {
	cfg := gotest.Config{Dir: "."}
	asJSON := false
	// at is file:line, the test to run alone.
	at := ""
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "-json":
			asJSON = true
		case args[i] == "-race":
			cfg.Race = true
		case args[i] == "-cover":
			cfg.Cover = true
		case args[i] == "--at" && i+1 < len(args):
			i++
			at = args[i]
		case args[i] == "-run" && i+1 < len(args):
			i++
			cfg.Run = args[i]
		case strings.HasPrefix(args[i], "-"):
			return fail(fmt.Errorf("test: unknown flag %s", args[i]))
		default:
			cfg.Packages = append(cfg.Packages, args[i])
		}
	}
	if at != "" {
		if cfg.Run != "" || len(cfg.Packages) > 0 {
			return fail(errors.New("test: --at chooses the test and its package; leave out -run and the packages"))
		}
		file, lineText, ok := cutLast(at, ":")
		line, err := strconv.Atoi(lineText)
		if !ok || err != nil {
			return fail(fmt.Errorf("test: --at wants file:line, got %q", at))
		}
		abs, err := filepath.Abs(file)
		if err != nil {
			return fail(err)
		}
		one, fn, err := gotest.AtFile(abs, line)
		if err != nil {
			return fail(err)
		}
		one.Race, one.Cover = cfg.Race, cfg.Cover
		cfg = one
		fmt.Fprintln(os.Stderr, "running", fn.Name)
	}
	var onTest func(gotest.Test)
	if !asJSON {
		onTest = func(t gotest.Test) {
			if t.Status == gotest.Fail {
				fmt.Printf("FAIL  %s  %s\n%s", t.Package, t.Name, t.Output)
			}
		}
	}
	report, err := gotest.Run(ctx, cfg, onTest)
	if err != nil {
		if ctx.Err() != nil {
			return 130
		}
		return fail(err)
	}
	if asJSON {
		printJSON(report)
	} else {
		if report.BuildOutput != "" {
			fmt.Print(report.BuildOutput)
		}
		for _, p := range report.Packages {
			fmt.Printf("%-4s  %s  (%d tests, %.2fs)\n", p.Status, p.Path, len(p.Tests), p.Seconds)
		}
		fmt.Println(report.Summary())
		if c := report.Coverage; c != nil {
			wd, _ := os.Getwd()
			for _, f := range c.Files {
				name := f.File
				if rel, err := filepath.Rel(wd, name); err == nil && filepath.IsLocal(rel) {
					name = rel
				}
				fmt.Printf("%5.1f%%  %s%s\n", f.Percent, name, missedText(f, 8))
			}
			fmt.Printf("coverage: %.1f%% of %d statements\n", c.Percent, c.Statements)
		}
	}
	if !report.OK() {
		return 1
	}
	return 0
}

// configInfo is a run configuration as shown to the outside: environment
// variables by name only.
type configInfo struct {
	Name    string   `json:"name"`
	Package string   `json:"package"`
	Args    []string `json:"args,omitempty"`
	WorkDir string   `json:"workDir,omitempty"`
	Env     []string `json:"env,omitempty"`
}

func describeConfigs(configs []runconfig.Config) []configInfo {
	out := make([]configInfo, 0, len(configs))
	for _, c := range configs {
		info := configInfo{Name: c.Name, Package: c.Package, Args: c.Args, WorkDir: c.WorkDir}
		for k := range c.Env {
			info.Env = append(info.Env, k)
		}
		sort.Strings(info.Env)
		out = append(out, info)
	}
	return out
}

// parsePlace reads "file:line:col", the form compilers print.
func parsePlace(s string) (file string, line, col int, err error) {
	bad := fmt.Errorf("expected <file>:<line>:<col>, got %q", s)
	j := strings.LastIndexByte(s, ':')
	if j < 0 {
		return "", 0, 0, bad
	}
	i := strings.LastIndexByte(s[:j], ':')
	if i <= 0 {
		return "", 0, 0, bad
	}
	if line, err = strconv.Atoi(s[i+1 : j]); err != nil {
		return "", 0, 0, bad
	}
	if col, err = strconv.Atoi(s[j+1:]); err != nil {
		return "", 0, 0, bad
	}
	return s[:i], line, col, nil
}

// doctor prints what a person needs to know when something does not work:
// which Go is in use and which tools are missing. It exits 1 if Go itself
// is missing, since nothing else can work then.
func doctor(ctx context.Context) int {
	env, err := toolchain.Environment(ctx, ".")
	if err != nil {
		return fail(err)
	}
	fmt.Printf("Go        %s (%s/%s)\n", strings.TrimPrefix(env.Version, "go"), env.GOOS, env.GOARCH)
	fmt.Printf("go        %s\n", env.Go)
	fmt.Printf("GOROOT    %s\n", env.GOROOT)
	fmt.Printf("GOPATH    %s\n", env.GOPATH)
	onPath := ""
	if !env.BinDirOnPath {
		onPath = "  (not on PATH; " + product.Name + " finds tools there anyway)"
	}
	fmt.Printf("tools in  %s%s\n\n", env.BinDir, onPath)
	for _, st := range toolchain.Inspect(ctx) {
		switch {
		case !st.Installed:
			fmt.Printf("%-12s missing    %s\n%14sinstall: pudim tools install %s\n", st.Name, st.Purpose, "", st.Name)
		default:
			version := st.Version
			if version == "" {
				version = "unknown version"
			}
			fmt.Printf("%-12s %-10s %s\n%14s%s\n", st.Name, version, st.Purpose, "", st.Path)
		}
	}
	return 0
}
