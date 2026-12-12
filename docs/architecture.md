# Architecture

## Shape

```
cmd/pudim          one binary: `open`, `run`, `build`, `modules`, `project inspect`, `mcp serve`
internal/ui        GTK4 front end (the only package that imports GTK)
internal/mcp       MCP server: tools are adapters over the packages below
assets             artwork: icon, wordmark, mascot, splash; embedded where the IDE uses it
internal/database  saved database connections, opening them, reading the catalogue
internal/apiclient saved HTTP requests, environments, variables and sending them
internal/goroutes  the HTTP routes a project's Go code registers, read from its syntax
internal/apiexchange  collections in other tools' formats: curl, Postman, OpenAPI, Insomnia, Bruno
internal/product   the product's names and identifiers, and the move from the earlier name
internal/lsp       gopls client, JSON-RPC over stdio
internal/runconfig named run configurations; env values kept local
internal/runner    build and run main packages; parse compiler diagnostics
internal/git       status, diff, stage and commit through the git command
internal/gotest    run go test -json and build a report of the results
internal/modules   dependencies through go list -m, go get and go mod tidy
internal/permissions  what MCP clients may do per workspace; audit log
internal/workspace questions about a Go project, answered by the go command
internal/watch     the project's files as other programs change them
internal/process   external commands: streaming output, cancellation, tree kill
```

The GUI, the CLI and the MCP server are three front ends over one set of
packages. `pudim project inspect` and the MCP tool `project_inspect` both
call `workspace.Inspect`; neither contains logic of its own. New features
follow the same rule, so anything a person can do in the window an agent can
do over MCP.

Packages are added when there is code for them. The longer list in the
original brief (sdk, modules, runner, git, workflow, database, ...) is the
roadmap, not the current tree.

## Phase 0 findings (macOS 26, Apple Silicon, Go 1.27)

Measured on the development machine with GTK 4.24, GtkSourceView 5.22 and
gotk4 at an unreleased commit (v0.4.2 pre-release).

| Measure | Result | Target |
|---|---|---|
| Clean build | 48 s | — |
| Incremental build | 2.3 s | — |
| Time to first idle after window present | 0.2–0.5 s | ~1 s |
| Peak RSS, one window with one editor | 137 MB | < 100 MB |
| Binary size | ~22 MB | — |
| gopls ready after opening a file | 73 ms | — |
| Completion, cold / warm | 167 ms / 5 ms | < 200 ms warm |

### What works

- gotk4 builds and runs on macOS ARM64 with Homebrew's GTK stack. Build
  requires `gobject-introspection` in addition to GTK itself.
- GObject interfaces can be implemented in Go. The completion provider is a
  Go subclass registered with `coreglib.RegisterSubclass`, and the native
  GtkSourceView popup shows gopls proposals.
- The official MCP Go SDK serves over stdio and its in-memory transport lets
  tests drive the server through a real client session.

### Known costs and risks

1. **gotk4 has no regular releases.** gotk4-sourceview requires a gotk4
   pseudo-version, not a tag. We depend on a binding whose pace we do not
   control. A no-cgo alternative (puregotk) has not been evaluated yet.
2. **Completion populates synchronously.** The binding exposes only the
   synchronous `populate` virtual function, so the gopls request blocks the
   GTK main loop, bounded to 500 ms. Making it asynchronous means working
   around the binding.
3. **Binding rough edges.** Returning nil from `PopulateFinish` segfaults
   (leave it unset instead). Proposals come back from C as the interface
   wrapper type, not the Go subclass, so per-proposal data is looked up by
   native pointer.
4. **Memory is above target** with a single editor. The GTK renderer choice
   is the first thing to investigate.
5. **GTK4 on macOS is second-class.** GDK logs frame-timing warnings during
   normal use and an assertion on window close. They are harmless so far.
   The look is GTK's, not the system's.
6. **Some GObject properties cannot be set from Go.** `SetObjectProperty`
   panics on a `GdkRGBA` value, so a text tag's underline colour is out of
   reach; warnings use a plain underline instead of an amber squiggle. There
   is also no constructor for `GtkAlertDialog`.
7. **Not yet validated:** an integrated terminal (VTE has no Windows port),
   self-contained packaging on any platform, and anything at all on Linux or
   Windows. `internal/process` has a Windows code path that has never run.

## Editor window

`internal/ui` builds one window per project: a file tree
(`GtkListView` over a `GtkTreeListModel`, directories read on first
expansion), a notebook of documents, and one gopls client shared by every Go
document. Reading, validating and writing files is done by
`internal/workspace`, which refuses binary or oversized files and saves
atomically through a temporary file.

`PUDIM_SELFTEST=1 pudim open <scratch project>` drives the window
programmatically and prints what happened. It is the regression check for UI
behaviour until there is a proper GUI test harness. It cannot judge
appearance, keyboard shortcuts or the unsaved-changes dialogs.

`PUDIM_TOUR=<folder> pudim open <scratch project>` is for appearance: the
window walks through its pages, tabs and dialogs, runs the tests with
coverage, a merge that conflicts and the debugger, and saves a PNG of
each state in the folder (`internal/ui/tour.go`). GTK draws the pictures
from the widgets, so it works with the display off or locked. The
project needs a branch called `feature` that conflicts with the current
one. Popovers and menus are not in the pictures, and nothing is clicked:
what a click does is the self-test's to check, and a person's.

What GtkSourceView does by itself is turned on in
`internal/ui/sourceview.go`: indentation keys, the drawing of white
space, the minimap, snippets (the IDE's own are embedded and written to
the `snippets` folder of the user's configuration, which is on the
snippet manager's search path), the words of the file as completions
outside Go, and joining, sorting and changing the case of lines. How a
file indents is found by `textedit.DetectIndent`. gopls is told the
editor takes snippets, so a completed function arrives with places to
fill in (`lsp.CompletionItem.IsSnippet`); `Plain` is the same text for
whoever has no snippets. GtkSourceView has one cursor: several at once
are not offered.

gopls drives four editor features. Diagnostics arrive as notifications,
are underlined in open documents and listed in the Problems tab, merged with
the compiler's problems from the last build (`problemSet`: gopls is fresher,
so it wins wherever it has spoken about a file). Saving a Go file first asks
gopls to organize imports and format it; code that does not parse is saved as
typed. F12 jumps to a definition, and files outside the project, such as the
standard library, open read-only.

LSP columns are UTF-16 code units, the compiler's are bytes and GTK offers
both bytes and characters. All conversion goes through `lsp.UTF16ToByte` and
`lsp.ByteToUTF16`; edits from gopls are applied by `lsp.ApplyEdits` to the
text and then written into the buffer as the smallest differing span.

Not built yet: split views, hover, find references, rename,
navigation history, and incremental document sync (every edit sends the whole
document to gopls). Completion waits for gopls on the main thread, bounded
by a short timeout.

