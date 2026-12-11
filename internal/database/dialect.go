package database

import (
	"context"
	"crypto/tls"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
)

// dialect is what is particular to one kind of server.
type dialect interface {
	defaultPort() int
	// connector opens connections as o says.
	connector(c *Connection, o openOptions) (driver.Connector, error)

	// perDatabase says a connection reaches one database only, so that
	// another database is another pool (PostgreSQL).
	perDatabase() bool
	// hasSchemas says there are schemas between a database and its
	// tables.
	hasSchemas() bool
	// hasRoutines and hasSequences say whether the server has stored
	// procedures and functions, and sequences, at all.
	hasRoutines() bool
	hasSequences() bool
	// param is the n-th parameter of a statement, counted from one.
	param(n int) string
	// asText reads a column as text, for a search inside what it shows.
	asText(column string) string
	// like is the comparison a search uses; one that ignores case where
	// the server has it.
	like() string
	// insertDefaults is the INSERT of a row with nothing given.
	insertDefaults(table string) string
	// readOnly is how the server is asked to refuse changes, in words
	// for the user; "" when it cannot be asked.
	readOnly() string
	// quote writes a name so that the server reads it as that name.
	quote(name string) string

	version(ctx context.Context, q queryer) (string, error)
	// current is the database, and the schema, a query with no names
	// lands in.
	current(ctx context.Context, q queryer) (database, schema string, err error)
	databases(ctx context.Context, q queryer) ([]string, error)
	schemas(ctx context.Context, q queryer, database string) ([]string, error)
	objects(ctx context.Context, q queryer, database, schema string) ([]Object, error)
	table(ctx context.Context, q queryer, ref Ref) (*Table, error)
	// qualified is a table's name in full, as a query on its pool
	// writes it.
	qualified(ref Ref) string
	// page is the end of a query that takes limit rows after offset, in
	// the order of the quoted names in order.
	page(order []string, limit, offset int) string
	// ddl is the SQL that makes t; see Session.DDL.
	ddl(ctx context.Context, q queryer, t *Table) (string, error)
	routines(ctx context.Context, q queryer, database, schema string) ([]Routine, error)
	sequences(ctx context.Context, q queryer, database, schema string) ([]string, error)
}

// openOptions is what a dialect needs besides the connection's settings.
type openOptions struct {
	password string
	// database replaces the connection's own, for a pool on another one.
	database string
	// file is the SQLite file, already an absolute path.
	file string
	// dial replaces the network, when the server is behind a tunnel.
	dial func(ctx context.Context, network, addr string) (net.Conn, error)
	// tls is nil for a conversation in the clear.
	tls *tls.Config
}

// queryer is what reading a catalogue needs: a pool, or one connection.
type queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func dialectOf(name string) (dialect, error) {
	switch name {
	case MySQL:
		return mysqlDialect{}, nil
	case MariaDB:
		return mysqlDialect{maria: true}, nil
	case Postgres:
		return postgresDialect{}, nil
	case SQLite:
		return sqliteDialect{}, nil
	case SQLServer:
		return sqlserverDialect{}, nil
	}
	return nil, fmt.Errorf("database: the driver is one of %s, not %q", strings.Join(Drivers, ", "), name)
}

// each runs a query and calls scan for every row.
func each(ctx context.Context, q queryer, query string, args []any, scan func(*sql.Rows) error) error {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := scan(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

// names runs a query of one column of text.
func names(ctx context.Context, q queryer, query string, args ...any) ([]string, error) {
	var out []string
	err := each(ctx, q, query, args, func(r *sql.Rows) error {
		var s string
		if err := r.Scan(&s); err != nil {
			return err
		}
		out = append(out, s)
		return nil
	})
	return out, err
}

// initConnector runs statements on every connection a pool opens, which
// is how a setting of the session reaches all of them.
type initConnector struct {
	driver.Connector
	statements []string
}

func (c initConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	execer, ok := conn.(driver.ExecerContext)
	if !ok {
		conn.Close()
		return nil, fmt.Errorf("database: the driver cannot prepare a session")
	}
	for _, s := range c.statements {
		if _, err := execer.ExecContext(ctx, s, nil); err != nil {
			conn.Close()
			return nil, fmt.Errorf("database: preparing the session (%s): %w", s, err)
		}
	}
	return conn, nil
}

// hostPort is the address of the server.
func hostPort(c *Connection, d dialect) string {
	port := c.Port
	if port == 0 {
		port = d.defaultPort()
	}
	return net.JoinHostPort(c.Host, fmt.Sprint(port))
}

// errNoTable is a table that is not there; ref says which.
func errNoTable(ref Ref) error {
	return fmt.Errorf("database: there is no table or view %s", ref.String())
}

// String is the name as a person writes it.
func (r Ref) String() string {
	parts := []string{}
	for _, p := range []string{r.Database, r.Schema, r.Name} {
		if p != "" {
			parts = append(parts, p)
		}
	}
	return strings.Join(parts, ".")
}

// The pool is small: an IDE asks one thing at a time, and a server's
// connections are not ours to use up.
const (
	poolOpen = 4
	poolIdle = 2
	poolLife = 5 * time.Minute
)

func (postgresDialect) hasRoutines() bool   { return true }
func (postgresDialect) hasSequences() bool  { return true }
func (sqliteDialect) hasRoutines() bool     { return false }
func (sqliteDialect) hasSequences() bool    { return false }
func (sqlserverDialect) hasRoutines() bool  { return true }
func (sqlserverDialect) hasSequences() bool { return true }

func (mysqlDialect) param(int) string            { return "?" }
func (mysqlDialect) asText(column string) string { return "CAST(" + column + " AS CHAR)" }

// LIKE follows the column's collation, which on MySQL usually ignores
// case already.
func (mysqlDialect) like() string { return "LIKE" }
func (mysqlDialect) insertDefaults(table string) string {
	return "INSERT INTO " + table + " () VALUES ()"
}

func (postgresDialect) param(n int) string          { return "$" + strconv.Itoa(n) }
func (postgresDialect) asText(column string) string { return column + "::text" }
func (postgresDialect) like() string                { return "ILIKE" }
func (postgresDialect) insertDefaults(table string) string {
	return "INSERT INTO " + table + " DEFAULT VALUES"
}

func (sqliteDialect) param(int) string            { return "?" }
func (sqliteDialect) asText(column string) string { return "CAST(" + column + " AS TEXT)" }

// SQLite's LIKE ignores the case of ASCII letters only.
func (sqliteDialect) like() string { return "LIKE" }
func (sqliteDialect) insertDefaults(table string) string {
	return "INSERT INTO " + table + " DEFAULT VALUES"
}

func (sqlserverDialect) param(n int) string { return "@p" + strconv.Itoa(n) }
func (sqlserverDialect) asText(column string) string {
	return "CAST(" + column + " AS NVARCHAR(MAX))"
}
func (sqlserverDialect) like() string { return "LIKE" }
func (sqlserverDialect) insertDefaults(table string) string {
	return "INSERT INTO " + table + " DEFAULT VALUES"
}
