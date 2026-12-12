<p align="center">
  <img src="assets/branding/pudim-splash.png" width="820" alt="Pudim, a native Go IDE: the splash screen, with the name, the gopher mascot holding a pudding and the TIBRAS signature">
</p>
<p align="center">
  <b>Native Go IDE</b> · Built in Go. Built for Go.<br>
  A TIBRAS open source project · MIT
</p>

Pudim is a lightweight, native desktop IDE made for one language: Go. It
is written in Go with GTK4, starts fast, and leans on the official Go
tools (`go`, `gopls`, `dlv`) instead of reimplementing them. There is no
Electron, no web view, no account, no telemetry, and it works offline.

Everything the window can do, the command line and a built-in MCP server
can do too, because all three sit on the same code. An AI agent such as
Claude or Codex can inspect a project, run its tests or stop at a
breakpoint through the IDE, under permissions you set per project.

> **Status: early development, version 0.5.** Pudim is developed and tested
> on macOS (Apple Silicon), and the
> [releases](https://github.com/gtcesar/pudim/releases) carry a disk
> image for it. From 0.5.1 they also carry a package for Ubuntu 26.04
> (amd64), built in a container on GitHub; 0.5.2 is the first one used
> on a real desktop, a 1366x768 notebook. Windows is planned and has
> not been tried. Expect rough edges.

## A look at it

| | |
|---|---|
| ![The editor on a Go file, with the project tree, the types of the variables written in grey beside the lines and the Go panel on the right](docs/screenshots/editor.png) **Editor**: gopls, with types and parameter names beside the lines | ![The Tests tab with one failed test and the coverage of each file, and the editor painting in green the lines the tests ran](docs/screenshots/tests-coverage.png) **Tests**: results, and coverage painted in the editor |
| ![The debugger paused at a breakpoint with a condition: goroutines, call stack and variables under the editor](docs/screenshots/debugger.png) **Debugger**: Delve, paused at a breakpoint with a condition | ![A merge with a conflict: the bar above the editor offers to keep mine, theirs or both, and the two sides are tinted](docs/screenshots/merge.png) **Git**: a merge, and its conflict resolved in the editor |
| ![The API client: a collection of requests, a GET with a parameter and its JSON answer, 200 OK](docs/screenshots/api-client.png) **API client**: collections, environments, the answer | ![The database explorer: the tables of a connection in the sidebar and the rows of one in a grid](docs/screenshots/database.png) **Databases**: the tree of a connection and a table's rows |

The pictures are made by Pudim itself: `PUDIM_TOUR=<folder> pudim open
<project>` walks through its own screens and saves each one.

## What it does

**Edit**
- Tabs, a project tree with file actions, and Go syntax highlighting with
  a choice of themes
- `gopls` built in: completion, live errors and a Problems list, hover
  documentation, signature help, go to definition, find references, rename
- Quick fixes and rewrites at the cursor (Alt+Enter)
- Organize imports and `gofmt` on save
- Outline, code folding, comment and duplicate lines
- Find in the file, search and replace across the project, and a go-to
  prompt (⌘P) for files and symbols
- Marks in the margin for lines changed since the last commit

**Run, test, debug**
- Run, Stop and Build from the toolbar, with live output and clickable
  compiler errors
- Run configurations: arguments, working directory and environment per
  program. Environment values stay on your machine, out of Git
- A Tests tab that runs `go test`, lists the results and opens the
  failing line; one test at the cursor, run or debugged; coverage painted
  on the lines of the editor
- A debugger on Delve: breakpoints in the margin, with conditions, step,
  call stack, goroutines, variables, evaluate; programs and tests
- A real terminal in the bottom panel (your shell, with a TTY)

**Git**
- Changed files, diff, stage, unstage, commit, branches and history
- Fetch, pull (fast-forward only) and push (never forced, asks first)

**Go tooling**
- A Modules page: dependencies, available updates, add, update, remove,
  `go mod tidy`
- An Environment tab and `pudim doctor`: which Go is in use and which of
  `gopls`, `dlv` and `govulncheck` are installed

**For AI agents**
- `pudim mcp serve`: an MCP server over stdio, confined to one project,
  with thirty-six tools
- Permissions per project and per kind of action (read, build, execute,
  dependencies, network, database, database-write): allow, ask or deny,
  enforced in the server
- An audit log of every call. No tool runs arbitrary commands, and
  credentials are never exposed to a client

**From the command line**
- The same features as commands with JSON output: `pudim run`, `build`,
  `test`, `debug`, `search`, `symbols`, `references`, `rename`, `git`,
  `modules`, `project inspect`. Run `pudim` with no arguments for the list

Not there yet: multiple cursors, merge and conflict handling, and
installers. See
[docs/architecture.md](docs/architecture.md) for the design.

## Building (macOS)

You need Go, and the GTK libraries from Homebrew:

```bash
brew install pkgconf gtk4 gtksourceview5 libadwaita gobject-introspection vte3
go install golang.org/x/tools/gopls@latest
go install github.com/go-delve/delve/cmd/dlv@latest   # optional, for debugging
```

```bash
git clone https://github.com/gtcesar/pudim.git
cd pudim
go build -o bin/pudim ./cmd/pudim
```

The first build compiles the GTK bindings and takes about a minute.
`vte3` is only for the terminal; build with `-tags novte` to do without.

```bash
bin/pudim open .            # a project folder, or a file inside one
bin/pudim open              # the project opened last, or a dialog that asks for one
bin/pudim doctor            # what Go and which tools Pudim found
bin/pudim test ./...
bin/pudim mcp serve .       # the MCP server for this project
```

Started from a terminal like this, the window has the system's generic
icon; the Pudim icon comes with the packaged application:

```bash
packaging/macos/build-dmg.sh    # dist/Pudim.app and dist/Pudim-<version>-<arch>.dmg
```

`Pudim.app` carries GTK and the other libraries it links to, so the Mac
it is copied to does not need Homebrew. It does not carry Go: it uses
the `go`, `gopls` and `dlv` of the machine, and finds them through your
login shell when it is opened from the Finder. The command line is
inside it too: `/Applications/Pudim.app/Contents/MacOS/pudim mcp serve .`

Known limitations: the application is signed ad hoc, not with an Apple
Developer ID, and is not notarized: a Mac that downloaded the disk image
asks before opening it the first time (right-click the application,
Open). It is built for the architecture of the machine that builds it.
It was run on the Mac that built it, where every library it loaded was
its own; it was not tried on a Mac without Homebrew, where GTK's
translations and the fonts' cache, which GTK looks for under Homebrew's
folder, are not there.

### Ubuntu and Debian package

The [releases](https://github.com/gtcesar/pudim/releases) carry the
package for Ubuntu 26.04 on amd64, built by
`.github/workflows/deb.yml`; install it with
`sudo apt install ./pudim_<version>_amd64.deb`. To build it yourself,
on the machine the package is for:

```bash
sudo apt install golang-go gcc pkg-config dpkg-dev libgtk-4-dev libgtksourceview-5-dev libvte-2.91-gtk4-dev libgirepository1.0-dev
```

```bash
packaging/linux/build-deb.sh
```

It writes `dist/pudim_<version>_<arch>.deb` and says how to install it
(`sudo apt install ./dist/pudim_….deb`). The package carries the
program, its menu entry and its icons; GTK, GtkSourceView and VTE are
its dependencies, and Go is recommended, not carried. The first build
compiles the GTK bindings and takes ten minutes or more.

The script runs on GitHub in an Ubuntu 26.04 container, where the
package is also installed and `pudim version` run. That is all that is
checked there. The window was opened and used on one Ubuntu 26.04
desktop (GNOME on Wayland, the Yaru theme, 1366x768) for 0.5.2. If
the build fails on a symbol of GtkSourceView, the system's is older
than the one the bindings were made for. There is no installer for Windows yet.

## Using it with an AI agent

Point an MCP client at the server, for example in Claude Code:

```bash
claude mcp add pudim -- /path/to/bin/pudim mcp serve /path/to/your/project
```

Every module of the IDE has its tools there, 58 in all:

| Module | Tools |
|---|---|
| Project and files | `project_inspect`, `find_files`, `search_text`, `text_replace`, `file_format`, `files_changed` |
| Go code (gopls) | `go_symbols`, `go_definition`, `go_references`, `go_implementations`, `go_hover`, `go_hints`, `go_actions`, `go_action_apply`, `go_rename` |
| Build, run, test, debug | `build_execute`, `app_run`, `run_config_list`, `test_run`, `debug_breakpoints`, `debug_run_to_breakpoint` |
| Modules and tools | `module_list`, `module_updates`, `module_get`, `module_tidy`, `go_tools`, `go_tool_install` |
| Git | `git_status`, `git_diff`, `git_log`, `git_show`, `git_branches`, `git_conflicts`, `git_stage`, `git_commit`, `git_switch`, `git_merge`, `git_resolve` |
| API client | the twelve `api_*` tools |
| Databases | `db_connections`, `db_schema`, `db_ddl`, `db_rows`, `db_count`, `db_query`, `db_go_structs`, `db_execute` |

What each may do is decided by permission classes, checked in the
server before a tool runs. Reading the project is allowed; changing a
database is denied; everything else **asks you** for each call:
compiling, running code, rewriting source files (`edit`), changing the
local repository (`git`), dependencies, HTTP requests, reading a
database. See and change that with `pudim mcp permissions`, or in the
MCP tab of the window. A client that cannot show the question is
refused.

Left out on purpose, whatever the permissions: fetch, pull and push
(nothing an agent does here reaches a Git remote), discarding changes,
a shell or the terminal, and anything that would show or take a
password, token or key.

## API client

Requests to HTTP APIs are kept with the project, one small JSON file per
request under `.pudim/api/`, so they can be committed and reviewed like
code.

**In the window**, the API page of the sidebar lists the collections,
their folders and requests. A request opens in a tab: method, address,
Send, and under them Params, Authorization (basic, bearer, API key or
OAuth 2.0), Headers, Body (JSON, XML, text, form, multipart, a file
or a GraphQL query with its variables) and Messages, for a WebSocket. The response shows the status, the
time and the size; a JSON or XML body is laid out and coloured, with a
Raw switch, search, copy and save to a file; an image is drawn; the
headers have a tab of their own. The environment is chosen at the top,
and the button next to it edits environments, variables and secrets.
⌘Enter sends, ⌘S saves the request, ⌘F searches the response.

A request's **Tests** section says what its response has to satisfy —
the status, a header, the time, the size, the body's text, a value in
its JSON found by a path such as `data.items[0].name`, or the whole of
it against a JSON Schema kept in the project — and which values to keep
as variables for the requests that follow: a login's token, a new
record's id. The checks are data, not scripts, so a request file can be
read at a glance. A request with no check on the status is expected to
answer below 400. The response's Tests tab shows how each went.

The play button of the sidebar **runs** a collection, a folder or one
request: every request in tree order (folders first, then by name — so
`1 login` comes before `2 users`), each response checked, the values
kept from one used by the next. `pudim api run` does the same for CI.

**From the command line:**

```bash
pudim api new collection shop
pudim api new request shop/users/list GET '{{base}}/users?page={{page}}'
pudim api env new local
pudim api env set local base http://localhost:8080
pudim api env set local page 1
pudim api env secret local token      # the value is read from standard input
pudim api send shop/users/list -e local
```

- **Requests:** GET, POST, PUT, PATCH, DELETE, HEAD, OPTIONS; query
  parameters, headers, cookies; JSON, XML, text, form, multipart and file
  bodies; a timeout per request.
- **Authentication:** Basic, Bearer and API key, set on a request, a
  folder or the collection and inherited downwards.
- **Variables:** `{{name}}` anywhere in a request, from the project, the
  collection, the environment and `-v name=value`, the later winning.
  `{{$timestamp}}`, `{{$isoTimestamp}}` and `{{$uuid}}` are computed when
  sending. A request with an undefined variable is not sent.
- **Secrets:** the shared environment file lists a secret's name only.
  Its value is in `.pudim/local/`, which Git ignores, in a file only you
  can read. It is a file, not the system keychain.
- **Protected environments:** in one created with `--protected`,
  anything but GET, HEAD and OPTIONS needs `--yes`.
- **History:** what was sent from this machine, without headers or
  bodies and with secrets replaced by their names.

`pudim api send` writes the body to standard output and the status and
the checks to standard error, and exits with 1 when a check fails — for
a request with none, a response from 400 up — so it fits in a script. Project-wide TLS options (extra certificate authorities, a
client certificate, skipping verification) and following redirects are
set in `.pudim/api/settings.json`.

```bash
pudim api run shop -e local                       # exit status 1 if anything fails
pudim api run shop/users -e ci --stop --junit report.xml
pudim api run shop -e ci --json > report.json
```

Values kept from a response live in memory only: for the run, or
in the window until the environment changes or the window closes.

### Working with the Go code

Pudim reads the project's Go source for the HTTP routes it registers,
so the requests do not have to be typed in.

```bash
pudim api routes                       # method, path, handler, file:line
pudim api routes import shop           # a request for each route the collection lacks
pudim api handler shop/users/GET\ users\ id    # where the function that answers it is
pudim api code shop/users/GET\ users\ id --lang curl -e local
pudim api code shop --lang gotest -e local -o api_test.go
```

- **Routes** are found in the syntax tree, with nothing compiled or
  run, so it works on a project that does not build. Recognised:
  `net/http` (including `"GET /users/{id}"` patterns), chi, gin, echo,
  fiber, gorilla/mux, httprouter and routers written in their manner,
  with group prefixes followed through variables, through
  `Group`/`Route` literals and into functions that receive the router.
- **Requests from routes:** the address under `{{base}}`, each path
  parameter as a variable, the query parameters the handler reads, and a
  JSON skeleton of the struct it decodes the body into. They go in a
  folder per first path segment. Importing again only adds what is new,
  whatever the existing requests were renamed to. When the code says
  where it listens, a new collection's `base` is set to it.
- **To the handler:** from a request, the link button (or
  `api handler`) opens the function that answers it.
- **Code from requests:** a Go program with `net/http`, a curl command,
  or a Go test — the requests of a collection in order, their checks as
  assertions, values kept from one response used by the next, depending
  on nothing but the standard library. Secrets are never written into
  the code: it reads them from the environment (`{{token}}` is
  `TOKEN`), and a test missing one is skipped.

In the window, **Go routes** at the top of the API page lists them, and
the two small buttons next to Save show a request as code and jump to
its handler.

What route discovery does not see: a path built while the program runs;
a router that one function builds and returns for another to mount; a
prefix the framework adds by itself (such as `/api` for a routes file);
routes registered from a table or by reflection. A handler's query
parameters and body are read only when it uses the framework's usual
calls directly.

Known limitations: no cookie jar between requests; a run takes the
requests in tree order and one at a time, with no data file, repeat
count or delay; a path into JSON has no wildcards or filters; there is no
check on XML other than on its text; a file to upload has
to be inside the project; cookies, the timeout and a request's notes are
edited in its file, not in the window; the history has no page in the
window yet (`pudim api history`).

### OAuth 2.0, GraphQL, event streams and WebSocket

**OAuth 2.0.** An authentication of this type says where tokens come from
— the grant, the token address, the client's name and secret, the scope —
and Pudim asks for the token when a request needs one. Three grants:
client credentials, a user's name and password, and the authorization
code, where you sign in with the browser (with PKCE; the browser comes
back to an address on 127.0.0.1 that exists only while Pudim waits).

- The token is never in the project's files. It is remembered in
  `.pudim/local/`, like a secret, used until it is about to expire, then
  refreshed if the server gave the means, then asked for again.
- Write the client's secret as `{{client_secret}}` and keep the value in
  a secret of the environment, as for any credential.
- In the window, Send gets the token first, opening the browser when it
  takes one; "Get a token" (or "Sign in…") asks for a new one and
  "Forget tokens" drops them. From the command line `pudim api send` and
  `pudim api run` never open a browser, so that a script does not stop
  to wait for somebody: run `pudim api login <request>` once, and
  `pudim api logout` to forget.
- Not there: the device and implicit grants, and a client that proves
  who it is with a certificate or a signed assertion. The audience, a
  fixed redirect address (`redirectUrl`, for providers that want the
  exact one registered) and sending the client's secret in the body
  (`clientIn`) are fields of the file with no place in the window.
- Code generated from such a request reads the token from the
  `OAUTH_TOKEN` environment variable: code has nowhere to sign in.

**GraphQL.** A body of this kind holds the query and, apart, its
variables as a JSON object; it goes out as the usual JSON over POST. A
GraphQL server answers 200 to a query that failed and says so in the
body, so a request with such a body is also expected to come back with
no `errors`, unless it has a check of its own on them. There is no
schema browser or completion of the query.

**Event streams (SSE).** When the answer is `text/event-stream`, Pudim
listens instead of waiting for an end that does not come: the events
show as they arrive, each with when it came, and Cancel stops listening
and keeps what arrived. A request file can say how much to listen
(`maxEvents`, `listenSeconds`); otherwise the timeout ends it. A check on
JSON reads the last event; a check on the body reads the whole stream.

```bash
pudim api send feed/changes --events 5 --listen 30
```

**WebSocket.** A request whose address starts with `ws://` or `wss://`
opens a WebSocket instead of asking one thing. Its headers and
authentication go with the opening; its Messages are sent, in order,
once it is open; then Pudim listens. What went out and what came in is
shown in order, each with when, and a check on JSON reads the last
message that came in.

- In the window the connection stays open until you press Cancel or the
  other side closes it, and a line under the messages sends more while
  it is open.
- Elsewhere it has to end by itself: after `maxEvents` messages have
  arrived, after `listenSeconds`, or after as long as the timeout when
  neither is set. `pudim api send chat/room -m '{"join": 1}' --events 3`
  adds a message and a limit from the command line.
- A server that refuses to open one gives an ordinary response (a 401, a
  404), which the checks see.
- In a protected environment a WebSocket always asks first: what a
  message does on the other side cannot be told from here.
- Not there: sending binary messages (they are received, and shown as
  base64), code generated from such a request, and a place in the other
  tools' formats — an export to Postman, OpenAPI, Insomnia, Bruno or curl
  leaves these requests out and says so. Insomnia's WebSocket requests
  are read, without their saved messages.

### Import and export

The download button in the API client's bar, `pudim api import` and
`pudim api export` read and write other tools' collections:

| Format | Read | Written |
|---|---|---|
| curl | a command, pasted or piped in | a shell script, one command per request |
| Postman | collections v2.0 and v2.1, environments | a v2.1 collection and one environment file each |
| OpenAPI | OpenAPI 3 and Swagger 2, JSON or YAML | OpenAPI 3.0, in JSON |
| Insomnia | export formats 4 (JSON) and 5 (YAML) | export format 4 |
| Bruno | the collection's folder | a folder |
| Pudim | one JSON file | one JSON file, with everything |

```bash
pudim api import shop.postman_collection.json
pbpaste | pudim api import - --into shop        # a curl command from the clipboard
pudim api export shop --format bruno -o ./shop-bruno
```

An import never replaces a collection or an environment that exists:
`--as` gives another name and `--into` adds to one. What a format says
that Pudim has no place for is listed after the import, not dropped in
silence: scripts (none is ever run), the authentications Pudim does not
have (digest, AWS, OAuth's implicit grant), examples of responses. OAuth
2.0 settings and GraphQL bodies are read and written in the formats that
have them; a token another tool had stored is not brought along. From a Postman test script
only the status it expects is read, and becomes a check; Bruno's
assertions become checks.

Credentials: variables of an imported environment whose names look like
credentials (`token`, `password`, `api_key` and the like) are stored as
secrets, on this machine only, and the import says which. A credential
written straight into a request or into a collection's variables cannot
be moved anywhere, so the import warns about it instead. An export names
the secrets and never has their values.

An OpenAPI description says what an API accepts, so reading one gives a
request per operation with every parameter listed (the optional ones
switched off), a body built from the schema, and the first success the
description promises as the check. Writing one describes only what the
saved requests show.

Not read: references from an OpenAPI file to other files.

### Agents and the API client

Twelve of the MCP tools are the API client. Reading is in the `read` class:
`api_list`, `api_request_get`, `api_routes`, `api_history`, `api_code`
and `api_export`.
Everything that changes a saved request or sends one is in a class of its
own, `network`, which starts at `ask`: `api_request_save`,
`api_environment_save`, `api_routes_import`, `api_import`, `api_send` and
`api_run`.

What an agent never gets is a secret's value:

- Environments list secrets by name and whether a value is set. No tool
  returns a value or takes one; you set them, in the window or with
  `pudim api env secret`.
- A response is searched for the secrets that were sent and for the values
  kept from earlier responses, and they come back as `{{name}}`. Kept values
  stay in the server's process.
- An OAuth 2.0 token is asked for by the IDE and sent with the request; the
  agent sees `{{oauth_token}}`. No browser is ever opened for an agent: a
  request whose token takes you signing in is refused until you have.
- A request sent for an agent cannot upload a hidden file (`.env`, `.git`),
  and nobody's request can upload `.pudim/local`, where the secrets are.

Protected environments: anything but GET, HEAD and OPTIONS there needs your
confirmation each time, even with `network` set to `allow`, and so does
changing the environment. An agent can mark an environment protected, not
unmark it. A client that cannot show a prompt is refused.

A stream of events, or a WebSocket, is cut for an agent at 20 events or 10
seconds unless it asks for more, and at 200 events or 60 seconds whatever it
asks. `api_send` takes `messages` to say on a WebSocket after the ones the
request has; there is no talking back and forth within one call.

The prompt for a send names the hosts it goes to — the one an OAuth 2.0
token is asked from included — and the secrets it carries, and the audit
log records both. Read them: an agent that may
change requests and send them can aim a request carrying a secret at any
host, and hiding the value in the answer does not undo that. With `network`
on `allow` nobody is looking, so keep it on `ask` in projects whose
environments hold real credentials. Two more limits: a credential typed
straight into a request, rather than kept as a secret, is in a file meant
to be shared and agents read it like the rest; and a secret that a server
returns transformed (encoded, hashed, cut) is not recognised.

## Databases

Pudim is growing a database client of its own, for MySQL, MariaDB,
PostgreSQL, SQLite and Microsoft SQL Server: connections and reading
what a server holds, the explorer in the window, the data grid with
filters, ordering and editing, the SQL console, and the MCP tools, Go
structs and files in and out. It was measured against tables of a
million rows on SQLite, MySQL 8 and PostgreSQL 16;
[docs/database.md](docs/database.md) has the numbers, what was decided
at each stage and what is still missing.

In the window, **Data** in the rail opens the explorer: connections,
then databases, schemas, tables, views, procedures, functions and
sequences, and under a table its columns, indexes, foreign keys,
constraints and triggers. A level is read when it is opened, never
before. A double click on a table or view opens it in a tab with its
rows, 200 at a time, its structure and the SQL that makes it. The
toolbar adds, edits, duplicates and deletes connections, connects and
disconnects, reads again (F5) and imports the project's `.env`. A
connection marked production is red, and stays labelled in every tab it
opens.

In a table's **Data** page the server does the work, a page at a time:

- **Order** by clicking a heading (again for descending; more headings
  for more columns).
- **Filter** with the row above the grid: a column, a comparison, a
  value, Enter. The magnifier filters by the value of the current cell.
  Filters add up; each has an ✕.
- **Count** counts the rows the filters keep, and only when clicked: on
  a large table it reads all of it.
- **Edit** a cell with a double click, Enter or F2; *Set NULL* is not
  the same as an empty text. **Row** adds one, Delete marks the selected
  rows. Nothing is sent yet: changed cells are amber, new rows green,
  deleted rows struck through.
- **Apply…** shows the SQL and sends all of it in one transaction, or
  none of it. **Discard** forgets it. A connection marked production
  asks for the table's name to be typed first.
- A table is edited only if its rows can be told apart: by a primary
  key, or a unique index over required columns. A view, a read-only
  connection and a computed column are never edited, and the grid says
  why.

The same from the command line:

```bash
pudim db add shop --driver postgres --host db.internal --user app --database shop \
    --env production --read-only --tls verify-full --ssh ops@bastion.internal
pudim db password shop < password.txt
pudim db test shop
pudim db tables shop -s public
pudim db describe shop orders
pudim db ddl shop orders
pudim db rows shop orders --limit 20 --offset 40
pudim db rows shop orders --where total '>=' 100 --where note null --order total:desc
pudim db count shop orders --where customer_id = 7
pudim db apply shop orders < changes.json          # shows the SQL, changes nothing
pudim db apply shop orders --yes < changes.json    # runs it, all or nothing
pudim db query shop -e 'select id, total from orders where total > 100' --max 50
pudim db query shop --yes < migration.sql          # several statements, in order, on one connection
pudim db history shop                              # what was run, newest first
pudim db export shop orders -o orders.csv          # every row; .json, .jsonl and .sql too
pudim db export shop orders --where total '>' 100 --format sql > big.sql
pudim db export shop -e 'select day, sum(total) from orders group by day' -o days.json
pudim db import shop orders new.csv                # reads and checks the file, writes nothing
pudim db import shop orders new.csv --yes          # adds its rows, all or none
pudim db gen shop orders customers --package shop --tags json,gorm > models.go
```

`changes.json` is a list such as
`[{"kind":"update","key":{"id":{"text":"3"}},"set":{"note":{"null":true}}},
{"kind":"insert","set":{"customer_id":{"text":"7"}}},
{"kind":"delete","key":{"id":{"text":"9"}}}]`. A connection marked
production also wants `--production`.

- **Where a connection is kept.** With the project, in
  `.pudim/db/connections.json`, which a team can commit; or with
  `--global`, in your own configuration directory. Neither file ever
  holds a password.
- **Passwords** go to the operating system's credential store: the
  Keychain on macOS, the Secret Service on Linux, the Credential Manager
  on Windows. They are read from standard input, never from an argument.
  On a machine with no credential store that answers, a password is not
  kept at all and has to be given again.
- **Read-only** is asked of the server, not guessed from the SQL:
  PostgreSQL and MySQL/MariaDB sessions get read-only transactions, and
  a SQLite file is opened read-only. SQL Server has no such setting, so
  there a read-only connection is only as read-only as its login.
  `pudim db test` says which applies.
- **TLS** has three modes: `require` (encrypted, certificate not
  checked), `verify-ca` and `verify-full`, with your own authorities
  and a client certificate if the server wants one.
- **SSH tunnel.** `--ssh user@host` reaches the server through another
  machine, with a key file, a password or the running SSH agent. The
  machine's key is checked against `~/.ssh/known_hosts`, like `ssh`
  does; one that is not there is refused, and connecting once with
  `ssh` records it.
- **`.env`.** `pudim db import-env` shows the connections the project's
  `.env` describes (`DATABASE_URL`, `DB_*`, `POSTGRES_*`, `MYSQL_*`) and
  changes nothing; `--save` keeps them, with the password in the
  credential store.
- **Nothing counts rows.** The number beside a table is the server's own
  estimate, or -1. A page of rows says whether there are more after it,
  not how many.
- **Long values are cut.** A cell carries at most 2000 characters and
  says when it was cut; bytes that are not text are shown as a few of
  them in hexadecimal and their count.

- **The SQL console.** The terminal button above the connections (or
  *SQL console* in a connection's menu) opens a tab to type SQL in,
  with the editor's colours and completion of tables, views, schemas,
  columns of the tables the statement names (after an alias too) and
  SQL's words. ⌘↵ (Ctrl+Enter) runs the selection, or the statement
  the cursor is in; ⇧⌘↵ runs them all, stopping at the first that
  fails. *Stop* cancels what is running, on the server too. Rows come
  back in the same grid as a table's, at most 1000 of them: a console
  is for looking, and a table's own tab pages through all of it.
  *Messages* has a line for every statement.
- **Transactions.** With *Auto-commit* on, every statement is kept as
  it runs. With it off, statements run in a transaction that stays open
  until *Commit* or *Rollback*; the tab shows a dot meanwhile, and
  closing the tab undoes what was not committed, after asking. A
  console keeps one connection of its own, so `SET`, `USE` and
  temporary tables last from one statement to the next.
- **Before a statement that deserves it**, the console asks: a `DROP`,
  a `TRUNCATE`, an `ALTER`, a `DELETE` or `UPDATE` with no `WHERE`. On
  a production connection it asks before anything that changes, and for
  the risky ones wants the connection's name typed. `pudim db query`
  wants `--yes` and `--production` for the same. These questions read
  the first words of a statement and are a courtesy, not a safeguard:
  what keeps a read-only connection read-only is the server.
- **History** is what was run on each connection, the last 200, kept in
  your own configuration directory and never with the project. A
  statement that sets a password is not written there.

- **Rows out to a file.** The download button of a table's tab writes
  every row its filters select, in its order, as CSV, JSON (one array),
  JSONL (an object a line) or SQL (`INSERT` statements), by the file's
  name. Rows go from the server to the file one at a time, so the size
  of the table is not the size of anything in memory. A console has the
  same button for what its last query answers; it runs the query again
  to do so, and only if the query reads. In CSV a missing value and an
  empty text are both an empty field.
- **Rows in from a file.** The button beside it reads a CSV file (first
  line the column names; commas, semicolons or tabs), a JSON array of
  objects or a JSONL file, checks it against the table, says how many
  rows it has and asks. Then all of them are inserted in one
  transaction, 500 rows a statement, or none: the first row the server
  refuses undoes the import and is named by its line. Rows that exist are not updated. On
  production the table's name has to be typed.
- **Go structs.** The *Go* page of a table's tab, and `pudim db gen`,
  write a table as a Go struct: a field a column, a pointer where the
  column accepts NULL, `json` and `db` tags, or `gorm` ones with the
  table's name. Decimals are strings so that no digit is lost. It is a
  start to read and adjust, not a mapping to trust blindly.
- **AI agents** reach a database through MCP only by the id of a
  connection you saved, and never see how it is made: no host, no user,
  no password. Reading (`db_schema`, `db_rows`, `db_query`,
  `db_go_structs`) is the `database` permission, which starts at `ask`;
  it runs in a session the server itself keeps read-only, whatever the
  SQL says, and an answer carries at most 200 rows, 2000 characters a
  value and about 256 KB. Changing (`db_execute`) is the
  `database-write` permission, which starts at **deny**: nothing an
  agent does turns it on, only
  `pudim mcp permissions set database-write ask`. Even allowed, a
  connection marked read-only is refused, and production or a
  statement with no `WHERE` is confirmed call by call. With `database`
  set to `allow` nobody is looking at what an agent reads from a
  development database: rows it reads go to the model's provider.

Not verified: SQL Server and MariaDB. Their code is written and
compiles, and no such server was at hand to run it against.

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

- **Format the document** (⌘⌥L, or "Lines and text" in the editor's
  menu): a Go file is laid out by gopls, imports included, as saving it
  does; JSON is indented with two spaces, keys kept in their order; HTML,
  CSS, JavaScript, TypeScript, Vue, Svelte, Markdown and YAML go through
  the project's own Prettier (`node_modules/.bin/prettier`) when it has
  one. The result stays in the buffer, unsaved, so it can be undone. A
  file that does not parse is left alone and the reason shown.
  `pudim format <file>...` does the same to files on disk, and the MCP
  tool `file_format` does it for Go and JSON only: it runs no program of
  the project. SQL and XML are not formatted.
- **Other languages are coloured, not understood.** Beside what
  GtkSourceView already colours (HTML, CSS, JavaScript, TypeScript, JSX,
  JSON, XML, SQL and many more), Pudim carries grammars for Vue and
  Svelte files, with TypeScript in `<script lang="ts">`, and for `.env`
  files. Completion, navigation and the rest are for Go only.
- **Folders that say what they hold:** in the project tree `database`,
  `public`, `tests`, `config`, `routes`, `models`, `resources`,
  `internal`, `docs`, `scripts`, `node_modules` and their usual
  relatives each have their own sign and colour.
- **What a declaration says, in the Outline:** resting the pointer on a
  row shows the comment written above the declaration and, under it,
  its signature. `pudim symbols` and `go_symbols` carry the same
  comment as `doc`.
- **Signature while typing a call:** after `(` or `,` a small box above
  the cursor shows the function's signature with the current parameter
  in bold. It follows the cursor between arguments and goes away when
  the cursor leaves the call, on Escape, or when the editor loses focus.
- **Go to implementation** (⌘F12): from an interface or one of its
  methods to the types that implement it, and from a type or a method
  to the interfaces it satisfies. One answer opens; several are listed
  in the References tab. `pudim implementations file.go:12:6` and the
  MCP tool `go_implementations` answer the same question.
- **Types and parameter names beside lines:** after a line of Go, in
  grey, the type of each variable it declares, the value of a constant,
  and the parameter each argument goes to: `n int  ‹by, label›`. They
  are at the end of the line, not inside it: GtkSourceView writes
  beside a line, not between its words. The settings menu turns them
  off. `pudim hints file.go` and the MCP tool `go_hints` give them
  with their positions.
- **Right-click in a Go file:** definition, implementation, references,
  rename, fixes and, in a test file, running or debugging the test. The
  items are about where the cursor is, not where the click was.
- **Comment lines:** ⌘/ comments the selected lines out, or back in.
  Works for Go and for the other languages with a line comment
  (`//`, `#`, `--`); not for HTML or Markdown.
- **Duplicate line:** ⌘D copies the current line or the selected lines
  right below.
- **Files changed by another program:** an agent, git in a terminal or
  a generator writes while the window is in front, and the window
  follows within a moment: tabs without unsaved edits are reloaded, new
  and removed files show in the project tree, the Git page reads again.
  A tab with unsaved edits keeps them; you are told once, and saving
  asks before overwriting the other version. A tab whose file was
  removed keeps its text. `pudim watch` prints the same changes in a
  terminal, and agents ask for them with the MCP tool `files_changed`.

Hovering a symbol shows its documentation, and saving a Go file
organizes its imports and formats it; both were already there.

Known limitations: no multiple cursors (GtkSourceView has none); hints
are not asked for in files over 6000 lines, and while a file does not
parse the last ones stay; hidden folders, `vendor` and `node_modules`
are not watched, and of a project with more than 4000 folders only a
part is, the rest being noticed when the window becomes active.

### What the editor does while you type

The editor is GtkSourceView, and Pudim turns on what it offers:

- **Snippets.** Type a short name and press Tab: `iferr`, `forr`, `fori`,
  `forn`, `func`, `meth`, `main`, `test`, `tbl` (table test), `bench`,
  `struct`, `iface`, `switch`, `select`, `gof`, `deferf`, `errf`, `pl`,
  `pf`, `handler`. Tab then goes from one place to fill in to the next.
  They are offered with the completions too. Your own go in any
  `.snippets` file of the `snippets` folder of Pudim's configuration
  (GtkSourceView's format; `pudim-go.snippets` there is an example, and
  is written again at every start).
- **Completions that leave the cursor in place.** Accepting a function
  from gopls writes its brackets and puts the cursor between them.
- **Indentation as the file has it.** A file is continued the way it is
  written, tabs or spaces and how many, found in its own text. A new
  file takes its language's usual way: tabs for Go and Makefiles, two
  spaces for YAML, JSON, HTML, CSS and JavaScript, four elsewhere. Go
  files are always tabs, as gofmt wants.
- **Keys that know about indentation.** Tab and Shift+Tab move the
  selected lines a level in or out; Backspace in the indentation takes
  a whole level; Home goes to the first character of the line, then to
  column one.
- **Lines.** ⌥↑ and ⌥↓ move the selected lines, ⌘D duplicates, ⌘J joins,
  ⌘/ comments; sorting the selected lines and changing case are in the
  menu a right-click opens, under *Lines and text*.
- **Words of the file** are offered as you type in files that are not Go.
- **Spaces left at the end of a line** are drawn, and so are no-break
  spaces. *Show tabs and spaces* in the settings (the gear) draws all
  of them.
- **Minimap**, in the settings: a small picture of the whole file beside
  the text; click or drag in it to move.

Not there: several cursors at once. GtkSourceView has one cursor, and
that is not something to build on top of it.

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

## Merging branches

The merge button beside the branch name lists the other local branches;
choosing one merges it into the current one. It ends in one of four
ways: nothing to do, the branch moved forward, a merge commit was made,
or it **stopped at conflicts**.

When it stops, the Git page says how many files are in conflict and
marks them `!`; the first opens in the editor, and a bar above it does
the work:

- this branch's lines are green, the other branch's blue;
- ↑ and ↓ go from conflict to conflict;
- **Keep mine**, **Keep theirs** and **Keep both** replace the conflict
  the cursor is in, and Undo takes that back. You can also just edit;
- with none left, **Mark as resolved** saves the file and tells Git.

**Finish merge** commits once no file is in conflict; **Abort** puts
every file back as it was before the merge, after asking. Staging a
file that still has markers asks first.

```bash
pudim git merge feature            # JSON; exit status 1 when it stops at conflicts
pudim git merge --status
pudim git conflicts cart.go        # each conflict's lines and sides (JSON)
pudim git resolve cart.go theirs 2 # one conflict; without the number, all
pudim git merge --continue         # or --abort
```

MCP clients can read the state of a merge and a file's conflicts with
`git_conflicts`, and with the `git` permission, which asks by default,
merge with `git_merge` and keep a side with `git_resolve`.

Known limitations: only local branches are merged (fetch first, then
merge the tracking branch from a terminal); no rebase, no cherry-pick;
a file deleted on one side and changed on the other has no markers and
is resolved by staging or removing it; the sides are not shown side by
side.

Not there yet: rebasing, choosing among several remotes, tags, and force push (which
will need its own confirmation). MCP clients get no fetch, pull or push
tool: `git_status` reports ahead and behind, and what they commit stays
local until you push it.

## Tests

**Test** (⌘T) runs every test of the project; the Tests tab lists what
failed first, and a row opens the failing line. The arrow beside the
button has the rest:

- **Run the test at the cursor** (⌘⇧T): in a `_test.go` file, only the
  test, fuzz target or example the cursor is in. A right-click in the
  editor offers the same.
- **Debug the test at the cursor** (⌘⇧D): that test under the debugger,
  stopping at your breakpoints.
- **Run all tests with coverage:** afterwards the lines the tests ran
  are green in the editor, the ones they did not are red, and a line
  with some of each is amber. The Tests tab lists the files, least
  covered first; a row goes to the first line not run. **Clear
  coverage** removes the colours.

```bash
pudim test ./...
pudim test -cover ./internal/cart      # percentages and the lines not run
pudim test --at cart_test.go:42        # the test that line is in
```

MCP clients have `test_run`, which takes `cover` and `file` with `line`
the same way and answers with the lines no test ran, per file.

Known limitations: the colours are of the last run with coverage and do
not follow edits made since (a file saved after the run is not painted
when opened); subtests are run with their test, not one by one;
benchmarks are not run; results appear when the run ends.

## Debugging

Pudim debugs with Delve (`pudim tools install dlv`).

- **Breakpoints:** click in the margin to the left of a line number in a
  Go file; a red arrow pointing at the line appears (orange when it has
  a condition). Click again to remove it. They are kept in
  `.pudim/local/breakpoints.json`, which Git ignores.
- **A condition:** right-click a line's margin (or ⌥-click) and type a
  Go expression in the words of that line, such as `i == 10` or
  `err != nil`. The dot becomes a diamond and the program stops there
  only when the expression is true. It cannot call functions; Delve
  refuses that in a condition.
- **Debug** (F5), next to Run, starts what Run would start, with the
  same configuration. Stop ends it, as does closing the window.
- When the program stops, the line is highlighted and the **Debug** tab
  shows the call stack and the variables of the selected frame; click a
  variable with parts to open it, click a frame to look at its caller.
  The field under the variables evaluates a Go expression in that frame.
- **Goroutines** are listed beside the call stack, the one that stopped
  selected. Click another to see where it is: the stack, the variables
  and the steps are then about that one.
- Continue (F5), step over (F10), step into (F11), step out (⇧F11) and
  pause are in the Debug tab. The program's output goes to Output.

From the command line, one stop at a time:

```bash
pudim debug ./cmd/server --break main.go:42 -- --port 8080
pudim debug ./cmd/server --break main.go:42 --if 'len(items) > 100'
pudim debug ./internal/cart --test '^TestTotal$' --break cart.go:30
```

That prints the stack, the innermost frame's variables and the
goroutines as JSON; the program's own output goes to stderr. With
`--test` the package's tests run under the debugger instead of its
program.

MCP clients get two tools, both under the `execute` permission:
`debug_breakpoints` lists or sets the saved breakpoints, and
`debug_run_to_breakpoint` runs to the first stop and returns the stack,
the local variables and the goroutines. Both take conditions, and the
second takes `test` to debug a package's tests. There is deliberately no tool to evaluate
expressions: Delve can call the program's functions from one, which
would be arbitrary code execution.

Known limitations: a breakpoint is a line number and does not move when
lines are added above it; no attaching to a running process; no hit
counts or log points; a condition that is not valid for a line is only
discovered when the program gets there or, when it does not parse, when
the debugger is started.

## Versioning

`v0.1.0` is the first tag, `v0.2.0` the API client, `v0.3.0` the
database explorer and `v0.4.0` the rest of the database client: the
data grid, the SQL console, files in and out, and its MCP tools.
`v0.5.0` is debugging tests, coverage in the editor, merging with
conflicts, every module over MCP, what GtkSourceView offers the editor,
and the first packaged application, for macOS. `v0.5.1` keeps other
programs' work safe: changes across files are applied whole or not at
all, the window follows files as agents and git change them, saving no
longer waits for gopls, and there is a package for Ubuntu 26.04.
`v0.5.2` is that package made to work on a real Ubuntu desktop: the
window keeps the system's theme, gets as narrow as 853 pixels, and
names shortcuts by the keys of the keyboard in front of it. `v0.5.3`
is the editor: folded blocks marked `[-]` and `[+]` with line numbers
that stay right, a sidebar that can be put away, formatting of Go, JSON
and (with the project's Prettier) the web's files, colours for Vue,
Svelte and `.env`, folders told apart by what they hold, and the
comment of a declaration in the Outline. `0.x` means the IDE is still changing shape;
`1.0.0` is for when the daily editing flow is complete and stable on the
three systems. A build made from a tag is given its number at build time
(`-ldflags "-X main.version=0.5.3"`); any other build reports the
version it is heading to with `-dev+<commit>`, and `.dirty` when the tree
had uncommitted changes. The commit comes from what the go command
records in the binary, not from a number typed by hand. `pudim version`
prints it.

## License

[MIT](LICENSE) for the code. The TIBRAS logotype and pennant belong to
TIBRAS, and the mascot is drawn in the spirit of the Go gopher designed
by Renee French (CC BY 4.0); see
[assets/branding/NOTICE](assets/branding/NOTICE).
