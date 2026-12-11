# Database client: stages and what is pending

The database client is built in six stages. This file says where it is.

| Stage | What | State |
|---|---|---|
| 1 | Foundation: connections, credential store, dialects, catalogue | done |
| 2 | Navigation: the explorer in the window, opening a table, its structure | next |
| 3 | Data grid: a reusable grid, pages, filters, ordering, editing | pending |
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
- The table's own SQL (the DDL) is not read yet; it belongs to stage 2,
  with the SQL tab.
- Nothing lists the relationships of a whole schema in one question; a
  table's foreign keys are read with the table.
- An SSH host that is not in `known_hosts` has to be added with `ssh`.
  The window could offer to add it after showing its key.