Saving does not hold the window. `window.saveThen` asks gopls to organize
imports and to format from another goroutine (`document.formatThen`),
applies each answer back on the main thread and then writes the file. An
answer is about the text as it was when the question was asked: if the
user typed meanwhile it is dropped and the text is written as it is,
unformatted until the next save. A second save while one waits joins it.
What needs the files on disk first (run, build, test, debug, merge, mark
as resolved, closing) goes through `savedOr` or `saveAllThen`, which save
every unsaved tab at once and then call the caller again, so its own
conditions are looked at as they are by then. Without gopls, or for a
file that is not Go, all of it still happens before the call returns.

## Running programs

`internal/runner` always builds to a binary in the user cache and then
executes it, instead of `go run`. Compiler output stays separate from program
output, the program's own exit code is reported, and Stop signals the
program's process group rather than a wrapping go command. Quitting the IDE
stops a running program and waits for it to be gone.

The toolbar saves modified documents before building, so what runs is what
is on screen. Output reaches the view in batches, one main-loop callback per
burst, and the view keeps the last 10 000 lines.

Not built yet: saved run configurations (arguments, environment, build
flags), several programs at once, Restart, stdin for the running program, and
exposing run and build over MCP. That last one waits for the permission
model: letting an agent execute project code is exactly what the confirmation
rules are for.

## Hover and themes

Hovering asks gopls for `textDocument/hover` as plain text and shows it in
a tooltip. GTK queries tooltips synchronously and often, so the query never
waits: the answer is fetched in the background, cached per word and
document version, and GTK is asked to query again when it arrives.

The editor theme is any installed GtkSourceView style scheme. The window
chrome follows the scheme's light or dark variant. The choice is the first
entry in `pudim/settings.json` in the user's configuration directory
(`internal/settings`).

## Code folding

GtkSourceView 5 has no folding, so `internal/ui/folding.go` builds it from
what the toolkit does have: a text tag with `invisible` set hides the lines
of a collapsed block, and a column of the gutter shows `[-]` where a block
can be collapsed and `[+]` where one is. With the pointer on a `[-]` the
block's lines stand out. What is hidden is whole lines, each with its
line break; a line whose break alone is visible would be an empty row.

The line numbers are a gutter column of the project's too, which the
settings can hide. GtkSourceView's own numbers every line of the buffer,
hidden or not, and wrote the numbers of a collapsed block on top of each
other. The
blocks come from gopls (`textDocument/foldingRange`, whole lines only),
refreshed 400 ms after typing stops. Folding changes no text and does not
mark the file modified.

Hidden text is never left unreachable: collapsing moves a cursor that was
inside to the visible first line, jumping to a definition or a problem
expands whatever hides the target, and a hidden region whose block was
edited away is expanded on the next refresh.

Limitations: one tag serves all blocks, so expanding an outer block also
expands blocks collapsed inside it; there is no fold-all or unfold-all;
folds are not remembered when a file is closed; files without gopls (not
Go, or gopls missing) have no folding.

## Code actions

Alt+Enter asks gopls what it can do at the cursor or selection: fix a
diagnostic ("Create variable y"), rewrite what is there ("Fill P",
"Extract variable"), or tidy the file ("Organize Imports"). Fixes come
first in the menu.

- Diagnostics are kept exactly as the server sent them (`Diagnostic.Raw`)
  and handed back with the request, since fixes hang off them.
- Many actions arrive without their edit; `Client.Edits` asks for it with
  `codeAction/resolve` only when the action is chosen.
- Only actions that change code are listed. gopls also offers ones that
  open a browser page or another view (documentation, assembly, free
  symbols); this editor has nowhere to show those. Actions that create or
  move files, such as "Add test for f", are refused when chosen.
- Applying goes through `PlanRewrites` and the same path as rename: open
  tabs change in place as one undoable step, and a confirmation comes
  first if a file that is not open would be rewritten.

`pudim actions <file>:<line>:<col>` lists them and `--apply "<title>"`
applies one; it starts its own gopls and waits up to four seconds for the
diagnostics a fix depends on. Not offered over MCP, which writes no source.

Known limitations: no light-bulb hint that actions exist at a place, and
the menu is opened by keyboard only.

## Window layout

The window is a header, a body and a status line.

- **Header**: project name, a button that opens the go-to prompt, the run
  target with Run / Stop / Build / Test, a settings menu (editor theme) and
  the toggle for the right-hand panel. It is the window's title bar, so
  there is no second, system-drawn bar above it.
- **Rail**: one button per sidebar page (Project, Search, Git, Outline,
  Modules). The sidebar itself is a stack; the rail and the page title
  follow it however a page came to be shown.
- **Centre**: the editor tabs, or a welcome page listing the main
  shortcuts while no file is open. A tab shows the file's icon and name;
  the label is given the name's width, since an ellipsizing label on its
  own asks for none and the tab showed only "…".
- **Right panel**: a summary of the Go side (SDK, module, GOROOT and
  GOPATH, tools). It shows what the Environment tab and the Modules page
  already know and links to them; it can be hidden.
- **Bottom**: the tool tabs, each with an icon.

Three dividers (sidebar, bottom, right panel) are wide enough to see and
drag, and their positions are part of the session.

Icons are Lucide's (ISC licence, `internal/ui/icons/LICENSE`), embedded in
the binary. Icon names from the desktop theme are not used for the
interface: which exist varies by system, and on macOS several were drawn
as broken images. Lucide icons are outlines in `currentColor`, which GTK's
symbolic recolouring does not handle, so `icons.go` writes the colour into
the SVG and redraws every icon in use when the window turns light or dark.
`style.go` holds the one stylesheet that decides spacing and type sizes.

On a first run the theme follows the system's light or dark appearance;
after that it is whatever the user picked.

Not there, because nothing exists behind them yet: a terminal, a debugger,
switching Go versions and build targets.

## Session

`internal/session` remembers, per project, which files were open and
where the cursor was in each, which tab was in front, the sidebar page,
the window size and the two divider positions. It lives in
`.pudim/local/session.json` (mode 0600), next to the run environment
values and equally outside version control; `workspace.LocalDir` creates
that directory with its own `.gitignore`.

The state is saved when a tab opens or closes and when the window closes,
and restored when the project is opened; a file named on the command line
opens in addition and ends up in front. Only names and positions are
stored, never file contents: unsaved text is not kept. Files outside the
project, such as the standard library reached by go-to-definition, are
not recorded. On load, paths that are absolute or leave the project are
dropped, missing files are skipped silently, and a damaged file means an
empty session, never a failure to open the project.

This is window state, so it has no command-line or MCP counterpart.

Known limitations: collapsed blocks, the bottom tab in front and scroll
positions other than the cursor's are not remembered.

## Replace

In one file, replacing is GtkSourceView's: the find bar's Replace and All
act on the buffer, and All is a single undoable action.

Across the project, `search.PlanReplace` computes the new contents of
every affected file without writing anything. It considers the same files
as text search, counts every occurrence on a line, matches per line so
line endings survive, and takes the replacement literally unless the
query is a regular expression, in which case `$1` and `${name}` refer to
groups. Unsaved editor buffers are replaced as they are in the editor.

The Search page shows the totals and asks before applying. Applying uses
the same path as rename: open tabs are edited in place and left unsaved,
other files are rewritten on disk atomically with their permissions kept.
`pudim replace` writes directly; `-n` lists what would change. A plan
that would touch more than 2000 files is refused as a likely mistake.

