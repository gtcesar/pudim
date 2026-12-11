# Database client: stages and what is pending

The database client is built in six stages. This file says where it is.

| Stage | What | State |
|---|---|---|
| 1 | Foundation: connections, credential store, dialects, catalogue | done |
| 2 | Navigation: the explorer in the window, opening a table, its structure | done |
| 3 | Data grid: a reusable grid, pages, filters, ordering, editing | done |
| 4 | SQL editor: running, results, history, completion, transactions | next |
| 5 | Integrations: MCP tools, Go code from tables, import and export | pending |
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
