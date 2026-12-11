package database

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"strings"

	"github.com/go-sql-driver/mysql"
)

// mysqlDialect is MySQL and, with maria, MariaDB. A database is the only
// level above a table; the catalogue is information_schema, which both
// have, read by position because the two disagree on the case of its
// column names.
type mysqlDialect struct{ maria bool }

func (mysqlDialect) defaultPort() int     { return 3306 }
func (mysqlDialect) perDatabase() bool    { return false }
func (mysqlDialect) hasSchemas() bool     { return false }
func (d mysqlDialect) hasRoutines() bool  { return true }
func (d mysqlDialect) hasSequences() bool { return d.maria }

func (mysqlDialect) readOnly() string {
	return "every transaction of the session is read-only (SET SESSION TRANSACTION READ ONLY); SQL typed by hand can turn that off"
}

func (mysqlDialect) quote(name string) string {
	return "`" + strings.ReplaceAll(name, "`", "``") + "`"
}

func (d mysqlDialect) connector(c *Connection, o openOptions) (driver.Connector, error) {
	cfg := mysql.NewConfig()
	cfg.User, cfg.Passwd, cfg.DBName = c.User, o.password, c.Database
	cfg.Net, cfg.Addr = "tcp", hostPort(c, d)
	if strings.HasPrefix(c.Host, "/") {
		cfg.Net, cfg.Addr = "unix", c.Host
	}
	cfg.Timeout = c.Timeout()
	cfg.TLS = o.tls
	cfg.DialFunc = o.dial
	// Dates stay as the server writes them: a viewer shows 0000-00-00 as
	// that, and time.Time has no such day.
	cfg.ParseTime = false
	// An UPDATE answers with the rows it found, not the rows it had to
	// rewrite: changing a row is checked by that number being one, and a
	// value set to what it already was is still one row found.
	cfg.ClientFoundRows = true
	// What the driver would print (a connection the server closed) comes
	// back as an error anyway; an IDE's standard error is nobody's log.
	cfg.Logger = &mysql.NopLogger{}
	connector, err := mysql.NewConnector(cfg)
	if err != nil {
		return nil, err
	}
	if c.ReadOnly {
		return initConnector{connector, []string{"SET SESSION TRANSACTION READ ONLY"}}, nil
	}
	return connector, nil
}

func (mysqlDialect) version(ctx context.Context, q queryer) (string, error) {
	var v, comment string
	err := q.QueryRowContext(ctx, "SELECT VERSION(), @@version_comment").Scan(&v, &comment)
	return strings.TrimSpace(comment + " " + v), err
}

func (mysqlDialect) current(ctx context.Context, q queryer) (string, string, error) {
	var db sql.NullString
	err := q.QueryRowContext(ctx, "SELECT DATABASE()").Scan(&db)
	return db.String, "", err
}

func (mysqlDialect) databases(ctx context.Context, q queryer) ([]string, error) {
	return names(ctx, q, "SELECT SCHEMA_NAME FROM information_schema.SCHEMATA ORDER BY SCHEMA_NAME")
}

func (mysqlDialect) schemas(context.Context, queryer, string) ([]string, error) { return nil, nil }

func (mysqlDialect) objects(ctx context.Context, q queryer, database, _ string) ([]Object, error) {
	var out []Object
	err := each(ctx, q, `SELECT TABLE_NAME, TABLE_TYPE, TABLE_COMMENT, TABLE_ROWS
		FROM information_schema.TABLES WHERE TABLE_SCHEMA = ? AND TABLE_TYPE <> 'SEQUENCE' ORDER BY TABLE_NAME`,
		[]any{database}, func(r *sql.Rows) error {
			var o Object
			var kind string
			var rows sql.NullInt64
			if err := r.Scan(&o.Name, &kind, &o.Comment, &rows); err != nil {
				return err
			}
			o.Kind, o.Rows = mysqlKind(kind), -1
			if rows.Valid && o.Kind == KindTable {
				o.Rows = rows.Int64
			}
			if o.Kind == KindView {
				o.Comment = "" // the server writes "VIEW" there
			}
			out = append(out, o)
			return nil
		})
	return out, err
}

func mysqlKind(tableType string) string {
	if strings.Contains(tableType, "VIEW") {
		return KindView
	}
	return KindTable
}