Over MCP it is `text_replace`, in the `edit` class, which asks by
default; the query and the replacement are not written to the audit log.

Known limitations: no per-match preview or exclusion, no whole-word
option, and no way to limit the replacement to a folder or file type.

## Outline and go to

gopls supplies declarations in two forms, both turned by `internal/lsp`
into `Symbol` values with 1-based lines and byte columns: the nested
outline of one document, and a by-name search across the workspace.
Workspace results are cut down to files under the project root, since
gopls also answers with the standard library and dependencies.
`search.Files` finds files by name with the same exclusions as text
search (hidden files, vendor, node_modules).

- The Outline page asks only while it is visible, follows the tab in
  front, and refreshes half a second after typing stops. While a file does
  not parse it keeps the last good outline instead of going blank.
- The go-to prompt lists matching files first and then declarations, the
  latter only when gopls is running and the query has two letters or more.
- `pudim symbols` and the MCP tool `go_symbols` start a gopls per call
  and read the disk; `find_files` needs no gopls.

Known limitations: the outline has no filter and does not highlight the
declaration the cursor is in; the go-to prompt has no keyboard movement
from the entry into the list beyond Tab, Enter opens the first result.

A document symbol also carries `Doc`, the comment above the declaration.
gopls does not send it with the symbols, so `docAbove` reads it from the
text: the run of `//` lines, or the `/* */` block, that ends on the line
before, with `//go:` directives left out. The Outline shows it in the
row's tooltip above the signature.

## Formatting and other languages

`internal/format` lays a file out with the tool of its language and
reimplements none: `go/format` for Go, `encoding/json` for JSON, and the
project's own Prettier, started through `internal/process` with the text
on standard input, for the languages of the web. A project without
Prettier gets `ErrNoPrettier`, never a global one. In the editor a Go
file still goes through gopls, which also organizes the imports. The MCP
tool `file_format` is in the `edit` class and takes Go and JSON only:
starting Prettier is running a program of the project, which that class
does not do.

Grammars GtkSourceView lacks (Vue, Svelte, `.env`) are embedded from
`internal/ui/languages`, written to the user's cache folder and added to
the language manager's search path by `languages()`, which every caller
uses instead of the default manager: the path can only grow before the
manager's first use. They colour and do nothing else.

Known limitations: expressions between braces in Vue and Svelte
templates are not read as JavaScript; Svelte needs the project to have
Prettier's plugin for it; JSON with comments is refused.

## Editing aids

`internal/textedit` holds text operations that need no widget
(`ToggleLineComments`, `CommentMarker`); the editor applies their result.
`lsp.Client.SignatureHelp` asks gopls for the call around a position;
`internal/ui/signature.go` shows it in a popover that never takes focus.
`internal/ui/diskwatch.go` keeps open tabs in step with their files; see
"Changes made outside" below.

## Git remotes

`internal/git/remote.go` holds `Fetch`, `Pull`, `PlanPush` and `Push`.
The rules are in the functions, not in the front ends: pull is
`--ff-only`, push names full refs on both sides and has no force option,
and prompts are impossible (`GIT_TERMINAL_PROMPT=0`, ssh in batch mode
unless the user configured their own ssh command), so a missing
credential is an error rather than a hang. Everything these functions
return passes through `Redact`, which strips the user part of URLs.

`PlanPush` exists so a front end can show what a push would do before
doing it; the window asks, the CLI treats the typed command as the
answer. Nothing here is exposed to MCP: a push leaves the machine with
the user's credentials, which an agent should not trigger.

## Debugger

`internal/debug` speaks the Debug Adapter Protocol to `dlv dap` over a
local TCP connection. Like gopls, dlv is a long-lived protocol server, so
the package owns its process (own process group; `Stop` disconnects, then
kills what is left) instead of using `internal/process`. The debug binary
is built in a private temporary folder, never in the project.

`Start` builds and loads the program, `SetBreakpoints` and `Run` follow,
and events (stopped, output, exited, terminated) arrive in order on one
goroutine. `RunToStop` is the one-shot form used by `pudim debug`.
`Evaluate` can call functions of the program, so it is for the person at
the keyboard and must not be offered to MCP clients.

In the window, `internal/ui/debugpanel.go` is the adapter: a margin
column per Go document for breakpoints, the Debug tab, and the controls.
A debug session takes the run panel's place as "the thing running", so
Stop and closing the window end it the same way; on close the session is
stopped synchronously, because nothing asynchronous would finish.
Breakpoints are stored by `internal/debug` (`LoadBreakpoints`,
`SaveBreakpoints`), not by the UI.

## Brand, splash and terminal

The `assets` package holds the artwork and embeds the drawings the IDE
shows; `assets/branding/NOTICE` says whose they are and `assets/README.md`
lists the files, the palette and what each system needs. The splash is one
SVG, `assets/branding/pudim-splash.svg`, filled in at start (`splash.go`)
so its layout does not depend on widget allocation. The header mark is the
application icon (`brand.go`).

The Terminal tab has two forms behind one small interface
(`terminalTab`, `vterm.go`). The default is a real terminal: VTE's GTK 4
widget, reached through `internal/ui/vte`, a hand-written cgo binding of
the dozen calls needed, because gotk4 has none. The widget pointer is
handed to gotk4 as a plain `GtkWidget`. The shell runs in a
pseudo-terminal VTE owns, so it does not go through `internal/process`;
closing the window hangs it up. Built with `-tags novte`, on Windows, or
with `PUDIM_TERMINAL=plain`, the tab is the older console
(`terminal.go`), which runs each command through `internal/process` with
no TTY. Either way it is deliberately GUI-only; arbitrary command
execution is never offered to MCP clients.

## Environment and tools

`internal/toolchain` reports the Go installation (`go env`) and the three
tools the IDE relies on: gopls, dlv and govulncheck. A tool is looked for
on PATH and then where `go install` puts binaries, because a desktop
application rarely inherits a shell's PATH. Versions are read from the
build information inside each binary; nothing is executed to find out.

Installing is `go install <package>@latest`, nothing more. It writes one
binary into GOBIN (or GOPATH/bin). It does not touch the Go installation,
PATH or shell configuration, and it happens only after the user confirms a
dialog that shows the exact command and the destination, or types
`pudim tools install <name>`. The package paths are fixed in the code;
the version, when given, must be `latest` or a semantic version.

Over MCP, `go_tools` says which tools are installed and their versions,
without paths. Installing is not offered to MCP clients.

Not built yet: installing or switching Go versions, checking whether a
newer version of a tool exists before updating, and using dlv and
govulncheck themselves.

## References and rename

gopls answers both; `internal/lsp` turns the answers into things a front
end can use without knowing the protocol: references as 1-based lines with
byte columns and the line's text, and a rename as a plan of whole new file
contents (`PlanRewrites`).

- A rename is planned completely before anything changes. The plan fails
  as a whole if an edit does not fit its file or reaches a file outside the
  project (through a symbolic link included), so the standard library and
  dependencies cannot be rewritten.
