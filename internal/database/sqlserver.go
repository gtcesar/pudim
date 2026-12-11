package database

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"net"
	"net/url"
	"strings"

	"github.com/gtcesar/pudim/internal/product"
	mssql "github.com/microsoft/go-mssqldb"
	"github.com/microsoft/go-mssqldb/msdsn"
)

// sqlserverDialect is Microsoft SQL Server. One connection reaches every
// database by a three-part name, so there is one pool; schemas are the
// level under a database. The catalogue is the sys views of each
// database.
//
// Nothing asks this server for a read-only session: there is no such
// setting (ApplicationIntent only chooses a replica). A read-only
// connection is as read-only as its login's permissions.
type sqlserverDialect struct{}

func (sqlserverDialect) defaultPort() int  { return 1433 }
func (sqlserverDialect) perDatabase() bool { return false }
func (sqlserverDialect) hasSchemas() bool  { return true }
func (sqlserverDialect) readOnly() string  { return "" }

func (sqlserverDialect) quote(name string) string {
	return "[" + strings.ReplaceAll(name, "]", "]]") + "]"
}

// tunnelDialer gives the driver our network.
type tunnelDialer struct {
	dial func(ctx context.Context, network, addr string) (net.Conn, error)
}

func (t tunnelDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return t.dial(ctx, network, addr)
}

func (d sqlserverDialect) connector(c *Connection, o openOptions) (driver.Connector, error) {
	q := url.Values{"app name": {product.Name}, "dial timeout": {fmt.Sprint(int(c.Timeout().Seconds()))}}
	if c.Database != "" {
		q.Set("database", c.Database)
	}
	// Without TLS asked for, only the login is encrypted, which is what
	// the server does by itself.
	q.Set("encrypt", "false")
	if o.tls != nil {
		q.Set("encrypt", "true")
		q.Set("TrustServerCertificate", "true") // replaced by our own checks below
	}
	u := url.URL{Scheme: "sqlserver", Host: hostPort(c, d), RawQuery: q.Encode()}
	if c.User != "" {
		u.User = url.UserPassword(c.User, o.password)
	}
	cfg, err := msdsn.Parse(u.String())
	if err != nil {
		return nil, err
	}
	if o.tls != nil {
		own := o.tls.Clone()
		// The protocol wraps TLS records in its own packets, which
		// breaks when their size changes along the way.
		own.DynamicRecordSizingDisabled = true
		cfg.TLSConfig, cfg.HostInCertificateProvided = own, true
	}
	connector := mssql.NewConnectorConfig(cfg)
	if o.dial != nil {
		connector.Dialer = tunnelDialer{o.dial}
	}
	return connector, nil
}

func (sqlserverDialect) version(ctx context.Context, q queryer) (string, error) {
	var v string
	err := q.QueryRowContext(ctx, "SELECT @@VERSION").Scan(&v)
	if i := strings.IndexByte(v, '\n'); i > 0 {
		v = v[:i] // the rest is the build date and the operating system
	}
	return strings.TrimSpace(v), err
}

func (sqlserverDialect) current(ctx context.Context, q queryer) (database, schema string, err error) {
	var s sql.NullString
	err = q.QueryRowContext(ctx, "SELECT DB_NAME(), SCHEMA_NAME()").Scan(&database, &s)
	return database, s.String, err
}

func (sqlserverDialect) databases(ctx context.Context, q queryer) ([]string, error) {
	return names(ctx, q, "SELECT name FROM sys.databases WHERE state = 0 AND HAS_DBACCESS(name) = 1 ORDER BY name")
}

// sys is the catalogue of a database.
func (d sqlserverDialect) sys(database string) string { return d.quote(database) + ".sys." }

func (d sqlserverDialect) schemas(ctx context.Context, q queryer, database string) ([]string, error) {
	// The schemas of the fixed roles are numbered from 16384.
	return names(ctx, q, `SELECT name FROM `+d.sys(database)+`schemas
		WHERE schema_id < 16384 AND name NOT IN ('sys', 'INFORMATION_SCHEMA', 'guest') ORDER BY name`)
}

