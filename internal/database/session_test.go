package database

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/gtcesar/pudim/internal/product"
)

// The tests below talk to real servers. SQLite always runs. MySQL and
// PostgreSQL run when a variable says where a throwaway database is:
//
//	PUDIM_TEST_MYSQL=mysql://root@127.0.0.1:3306/pudim_test
//	PUDIM_TEST_POSTGRES=postgres://root@127.0.0.1:5432/pudim_test
//
// Everything they create is dropped first and is in that database only;
// one whose name does not say "test" is refused.

// target is a server to test against.
type target struct {
	conn     Connection
	password string
	// schema is where the fixture is, for servers with schemas.
	schema string
	// setup creates the fixture; each statement runs alone.
	setup []string
}

func fromEnv(t *testing.T, variable, driver string) (Connection, string) {
	t.Helper()
	raw := product.Getenv(variable)
	if raw == "" {
		t.Skipf("%s is not set", product.EnvName(variable))
	}
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	c := Connection{ID: "t", Driver: driver, Host: u.Hostname(), User: u.User.Username(), Database: strings.TrimPrefix(u.Path, "/"), Scope: ScopeProject}
	if !strings.Contains(c.Database, "test") {
		t.Fatalf("%s names the database %q, which does not say it is for tests", product.EnvName(variable), c.Database)
	}
	if p := u.Port(); p != "" {
		var port int
		for _, ch := range p {
			port = port*10 + int(ch-'0')
		}
		c.Port = port
	}
	password, _ := u.User.Password()
	return c, password
}

func mysqlTarget(t *testing.T) target {
	c, pw := fromEnv(t, "TEST_MYSQL", MySQL)
	return target{conn: c, password: pw, setup: []string{
		"DROP VIEW IF EXISTS big_orders",
		"DROP TABLE IF EXISTS order_items, orders, customers, `odd ``name`, later",
		"DROP FUNCTION IF EXISTS order_total",
		"DROP PROCEDURE IF EXISTS close_order",
		`CREATE TABLE customers (
			id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
			email VARCHAR(120) NOT NULL COMMENT 'where invoices go',
			name VARCHAR(80) NULL DEFAULT 'anonymous',
			created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			UNIQUE KEY customers_email (email)
		) COMMENT='who buys'`,
		`CREATE TABLE orders (
			id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
			customer_id BIGINT UNSIGNED NOT NULL,
			total DECIMAL(10,2) NOT NULL DEFAULT 0,
			doubled DECIMAL(11,2) GENERATED ALWAYS AS (total * 2) VIRTUAL,
			KEY orders_customer_total (customer_id, total),
			CONSTRAINT orders_customer FOREIGN KEY (customer_id) REFERENCES customers (id) ON DELETE CASCADE,
			CONSTRAINT orders_total_positive CHECK (total >= 0)
		)`,
		`CREATE TABLE order_items (
			order_id BIGINT UNSIGNED NOT NULL,
			line INT NOT NULL,
			sku VARCHAR(40) NOT NULL,
			PRIMARY KEY (order_id, line),
			CONSTRAINT items_order FOREIGN KEY (order_id) REFERENCES orders (id)
		)`,
		"CREATE TABLE `odd ``name` (`a b` INT)",
		"CREATE VIEW big_orders AS SELECT id, total FROM orders WHERE total > 100",
		"CREATE TRIGGER orders_stamp BEFORE INSERT ON orders FOR EACH ROW SET NEW.total = COALESCE(NEW.total, 0)",
		"CREATE FUNCTION order_total(o BIGINT) RETURNS DECIMAL(10,2) READS SQL DATA RETURN (SELECT total FROM orders WHERE id = o)",
		"CREATE PROCEDURE close_order(IN o BIGINT, OUT done INT) SET done = 1",
	}}
}