- In the window, files open in tabs are changed in their buffers, as one
  undoable step each, and left unsaved. Files that are not open are
  rewritten on disk; because the editor cannot undo that, the window asks
  first whenever a rename touches such a file. Version control is the way
  back for those.
- Unsaved buffers are what the plan is computed against, not the disk.
- `pudim rename` writes every file directly; `-n` lists what would
  change. `pudim references` and the MCP tool `go_references` read the
  disk and start a gopls of their own for each call, which costs a few
  seconds. Over MCP, `go_rename` and `go_action_apply` write through the
  same plan, in the `edit` class, which asks by default; every file of a
  plan is checked against the workspace before the first is written.

Implementations (`textDocument/implementation`) follow the same three
routes as references: `lsp.FindImplementations`, `pudim implementations`,
`go_implementations`, and ⌘F12 in the window. gopls answers with an
error for a symbol that cannot have any, and that text is what is shown.

Inlay hints: gopls gives none unless its settings name the kinds, so
`Start` sends them as initialization options (variable types of `:=`
and `range`, parameter names, constant values, composite literal
fields). `Client.InlayHints` turns positions into byte columns, names
the variable a type hint is about, and drops what the server returns
outside the lines asked for (it answers for whole declarations).
GtkSourceView cannot draw inside a line, so the window shows them with
its annotations, one text after the end of each line, built by
`lsp.LineHints`. That needs GtkSourceView 5.18.

Known limitations: renaming a package, which moves files, is refused;
there is no preview of the individual edits.

A plan that spans files, from a rename, a quick fix or a replacement, is
applied whole or not at all, by `workspace.Apply` for the command line,
the MCP server and the window alike. Each plan carries the text it was
worked out from; a file or a tab that is no longer that text, because an
agent or another editor wrote it meanwhile, stops the plan before
anything is touched, and a write that fails part way puts back the files
already written. The comparison and the writes are not one step: a file
written in the instant between them is still overwritten.

## Run configurations

A run configuration names a main package with arguments, a working
directory and environment variables. `internal/runconfig` stores it in two
files:

- `.pudim/run.json` is meant to be committed. It has everything except
  the values of environment variables: only their names.
- `.pudim/local/run-env.json` (mode 0600) has the values. The directory
  carries its own `.gitignore` containing `*`, so it stays out of version
  control whatever the project's ignore rules say.

The split exists because a run environment is where database passwords and
API keys end up, and the rule is that credentials are never written to
shareable files. Someone who clones the project gets the configuration and
a notice listing the variables that have no value on their machine.

`run.json` arrives with the repository, so it is validated like outside
input: an entry whose package is not a pattern inside the project, whose
working directory leaves it, or whose variable names are malformed is
dropped on load. The working directory is checked again with symbolic links
resolved when a run starts.

Arguments are split shell-style (quotes and backslashes) with nothing
expanded. The environment also applies to the build step.

Over MCP, `run_config_list` reads only the committed file and returns
variable names, never values. `app_run` accepts a configuration name and
then runs with its environment; that needs the execute permission, under
which the program could read those values anyway.

Not built yet: build flags and tags per configuration, running several
programs at once, and compound configurations.

## Git

`internal/git` drives the `git` command for the everyday loop: status
(porcelain v2), the diff of one file, stage, unstage, commit. It contains
nothing that pushes, pulls, rewrites history or discards work, so there is
no destructive operation to confirm yet; those arrive with their
confirmations when they are built.

- Paths are checked to be inside the repository and passed after `--` as
  `:(literal)` pathspecs, so a file called `--all` or `*.txt` is only that
  file. The commit message goes as `--message=<text>`.
- git runs with prompts and editors disabled: a command that needs a
  password fails instead of hanging. Commits run the repository's hooks.
- A commit is made only by the Commit button, takes only what is staged,
  and never saves editor buffers first; unsaved edits are simply not in it.

Over MCP only reading is exposed. `git_diff` takes one file and refuses
hidden files and symbolic links, for the same reason search skips them.

Branches, history and discard came next:

- `Switch` checks out an existing local branch and `CreateBranch` starts
  one at the current commit. Neither forces: when uncommitted changes
  would be overwritten Git refuses and the refusal is shown. Names are
  validated by Git and may not start with `-`.
- `Log` lists commits and `Show` returns one commit's message and diff;
  `Show` accepts only a commit id, never a name.
- `Discard` is the one destructive operation. It restores the unstaged
  change of tracked files from the index and leaves staged changes alone.
  Untracked files are refused: Git has no copy, and deleting belongs to
  the file tree, which has the trash. The window always asks first, and
  it exists only in the window: not on the command line, not over MCP.
- After a switch or a discard the file tree is re-read and every tab
  without unsaved edits is reloaded; tabs with unsaved edits keep them.

Over MCP, `git_log` joins the read-only tools. Commit diffs (`Show`) are
not exposed there, because a commit may contain a hidden file's contents.

Change marks: `git.Changes` compares a file's current text, saved or
not, with its version in the last commit and returns runs of added,
modified and deleted lines. Git does the comparing (`diff --no-index
--unified=0` on two files in a private temporary directory), so there is
no diff algorithm of our own. The editor shows the result in a narrow
gutter column, green for added, blue for modified, a red line where lines
were removed; it is recomputed half a second after typing stops and after
anything on the Git page. `pudim git changes <file>` prints the same.
Files the last commit does not have get no marks, and neither do files
over 2 MB. The marks cannot be clicked yet to see or revert the old text.

Not built yet: push, pull, fetch, remote branches, deleting or merging
branches, staging individual hunks, conflict resolution, and change
colours in the file tree.

## File operations

Creating, renaming and deleting go through `internal/workspace`
(`CreateFile`, `CreateDir`, `Rename`, `Remove`), which holds the rules:
every path is checked against the project root with symbolic links
resolved, names are validated, nothing is ever overwritten, and the root
itself cannot be renamed or removed. There is no CLI or MCP front end for
these on purpose: a shell already does it, and agents writing files need a
permission class that does not exist yet.

In the window, delete means the system trash (GIO), after confirmation;
only if the trash is unavailable is permanent deletion offered, in a second
dialog that says so. Renaming moves open tabs with it, unsaved edits
included, and tells gopls. It does not update references in code.

The tree re-reads the directories it has shown after each operation and
whenever the window regains focus, changing only the rows that differ so
expanded folders stay expanded. Changes made by other programs arrive
through the watcher, described next.

## Changes made outside

An agent, git in a terminal or a generator writes files while the window
stays in front. `internal/watch` follows the project with fsnotify and
delivers batches of `Change{Path, Kind, Dir}`: created, written, removed,
and repository, which is Git's own files changing and comes once per
batch. Events are held until the disk has been still for 150 ms, at most
a second, and then checked against the disk: a save through a temporary
file and a rename is one written, a file that came and went is nothing.
Hidden directories, `vendor` and `node_modules` are not watched, the
same rule as a search; `.git` itself is, without what is under it.

Each front end listens:

- The window (`diskwatch.go`): a tab without unsaved edits is reloaded,
  comparing contents, not only time and size; a tab with unsaved edits
  keeps them and the user is told once; a tab whose file was removed
  keeps its text, the user is told, and it is not marked unsaved, since
  running or testing saves what is unsaved and would put the file back.
  The tree refreshes the folders touched, gopls is sent
  `workspace/didChangeWatchedFiles`, the Git page reads again and the
  change marks follow a commit made outside. Because the Git page now
  reads by itself, an operation asked for while it reads waits its turn
  instead of being dropped.
- `pudim watch [dir]` prints one line per change until interrupted.
- The MCP tool `files_changed` answers what changed since a cursor, from
  a `watch.Journal` of the last 2000 changes kept since the server
  started; `missed` says when more changed than was kept. Hidden files
  are left out of its answer.

The window still looks at every open file when it becomes the active
one, which covers what the watcher cannot.

Known limitations: symbolic links are not followed. On macOS and the
BSDs every watched directory and file costs an open file, so at most
4000 directories are watched and a larger project is watched in part
(`Watcher.Partial`). A network disk may deliver nothing. If the system
drops events, nothing is delivered for them.

Limitations: no drag and drop or move between folders, no multi-selection,
and a symbolic link that points outside the project cannot be renamed or
deleted from the tree.

## Search

Find in file is GtkSourceView's search context: one settings object shared
by all documents, so the query follows the user between tabs. A match
inside a collapsed block expands it.

Project search is `internal/search`, in Go with no external tool. It reads
what is on disk, so unsaved edits are not seen. It never reads hidden files
or directories, which keeps `.git` out and, deliberately, `.env` files:
results are returned to MCP clients under the read permission, and the rule
is that credentials are not exposed to them. It also skips `vendor`,
`node_modules`, binary files, files over 2 MB, and does not follow symbolic
links, so it cannot leave the root. Only the first match on a line is
reported. `search_text` does not record the query in the audit log.

Not built yet: replace, search in a subset of files, and results that
update as files change.

## Tests

`internal/gotest` runs `go test -json` and folds the event stream into a
report: per package and per test status, time and output, plus the
compiler's messages when something did not build. A failed test gets the
file and line of the first message it logged, which is what the Tests tab
and `test_run` use to point at the failure. A test still running when its
package ended (panic, `os.Exit`, timeout) is reported as failed.

Tests execute project code, so over MCP `test_run` needs the execute
permission, not build. It returns counts, package statuses and the failed
tests only (at most 50); passing tests are counted, not listed.

One test: `gotest.Funcs` parses a `_test.go` file for what `go test -run`
can choose (tests, fuzz targets, examples; not benchmarks or `TestMain`)
and `gotest.AtFile` turns a file and a line into the run of that one
function in its package. The window (⌘⇧T, the editor's menu),
`pudim test --at` and `test_run` with `file` and `line` all go through
it, and debugging a test hands the same name to `debug.StartTest`.

Coverage: `Config.Cover` adds `-coverprofile` to a temporary file and the
report carries its blocks per source file, with the absolute path asked
of `go list`. `FileCoverage.Lines` reduces the blocks to a state per line
(run, not run, some of each) and `MissedRanges` to the runs of lines not
run; the editor paints the first, the command line and MCP print the
second. MCP lists at most 150 files, least covered first, and 40 runs
of lines each.

Not built yet: running one subtest, re-running
only failures, benchmarks, and live results while a long suite is
still running (the status line shows a count).

## Dependencies

`internal/modules` reads the build list with `go list -m -json all` and
changes it only through `go get` and `go mod tidy`; nothing edits `go.mod`
directly. Listing is offline. Checking for updates is a separate, explicit
action because it contacts the module proxy for every dependency.

A module argument reaches a command line, so `modules.CheckSpec` accepts only
characters valid in a module path or version and refuses a leading dash, and
`go get` is invoked with `--` before it.

The sidebar page loads its list the first time it is shown. After a command
that rewrites `go.mod`, the list is reloaded, an open and unmodified tab on
the file is refreshed, and gopls is told the files changed.

Over MCP, `module_list` needs the read permission and `module_get` and
`module_tidy` the dependencies permission.

Not built yet: the dependency graph, `go mod why`, vulnerability audit with
govulncheck, licences, and previewing the go.mod diff before an update.

## MCP

`pudim mcp serve [dir]` speaks MCP over stdio and is confined to `dir`.
Confinement is enforced in `internal/mcp` (`Server.resolve`): paths are made
absolute, symlinks are resolved, and anything outside the root is refused
before a tool runs. Tool results are structured, with schemas inferred from
the Go types.

Values that can carry credentials (`GOPROXY`, `GOPRIVATE`, `GOFLAGS`) are
deliberately absent from what `project_inspect` returns.

### Permissions

Every tool belongs to one class, and the user sets a decision per class and
per workspace:

| Class | Tools | Default |
|---|---|---|
| read | `project_inspect`, `module_list`, `search_text`, `git_status`, `git_diff`, `run_config_list`, `go_references`, `go_implementations`, `go_hints`, `go_tools`, `go_symbols`, `find_files`, `git_log`, `go_definition`, `go_hover`, `go_actions`, `files_changed`, `git_branches`, `git_show`, `git_conflicts`, `module_updates` | allow |
| build | `build_execute` | ask |
| execute | `app_run`, `test_run`, `debug_breakpoints`, `debug_run_to_breakpoint` | ask |
| edit | `go_rename`, `go_action_apply`, `text_replace` | ask |
| git | `git_stage`, `git_commit`, `git_switch`, `git_merge`, `git_resolve` | ask |
| dependencies | `module_get`, `module_tidy`, `go_tool_install` | ask |
| network | `api_request_save`, `api_environment_save`, `api_routes_import`, `api_import`, `api_send`, `api_run` | ask |
| database | `db_schema`, `db_ddl`, `db_rows`, `db_count`, `db_query`, `db_go_structs` | ask |
| database-write | `db_execute` | deny |

The API client's reading tools (`api_list`, `api_request_get`,
`api_routes`, `api_history`, `api_code`, `api_export`) are in read, and
so is `db_connections`, which connects to nothing.

Every module of the IDE is reachable over MCP (`internal/mcp/more.go`
holds what was added last: definitions, hover, fixes, rename, replace,
the local Git operations, available updates, tool installation, DDL and
counts). Two classes exist for what changes the project: `edit` rewrites
source files and `git` changes the local repository. Both ask.

Left out whatever the policy: fetch, pull and push (no tool reaches a
Git remote), discarding changes, a shell or the terminal, and anything
that shows or takes a credential (adding a connection, API logins).
`git_commit` records the subject of the message in the audit log, not
its body.

A tool can also demand confirmation for one call whatever the policy says,
by setting `Confirm` in what it describes: under `allow` the call is then
treated as `ask`, and `deny` stays `deny`. The API client uses it for
protected environments.

`register` in `internal/mcp/server.go` is the only way a tool is added, and
it puts the check in front of the tool's code. Rules that hold:

- The policy is stored in the user's configuration directory
  (`pudim/permissions.json`), never in the project, so a repository cannot
  grant itself anything. No MCP tool changes it; the user does, with
  `pudim mcp permissions set` or the MCP tab.