func (d sqlserverDialect) objects(ctx context.Context, q queryer, database, schema string) ([]Object, error) {
	sys := d.sys(database)
	var out []Object
	err := each(ctx, q, `SELECT o.name, RTRIM(o.type), CAST(ISNULL(ep.value, '') AS nvarchar(4000)),
			ISNULL((SELECT SUM(p.rows) FROM `+sys+`partitions p WHERE p.object_id = o.object_id AND p.index_id IN (0, 1)), -1)
		FROM `+sys+`objects o JOIN `+sys+`schemas s ON s.schema_id = o.schema_id
		LEFT JOIN `+sys+`extended_properties ep
		  ON ep.class = 1 AND ep.major_id = o.object_id AND ep.minor_id = 0 AND ep.name = 'MS_Description'
		WHERE s.name = @p1 AND o.type IN ('U', 'V') ORDER BY o.name`,
		[]any{schema}, func(r *sql.Rows) error {
			var o Object
			var kind string
			if err := r.Scan(&o.Name, &kind, &o.Comment, &o.Rows); err != nil {
				return err
			}
			o.Kind = KindTable
			if kind == "V" {
				o.Kind, o.Rows = KindView, -1
			}
			out = append(out, o)
			return nil
		})
	return out, err
}

// sqlserverType writes a type with its size, which the catalogue keeps
// apart.
func sqlserverType(name string, length, precision, scale int) string {
	switch name {
	case "nvarchar", "nchar", "varchar", "char", "varbinary", "binary":
		if length == -1 {
			return name + "(max)"
		}
		if name[0] == 'n' {
			length /= 2 // kept in bytes, two per character
		}
		return fmt.Sprintf("%s(%d)", name, length)
	case "decimal", "numeric":
		return fmt.Sprintf("%s(%d,%d)", name, precision, scale)
	case "datetime2", "time", "datetimeoffset":
		return fmt.Sprintf("%s(%d)", name, scale)
	}
	return name
}

