# Pudim

**Built in Go. Built for Go.**

A lightweight, native, open-source IDE built exclusively for Go developers.
A TIBRAS Open Source Project. Free forever, MIT licensed.
<https://github.com/gtcesar/pudim>

Pudim is a native desktop IDE dedicated exclusively to the Go language,
built with Go and GTK4. The GUI, the CLI and the built-in MCP server all sit
on the same internal services, so AI agents can configure and operate the IDE
the same way a person does.

## Name

| | |
|---|---|
| Product | Pudim |
| Executable | `pudim` |
| MCP server | `pudim-mcp` (started with `pudim mcp serve`) |
| Application ID | `br.com.tibras.pudim` |
| Publisher | TIBRAS |
| Per-project folder | `.pudim/` |
| Environment variables | `PUDIM_*` |

These live in one file, `internal/product/product.go`.

Pudim was called GoForge during early development. Nothing needs doing
when upgrading from such a build: on first start the per-user settings
folder (`goforge` in the user configuration directory) is renamed to
`pudim`, and a project's `.goforge/` folder is renamed to `.pudim/` the
first time the project is used. Neither rename overwrites anything; if
both folders exist the new one wins and the old one is left where it is.
In a Git repository that committed `.goforge/run.json`, the rename shows
up as a change to commit. An MCP client configured to launch `goforge`
has to be pointed at `pudim` by hand.

## Status

Early development. What exists today:

- a project window: file tree and tabbed editor with Go syntax highlighting
- `gopls` in the editor: autocomplete, live error underlines and a Problems
  list, organize imports and gofmt on save, go to definition (F12)
- Run, Stop and Build from the toolbar, with live output and clickable
  compiler errors; the same from the CLI with `pudim run` and `pudim build`
- one window layout on every system: a rail that switches the sidebar, a
  header with search and Run / Build / Test, named editor tabs, a Go panel
  on the right, and dividers you can drag; icons are embedded (Lucide)
- marks in the editor margin for lines added, changed or deleted since the
  last commit
- quick fixes and rewrites from gopls at the cursor (Alt+Enter), also as
  `pudim actions`
- the window reopens as it was left: tabs, cursors, sidebar page, size
- replace: in the file from the find bar, and across the project from the
  Search page (asks first) or with `pudim replace`
- an Outline page for the file in front, and a go-to prompt (Cmd/Ctrl+P)
  that opens files by name and declarations by symbol; `pudim files`,
  `pudim symbols` and the MCP tools `find_files` and `go_symbols`
- an Environment tab and `pudim doctor`: which Go is in use, which of
  gopls, dlv and govulncheck are installed, and installing them on request
- find references (Shift+F12) and rename symbol (F2) through gopls, also as
  `pudim references` / `pudim rename` and the MCP tool `go_references`
- run configurations: arguments, environment and working directory per
  program, saved in `.pudim/run.json` with environment values kept in
  `.pudim/local/`, out of version control
- a Git page: changed files, diff, stage, unstage, commit, discard (asks
  first), branches and history (no push or pull yet); `pudim git status|diff` and read-only MCP tools
- file tree actions: new file, new folder, rename, move to trash; the
  tree and open tabs catch up with the disk when the window regains focus
- find in file (Ctrl/Cmd+F) and project-wide search (Ctrl/Cmd+Shift+F);
  also `pudim search` and the MCP tool `search_text`
- a Tests tab that runs `go test`, lists results and opens the failing
  line; also `pudim test` and the MCP tool `test_run`
- code folding from the gutter or with Ctrl/Cmd+period
- hover documentation from gopls, Ctrl/Cmd+click to go to a definition,
  and a choice of editor themes that is remembered
- a Modules sidebar page: dependencies with versions, available updates,
  add, update, remove and `go mod tidy`; also `pudim modules` on the CLI