- Anything unclear is a refusal: a missing or malformed rule is `deny`, and
  an unreadable policy file refuses every call, including reads.
- `ask` returns an elicitation to the client (SEP-2322 input request; the
  SDK falls back to a mid-call request for older protocol versions). The
  prompt names the client, the action, its arguments and the workspace. The
  server issues a random single-use token bound to the tool name and exact
  arguments, valid for ten minutes, so an approval cannot be replayed or
  moved to another call. A client that did not declare elicitation is
  refused outright.
- Permission does not replace validation: package patterns
  (`runner.CheckPackage`), module arguments (`modules.CheckSpec`) and paths
  (`Server.resolve`) are checked on every call whatever the policy says.
- `debug_run_to_breakpoint` has the same timeout and ends the program
  at its first stop. It returns at most 100 local variables, values cut
  at 400 characters, one level deep; values are never written to the
  audit log. Breakpoint files, saved or given, go through `resolve`.
  No tool evaluates expressions, and a test keeps it that way.
- `app_run` is bounded: a timeout (60 s by default, 600 s at most) and the
  last 400 lines or 64 KB of output.

Known limit, stated plainly: the confirmation prompt is drawn by the MCP
client. `ask` therefore stops a model from acting without the user seeing
it in an honest client; it does not stop a client program written to
approve itself. Such a program already runs as the user and could run
commands directly, so nothing is gained by it, but `deny` is the setting
that does not depend on the client. The client name in prompts and logs is
what the client claims, not an authenticated identity.

### Audit log

Every call is appended to `pudim/mcp-audit.jsonl` in the user's
configuration directory (mode 0600, rotated at 4 MB keeping one old file):
time, workspace, client, tool, class, how the permission check ended
(allowed, approved, declined, denied), whether the tool succeeded, and the
arguments. Program arguments passed to `app_run` are shown in the prompt but
only counted in the log, since they can carry secrets. An unanswered prompt
leaves no entry.

`pudim mcp log` and the MCP tab read it.

Not built yet: talking to a running IDE window over local IPC so the UI
shows MCP activity as it happens and can draw the confirmation itself
(which would remove the limit above), per-client rules, and remembering an
approval for a session. The MCP tab reloads when opened or on Refresh.

## Databases

`internal/database` is the database client's core, with no GTK. Stages
1 to 3 of 6 (see [database.md](database.md)): connections, the
catalogue, a table's SQL, its rows a page at a time filtered and ordered
by the server, and changes to them.

**Connections** (`Store`) are JSON in two places, the project's
`.pudim/db/connections.json` and the user's configuration directory. An
id belongs to one of them. Secrets are behind the `Secrets` interface,
which has two implementations because both are used: the operating
system's store (`github.com/zalando/go-keyring`) and memory, which is
what a machine without a store gets and what tests use. A project's
secret is keyed by the project's path, so two projects with a
connection of the same id do not share a password.

**A session** (`Session`) is an open connection: a small `database/sql`
pool, the SSH tunnel it goes through, and a cache of what was read of
the catalogue. The cache has no invalidation of its own; `Refresh`
empties it, and whatever changes a structure must call it.

**Dialects** (`dialect`, one file per server) hold everything particular
to a server: how it is opened, how a name is quoted, and the catalogue
queries. Two questions shape the rest and are answered by the dialect,
not assumed:

- `perDatabase`: a PostgreSQL connection reaches one database, so the
  session keeps a pool per database asked about. The others reach every
  database through one pool, by qualified names.
- `hasSchemas`: PostgreSQL and SQL Server have schemas under a database;
  MySQL, MariaDB and SQLite do not.

The catalogue comes back in the same shapes for every server (`Object`,
`Table`, `Column`, `Index`, `ForeignKey`, `Constraint`, `Trigger`,
`Routine`), which is what a future diagram of relationships will read.

**Read-only** is a session setting run on every connection the pool
opens (`initConnector`), or a connection parameter; never a look at the
SQL. `Session.ReadOnly` says in words what the server was asked, and
says nothing for SQL Server, which cannot be asked.

**The tunnel** gives the drivers a dial function, so nothing listens on
the local machine; each pooled connection is a channel of one SSH
connection, reopened once if it dropped. The host key is checked with
`knownhosts`; there is no "accept anyway".

**Rows** (`Session.Select`) are read a page at a time, asking for one
row more than the page to know whether another follows. A `Query` names
filters and an order; both are checked against the table's columns and
written by the dialect (placeholders, how a column is read as text, the
comparison a search uses), and a filter's value is always a parameter.
The primary key ends every order, so pages do not overlap. Nothing is
counted unless `Session.Count` is called. A value becomes a
`Cell` of text, cut at `MaxCell`, so a page has a bounded size whatever
the table holds. **The SQL of a table** (`Session.DDL`) is the server's
own where it has one (MySQL, MariaDB, SQLite) and rebuilt from the
catalogue where it has not (PostgreSQL, SQL Server), which the text
says on its first line.

**Changes** (`Session.Apply`) are a list of updates, inserts and deletes
run in one transaction. A row is named by `Table.Identity`: the primary
key, or a unique index that is not partial and whose columns are all
required; without one, updates and deletes are refused. Each must touch
exactly one row or everything is undone, which is also what catches a
row somebody else changed (MySQL is opened with `ClientFoundRows` so
that "one row" means found, not rewritten). `Session.Preview` writes the
same statements with the values in place, for a person to read; that
text is never run. A connection marked read-only is refused in `Apply`
itself, besides what the server was asked.

**A console** (`Session.Console`, `console.go`) is one connection taken
out of the pool for somebody typing SQL, so that a transaction, the
database in use or a variable outlives the statement that set it. It is
never given back: it is closed for good, because what was typed may
have left it in a state nobody else expects. `Run` sends one statement,
as a query or as an exec by its first word (`returnsRows`), and keeps
at most `MaxResult` rows. `Begin` opens a transaction with a context of
its own, since `database/sql` undoes a transaction when the context it
was opened with ends. Stopping a statement can cost the connection;
the next `Run` then opens another and says so (`Result.Reconnected`).

`script.go` reads SQL only as far as an editor needs: `Split` cuts a
script at the semicolons outside strings, names, comments, PostgreSQL's
dollar quotes and `BEGIN … END` bodies (and at `GO` and `DELIMITER`
where those exist); `Changes` and `Risky` guess from a statement's
words whether to ask first. None of it is a safeguard, and nothing may
treat it as one: permission is the server's. `Suggest` (`suggest.go`)
answers completion from the catalogue the session already caches.
History (`history.go`) is a file in the user's configuration directory,
keyed like a connection's secrets and removed with the connection.

**Connections.** A session keeps a pool of four connections for each
database it reads, and everything short goes through it: the tree, a
page of a grid, a count, an export. What keeps a connection for as
long as a tab is open does not: a `Console` asks the session for one
of its own (`Session.own`), so that consoles cannot leave the grids
without any. `Session.Close` closes both kinds.