func (d mysqlDialect) table(ctx context.Context, q queryer, ref Ref) (*Table, error) {
	t := &Table{Ref: ref}
	var kind string
	err := q.QueryRowContext(ctx, `SELECT TABLE_TYPE, TABLE_COMMENT FROM information_schema.TABLES
		WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ?`, ref.Database, ref.Name).Scan(&kind, &t.Comment)
	if err == sql.ErrNoRows {
		return nil, errNoTable(ref)
	}
	if err != nil {
		return nil, err
	}
	if t.Kind = mysqlKind(kind); t.Kind == KindView {
		t.Comment = ""
	}
	args := []any{ref.Database, ref.Name}

	err = each(ctx, q, `SELECT COLUMN_NAME, COLUMN_TYPE, IS_NULLABLE, COLUMN_DEFAULT, EXTRA, COLUMN_COMMENT
		FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ? ORDER BY ORDINAL_POSITION`,
		args, func(r *sql.Rows) error {
			var c Column
			var nullable, extra string
			var def sql.NullString
			if err := r.Scan(&c.Name, &c.Type, &nullable, &def, &extra, &c.Comment); err != nil {
				return err
			}
			extra = strings.ToLower(extra)
			c.Nullable = nullable == "YES"
			c.Auto = strings.Contains(extra, "auto_increment")
			// "VIRTUAL GENERATED" and "STORED GENERATED" are computed
			// columns; "DEFAULT_GENERATED" only says the default is an
			// expression, and such a column is written like any other.
			c.Generated = strings.Contains(extra, "virtual") || strings.Contains(extra, "stored") || strings.Contains(extra, "persistent")
			// MariaDB writes the word NULL for "no default" on a column
			// that takes nulls.
			if def.Valid && !(d.maria && def.String == "NULL") {
				c.Default = &def.String
			}
			t.Columns = append(t.Columns, c)
			return nil
		})
	if err != nil {
		return nil, err
	}

	// An index part that is an expression has no column name (MySQL 8).
	byName := map[string]*Index{}
	err = each(ctx, q, `SELECT INDEX_NAME, NON_UNIQUE, COALESCE(COLUMN_NAME, '(expression)'), INDEX_TYPE
		FROM information_schema.STATISTICS WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ? ORDER BY INDEX_NAME, SEQ_IN_INDEX`,
		args, func(r *sql.Rows) error {
			var name, column, method string
			var nonUnique int
			if err := r.Scan(&name, &nonUnique, &column, &method); err != nil {
				return err
			}
			ix := byName[name]
			if ix == nil {
				t.Indexes = append(t.Indexes, Index{Name: name, Unique: nonUnique == 0, Primary: name == "PRIMARY", Method: method})
				ix = &t.Indexes[len(t.Indexes)-1]
				// The slice may move as it grows: the map is rebuilt.
				for i := range t.Indexes {
					byName[t.Indexes[i].Name] = &t.Indexes[i]
				}
			}
			ix.Columns = append(ix.Columns, column)
			return nil
		})
	if err != nil {
		return nil, err
	}
	for _, ix := range t.Indexes {
		if ix.Primary {
			markPrimary(t, ix.Columns)
		}
	}

	err = each(ctx, q, `SELECT k.CONSTRAINT_NAME, k.COLUMN_NAME, k.REFERENCED_TABLE_SCHEMA, k.REFERENCED_TABLE_NAME,
			k.REFERENCED_COLUMN_NAME, r.UPDATE_RULE, r.DELETE_RULE
		FROM information_schema.KEY_COLUMN_USAGE k
		JOIN information_schema.REFERENTIAL_CONSTRAINTS r
		  ON r.CONSTRAINT_SCHEMA = k.CONSTRAINT_SCHEMA AND r.CONSTRAINT_NAME = k.CONSTRAINT_NAME AND r.TABLE_NAME = k.TABLE_NAME
		WHERE k.TABLE_SCHEMA = ? AND k.TABLE_NAME = ? AND k.REFERENCED_TABLE_NAME IS NOT NULL
		ORDER BY k.CONSTRAINT_NAME, k.ORDINAL_POSITION`,
		args, func(r *sql.Rows) error {
			var name, column, refDB, refTable, refColumn, onUpdate, onDelete string
			if err := r.Scan(&name, &column, &refDB, &refTable, &refColumn, &onUpdate, &onDelete); err != nil {
				return err
			}
			if n := len(t.ForeignKeys); n == 0 || t.ForeignKeys[n-1].Name != name {
				fk := ForeignKey{Name: name, RefTable: refTable, OnUpdate: onUpdate, OnDelete: onDelete}
				if refDB != ref.Database {
					fk.RefDatabase = refDB
				}
				t.ForeignKeys = append(t.ForeignKeys, fk)
			}
			fk := &t.ForeignKeys[len(t.ForeignKeys)-1]
			fk.Columns, fk.RefColumns = append(fk.Columns, column), append(fk.RefColumns, refColumn)
			return nil
		})
	if err != nil {
		return nil, err
	}

	// A check's name is the schema's in MySQL and the table's in MariaDB,
	// whose catalogue says which table it is of.
	join := ""
	if d.maria {
		join = " AND c.TABLE_NAME = t.TABLE_NAME"
	}
	err = each(ctx, q, `SELECT t.CONSTRAINT_NAME, t.CONSTRAINT_TYPE, c.CHECK_CLAUSE
		FROM information_schema.TABLE_CONSTRAINTS t
		LEFT JOIN information_schema.CHECK_CONSTRAINTS c
		  ON c.CONSTRAINT_SCHEMA = t.CONSTRAINT_SCHEMA AND c.CONSTRAINT_NAME = t.CONSTRAINT_NAME`+join+`
		WHERE t.TABLE_SCHEMA = ? AND t.TABLE_NAME = ? ORDER BY t.CONSTRAINT_TYPE, t.CONSTRAINT_NAME`,
		args, func(r *sql.Rows) error {
			var c Constraint
			var kind string
			var clause sql.NullString
			if err := r.Scan(&c.Name, &kind, &clause); err != nil {
				return err
			}
			c.Kind, c.Definition = strings.ToLower(kind), clause.String
			switch c.Kind {
			case ConstraintPrimary, ConstraintUnique:
				for _, ix := range t.Indexes {
					if ix.Name == c.Name {
						c.Columns = ix.Columns
					}
				}
			case ConstraintForeign:
				for _, fk := range t.ForeignKeys {
					if fk.Name == c.Name {
						c.Columns = fk.Columns
					}
				}
			}
			t.Constraints = append(t.Constraints, c)
			return nil
		})
	if err != nil {
		return nil, err
	}

	err = each(ctx, q, `SELECT TRIGGER_NAME, ACTION_TIMING, EVENT_MANIPULATION, ACTION_STATEMENT
		FROM information_schema.TRIGGERS WHERE EVENT_OBJECT_SCHEMA = ? AND EVENT_OBJECT_TABLE = ? ORDER BY TRIGGER_NAME`,
		args, func(r *sql.Rows) error {
			var g Trigger
			if err := r.Scan(&g.Name, &g.Timing, &g.Event, &g.Definition); err != nil {
				return err
			}
			t.Triggers = append(t.Triggers, g)
			return nil
		})
	return t, err
}

