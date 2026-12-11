package database

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"strings"

	"github.com/gtcesar/pudim/internal/product"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

// postgresDialect is PostgreSQL. A connection reaches one database, so
// each database asked about is a pool of its own; schemas are the level
// under it. The catalogue is pg_catalog, which says more than
// information_schema and does not hide what the user cannot change.
//
// Routines are read with pg_proc.prokind, which is PostgreSQL 11's.
type postgresDialect struct{}

func (postgresDialect) defaultPort() int  { return 5432 }
func (postgresDialect) perDatabase() bool { return true }
func (postgresDialect) hasSchemas() bool  { return true }

func (postgresDialect) readOnly() string {
	return "every transaction of the session is read-only by default (default_transaction_read_only); SQL typed by hand can turn that off"
}

func (postgresDialect) quote(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

// sep joins the parts of a list inside one column: a character no name
// has.
const sep = "\x1f"

func (d postgresDialect) connector(c *Connection, o openOptions) (driver.Connector, error) {
	database := o.database
	if database == "" {
		database = c.Database
	}
	if database == "" {
		database = "postgres" // the one every server has
	}
	value := func(s string) string {
		return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(s) + "'"
	}
	port := c.Port
	if port == 0 {
		port = d.defaultPort()
	}
	// Everything is said here, so that the PG* variables of whoever
	// started the IDE do not decide where a saved connection goes. TLS
	// is set below, by us.
	cfg, err := pgx.ParseConfig(fmt.Sprintf("host=%s port=%d user=%s password=%s dbname=%s sslmode=disable connect_timeout=%d",
		value(c.Host), port, value(c.User), value(o.password), value(database), int(c.Timeout().Seconds())))
	if err != nil {
		return nil, err
	}
	cfg.TLSConfig = o.tls
	cfg.Fallbacks = nil
	if o.dial != nil {
		cfg.DialFunc = o.dial
	}
	cfg.RuntimeParams["application_name"] = product.Name
	if c.ReadOnly {
		cfg.RuntimeParams["default_transaction_read_only"] = "on"
	}
	return stdlib.GetConnector(*cfg), nil
}

func (postgresDialect) version(ctx context.Context, q queryer) (string, error) {
	var v string
	err := q.QueryRowContext(ctx, "SELECT 'PostgreSQL ' || current_setting('server_version')").Scan(&v)
	return v, err
}

func (postgresDialect) current(ctx context.Context, q queryer) (database, schema string, err error) {
	var s sql.NullString
	err = q.QueryRowContext(ctx, "SELECT current_database(), current_schema()").Scan(&database, &s)
	return database, s.String, err
}

func (postgresDialect) databases(ctx context.Context, q queryer) ([]string, error) {
	return names(ctx, q, "SELECT datname FROM pg_database WHERE NOT datistemplate AND datallowconn ORDER BY datname")
}

func (postgresDialect) schemas(ctx context.Context, q queryer, _ string) ([]string, error) {
	return names(ctx, q, `SELECT nspname FROM pg_namespace
		WHERE nspname NOT LIKE 'pg\_%' AND nspname <> 'information_schema' ORDER BY nspname`)
}

func postgresKind(relkind string) string {
	switch relkind {
	case "v":
		return KindView
	case "m":
		return KindMaterialized
	}
	return KindTable // ordinary, partitioned, foreign
}

func (postgresDialect) objects(ctx context.Context, q queryer, _, schema string) ([]Object, error) {
	var out []Object
	err := each(ctx, q, `SELECT c.relname, c.relkind::text, coalesce(obj_description(c.oid, 'pg_class'), ''), c.reltuples::bigint
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = $1 AND c.relkind IN ('r', 'p', 'v', 'm', 'f') ORDER BY c.relname`,
		[]any{schema}, func(r *sql.Rows) error {
			var o Object
			var kind string
			if err := r.Scan(&o.Name, &kind, &o.Comment, &o.Rows); err != nil {
				return err
			}
			if o.Kind = postgresKind(kind); o.Kind == KindView {
				o.Rows = -1
			}
			out = append(out, o)
			return nil
		})
	return out, err
}

// pgColumns is a subquery: the names of the columns numbered in an
// array, in the array's order, joined by sep.
func pgColumns(array, table string) string {
	return `array_to_string(ARRAY(SELECT a.attname FROM unnest(` + array + `) WITH ORDINALITY k(n, o)
		JOIN pg_attribute a ON a.attrelid = ` + table + ` AND a.attnum = k.n ORDER BY k.o), chr(31))`
}

func split(list string) []string {
	if list == "" {
		return nil
	}
	return strings.Split(list, sep)
}

var pgActions = map[string]string{"a": "NO ACTION", "r": "RESTRICT", "c": "CASCADE", "n": "SET NULL", "d": "SET DEFAULT"}

var pgConstraints = map[string]string{"p": ConstraintPrimary, "u": ConstraintUnique, "f": ConstraintForeign,
	"c": ConstraintCheck, "x": ConstraintExclude, "n": ConstraintNotNull}

func (postgresDialect) table(ctx context.Context, q queryer, ref Ref) (*Table, error) {
	t := &Table{Ref: ref}
	var oid int64
	var kind string
	err := q.QueryRowContext(ctx, `SELECT c.oid::bigint, c.relkind::text, coalesce(obj_description(c.oid, 'pg_class'), '')
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = $1 AND c.relname = $2 AND c.relkind IN ('r', 'p', 'v', 'm', 'f')`,
		ref.Schema, ref.Name).Scan(&oid, &kind, &t.Comment)
	if err == sql.ErrNoRows {
		return nil, errNoTable(ref)
	}
	if err != nil {
		return nil, err
	}
	t.Kind = postgresKind(kind)
	args := []any{oid}

	err = each(ctx, q, `SELECT a.attname, format_type(a.atttypid, a.atttypmod), NOT a.attnotnull,
			pg_get_expr(d.adbin, d.adrelid), a.attidentity <> '', a.attgenerated <> '',
			coalesce(col_description(a.attrelid, a.attnum), '')
		FROM pg_attribute a LEFT JOIN pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum
		WHERE a.attrelid = $1 AND a.attnum > 0 AND NOT a.attisdropped ORDER BY a.attnum`,
		args, func(r *sql.Rows) error {
			var c Column
			var def sql.NullString
			var identity bool
			if err := r.Scan(&c.Name, &c.Type, &c.Nullable, &def, &identity, &c.Generated, &c.Comment); err != nil {
				return err
			}
			if def.Valid {
				c.Default = &def.String
			}
			// A serial is a default that takes the next of a sequence.
			c.Auto = identity || (def.Valid && !c.Generated && strings.HasPrefix(def.String, "nextval("))
			t.Columns = append(t.Columns, c)
			return nil
		})
	if err != nil {
		return nil, err
	}

	err = each(ctx, q, `SELECT i.relname, x.indisunique, x.indisprimary, x.indpred IS NOT NULL, am.amname,
			array_to_string(ARRAY(SELECT pg_get_indexdef(x.indexrelid, k, true) FROM generate_series(1, x.indnkeyatts) k), chr(31))
		FROM pg_index x JOIN pg_class i ON i.oid = x.indexrelid JOIN pg_am am ON am.oid = i.relam
		WHERE x.indrelid = $1 ORDER BY i.relname`,
		args, func(r *sql.Rows) error {
			var ix Index
			var columns string
			if err := r.Scan(&ix.Name, &ix.Unique, &ix.Primary, &ix.Partial, &ix.Method, &columns); err != nil {
				return err
			}
			ix.Columns = split(columns)
			// Names come back quoted when they need it; the key's are
			// compared with plain ones below.
			if ix.Primary {
				plain := make([]string, len(ix.Columns))
				for i, c := range ix.Columns {
					plain[i] = unquotePG(c)
				}
				markPrimary(t, plain)
			}
			t.Indexes = append(t.Indexes, ix)
			return nil
		})
	if err != nil {
		return nil, err
	}

	err = each(ctx, q, `SELECT c.conname, `+pgColumns("c.conkey", "c.conrelid")+`, fn.nspname, f.relname,
			`+pgColumns("c.confkey", "c.confrelid")+`, c.confupdtype::text, c.confdeltype::text
		FROM pg_constraint c JOIN pg_class f ON f.oid = c.confrelid JOIN pg_namespace fn ON fn.oid = f.relnamespace
		WHERE c.conrelid = $1 AND c.contype = 'f' ORDER BY c.conname`,
		args, func(r *sql.Rows) error {
			var fk ForeignKey
			var columns, refColumns, onUpdate, onDelete string
			if err := r.Scan(&fk.Name, &columns, &fk.RefSchema, &fk.RefTable, &refColumns, &onUpdate, &onDelete); err != nil {
				return err
			}
			fk.Columns, fk.RefColumns = split(columns), split(refColumns)
			fk.OnUpdate, fk.OnDelete = pgActions[onUpdate], pgActions[onDelete]
			t.ForeignKeys = append(t.ForeignKeys, fk)
			return nil
		})
	if err != nil {
		return nil, err
	}

	err = each(ctx, q, `SELECT c.conname, c.contype::text, `+pgColumns("c.conkey", "c.conrelid")+`, pg_get_constraintdef(c.oid, true)
		FROM pg_constraint c WHERE c.conrelid = $1 ORDER BY c.contype, c.conname`,
		args, func(r *sql.Rows) error {
			var c Constraint
			var kind, columns string
			if err := r.Scan(&c.Name, &kind, &columns, &c.Definition); err != nil {
				return err
			}
			c.Kind, c.Columns = pgConstraints[kind], split(columns)
			if c.Kind == "" {
				c.Kind = kind
			}
			t.Constraints = append(t.Constraints, c)
			return nil
		})
	if err != nil {
		return nil, err
	}

	err = each(ctx, q, `SELECT tgname, tgtype::int, pg_get_triggerdef(oid, true) FROM pg_trigger
		WHERE tgrelid = $1 AND NOT tgisinternal ORDER BY tgname`,
		args, func(r *sql.Rows) error {
			var g Trigger
			var bits int
			if err := r.Scan(&g.Name, &bits, &g.Definition); err != nil {
				return err
			}
			// pg_trigger.tgtype, as the server's own headers name its bits.
			switch {
			case bits&64 != 0:
				g.Timing = "INSTEAD OF"
			case bits&2 != 0:
				g.Timing = "BEFORE"
			default:
				g.Timing = "AFTER"
			}
			var events []string
			for _, e := range []struct {
				bit  int
				name string
			}{{4, "INSERT"}, {16, "UPDATE"}, {8, "DELETE"}, {32, "TRUNCATE"}} {
				if bits&e.bit != 0 {
					events = append(events, e.name)
				}
			}
			g.Event = strings.Join(events, " OR ")
			t.Triggers = append(t.Triggers, g)
			return nil
		})
	return t, err
}

// unquotePG undoes the quoting pg_get_indexdef puts on a name.
func unquotePG(s string) string {
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		return strings.ReplaceAll(s[1:len(s)-1], `""`, `"`)
	}
	return s
}

func (postgresDialect) routines(ctx context.Context, q queryer, _, schema string) ([]Routine, error) {
	var out []Routine
	err := each(ctx, q, `SELECT p.proname, p.prokind::text, pg_get_function_identity_arguments(p.oid),
			coalesce(pg_get_function_result(p.oid), '')
		FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
		WHERE n.nspname = $1 AND p.prokind IN ('f', 'p') ORDER BY p.proname, 3`,
		[]any{schema}, func(r *sql.Rows) error {
			var ro Routine
			var kind string
			if err := r.Scan(&ro.Name, &kind, &ro.Arguments, &ro.Returns); err != nil {
				return err
			}
			ro.Kind = KindFunction
			if kind == "p" {
				ro.Kind = KindProcedure
			}
			out = append(out, ro)
			return nil
		})
	return out, err
}

func (postgresDialect) sequences(ctx context.Context, q queryer, _, schema string) ([]string, error) {
	return names(ctx, q, `SELECT c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = $1 AND c.relkind = 'S' ORDER BY c.relname`, schema)
}
