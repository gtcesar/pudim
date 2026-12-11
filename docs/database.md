# Database client: stages and what is pending

The database client is built in six stages. This file says where it is.

| Stage | What | State |
|---|---|---|
| 1 | Foundation: connections, credential store, dialects, catalogue | done |
| 2 | Navigation: the explorer in the window, opening a table, its structure | done |
| 3 | Data grid: a reusable grid, pages, filters, ordering, editing | done |
| 4 | SQL editor: running, results, history, completion, transactions | done |
| 5 | Integrations: MCP tools, Go code from tables, import and export | next |
| 6 | Quality: performance, memory, concurrency, documentation | pending |

## Decided

- The grid is a generic component of `internal/ui`, with no knowledge of
  databases.
- No diagram or modeller yet. The catalogue types in
  `internal/database/meta.go` are what one will read.
- Frozen columns are not planned: `GtkColumnView` has none, and two
  grids kept in step are not worth their weight now.
- Over MCP the database is read-only by default, behind a permission of
  its own.

## Pending from stage 1

- SQL Server and MariaDB were never run against a real server.
- A password typed at a terminal is echoed: it is meant to be piped in.
  The window's form will not have this problem.
- Nothing lists the relationships of a whole schema in one question; a
  table's foreign keys are read with the table.
- An SSH host that is not in `known_hosts` has to be added with `ssh`.
  The window could offer to add it after showing its key.

## Pending from stage 2

- A table with no primary key has no stable order between pages unless
  a heading is clicked to give it one.
- Procedures, functions and sequences are listed and do nothing when
  opened; their SQL is not read.
- PostgreSQL and SQL Server have no question that returns a table's SQL:
  it is rebuilt from the catalogue, says so on its first line, and
  leaves out what the catalogue questions do not read (storage options,
  partitions, grants, comments).
- "Find" in the tree searches what was already read. Nothing searches a
  server for a name.
- The explorer was run on screen against MySQL 8, PostgreSQL 16 and
  SQLite, on macOS only. The context menu was not exercised by hand.
- The connection form keeps a password in the credential store; that
  path was run only with the memory store (self-test) and, from the
  command line, with the real Keychain.

## Decided in stage 3

- A change waits on the page it was made on and is sent with the others
  in one transaction, after the SQL is shown. An update or a delete
  that does not find exactly one row undoes everything.
- A row is named by the table's primary key, or by a unique index that
  covers every row and whose columns are all required. A table with
  neither is not edited or deleted from; rows can still be added to it.
- Values travel as text parameters and the server converts them to the
  column's type. Nothing typed is ever part of a statement.
- A read-only connection is refused before the server is asked, and by
  the server too where it can be told.
- Production wants the table's name typed in the window, and
  `--production` beside `--yes` on the command line.

## Pending from stage 3

- Bytes, and values longer than the 2000 characters a page carries, are
  shown and not edited.
- A filter compares one column with one value; filters are joined by
  AND. There is no OR, no list of values, no filter written as SQL.
- "contains", "starts with" and "ends with" ignore case on PostgreSQL
  (ILIKE), follow the column's collation on MySQL and MariaDB, and
  ignore the case of ASCII letters only on SQLite.
- A key column whose value does not come back as it is stored (a
  timestamp used as a key, a float) may not find its row; the change is
  then undone and says so.
- The grid selects rows and has one current cell; there is no selection
  of a block of cells, and no context menu.
- Column widths, order and hidden columns last while the tab is open;
  they are not remembered.
- There is no foreign-key navigation (jumping to the row a value points
  at), and no editor for dates, booleans or JSON: every value is text.
- On screen, editing was run against MySQL 8 and SQLite and refused on a
  read-only PostgreSQL. The question that asks for the table's name on a
  production connection was not exercised by hand.
- SQL Server and MariaDB: written, compiled, never run.

## Decided in stage 4

- A console is one connection of its own, closed for good when the tab
  closes and never returned to the pool. A session's pool is four
  connections, so three consoles with statements running leave one for
  everything else on that connection.
- Reading a statement's words (`Split`, `Changes`, `Risky`) decides
  where to cut a script and when to ask "are you sure". It never
  decides what may run: a read-only connection is read-only because the
  server was told so, and a function called from a `SELECT` can change
  anything the login may change.
- With auto-commit off, the first statement opens the transaction, a
  `SELECT` included, as the server's own manual mode would.
- A console shows at most 1000 rows of an answer and the command line
  200 by default (`--max`, up to 10000). The rest is not read.
- History is per connection, the last 200 statements, in the user's
  configuration directory. Statements with `PASSWORD`, `IDENTIFIED`,
  `SECRET` or `CREDENTIAL` among their words are not written; values
  typed into ordinary statements are, which is why the file is never
  the project's.

## Pending from stage 4

- A console's result cannot be edited, ordered on the server or paged:
  it is what the statement answered. Its cells are cut at 2000
  characters like a table's.
- One result is shown: the last statement that answered with rows. The
  others are counted in Messages.
- A statement that answers with several result sets (a procedure) shows
  the first.
- Completion waits for the server the first time it meets a schema, for
  at most 600 ms, on the window's thread; the binding offers only the
  synchronous call. It does not know functions, nor the columns of a
  subquery or a CTE.
- `Split` knows `BEGIN … END` bodies of triggers, procedures, functions
  and events; an Oracle-style `/` or a body it does not recognise is
  cut at its first inner semicolon. Selecting the text and running the
  selection does not help there: on MySQL, write `DELIMITER`.
- The text of a console is not kept when its tab closes, and a `.sql`
  file opened in the editor has no "run on a connection".
- There is no EXPLAIN view, and no export of a result (stage 5).
- On screen, the console was run against MySQL 8 (a query, a
  transaction rolled back, the completion list) and opened on a
  read-only production PostgreSQL. Accepting a completion with Enter,
  the history menu and the production question were not exercised by
  hand; the self-test drives the rest on SQLite.
- SQL Server (`GO`, `USE`, `OUTPUT`) and MariaDB: written, compiled,
  never run.
