# Database client: stages and what is pending

The database client is built in six stages. This file says where it is.

| Stage | What | State |
|---|---|---|
| 1 | Foundation: connections, credential store, dialects, catalogue | done |
| 2 | Navigation: the explorer in the window, opening a table, its structure | done |
| 3 | Data grid: a reusable grid, pages, filters, ordering, editing | next |
| 4 | SQL editor: running, results, history, completion, transactions | pending |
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

- The grid shows and copies; it does not edit, filter or order. Rows
  come in the order of the primary key, 200 at a time. All of that is
  stage 3.
- A table's rows are read with no filter, so a table with no primary key
  has no stable order between pages.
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