- `pudim project inspect`, describing a Go project as JSON
- `pudim mcp serve`, an MCP server over stdio confined to one workspace,
  with eighteen tools behind per-project permissions (read, build, execute,
  dependencies: allow, ask or deny) and an audit log of every call; see
  `pudim mcp permissions` and the MCP tab

Developed on macOS ARM64. Linux and Windows are planned and untested.
See [docs/architecture.md](docs/architecture.md) for the design and the
measured results of the technology validation.

## Building (macOS)

```bash
brew install pkgconf gtk4 gtksourceview5 libadwaita gobject-introspection
go install golang.org/x/tools/gopls@latest
go build -o bin/pudim ./cmd/pudim
```

The first build compiles the GTK bindings and takes about a minute.

```bash
bin/pudim open .            # or a file inside a project
bin/pudim run ./cmd/pudim -- version
bin/pudim project inspect
bin/pudim mcp serve .
```

## Opening files and projects

The project's name in the header opens a menu with **Open file…** (⌘O) and
**Open project…** (⌘⇧O). The same two are buttons on the page shown
when no file is open, and the folder icon above the project tree opens
another project. A project opens in a window of its own; the one
you were in is left alone. The first time a project is opened Pudim
creates `.pudim/` in it: `run.json` (run configurations, meant to be
shared) and `local/` (window layout, open tabs and run environment,
ignored by Git through its own `.gitignore`).

## Terminal tab