func postgresTarget(t *testing.T) target {
	c, pw := fromEnv(t, "TEST_POSTGRES", Postgres)
	return target{conn: c, password: pw, schema: "pudim_meta", setup: []string{
		"DROP SCHEMA IF EXISTS pudim_meta CASCADE",
		"CREATE SCHEMA pudim_meta",
		"SET search_path = pudim_meta",
		`CREATE TABLE customers (
			id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
			email varchar(120) NOT NULL,
			name varchar(80) DEFAULT 'anonymous',
			created_at timestamptz NOT NULL DEFAULT now()
		)`,
		"CREATE UNIQUE INDEX customers_email ON customers (email)",
		"COMMENT ON TABLE customers IS 'who buys'",
		"COMMENT ON COLUMN customers.email IS 'where invoices go'",
		`CREATE TABLE orders (
			id bigserial PRIMARY KEY,
			customer_id bigint NOT NULL,
			total numeric(10,2) NOT NULL DEFAULT 0,
			doubled numeric(11,2) GENERATED ALWAYS AS (total * 2) STORED,
			CONSTRAINT orders_customer FOREIGN KEY (customer_id) REFERENCES customers (id) ON DELETE CASCADE,
			CONSTRAINT orders_total_positive CHECK (total >= 0)
		)`,
		"CREATE INDEX orders_customer_total ON orders (customer_id, total)",
		`CREATE TABLE order_items (
			order_id bigint NOT NULL,
			line int NOT NULL,
			sku varchar(40) NOT NULL,
			PRIMARY KEY (order_id, line),
			CONSTRAINT items_order FOREIGN KEY (order_id) REFERENCES orders (id)
		)`,
		`CREATE TABLE "odd ""name" ("a b" int)`,
		"CREATE VIEW big_orders AS SELECT id, total FROM orders WHERE total > 100",
		"CREATE FUNCTION stamp() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NEW; END $$",
		"CREATE TRIGGER orders_stamp BEFORE INSERT ON orders FOR EACH ROW EXECUTE FUNCTION stamp()",
		"CREATE FUNCTION order_total(o bigint) RETURNS numeric LANGUAGE sql AS 'SELECT total FROM pudim_meta.orders WHERE id = o'",
		"CREATE PROCEDURE close_order(o bigint) LANGUAGE sql AS 'SELECT 1'",
		"CREATE SEQUENCE invoice_numbers",
	}}
}

func sqliteTarget(t *testing.T) target {
	file := filepath.Join(t.TempDir(), "shop.db")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	return target{conn: Connection{ID: "t", Driver: SQLite, File: file, Scope: ScopeProject}, setup: []string{
		`CREATE TABLE customers (
			id INTEGER PRIMARY KEY,
			email VARCHAR(120) NOT NULL,
			name VARCHAR(80) DEFAULT 'anonymous',
			created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
		)`,
		"CREATE UNIQUE INDEX customers_email ON customers (email)",
		`CREATE TABLE orders (
			id INTEGER PRIMARY KEY,
			customer_id INTEGER NOT NULL REFERENCES customers (id) ON DELETE CASCADE,
			total DECIMAL(10,2) NOT NULL DEFAULT 0 CHECK (total >= 0),
			doubled DECIMAL(11,2) GENERATED ALWAYS AS (total * 2) VIRTUAL
		)`,
		"CREATE INDEX orders_customer_total ON orders (customer_id, total)",
		`CREATE TABLE order_items (
			order_id INTEGER NOT NULL REFERENCES orders (id),
			line INT NOT NULL,
			sku VARCHAR(40) NOT NULL,
			PRIMARY KEY (order_id, line)
		)`,
		`CREATE TABLE "odd ""name" ("a b" INT)`,
		"CREATE VIEW big_orders AS SELECT id, total FROM orders WHERE total > 100",
		"CREATE TRIGGER orders_stamp BEFORE INSERT ON orders BEGIN SELECT 1; END",
	}}
}

