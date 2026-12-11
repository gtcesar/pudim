package database

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"net/url"
	"strings"

	"github.com/mattn/go-sqlite3"
)

// sqliteDialect is a SQLite file. Its "databases" are main and whatever
// is attached; there are no schemas, routines or sequences. The
// catalogue is sqlite_master and the pragmas.
//
// A check constraint exists only in the table's own SQL, which is not
// parsed here: Constraints lists the keys and no checks.
type sqliteDialect struct{}

func (sqliteDialect) defaultPort() int  { return 0 }
func (sqliteDialect) perDatabase() bool { return false }
func (sqliteDialect) hasSchemas() bool  { return false }

func (sqliteDialect) readOnly() string {
	return "the file is opened read-only"
}

func (sqliteDialect) quote(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

// dsnConnector opens a driver with the same name every time; the SQLite
// driver has no connector of its own.
type dsnConnector struct {
	drv driver.Driver
	dsn string
}

func (c dsnConnector) Connect(context.Context) (driver.Conn, error) { return c.drv.Open(c.dsn) }
func (c dsnConnector) Driver() driver.Driver                        { return c.drv }

func (sqliteDialect) connector(c *Connection, o openOptions) (driver.Connector, error) {
	// mode=rw, never rwc: a mistyped path is an error, not a new empty
	// database.
	mode := "rw"
	params := url.Values{"_foreign_keys": {"1"}, "_busy_timeout": {"5000"}}
	if c.ReadOnly {
		mode = "ro"
		params.Set("_query_only", "1")
	}
	params.Set("mode", mode)
	dsn := "file:" + (&url.URL{Path: o.file}).EscapedPath() + "?" + params.Encode()
	return dsnConnector{&sqlite3.SQLiteDriver{}, dsn}, nil
}

func (sqliteDialect) version(ctx context.Context, q queryer) (string, error) {
	var v string
	err := q.QueryRowContext(ctx, "SELECT 'SQLite ' || sqlite_version()").Scan(&v)
	return v, err
}

func (sqliteDialect) current(context.Context, queryer) (string, string, error) {
	return "main", "", nil
}

func (sqliteDialect) databases(ctx context.Context, q queryer) ([]string, error) {
	return names(ctx, q, "SELECT name FROM pragma_database_list ORDER BY seq")
}

func (sqliteDialect) schemas(context.Context, queryer, string) ([]string, error) { return nil, nil }

func (d sqliteDialect) objects(ctx context.Context, q queryer, database, _ string) ([]Object, error) {
	var out []Object
	err := each(ctx, q, `SELECT name, type FROM `+d.quote(database)+`.sqlite_master
		WHERE type IN ('table', 'view') AND name NOT LIKE 'sqlite\_%' ESCAPE '\' ORDER BY name`,
		nil, func(r *sql.Rows) error {
			o := Object{Rows: -1}
			if err := r.Scan(&o.Name, &o.Kind); err != nil {
				return err
			}
			out = append(out, o)
			return nil
		})
	return out, err
}

func (d sqliteDialect) table(ctx context.Context, q queryer, ref Ref) (*Table, error) {
	t := &Table{Ref: ref}
	master := d.quote(ref.Database) + ".sqlite_master"
	err := q.QueryRowContext(ctx, `SELECT type FROM `+master+` WHERE type IN ('table', 'view') AND name = ?`, ref.Name).Scan(&t.Kind)
	if err == sql.ErrNoRows {
		return nil, errNoTable(ref)
	}
	if err != nil {
		return nil, err
	}
	args := []any{ref.Name, ref.Database}

	keyed := 0
	err = each(ctx, q, `SELECT name, type, "notnull", dflt_value, pk, hidden FROM pragma_table_xinfo(?, ?) ORDER BY cid`,
		args, func(r *sql.Rows) error {
			var c Column
			var notNull, hidden int
			var def sql.NullString
			if err := r.Scan(&c.Name, &c.Type, &notNull, &def, &c.Primary, &hidden); err != nil {
				return err
			}
			if hidden == 1 {
				return nil // a virtual table's own hidden column
			}
			c.Nullable, c.Generated = notNull == 0, hidden > 1
			if def.Valid {
				c.Default = &def.String
			}
			if c.Primary > 0 {
				keyed++
			}
			t.Columns = append(t.Columns, c)
			return nil
		})
	if err != nil {
		return nil, err
	}
	// A lone INTEGER primary key is the row's own number, which SQLite
	// gives when none is.
	if keyed == 1 {
		for i := range t.Columns {
			if c := &t.Columns[i]; c.Primary == 1 && strings.EqualFold(c.Type, "INTEGER") {
				c.Auto, c.Nullable = true, false
			}
		}
	}

	err = each(ctx, q, `SELECT name, "unique", origin, partial FROM pragma_index_list(?, ?) ORDER BY name`,
		args, func(r *sql.Rows) error {
			var ix Index
			var origin string
			if err := r.Scan(&ix.Name, &ix.Unique, &origin, &ix.Partial); err != nil {
				return err
			}
			ix.Primary = origin == "pk"
			t.Indexes = append(t.Indexes, ix)
			return nil
		})
	if err != nil {
		return nil, err
	}
	for i := range t.Indexes {
		ix := &t.Indexes[i]
		ix.Columns, err = names(ctx, q, `SELECT coalesce(name, '(expression)') FROM pragma_index_info(?, ?) ORDER BY seqno`, ix.Name, ref.Database)
		if err != nil {
			return nil, err
		}
		kind := ConstraintUnique
		if ix.Primary {
			kind = ConstraintPrimary
		}
		if ix.Unique {
			t.Constraints = append(t.Constraints, Constraint{Name: ix.Name, Kind: kind, Columns: ix.Columns})
		}
	}

	// The row's own number is a key with no index behind it.
	if key := t.PrimaryKey(); key != nil {
		listed := false
		for _, ix := range t.Indexes {
			listed = listed || ix.Primary
		}
		if !listed {
			t.Constraints = append([]Constraint{{Kind: ConstraintPrimary, Columns: key}}, t.Constraints...)
		}
	}

	// A foreign key has a number and no name here.
	last := -1
	err = each(ctx, q, `SELECT id, "table", "from", "to", on_update, on_delete FROM pragma_foreign_key_list(?, ?) ORDER BY id, seq`,
		args, func(r *sql.Rows) error {
			var id int
			var table, from, onUpdate, onDelete string
			var to sql.NullString
			if err := r.Scan(&id, &table, &from, &to, &onUpdate, &onDelete); err != nil {
				return err
			}
			if id != last {
				last = id
				t.ForeignKeys = append(t.ForeignKeys, ForeignKey{RefTable: table, OnUpdate: onUpdate, OnDelete: onDelete})
			}
			fk := &t.ForeignKeys[len(t.ForeignKeys)-1]
			fk.Columns = append(fk.Columns, from)
			if to.Valid { // absent when the key points at the other's primary key
				fk.RefColumns = append(fk.RefColumns, to.String)
			}
			return nil
		})
	if err != nil {
		return nil, err
	}
	for _, fk := range t.ForeignKeys {
		t.Constraints = append(t.Constraints, Constraint{Kind: ConstraintForeign, Columns: fk.Columns})
	}

	err = each(ctx, q, `SELECT name, coalesce(sql, '') FROM `+master+` WHERE type = 'trigger' AND tbl_name = ? ORDER BY name`,
		[]any{ref.Name}, func(r *sql.Rows) error {
			var g Trigger
			if err := r.Scan(&g.Name, &g.Definition); err != nil {
				return err
			}
			t.Triggers = append(t.Triggers, g)
			return nil
		})
	return t, err
}

func (sqliteDialect) routines(context.Context, queryer, string, string) ([]Routine, error) {
	return nil, nil
}

func (sqliteDialect) sequences(context.Context, queryer, string, string) ([]string, error) {
	return nil, nil
}