**Files** (`transfer.go`). `Export` and `ExportQuery` copy rows from
`sql.Rows` to a writer one at a time, whole, in CSV, JSON, JSONL or as
`INSERT` statements written for the server at hand (how it quotes,
escapes a backslash, writes bytes and booleans). `Import` reads CSV,
JSON or JSONL the same way, a row at a time, into one transaction with
`INSERT`s of up to 500 rows (`batch`), each behind a savepoint so that
a refused one can be sent again row by row to name the line; with
`dry` it only reads and checks. `GoStructs` (`gogen.go`) turns `Table`s into Go source and
runs it through `go/format`, so what it returns always parses.

**Over MCP** (`internal/mcp/db.go`) a tool names a saved connection by
id and nothing else about it. The reading tools use
`Store.ConnectReadOnly`: a session of its own that is read-only on the
server whatever the connection says, which is what makes `db_query`
safe to offer. `db_query` takes one statement on a connection that is
closed after it, so a statement that turns the setting off has nothing
left to run on; and where the server has no such setting (SQL Server)
the tool refuses. `db_execute` is another class, denied by default,
and runs its statements in one transaction on a console. Both kinds
bound what comes back (`dbRowsMax`, `MaxCell`, `dbAnswerMax`), and the
audit log keeps a statement's first words and length, never its text.

**In the window** the explorer is `dbPanel` (`dbpanel.go`), the
connection form `dbForm` and a table's tab `dbTab`. The tree is a
`GtkTreeListModel` whose rows are read when they are expanded: GTK asks
for the children of every row it shows only to know whether to draw an
arrow, so that question answers with an empty list and the reading
hangs on `notify::expanded`. Every question to a server runs in a
goroutine and comes back with `glib.IdleAdd`. `dataGrid`
(`datagrid.go`) is the grid: a `GtkColumnView` over rows of text, which
knows nothing of databases and is what the SQL console's results
(`dbConsole`, `dbconsole.go`) use too. It offers ordering and editing without doing either: a click
on a heading and a value typed in a cell are handed to its owner
(`onSort`, `canEdit`, `onEdit`), and cells carry a mark (changed, new,
gone) the owner sets. A table's pending changes live in `dbedit.go`,
on the page they were made on; the page is not left until they are
applied or discarded.