// markPrimary writes each column's place in the primary key.
func markPrimary(t *Table, key []string) {
	for pos, name := range key {
		for i := range t.Columns {
			if t.Columns[i].Name == name {
				t.Columns[i].Primary = pos + 1
			}
		}
	}
}

func (mysqlDialect) routines(ctx context.Context, q queryer, database, _ string) ([]Routine, error) {
	var out []Routine
	at := map[string]int{}
	err := each(ctx, q, `SELECT SPECIFIC_NAME, ROUTINE_NAME, ROUTINE_TYPE, COALESCE(DTD_IDENTIFIER, '')
		FROM information_schema.ROUTINES WHERE ROUTINE_SCHEMA = ? ORDER BY ROUTINE_NAME`,
		[]any{database}, func(r *sql.Rows) error {
			var specific, kind string
			var ro Routine
			if err := r.Scan(&specific, &ro.Name, &kind, &ro.Returns); err != nil {
				return err
			}
			ro.Kind = strings.ToLower(kind)
			at[specific] = len(out)
			out = append(out, ro)
			return nil
		})
	if err != nil {
		return nil, err
	}
	err = each(ctx, q, `SELECT SPECIFIC_NAME, COALESCE(PARAMETER_MODE, ''), COALESCE(PARAMETER_NAME, ''), DTD_IDENTIFIER
		FROM information_schema.PARAMETERS WHERE SPECIFIC_SCHEMA = ? AND ORDINAL_POSITION > 0
		ORDER BY SPECIFIC_NAME, ORDINAL_POSITION`,
		[]any{database}, func(r *sql.Rows) error {
			var specific, mode, name, kind string
			if err := r.Scan(&specific, &mode, &name, &kind); err != nil {
				return err
			}
			i, ok := at[specific]
			if !ok {
				return nil
			}
			arg := strings.TrimSpace(strings.TrimPrefix(mode+" "+name+" "+kind, "IN "))
			if out[i].Arguments != "" {
				out[i].Arguments += ", "
			}
			out[i].Arguments += arg
			return nil
		})
	return out, err
}

func (d mysqlDialect) sequences(ctx context.Context, q queryer, database, _ string) ([]string, error) {
	if !d.maria {
		return nil, nil // MySQL has none
	}
	return names(ctx, q, `SELECT TABLE_NAME FROM information_schema.TABLES
		WHERE TABLE_SCHEMA = ? AND TABLE_TYPE = 'SEQUENCE' ORDER BY TABLE_NAME`, database)
}
