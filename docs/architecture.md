# Architecture

## Shape

```
cmd/goforge        one binary: `open`, `run`, `build`, `project inspect`, `mcp serve`
internal/ui        GTK4 front end (the only package that imports GTK)
internal/mcp       MCP server: tools are adapters over the packages below
internal/lsp       gopls client, JSON-RPC over stdio
internal/runner    build and run main packages; parse compiler diagnostics
internal/workspace questions about a Go project, answered by the go command
internal/process   external commands: streaming output, cancellation, tree kill
```

The GUI, the CLI and the MCP server are three front ends over one set of
packages. `goforge project inspect` and the MCP tool `project_inspect` both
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
6. **Not yet validated:** an integrated terminal (VTE has no Windows port),
   self-contained packaging on any platform, and anything at all on Linux or
   Windows. `internal/process` has a Windows code path that has never run.

## Editor window

`internal/ui` builds one window per project: a file tree
(`GtkListView` over a `GtkTreeListModel`, directories read on first
expansion), a notebook of documents, and one gopls client shared by every Go
document. Reading, validating and writing files is done by
`internal/workspace`, which refuses binary or oversized files and saves
atomically through a temporary file.

`GOFORGE_SELFTEST=1 goforge open <scratch project>` drives the window
programmatically and prints what happened. It is the regression check for UI
behaviour until there is a proper GUI test harness. It cannot judge
appearance, keyboard shortcuts or the unsaved-changes dialogs.

Not built yet: refreshing the tree when files change on disk, noticing that
an open file changed on disk, split views, and incremental document sync
(every edit sends the whole document to gopls).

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

## MCP

`goforge mcp serve [dir]` speaks MCP over stdio and is confined to `dir`.
Confinement is enforced in `internal/mcp` (`Server.resolve`): paths are made
absolute, symlinks are resolved, and anything outside the root is refused
before a tool runs. Tool results are structured, with schemas inferred from
the Go types.

Values that can carry credentials (`GOPROXY`, `GOPRIVATE`, `GOFLAGS`) are
deliberately absent from what `project_inspect` returns.

Not built yet: talking to a running IDE window over local IPC so the UI
reflects MCP actions, per-agent permissions, confirmation prompts and the
audit log. Until the IPC exists the server is headless only.