Known limits: go-keyring runs `/usr/bin/security` on macOS by itself,
outside `internal/process`, and the value is for a moment an argument of
that command. SQLite check constraints are not listed (they exist only
in the table's SQL). PostgreSQL routines need version 11.

Tests talk to real servers: SQLite always, MySQL and PostgreSQL when
`PUDIM_TEST_MYSQL` and `PUDIM_TEST_POSTGRES` name a throwaway database
(the tests refuse one whose name does not say "test"). The SSH tunnel is
tested with an SSH server inside the test, in front of those servers.

## API client

`internal/apiclient` follows the split of the run configurations: what is
shared says everything but the secrets.

```
.pudim/api/settings.json                          project defaults, TLS
.pudim/api/environments/<name>.json               variables; secrets by name
.pudim/api/collections/<c>/collection.json        variables, authentication
.pudim/api/collections/<c>/<folder>/folder.json   authentication (optional)
.pudim/api/collections/<c>/<folder>/<request>.json
.pudim/local/api-secrets.json                     values, mode 0600, ignored
.pudim/local/api-history.jsonl                    what was sent, ignored
.pudim/local/api-tokens.json                      OAuth 2.0 tokens, mode 0600, ignored
```

One request per file keeps diffs small and lets two people edit
different requests without a conflict. An id is the path under
`collections/` with slashes, and `CheckID` is the only door: names with
no dots in front, no separators, no reserved words.

Sending is three steps so that each front end can put its own check in
the middle: `Scope` merges the variables, `Prepare` builds the request,
`Sender.Send` sends it. Between the last two a front end looks at
`Scope.Protected` and `Prepared.ReadOnly` and decides whether to ask.

Decisions that are easy to undo by accident:

- **Secrets are never searched for to hide them in a URL.** The URL is
  built a second time with the secrets' names in place of their values
  (`Prepared.DisplayURL`); escaping changes a value and a search would
  miss it. `Scope.Redact` (a search) is only for text that comes from
  elsewhere, such as a network error.
- **A declared secret with no value on this machine hides a variable of
  the same name from a wider scope,** so the request fails as undefined
  instead of sending something else as the token.
- **Variables in the query part of a URL are escaped as they go in;**
  before the question mark they are not, which is what lets `{{base}}`
  hold an address.
- **Uploads are read only from inside the project.** Request files come
  with the repository; a cloned one must not be able to post a file from
  the user's home.
- **History holds no headers and no bodies.**

In the window (`internal/ui/api*.go`) the client is a sidebar page and a
child of the centre stack, next to the editor: the centre shows it while
its sidebar page is up, and opening a file brings the editor back. It is
not a kind of editor tab because the editor's notebook is a list of
documents, and everything from saving to gopls assumes so. Save, close
and find go to whichever of the two is in front (`window.apiFront`).
Nothing is built until the page is first shown. A request is sent off
the main thread and comes back through `glib.IdleAdd`; the window asks
before sending anything but a read to a protected environment. A text
body over 2 MB is shown in part, since a text view with more stops the
window; Save still writes all of it.

A request carries its checks and extractions (`checks.go`). They are
data, never code: a request file from somebody else can only compare.
`Store.Check` evaluates them and adds one the request did not write —
status below 400 — unless it has a check on the status, so "expects a
404" is sayable. JSON is decoded with `UseNumber`, so a long id or 1.50
compares as written. JSON Schema validation uses
`github.com/google/jsonschema-go`, already in the module for the MCP
SDK.

`Store.Run` (`runner.go`) sends a collection, folder or request in tree
order with one `Sender`, and is what the window's run tab and
`pudim api run` both call. Extracted values go into the scope of the
following requests through `Scope.SetRuntime`, which also marks them
secret: what a login answers is usually a token, and it must not reach
the history or a report. They are never written to disk. A protected
environment refuses the whole run before the first request unless
writes were allowed, since half a run is worse than none.

`internal/goroutes` finds routes with `go/parser` alone: no type
checking, no `go list`, no build. That was chosen over `go/packages`
because it has to work on a project that does not compile or whose
dependencies are not downloaded, and because it is two orders of
magnitude quicker (148 routes in 185 files in 40 ms on a real project).
The cost is that a route is recognised by its shape, a call to a method
named like a router's with a path as first argument, not by the
receiver's type; requiring the path to start with a slash and a handler
to follow is what keeps `cache.Get(key)` and `http.Get(url)` out.
Prefixes are an environment of expression to prefix, extended at
assignments and at `Group`/`Route` literals, and carried into functions
that receive a router by re-reading until no new prefix is learnt.
`goroutes` imports `apiclient` (to write requests), never the reverse.

A request is linked to its handler by matching its method and path
against the routes each time (`goroutes.Find`), not by storing the
handler in the request: a stored location would go stale with the next
edit, and a request typed by hand would have none.

`apiclient.Code` writes a request as Go, a Go test or curl. It resolves
the request as `Prepare` does but against a scope where secrets stay
references, which is what guarantees no secret value reaches generated
code: the value is never in the text to begin with. Go output goes
through `go/format`, so code that does not parse is an error rather than
a file. The unit test compiles and runs a generated test against a
server, because parsing proves little.

### OAuth 2.0, GraphQL, event streams

**OAuth 2.0** adds a step before `Prepare`: `Store.Authorize` gets the
token and puts it in the scope under the name `oauth_token`, as a
runtime value, so it is redacted wherever secrets are. `Prepare` refuses
a request with this authentication whose scope has no token
(`ErrNoToken`) rather than send it bare. The step is separate because it
may take the network and, for the authorization code, the user: a front
end decides where that wait happens (the window runs it off the GTK
thread) and whether a browser may be opened at all
(`AuthorizeOptions.Open`; nil for a run, for `api send` and for MCP,
which fail with `ErrSignIn` instead of waiting for somebody).

- Tokens are remembered in `.pudim/local/api-tokens.json`, keyed by a
  hash of everything that decides which token a server gives, the
  secrets included, so a changed password does not keep the old user's
  token. The file is a plain one only the user can read, as for secrets.
- The sign-in listens on 127.0.0.1 only, for one answer, and checks the
  `state` it sent: any program on the machine can call that address.
  The page it serves is fixed text. PKCE (S256) is always used.
- The browser is opened by `process.Browse`, which takes http and https
  only: an authorization address comes from a shared file, and the
  system's opener would run whatever is registered for another scheme.
- An error from the token endpoint quotes the two fields the standard
  defines and nothing else of the body.
- `Store.Use` reports `TokenHost` and the secrets among the OAuth
  settings, so a prompt names the host the client's secret goes to.

**GraphQL** is a kind of body (`Body.Text` the query, `Variables`,
`Operation`), not a kind of request: everything else about the request
is the same. `Check` adds an implied "no GraphQL errors" to such a
request, as it implies a status below 400, unless the request checks
`errors` itself.

**Event streams.** `Sender.SendStream` reads `text/event-stream` with
`listen` until the server closes, the limit of events or of time is
reached, the context is cancelled, or `MaxResponseBytes` arrived;
`Response.Ended` says which. Running out of time is how listening
normally ends, so it is not an error. `Response.Body` is the stream as
it came, `Events` its parts; a check on JSON reads the last event. A
request carries its own limits (`Prepared.Stream`) and a front end
starts from those.

**WebSocket** is told by the address (`ws://`, `wss://`), not by a field:
`Prepare` sets `Prepared.WebSocket`, and `Sender.SendStream` hands such
a request to `converse`, which uses `github.com/coder/websocket` over
the project's own HTTP client, so the TLS settings and the proxy apply.
The answer has the shape of a stream's: the messages are `Events`, the
ones that went out marked `Sent`, and `Ended` says why it stopped. That
is what lets the checks, the runner, the history and the three front
ends treat it without a second code path.

- The address decides, and it may come from a variable, so whether a
  request is a WebSocket is only known after `Prepare`. `ReadOnly` is
  false for one whatever its method, and `Store.Use` does not report a
  read when the address cannot be resolved yet. Front ends that ask
  about a protected environment ask after `Prepare` for this reason.
- The timeout is for connecting. Listening lasts `Listen`, or the
  timeout again, or with `KeepOpen` until somebody ends it; only the
  window sets `KeepOpen`, because only there is somebody to close it.
- `StreamOptions.Outgoing` carries what is typed while it is open. The
  events are appended under a lock: the writer and the reader are two
  goroutines.
- A refused upgrade is returned as an ordinary `Response`.
- `apiexchange` leaves these requests out of every format but Pudim's
  own, with a note: written as HTTP requests they would mean something
  else.

### Over MCP

`internal/mcp/api.go` is a thin layer over the two packages. The decisions
in it:

- One class, network, for sending and for changing. They were not split
  because a saved request does nothing until it is sent, and an agent that
  can do only one of the two is of little use; what matters is that the
  user sees where a request goes when it goes. So the prompt and the audit
  entry of `api_send` and `api_run` are built from `Store.Use`, which says
  without sending: method, host, and the names of the secrets the request
  would carry, inherited authentication included.
- No tool takes or returns a secret's value. `api_environment_save` adds
  secret names and replaces plain variables, and refuses a variable named
  like a secret, which would put the value in the shared file.
- Answers are redacted with the scope that built the request, after adding
  the values the response itself filled in. Kept values live in the server
  process, per environment, and are never returned; `api_send` reports
  their names.
- The server opens the store with `OpenGuarded`, which refuses to read a
  hidden file for a request's body or parts. `.pudim/local` is refused for
  every store.
- A protected environment sets `Confirm` when a request is not a read, or
  when the environment or a request cannot be read at all: what cannot be
  told is not taken for harmless. Having passed the gate is the consent
  that `AllowWrites` stands for in `Run`. `api_environment_save` can set
  the mark and never clears it.
- Bodies are returned only when they are text, up to 64 KB.
- A stream of events ends for an agent after 20 events or 10 seconds by
  default and 200 events or 60 seconds at most: a call has to return.

What this does not do: stop an allowed agent from sending a secret to a
host of its choosing. The host is shown and logged, not restricted; an
allow-list of hosts per environment would be the next step if that proves
too weak.

### Other tools' formats

`internal/apiexchange` imports `apiclient`, never the reverse, like
`goroutes`. Every format is read into one neutral value, the `Bundle`
(a collection's own settings, folders, requests, environments, notes),
and written from one, so there are five readers and six writers rather
than a converter per pair. `Import` puts a bundle in the store and
`Load` takes one out.

Rules that hold across the formats:

- A file from somebody else is data. No script in it is run, no link in
  a Bruno folder is followed, and an OpenAPI reference to another file
  is counted, not fetched.
- Nothing is dropped in silence. A reader counts what it has no place
  for and the bundle carries the notes to the user; a count, not a line
  per item, because a collection can hold hundreds of scripts.
- Nothing that exists is replaced: not a collection (`Merge` adds to
  one), not an environment. An import that fails half way removes the
  collection it started.
- Names are made valid, not refused: `FileName` for files and folders
  (the request keeps the name it had as its display name), `VarName` for
  variables, with every reference rewritten to match.
- Secrets. `Load` never reads a secret's value, so no writer can leak
  one. On the way in, an environment's variables whose names look like
  credentials are moved to its secrets (`Env.splitSecrets`): other tools
  keep everything in one list, and what they keep there would otherwise
  land in a shared file. It is a guess by name, erring towards secret.
  A literal credential in a request has nowhere to go, so `finish`
  warns.

The curl reader has its own shell tokenizer (quotes, `$'...'`,
continued lines) because the command is pasted text, not something to
hand to a shell. OpenAPI bodies are built from schemas with a depth
limit and a guard for schemas that contain themselves.

YAML is turned into JSON before any reader sees it (`fromYAML`, with
`go.yaml.in/yaml/v3`, the one dependency of this package), so each
format has one reader whatever it was written in. Insomnia 5, which is
nested where format 4 is a flat list, is rewritten as format 4 for the
same reason.

Over MCP, `api_export` is in read (it returns the files and writes
none) and `api_import` in network; it takes a path through
`Server.resolve`, refuses hidden files like the upload rule does, or the
text itself.