The bottom panel has a Terminal tab (Ctrl+`) with a real terminal: your
shell in a pseudo-terminal, started in the project folder the first time
the tab is shown. Interactive and full-screen programs work (`vim`,
`top`, a REPL, `git` asking a question), with colours and a 10,000-line
scrollback. ⌘C / ⌘V (or Ctrl+Shift+C / Ctrl+Shift+V) copy and paste;
Ctrl+C stays the interrupt. While the terminal has the keyboard, the
window's Control shortcuts (Ctrl+R, Ctrl+D, Ctrl+P…) go to the shell
instead. The buttons on the left start a new shell, clear the screen and
copy the selection; when the shell ends, Enter starts another.

It uses [VTE](https://gitlab.gnome.org/GNOME/vte) (LGPL, linked
dynamically), the widget behind GNOME Terminal:

```bash
brew install vte3                      # macOS
sudo apt install libvte-2.91-gtk4-dev  # Debian/Ubuntu
```

To build without it, `go build -tags novte ./cmd/pudim`: the tab then
falls back to a command console that runs one command at a time with no
TTY (no interactive programs). `PUDIM_TERMINAL=plain` selects that
console at run time. There is no VTE on Windows, which always gets the
console.

The terminal is a GUI convenience only and is not reachable from the MCP
server. Known limitations: one terminal per window, no tabs or splits;
font and colours follow the light/dark theme and are not configurable;
a program started with `nohup` or `disown` outlives the window, as in
any terminal.

## Status line and splash

The status line shows the Git branch, the cursor's line and column, the Go
version in use and the machine (OS, architecture, CPUs). A splash is shown
while the first window is built; `PUDIM_NO_SPLASH=1` turns it off.

## Artwork

The icon, the wordmark, the mascot, the splash and the palette are in
[assets/](assets/README.md), with the icon ready for macOS (`.icns`),
Windows (`.ico`) and Linux (an icon-theme tree and a `.desktop` file in
`packaging/`). The brand board is
[assets/branding/pudim-brand-board.png](assets/branding/pudim-brand-board.png).

## Editing aids

- **Signature while typing a call:** after `(` or `,` a small box above
  the cursor shows the function's signature with the current parameter
  in bold. It follows the cursor between arguments and goes away when
  the cursor leaves the call, on Escape, or when the editor loses focus.
- **Comment lines:** ⌘/ comments the selected lines out, or back in.
  Works for Go and for the other languages with a line comment
  (`//`, `#`, `--`); not for HTML or Markdown.
- **Duplicate line:** ⌘D copies the current line or the selected lines
  right below.
- **Files changed by another program:** when you come back to the
  window, tabs without unsaved edits are reloaded. A tab with unsaved
  edits keeps them; you are told once, and saving asks before
  overwriting the other version.

Hovering a symbol shows its documentation, and saving a Go file
organizes its imports and formats it; both were already there.

Known limitations: no multiple cursors (GtkSourceView has none); changes
on disk are noticed when the window becomes active, not while it is in
front; files created or deleted outside appear in the project tree only
after Reload.

## Git remotes

The Git page has **Fetch**, **Pull** and **Push** under the branch name.
Pull and Push show how many commits are waiting (`Pull ↓2`, `Push ↑1`),
as of the last fetch.

- **Fetch** asks the remotes what they have. It changes no file.
- **Pull** fast-forwards the branch to its upstream and nothing else: it
  never creates a merge commit and never rebases. If the histories have
  diverged, or an uncommitted change would be overwritten, it refuses and
  says so; nothing is lost.
- **Push** first shows where the commits would go and which ones, and
  sends them only after you confirm. It is never forced: if the remote
  has commits you lack, it is refused and you are told to pull. A first
  push creates the branch on the remote (`origin`, or the only remote)
  and starts tracking it.

The same from the command line: `pudim git fetch`, `pudim git pull`,
`pudim git push`, `pudim git push --plan` and `pudim git remotes`.

Pudim never asks for a password and stores none: Git's credential
helper or your ssh agent must already work, as they do in a terminal. If
they do not, the operation fails with Git's message instead of hanging.
Credentials embedded in a remote URL are removed from everything shown.

Not there yet: merging or rebasing diverged branches, resolving
conflicts, choosing among several remotes, tags, and force push (which
will need its own confirmation). MCP clients get no fetch, pull or push
tool: `git_status` reports ahead and behind, and that is all.

## Debugging

Pudim debugs with Delve (`pudim tools install dlv`).

- **Breakpoints:** click in the margin to the left of a line number in a
  Go file; a red dot appears. Click again to remove it. They are kept in
  `.pudim/local/breakpoints.json`, which Git ignores.
- **Debug** (F5), next to Run, starts what Run would start, with the
  same configuration. Stop ends it, as does closing the window.
- When the program stops, the line is highlighted and the **Debug** tab
  shows the call stack and the variables of the selected frame; click a
  variable with parts to open it, click a frame to look at its caller.
  The field under the variables evaluates a Go expression in that frame.
- Continue (F5), step over (F10), step into (F11), step out (⇧F11) and
  pause are in the Debug tab. The program's output goes to Output.

From the command line, one stop at a time:

```bash
pudim debug ./cmd/server --break main.go:42 -- --port 8080
```

That prints the stack and the innermost frame's variables as JSON; the
program's own output goes to stderr.

MCP clients get two tools, both under the `execute` permission:
`debug_breakpoints` lists or sets the saved breakpoints, and
`debug_run_to_breakpoint` runs to the first stop and returns the stack
and the local variables. There is deliberately no tool to evaluate
expressions: Delve can call the program's functions from one, which
would be arbitrary code execution.

Known limitations: a breakpoint is a line number and does not move when
lines are added above it; no debugging of tests, no attaching to a
running process, no conditional breakpoints, no list of goroutines.

## Versioning

Pudim has had no release yet. Builds report `0.1.0-dev+<commit>`, with
`.dirty` when the tree had uncommitted changes; the commit comes from what
the go command records in the binary, not from a number typed by hand.
`0.x` means the IDE is still changing shape; `0.1.0` will be the first
tagged release, and `1.0.0` is for when the debugger and the daily editing
flow are complete and stable. `pudim version` prints it.

## License

[MIT](LICENSE) for the code. The TIBRAS logotype and pennant belong to
TIBRAS, and the mascot is drawn in the spirit of the Go gopher designed
by Renee French (CC BY 4.0); see
[assets/branding/NOTICE](assets/branding/NOTICE).