func (d sqlserverDialect) table(ctx context.Context, q queryer, ref Ref) (*Table, error) {
	sys := d.sys(ref.Database)
	t := &Table{Ref: ref}
	var id int64
	var kind string
	err := q.QueryRowContext(ctx, `SELECT o.object_id, RTRIM(o.type), CAST(ISNULL(ep.value, '') AS nvarchar(4000))
		FROM `+sys+`objects o JOIN `+sys+`schemas s ON s.schema_id = o.schema_id
		LEFT JOIN `+sys+`extended_properties ep
		  ON ep.class = 1 AND ep.major_id = o.object_id AND ep.minor_id = 0 AND ep.name = 'MS_Description'
		WHERE s.name = @p1 AND o.name = @p2 AND o.type IN ('U', 'V')`, ref.Schema, ref.Name).Scan(&id, &kind, &t.Comment)
	if err == sql.ErrNoRows {
		return nil, errNoTable(ref)
	}
	if err != nil {
		return nil, err
	}
	t.Kind = KindTable
	if kind == "V" {
		t.Kind = KindView
	}
	args := []any{id}

	err = each(ctx, q, `SELECT c.name, ty.name, c.max_length, c.precision, c.scale, c.is_nullable, dc.definition,
			c.is_identity, c.is_computed, CAST(ISNULL(ep.value, '') AS nvarchar(4000))
		FROM `+sys+`columns c JOIN `+sys+`types ty ON ty.user_type_id = c.user_type_id
		LEFT JOIN `+sys+`default_constraints dc ON dc.object_id = c.default_object_id
		LEFT JOIN `+sys+`extended_properties ep
		  ON ep.class = 1 AND ep.major_id = c.object_id AND ep.minor_id = c.column_id AND ep.name = 'MS_Description'
		WHERE c.object_id = @p1 ORDER BY c.column_id`,
		args, func(r *sql.Rows) error {
			var c Column
			var typeName string
			var length, precision, scale int
			var def sql.NullString
			if err := r.Scan(&c.Name, &typeName, &length, &precision, &scale, &c.Nullable, &def, &c.Auto, &c.Generated, &c.Comment); err != nil {
				return err
			}
			c.Type = sqlserverType(typeName, length, precision, scale)
			if def.Valid {
				c.Default = &def.String
			}
			t.Columns = append(t.Columns, c)
			return nil
		})
	if err != nil {
		return nil, err
	}

	// Heaps (type 0) are not indexes; included columns are not part of
	// the key.
	err = each(ctx, q, `SELECT i.name, i.is_unique, i.is_primary_key, i.has_filter, i.type_desc, c.name
		FROM `+sys+`indexes i
		JOIN `+sys+`index_columns ic ON ic.object_id = i.object_id AND ic.index_id = i.index_id
		JOIN `+sys+`columns c ON c.object_id = ic.object_id AND c.column_id = ic.column_id
		WHERE i.object_id = @p1 AND i.type > 0 AND ic.is_included_column = 0 ORDER BY i.name, ic.key_ordinal`,
		args, func(r *sql.Rows) error {
			var name, method, column string
			var unique, primary, partial bool
			if err := r.Scan(&name, &unique, &primary, &partial, &method, &column); err != nil {
				return err
			}
			if n := len(t.Indexes); n == 0 || t.Indexes[n-1].Name != name {
				t.Indexes = append(t.Indexes, Index{Name: name, Unique: unique, Primary: primary, Method: method, Partial: partial})
			}
			ix := &t.Indexes[len(t.Indexes)-1]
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

	err = each(ctx, q, `SELECT fk.name, pc.name, rs.name, rt.name, rc.name,
			fk.update_referential_action_desc, fk.delete_referential_action_desc
		FROM `+sys+`foreign_keys fk
		JOIN `+sys+`foreign_key_columns fkc ON fkc.constraint_object_id = fk.object_id
		JOIN `+sys+`columns pc ON pc.object_id = fkc.parent_object_id AND pc.column_id = fkc.parent_column_id
		JOIN `+sys+`objects rt ON rt.object_id = fk.referenced_object_id
		JOIN `+sys+`schemas rs ON rs.schema_id = rt.schema_id
		JOIN `+sys+`columns rc ON rc.object_id = fkc.referenced_object_id AND rc.column_id = fkc.referenced_column_id
		WHERE fk.parent_object_id = @p1 ORDER BY fk.name, fkc.constraint_column_id`,
		args, func(r *sql.Rows) error {
			var name, column, refSchema, refTable, refColumn, onUpdate, onDelete string
			if err := r.Scan(&name, &column, &refSchema, &refTable, &refColumn, &onUpdate, &onDelete); err != nil {
				return err
			}
			if n := len(t.ForeignKeys); n == 0 || t.ForeignKeys[n-1].Name != name {
				t.ForeignKeys = append(t.ForeignKeys, ForeignKey{Name: name, RefSchema: refSchema, RefTable: refTable,
					OnUpdate: strings.ReplaceAll(onUpdate, "_", " "), OnDelete: strings.ReplaceAll(onDelete, "_", " ")})
			}
			fk := &t.ForeignKeys[len(t.ForeignKeys)-1]
			fk.Columns, fk.RefColumns = append(fk.Columns, column), append(fk.RefColumns, refColumn)
			return nil
		})
	if err != nil {
		return nil, err
	}

	err = each(ctx, q, `SELECT name, RTRIM(type), '' FROM `+sys+`key_constraints WHERE parent_object_id = @p1
		UNION ALL SELECT name, 'C', definition FROM `+sys+`check_constraints WHERE parent_object_id = @p1
		UNION ALL SELECT name, 'F', '' FROM `+sys+`foreign_keys WHERE parent_object_id = @p1
		ORDER BY 2, 1`,
		args, func(r *sql.Rows) error {
			var c Constraint
			var kind string
			if err := r.Scan(&c.Name, &kind, &c.Definition); err != nil {
				return err
			}
			switch kind {
			case "PK", "UQ":
				c.Kind = ConstraintUnique
				if kind == "PK" {
					c.Kind = ConstraintPrimary
				}
				for _, ix := range t.Indexes {
					if ix.Name == c.Name {
						c.Columns = ix.Columns
					}
				}
			case "F":
				c.Kind = ConstraintForeign
				for _, fk := range t.ForeignKeys {
					if fk.Name == c.Name {
						c.Columns = fk.Columns
					}
				}
			default:
				c.Kind = ConstraintCheck
			}
			t.Constraints = append(t.Constraints, c)
			return nil
		})
	if err != nil {
		return nil, err
	}

	err = each(ctx, q, `SELECT tr.name, tr.is_instead_of_trigger, te.type_desc, ISNULL(m.definition, '')
		FROM `+sys+`triggers tr
		JOIN `+sys+`trigger_events te ON te.object_id = tr.object_id
		LEFT JOIN `+sys+`sql_modules m ON m.object_id = tr.object_id
		WHERE tr.parent_id = @p1 ORDER BY tr.name, te.type`,
		args, func(r *sql.Rows) error {
			var name, event, definition string
			var instead bool
			if err := r.Scan(&name, &instead, &event, &definition); err != nil {
				return err
			}
			if n := len(t.Triggers); n > 0 && t.Triggers[n-1].Name == name {
				t.Triggers[n-1].Event += " OR " + event
				return nil
			}
			g := Trigger{Name: name, Timing: "AFTER", Event: event, Definition: definition}
			if instead {
				g.Timing = "INSTEAD OF"
			}
			t.Triggers = append(t.Triggers, g)
			return nil
		})
	return t, err
}

func (d sqlserverDialect) routines(ctx context.Context, q queryer, database, schema string) ([]Routine, error) {
	sys := d.sys(database)
	var out []Routine
	at := map[int64]int{}
	err := each(ctx, q, `SELECT o.object_id, o.name, RTRIM(o.type)
		FROM `+sys+`objects o JOIN `+sys+`schemas s ON s.schema_id = o.schema_id
		WHERE s.name = @p1 AND o.type IN ('P', 'FN', 'IF', 'TF') ORDER BY o.name`,
		[]any{schema}, func(r *sql.Rows) error {
			var id int64
			var ro Routine
			var kind string
			if err := r.Scan(&id, &ro.Name, &kind); err != nil {
				return err
			}
			ro.Kind = KindFunction
			switch kind {
			case "P":
				ro.Kind = KindProcedure
			case "IF", "TF":
				ro.Returns = "table"
			}
			at[id] = len(out)
			out = append(out, ro)
			return nil
		})
	if err != nil {
		return nil, err
	}
	// Parameter 0 is what a scalar function returns.
	err = each(ctx, q, `SELECT p.object_id, p.parameter_id, p.name, ty.name, p.max_length, p.precision, p.scale, p.is_output
		FROM `+sys+`parameters p JOIN `+sys+`types ty ON ty.user_type_id = p.user_type_id
		JOIN `+sys+`objects o ON o.object_id = p.object_id JOIN `+sys+`schemas s ON s.schema_id = o.schema_id
		WHERE s.name = @p1 ORDER BY p.object_id, p.parameter_id`,
		[]any{schema}, func(r *sql.Rows) error {
			var id int64
			var n, length, precision, scale int
			var name, typeName string
			var output bool
			if err := r.Scan(&id, &n, &name, &typeName, &length, &precision, &scale, &output); err != nil {
				return err
			}
			i, ok := at[id]
			if !ok {
				return nil
			}
			kind := sqlserverType(typeName, length, precision, scale)
			if n == 0 {
				out[i].Returns = kind
				return nil
			}
			if out[i].Arguments != "" {
				out[i].Arguments += ", "
			}
			out[i].Arguments += name + " " + kind
			if output {
				out[i].Arguments += " OUTPUT"
			}
			return nil
		})
	return out, err
}

func (d sqlserverDialect) sequences(ctx context.Context, q queryer, database, schema string) ([]string, error) {
	sys := d.sys(database)
	return names(ctx, q, `SELECT q.name FROM `+sys+`sequences q JOIN `+sys+`schemas s ON s.schema_id = q.schema_id
		WHERE s.name = @p1 ORDER BY q.name`, schema)
}