// connect opens the target and builds its fixture.
func connect(t *testing.T, tg target) (*Store, *Session) {
	t.Helper()
	s, _ := newStore(t)
	se, err := s.ConnectWith(context.Background(), tg.conn, tg.password, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(se.Close)
	db, err := se.pool("")
	if err != nil {
		t.Fatal(err)
	}
	// One connection, so that a SET of the session holds for the rest.
	conn, err := db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	for _, stmt := range tg.setup {
		if _, err := conn.ExecContext(context.Background(), stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	return s, se
}

func TestCatalogue(t *testing.T) {
	for name, make := range map[string]func(*testing.T) target{"sqlite": sqliteTarget, "mysql": mysqlTarget, "postgres": postgresTarget} {
		t.Run(name, func(t *testing.T) {
			tg := make(t)
			_, se := connect(t, tg)
			ctx := context.Background()

			version, err := se.Version(ctx)
			if err != nil || version == "" {
				t.Fatalf("version %q %v", version, err)
			}
			t.Log(version)
			database, schema, err := se.Current(ctx)
			if err != nil {
				t.Fatal(err)
			}
			databases, err := se.Databases(ctx)
			if err != nil || !contains(databases, database) {
				t.Fatalf("databases %v, current %q: %v", databases, database, err)
			}
			schemas, err := se.Schemas(ctx, "")
			if err != nil {
				t.Fatal(err)
			}
			if se.HasSchemas() != (tg.schema != "") || (tg.schema != "" && (!contains(schemas, tg.schema) || !contains(schemas, schema))) {
				t.Errorf("schemas %v, current %q", schemas, schema)
			}
			for _, s := range schemas {
				if strings.HasPrefix(s, "pg_") || s == "information_schema" {
					t.Errorf("a schema of the server's own is listed: %s", s)
				}
			}

			objects, err := se.Objects(ctx, "", tg.schema)
			if err != nil {
				t.Fatal(err)
			}
			kinds := map[string]string{}
			for _, o := range objects {
				kinds[o.Name] = o.Kind
			}
			want := map[string]string{"customers": KindTable, "orders": KindTable, "order_items": KindTable, "odd \"name": KindTable, "big_orders": KindView}
			if name == "mysql" {
				delete(want, "odd \"name")
				want["odd `name"] = KindTable
			}
			if !reflect.DeepEqual(kinds, want) {
				t.Errorf("objects %v", kinds)
			}

			customers, err := se.Table(ctx, Ref{Schema: tg.schema, Name: "customers"})
			if err != nil {
				t.Fatal(err)
			}
			if got := columnNames(customers); !reflect.DeepEqual(got, []string{"id", "email", "name", "created_at"}) {
				t.Errorf("columns %v", got)
			}
			id, email, nm := customers.Columns[0], customers.Columns[1], customers.Columns[2]
			if id.Primary != 1 || !id.Auto || id.Nullable || email.Nullable || !nm.Nullable || email.Primary != 0 {
				t.Errorf("id %+v email %+v name %+v", id, email, nm)
			}
			if nm.Default == nil || !strings.Contains(*nm.Default, "anonymous") || email.Default != nil {
				t.Errorf("defaults: name %v email %v", nm.Default, email.Default)
			}
			if !strings.Contains(strings.ToLower(email.Type), "varchar(120)") && !strings.Contains(email.Type, "character varying(120)") {
				t.Errorf("type %q", email.Type)
			}
			if !reflect.DeepEqual(customers.PrimaryKey(), []string{"id"}) || customers.Kind != KindTable {
				t.Errorf("key %v kind %s", customers.PrimaryKey(), customers.Kind)
			}
			if name != "sqlite" && (customers.Comment != "who buys" || email.Comment != "where invoices go") {
				t.Errorf("comments %q %q", customers.Comment, email.Comment)
			}
			unique := index(customers, "customers_email")
			if unique == nil || !unique.Unique || unique.Primary || !reflect.DeepEqual(unique.Columns, []string{"email"}) {
				t.Errorf("indexes %+v", customers.Indexes)
			}

			orders, err := se.Table(ctx, Ref{Schema: tg.schema, Name: "orders"})
			if err != nil {
				t.Fatal(err)
			}
			if ix := index(orders, "orders_customer_total"); ix == nil || ix.Unique || !reflect.DeepEqual(ix.Columns, []string{"customer_id", "total"}) {
				t.Errorf("indexes %+v", orders.Indexes)
			}
			if len(orders.ForeignKeys) != 1 {
				t.Fatalf("foreign keys %+v", orders.ForeignKeys)
			}
			fk := orders.ForeignKeys[0]
			if !reflect.DeepEqual(fk.Columns, []string{"customer_id"}) || fk.RefTable != "customers" || !reflect.DeepEqual(fk.RefColumns, []string{"id"}) ||
				fk.OnDelete != "CASCADE" || fk.RefSchema != tg.schema || fk.RefDatabase != "" {
				t.Errorf("foreign key %+v", fk)
			}
			if name != "sqlite" && fk.Name != "orders_customer" {
				t.Errorf("foreign key name %q", fk.Name)
			}
			doubled := orders.Columns[3]
			if !doubled.Generated || doubled.Auto || !orders.Columns[0].Auto {
				t.Errorf("generated %+v id %+v", doubled, orders.Columns[0])
			}
			// A default that is an expression does not make a column computed.
			if stamp := customers.Columns[3]; stamp.Generated || stamp.Name != "created_at" {
				t.Errorf("created_at %+v", stamp)
			}
			byKind := map[string]int{}
			var check *Constraint
			for i, c := range orders.Constraints {
				byKind[c.Kind]++
				if c.Kind == ConstraintCheck && c.Name == "orders_total_positive" {
					check = &orders.Constraints[i]
				}
			}
			if byKind[ConstraintPrimary] != 1 || byKind[ConstraintForeign] != 1 {
				t.Errorf("constraints %+v", orders.Constraints)
			}
			if name != "sqlite" && (check == nil || !strings.Contains(check.Definition, "total")) {
				t.Errorf("the check is missing: %+v", orders.Constraints)
			}
			if len(orders.Triggers) != 1 || orders.Triggers[0].Name != "orders_stamp" || orders.Triggers[0].Definition == "" {
				t.Fatalf("triggers %+v", orders.Triggers)
			}
			if g := orders.Triggers[0]; name != "sqlite" && (g.Timing != "BEFORE" || g.Event != "INSERT") {
				t.Errorf("trigger %+v", g)
			}

			items, err := se.Table(ctx, Ref{Schema: tg.schema, Name: "order_items"})
			if err != nil || !reflect.DeepEqual(items.PrimaryKey(), []string{"order_id", "line"}) {
				t.Errorf("composite key %v: %v", items, err)
			}
			view, err := se.Table(ctx, Ref{Schema: tg.schema, Name: "big_orders"})
			if err != nil || view.Kind != KindView || !reflect.DeepEqual(columnNames(view), []string{"id", "total"}) || view.PrimaryKey() != nil {
				t.Errorf("view %+v: %v", view, err)
			}
			odd := "odd \"name"
			if name == "mysql" {
				odd = "odd `name"
			}
			if tb, err := se.Table(ctx, Ref{Schema: tg.schema, Name: odd}); err != nil || tb.Columns[0].Name != "a b" {
				t.Errorf("a name that needs quoting: %+v %v", tb, err)
			}
			if _, err := se.Table(ctx, Ref{Schema: tg.schema, Name: "nothing"}); err == nil || !strings.Contains(err.Error(), "no table or view") {
				t.Errorf("a table that is not there: %v", err)
			}

			// The SQL that makes them: the table's, with what hangs on
			// it, and the view's.
			ddl, err := se.DDL(ctx, Ref{Schema: tg.schema, Name: "orders"})
			if err != nil {
				t.Fatal(err)
			}
			for _, part := range []string{"CREATE TABLE", "customer_id", "orders_customer_total", "REFERENCES", "CASCADE", "orders_stamp", "total"} {
				if !strings.Contains(ddl, part) {
					t.Errorf("the SQL of orders lacks %q:\n%s", part, ddl)
				}
			}
			if rebuilt := strings.HasPrefix(ddl, rebuiltNote); rebuilt != (name == "postgres") {
				t.Errorf("rebuilt=%v:\n%s", rebuilt, ddl)
			}
			if name == "postgres" {
				// What was written again is SQL the server takes: it
				// makes the same table under another name.
				again := strings.ReplaceAll(strings.SplitN(ddl, ";", 2)[0], `"orders"`, `"orders_again"`)
				again = strings.NewReplacer("orders_customer", "again_customer", "orders_total_positive", "again_positive", "orders_pkey", "again_pkey").Replace(again)
				db, _ := se.pool("")
				if _, err := db.ExecContext(ctx, again); err != nil {
					t.Errorf("the rebuilt SQL does not run: %v\n%s", err, again)
				}
				twin, err := se.Table(ctx, Ref{Schema: tg.schema, Name: "orders_again"})
				if err != nil || !reflect.DeepEqual(columnNames(twin), columnNames(orders)) || !twin.Columns[3].Generated || len(twin.ForeignKeys) != 1 {
					t.Errorf("the twin: %+v %v", twin, err)
				}
				db.ExecContext(ctx, `DROP TABLE pudim_meta.orders_again`)
				se.Refresh()
				objects, _ = se.Objects(ctx, "", tg.schema)
			}
			if ddl, err = se.DDL(ctx, Ref{Schema: tg.schema, Name: "big_orders"}); err != nil || !strings.Contains(ddl, "VIEW") || !strings.Contains(ddl, "100") {
				t.Errorf("the SQL of the view: %v\n%s", err, ddl)
			}

			routines, err := se.Routines(ctx, "", tg.schema)
			if err != nil {
				t.Fatal(err)
			}
			sequences, err := se.Sequences(ctx, "", tg.schema)
			if err != nil {
				t.Fatal(err)
			}
			switch name {
			case "sqlite":
				if routines != nil || sequences != nil {
					t.Errorf("%v %v", routines, sequences)
				}
			default:
				found := map[string]Routine{}
				for _, r := range routines {
					found[r.Name] = r
				}
				fn, proc := found["order_total"], found["close_order"]
				if fn.Kind != KindFunction || proc.Kind != KindProcedure || !strings.Contains(fn.Arguments, "o bigint") || fn.Returns == "" {
					t.Errorf("routines %+v", routines)
				}
				if name == "mysql" && proc.Arguments != "o bigint, OUT done int" {
					t.Errorf("procedure arguments %q", proc.Arguments)
				}
				if (name == "postgres") != contains(sequences, "invoice_numbers") {
					t.Errorf("sequences %v", sequences)
				}
			}

			// What was read is kept until somebody says it changed.
			db, _ := se.pool("")
			if _, err := db.ExecContext(ctx, "CREATE TABLE "+qualified(se, tg.schema, "later")+" (x INT)"); err != nil {
				t.Fatal(err)
			}
			again, _ := se.Objects(ctx, "", tg.schema)
			if len(again) != len(objects) {
				t.Errorf("the list changed without a refresh: %d then %d", len(objects), len(again))
			}
			se.Refresh()
			if again, _ = se.Objects(ctx, "", tg.schema); len(again) != len(objects)+1 {
				t.Errorf("after the refresh: %d then %d", len(objects), len(again))
			}
		})
	}
}

func qualified(se *Session, schema, name string) string {
	if schema == "" {
		return se.Quote(name)
	}
	return se.Quote(schema) + "." + se.Quote(name)
}

func columnNames(t *Table) []string {
	var out []string
	for _, c := range t.Columns {
		out = append(out, c.Name)
	}
	return out
}

func index(t *Table, name string) *Index {
	for i := range t.Indexes {
		if t.Indexes[i].Name == name {
			return &t.Indexes[i]
		}
	}
	return nil
}

// A read-only connection is refused by the server itself, not by
// anything here looking at the SQL.
func TestReadOnlyIsTheServers(t *testing.T) {
	for name, make := range map[string]func(*testing.T) target{"sqlite": sqliteTarget, "mysql": mysqlTarget, "postgres": postgresTarget} {
		t.Run(name, func(t *testing.T) {
			tg := make(t)
			s, se := connect(t, tg)
			ctx := context.Background()
			table := qualified(se, tg.schema, "customers")
			insert := "INSERT INTO " + table + " (email) VALUES ('a@b.test')"
			db, _ := se.pool("")
			if _, err := db.ExecContext(ctx, insert); err != nil {
				t.Fatalf("the ordinary connection cannot write: %v", err)
			}

			ro := tg.conn
			ro.ReadOnly = true
			reader, err := s.ConnectWith(ctx, ro, tg.password, "")
			if err != nil {
				t.Fatal(err)
			}
			defer reader.Close()
			enforced, how := reader.ReadOnly()
			if !enforced || how == "" {
				t.Errorf("read-only: %v %q", enforced, how)
			}
			rdb, _ := reader.pool("")
			// Every connection of the pool, not only the first.
			var held []*sql.Conn
			for i := 0; i < poolOpen; i++ {
				conn, err := rdb.Conn(ctx)
				if err != nil {
					t.Fatal(err)
				}
				held = append(held, conn)
				if _, err := conn.ExecContext(ctx, "INSERT INTO "+table+" (email) VALUES ('ro@b.test')"); err == nil {
					t.Fatal("a read-only connection wrote")
				} else if i == 0 {
					t.Log(err)
				}
			}
			for _, conn := range held {
				conn.Close()
			}
			var n int
			if err := rdb.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table).Scan(&n); err != nil || n != 1 {
				t.Errorf("reading through it: %d %v", n, err)
			}
			if tb, err := reader.Table(ctx, Ref{Schema: tg.schema, Name: "orders"}); err != nil || len(tb.Columns) != 4 {
				t.Errorf("the catalogue through it: %v", err)
			}
			if e, how := se.ReadOnly(); e || how != "" {
				t.Errorf("the ordinary one says it is read-only: %q", how)
			}
		})
	}
}

// PostgreSQL reaches one database per connection: asking about another
// opens another pool, with the same settings.
func TestPostgresOtherDatabase(t *testing.T) {
	tg := postgresTarget(t)
	_, se := connect(t, tg)
	ctx := context.Background()
	schemas, err := se.Schemas(ctx, "postgres")
	if err != nil || !contains(schemas, "public") || contains(schemas, tg.schema) {
		t.Fatalf("schemas of postgres: %v %v", schemas, err)
	}
	if _, err := se.Objects(ctx, "postgres", "public"); err != nil {
		t.Error(err)
	}
	se.mu.Lock()
	pools := len(se.pools)
	se.mu.Unlock()
	if pools != 2 {
		t.Errorf("%d pools", pools)
	}
}

func TestConnectFailures(t *testing.T) {
	s, root := newStore(t)
	ctx := context.Background()
	// A SQLite file that is not there is an error, not a new database.
	missing := Connection{ID: "m", Driver: SQLite, File: "nowhere.db", Scope: ScopeProject}
	if _, err := s.ConnectWith(ctx, missing, "", ""); err == nil {
		t.Error("a missing file was opened")
	}
	if _, err := os.Stat(filepath.Join(root, "nowhere.db")); err == nil {
		t.Error("the missing file was created")
	}
	// Nothing listens there: the error comes within the timeout.
	dead := Connection{ID: "d", Driver: Postgres, Host: "127.0.0.1", Port: 1, User: "u", TimeoutSeconds: 2, Scope: ScopeProject}
	if _, err := s.ConnectWith(ctx, dead, "", ""); err == nil {
		t.Error("connected to a closed port")
	}
	if _, err := s.Connect(ctx, "nobody"); err == nil {
		t.Error("connected to a connection that is not saved")
	}
	// A saved one opens with its file relative to the project.
	if err := os.WriteFile(filepath.Join(root, "local.db"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := s.Save(Connection{ID: "local", Driver: SQLite, File: "local.db", Scope: ScopeProject}); err != nil {
		t.Fatal(err)
	}
	se, err := s.Connect(ctx, "local")
	if err != nil {
		t.Fatal(err)
	}
	if dbs, err := se.Databases(ctx); err != nil || !reflect.DeepEqual(dbs, []string{"main"}) {
		t.Errorf("%v %v", dbs, err)
	}
	se.Close()
	if err := se.Ping(ctx); err == nil {
		t.Error("a closed session answered")
	}
}

// Pages of rows: in the key's order, none twice, values as text.
func TestRows(t *testing.T) {
	for name, make := range map[string]func(*testing.T) target{"sqlite": sqliteTarget, "mysql": mysqlTarget, "postgres": postgresTarget} {
		t.Run(name, func(t *testing.T) {
			tg := make(t)
			_, se := connect(t, tg)
			ctx := context.Background()
			db, _ := se.pool("")
			table := qualified(se, tg.schema, "customers")
			for i := 1; i <= 7; i++ {
				nm := any(fmt.Sprintf("name %d", i))
				if i == 3 {
					nm = nil
				}
				insert := "INSERT INTO " + table + " (email, name) VALUES (?, ?)"
				if name == "postgres" {
					insert = "INSERT INTO " + table + " (email, name) VALUES ($1, $2)"
				}
				// Out of order, so that the order seen is the key's.
				if _, err := db.ExecContext(ctx, insert, fmt.Sprintf("u%d@x.test", 8-i), nm); err != nil {
					t.Fatal(err)
				}
			}
			ref := Ref{Schema: tg.schema, Name: "customers"}
			first, err := se.Rows(ctx, ref, 3, 0)
			if err != nil {
				t.Fatal(err)
			}
			if len(first.Rows) != 3 || !first.More || len(first.Columns) != 4 || first.Columns[1].Name != "email" {
				t.Fatalf("%+v", first)
			}
			if first.Rows[0][0].Text != "1" || first.Rows[0][1].Text != "u7@x.test" || first.Rows[0][2].Text != "name 1" {
				t.Errorf("first row %+v", first.Rows[0])
			}
			if c := first.Rows[2][2]; !c.Null || c.Text != "" {
				t.Errorf("a null: %+v", c)
			}
			if c := first.Rows[0][3]; c.Null || !strings.HasPrefix(c.Text, "20") {
				t.Errorf("a time: %+v", c)
			}
			last, err := se.Rows(ctx, ref, 3, 6)
			if err != nil || len(last.Rows) != 1 || last.More || last.Rows[0][0].Text != "7" || last.Offset != 6 {
				t.Errorf("last page %+v %v", last, err)
			}
			if view, err := se.Rows(ctx, Ref{Schema: tg.schema, Name: "big_orders"}, 10, 0); err != nil || len(view.Rows) != 0 || len(view.Columns) != 2 {
				t.Errorf("an empty view: %+v %v", view, err)
			}
		})
	}
}

func TestCell(t *testing.T) {
	long := strings.Repeat("é", MaxCell)
	for _, tc := range []struct {
		in   any
		want Cell
	}{
		{nil, Cell{Null: true}},
		{[]byte("plain"), Cell{Text: "plain"}},
		{[]byte{0xff, 0x00, 0x10}, Cell{Text: "0xff0010", Binary: true}},
		{make([]byte, 40), Cell{Text: "0x00000000000000000000000000000000… (40 bytes)", Binary: true}},
		{int64(-7), Cell{Text: "-7"}},
		{1.5, Cell{Text: "1.5"}},
		{true, Cell{Text: "true"}},
		{long, Cell{Text: strings.Repeat("é", MaxCell/2), Cut: true}},
	} {
		if got := cell(tc.in); got != tc.want {
			t.Errorf("%v: %+v", tc.in, got)
		}
	}
}
