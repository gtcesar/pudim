package database

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestExportImport(t *testing.T) {
	for name, make := range targets {
		t.Run(name, func(t *testing.T) {
			tg := make(t)
			s, se := connect(t, tg)
			ctx := context.Background()
			customers := seven(t, se, tg, name == "postgres")
			orders := Ref{Schema: tg.schema, Name: "orders"}
			items := Ref{Schema: tg.schema, Name: "order_items"}
			db, _ := se.pool("")
			exec := func(stmt string) {
				t.Helper()
				if _, err := db.ExecContext(ctx, stmt); err != nil {
					t.Fatalf("%s: %v", stmt, err)
				}
			}
			count := func(ref Ref) int64 {
				t.Helper()
				n, err := se.Count(ctx, ref, nil)
				if err != nil {
					t.Fatal(err)
				}
				return n
			}
			odd := `O'Brien, "x" \ y`
			if _, err := se.Apply(ctx, customers, []Change{{Kind: ChangeUpdate, Key: map[string]Value{"id": {Text: "1"}}, Set: map[string]Value{"name": {Text: odd}}}}); err != nil {
				t.Fatal(err)
			}
			exec("INSERT INTO " + qualified(se, tg.schema, "orders") + " (customer_id, total) VALUES (1, 10.50)")
			exec("INSERT INTO " + qualified(se, tg.schema, "orders") + " (customer_id, total) VALUES (2, 250)")
			export := func(q Query, format string) (string, int64) {
				t.Helper()
				var b bytes.Buffer
				n, err := se.Export(ctx, &b, q, format)
				if err != nil {
					t.Fatalf("%s: %v", format, err)
				}
				return b.String(), n
			}

			// CSV: a filter and an order the server applies, a missing
			// value as an empty field, quotes where they are needed.
			got, n := export(Query{Ref: customers, Filters: []Filter{{Column: "id", Op: OpLessEq, Value: "3"}}, Order: []Order{{Column: "id", Desc: true}}}, FormatCSV)
			lines := strings.Split(strings.TrimSpace(got), "\n")
			if n != 3 || len(lines) != 4 || !strings.HasPrefix(lines[0], "id,email,name,created_at") ||
				!strings.HasPrefix(lines[1], "3,u5@x.test,,") || !strings.HasPrefix(lines[3], `1,u7@x.test,"O'Brien, ""x"" \ y",`) {
				t.Errorf("csv (%d):\n%s", n, got)
			}

			// JSON: numbers are numbers, a missing value is null.
			got, n = export(Query{Ref: customers}, FormatJSON)
			var objects []map[string]any
			if err := json.Unmarshal([]byte(got), &objects); err != nil || n != 7 || len(objects) != 7 ||
				objects[0]["id"] != float64(1) || objects[0]["name"] != odd || objects[2]["name"] != nil || objects[1]["email"] != "u6@x.test" {
				t.Errorf("json (%d, %v):\n%s", n, err, got)
			}
			got, n = export(Query{Ref: customers, Limit: 2, Offset: 1}, FormatJSONL)
			if lines := strings.Split(strings.TrimSpace(got), "\n"); n != 2 || len(lines) != 2 || !strings.HasPrefix(lines[0], `{"id":2,"email":"u6@x.test","name":"Name 2","created_at":"2`) {
				t.Errorf("jsonl (%d):\n%s", n, got)
			}
			if got, n = export(Query{Ref: orders}, FormatJSONL); !strings.Contains(got, `"total":10.50,`) && !strings.Contains(got, `"total":10.5,`) {
				t.Errorf("a decimal in json (%d):\n%s", n, got)
			}

			// SQL: without the computed column, and it can be run back.
			got, n = export(Query{Ref: orders}, FormatSQL)
			q := se.Quote
			head := "INSERT INTO " + q("orders") + " (" + q("id") + ", " + q("customer_id") + ", " + q("total") + ") VALUES ("
			if n != 2 || strings.Count(got, head) != 2 || !strings.Contains(got, head+"1, 1, 10.5") || strings.Contains(got, "doubled") {
				t.Errorf("sql (%d):\n%s", n, got)
			}
			exec("DELETE FROM " + qualified(se, tg.schema, "orders"))
			for _, st := range Split(strings.ReplaceAll(got, "INTO "+q("orders"), "INTO "+qualified(se, tg.schema, "orders")), tg.conn.Driver) {
				exec(st.Text)
			}
			if count(orders) != 2 {
				t.Errorf("the SQL run back gave %d orders", count(orders))
			}
			// A text with a quote and a backslash comes back as it was.
			got, _ = export(Query{Ref: customers, Filters: []Filter{{Column: "id", Op: OpEqual, Value: "1"}}}, FormatSQL)
			var back string
			lit := got[strings.Index(got, "'O"):]
			lit = lit[:strings.Index(lit, " y'")+3]
			if err := db.QueryRowContext(ctx, "SELECT "+lit).Scan(&back); err != nil || back != odd {
				t.Errorf("the literal %s reads back as %q (%v)", lit, back, err)
			}

			// What a statement answers.
			var b bytes.Buffer
			if n, err := se.ExportQuery(ctx, &b, "", "SELECT COUNT(*) AS n FROM "+qualified(se, tg.schema, "customers"), FormatCSV, ""); err != nil || n != 1 || b.String() != "n\n7\n" {
				t.Errorf("a statement: %d %v %q", n, err, b.String())
			}
			if _, err := se.Export(ctx, &b, Query{Ref: customers}, "xml"); err == nil {
				t.Error("an unknown format was written")
			}

			// Import: checked first, then written.
			file := "order_id;line;sku\n1;1;A-1\n1;2;\"B;2\"\n"
			dry, err := se.Import(ctx, strings.NewReader(file), items, FormatCSV, true)
			if err != nil || dry.Rows != 2 || !dry.Dry || strings.Join(dry.Columns, ",") != "order_id,line,sku" || count(items) != 0 {
				t.Errorf("a dry import: %+v %v, rows now %d", dry, err, count(items))
			}
			done, err := se.Import(ctx, strings.NewReader("\xEF\xBB\xBF"+file), items, FormatCSV, false)
			if err != nil || done.Rows != 2 || count(items) != 2 {
				t.Fatalf("an import: %+v %v", done, err)
			}
			page, _ := se.Select(ctx, Query{Ref: items})
			if column(page, 2) != "A-1,B;2" {
				t.Errorf("imported: %s", column(page, 2))
			}
			// All or nothing: the third row repeats a key.
			_, err = se.Import(ctx, strings.NewReader("order_id,line,sku\n2,1,C\n2,2,D\n1,1,again\n"), items, FormatCSV, false)
			if err == nil || !strings.Contains(err.Error(), "line 4") || !strings.Contains(err.Error(), "nothing was imported") || count(items) != 2 {
				t.Errorf("a refused row: %v, rows now %d", err, count(items))
			}
			// JSON, with rows that do not name the same columns.
			done, err = se.Import(ctx, strings.NewReader(`[{"customer_id":1,"total":5.25},{"customer_id":2},{"total":"7","customer_id":3}]`), orders, FormatJSON, false)
			if err != nil || done.Rows != 3 || count(orders) != 5 || strings.Join(done.Columns, ",") != "customer_id,total" {
				t.Errorf("json: %+v %v", done, err)
			}
			done, err = se.Import(ctx, strings.NewReader("{\"email\":\"new@x.test\",\"name\":null}\n{\"email\":\"other@x.test\"}\n"), customers, FormatJSONL, false)
			if err != nil || done.Rows != 2 || count(customers) != 9 {
				t.Errorf("jsonl: %+v %v", done, err)
			}
			// An empty field is NULL where the column accepts it.
			if _, err = se.Import(ctx, strings.NewReader("email,name\nempty@x.test,\n"), customers, FormatCSV, false); err != nil {
				t.Fatal(err)
			}
			page, _ = se.Select(ctx, Query{Ref: customers, Filters: []Filter{{Column: "email", Op: OpEqual, Value: "empty@x.test"}}})
			if len(page.Rows) != 1 || !page.Rows[0][2].Null {
				t.Errorf("an empty field: %+v", page.Rows)
			}

			for what, c := range map[string]struct {
				ref  Ref
				file string
			}{
				"a column that is not there": {items, "order_id,line,sku,nope\n3,1,x,y\n"},
				"a computed column":          {orders, "customer_id,doubled\n1,2\n"},
				"a view":                     {Ref{Schema: tg.schema, Name: "big_orders"}, "id,total\n1,2\n"},
				"a row of another length":    {items, "order_id,line,sku\n3,1\n"},
				"no heading":                 {items, ""},
			} {
				before := count(items) + count(orders)
				if _, err := se.Import(ctx, strings.NewReader(c.file), c.ref, FormatCSV, false); err == nil || count(items)+count(orders) != before {
					t.Errorf("%s was imported (%v)", what, err)
				}
			}
			if _, err := se.Import(ctx, strings.NewReader(`{"a":1}`), items, FormatJSON, false); err == nil {
				t.Error("JSON that is not an array was imported")
			}

			// A read-only connection imports nothing, and exports.
			conn := tg.conn
			conn.ReadOnly = true
			ro, err := s.ConnectWith(ctx, conn, tg.password, "")
			if err != nil {
				t.Fatal(err)
			}
			defer ro.Close()
			if _, err := ro.Import(ctx, strings.NewReader(file), items, FormatCSV, false); err == nil {
				t.Error("a read-only connection imported")
			}
			b.Reset()
			if n, err := ro.Export(ctx, &b, Query{Ref: items}, FormatCSV); err != nil || n != 2 {
				t.Errorf("a read-only export: %d %v", n, err)
			}
		})
	}
}

func TestLiterals(t *testing.T) {
	for driver, want := range map[string]string{
		Postgres:  `'\x00ff' TRUE 'a''b\c' NULL 1.5`,
		MySQL:     `X'00ff' TRUE 'a''b\\c' NULL 1.5`,
		SQLite:    `X'00ff' 1 'a''b\c' NULL 1.5`,
		SQLServer: `0x00ff 1 'a''b\c' NULL 1.5`,
	} {
		se := &Session{Conn: Connection{Driver: driver}}
		var got []string
		for _, v := range []any{[]byte{0, 0xff}, true, `a'b\c`, nil, 1.5} {
			got = append(got, se.sqlLiteral(export(v, false)))
		}
		if strings.Join(got, " ") != want {
			t.Errorf("%s: %s", driver, strings.Join(got, " "))
		}
	}
	// What a driver hands over as text is a number only in a column of numbers.
	if e := export([]byte("42"), true); e.bare != "42" {
		t.Errorf("%+v", e)
	}
	if e := export([]byte("42"), false); e.text != "42" {
		t.Errorf("%+v", e)
	}
	if e := export("0042x", true); e.text != "0042x" {
		t.Errorf("%+v", e)
	}
	for name, want := range map[string]string{"a.CSV": FormatCSV, "b.json": FormatJSON, "c.ndjson": FormatJSONL, "d.sql": FormatSQL, "e.txt": ""} {
		if FormatOf(name) != want {
			t.Errorf("%s: %q", name, FormatOf(name))
		}
	}
}

func TestGoStructs(t *testing.T) {
	note := "what it is\nfor"
	tables := []*Table{
		{Ref: Ref{Schema: "shop", Name: "order_items"}, Kind: KindTable, Comment: "lines of an order", Columns: []Column{
			{Name: "id", Type: "bigint unsigned", Primary: 1, Auto: true},
			{Name: "order_id", Type: "bigint"},
			{Name: "api_url", Type: "varchar(200)", Nullable: true, Comment: note},
			{Name: "price", Type: "decimal(10,2)"},
			{Name: "paid", Type: "tinyint(1)"},
			{Name: "payload", Type: "json", Nullable: true},
			{Name: "photo", Type: "longblob", Nullable: true},
			{Name: "created_at", Type: "datetime(6)", Nullable: true},
			{Name: "type", Type: "int"},
			{Name: "2fa", Type: "smallint"},
			{Name: "Type", Type: "text"},
			{Name: "doubled", Type: "decimal(11,2)", Generated: true},
		}},
		{Ref: Ref{Name: "categories"}, Kind: KindView, Columns: []Column{{Name: "name", Type: "text"}}},
	}
	got, err := GoStructs(MySQL, tables, GoOptions{Package: "shop", Tags: []string{"json", "gorm"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"package shop\n", `"encoding/json"`, `"time"`,
		"// OrderItem is a row of order_items. lines of an order\ntype OrderItem struct {",
		"ID        uint64", "`json:\"id\" gorm:\"column:id;primaryKey;autoIncrement\"`",
		"OrderID   int64", "APIURL    *string", "// varchar(200); what it is for",
		"Price     string", "Paid      bool", "Payload   json.RawMessage", "Photo     []byte", "CreatedAt *time.Time",
		"Type      int32", "X2fa      int16", "Type2     string", "gorm:\"column:doubled;->\"",
		`func (OrderItem) TableName() string { return "shop.order_items" }`,
		"// Category is a row of the view categories.", `func (Category) TableName() string { return "categories" }`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	plain, err := GoStructs(Postgres, tables[1:], GoOptions{})
	if err != nil || !strings.HasPrefix(plain, "package models\n\n// Category") || !strings.Contains(plain, "Name string `json:\"name\" db:\"name\"` // text") || strings.Contains(plain, "TableName") {
		t.Errorf("%v\n%s", err, plain)
	}
	for driver, types := range map[string]map[string]string{
		Postgres:  {"integer": "int32", "bigint": "int64", "numeric(10,2)": "string", "timestamp with time zone": "time.Time", "boolean": "bool", "bytea": "[]byte", "jsonb": "json.RawMessage", "uuid": "string", "text[]": "string", "double precision": "float64", "real": "float32", "interval": "string", "character varying(20)": "string"},
		MySQL:     {"int unsigned": "uint32", "tinyint": "int8", "tinyint(1)": "bool", "year": "int16", "double": "float64", "time": "string", "enum('a','b')": "string"},
		SQLite:    {"INTEGER": "int64", "INT": "int64", "REAL": "float64", "BLOB": "[]byte", "": "string"},
		SQLServer: {"bit": "bool", "tinyint": "uint8", "datetime2": "time.Time", "nvarchar(50)": "string", "money": "string", "varbinary(max)": "[]byte"},
	} {
		for declared, want := range types {
			if got, _ := goType(driver, declared); got != want {
				t.Errorf("%s %q is %s, not %s", driver, declared, got, want)
			}
		}
	}
	for _, bad := range []GoOptions{{Package: "my-pkg"}, {Tags: []string{"yaml"}}} {
		if _, err := GoStructs(MySQL, tables, bad); err == nil {
			t.Errorf("%+v was accepted", bad)
		}
	}
	if _, err := GoStructs(MySQL, nil, GoOptions{}); err == nil {
		t.Error("no table was written")
	}
}

// The structs of real tables parse as Go.
func TestGoStructsOfTables(t *testing.T) {
	for name, make := range targets {
		t.Run(name, func(t *testing.T) {
			tg := make(t)
			_, se := connect(t, tg)
			ctx := context.Background()
			objects, err := se.Objects(ctx, "", tg.schema)
			if err != nil {
				t.Fatal(err)
			}
			var tables []*Table
			for _, o := range objects {
				tb, err := se.Table(ctx, Ref{Schema: tg.schema, Name: o.Name})
				if err != nil {
					t.Fatal(err)
				}
				tables = append(tables, tb)
			}
			got, err := GoStructs(tg.conn.Driver, tables, GoOptions{Tags: GoTags})
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range []string{"type Customer struct", "type Order struct", "type OrderItem struct", "type OddName struct", "type BigOrder struct", "Name      *string", "Email     string", "AB *"} {
				if !strings.Contains(got, want) {
					t.Errorf("missing %q in:\n%s", want, got)
				}
			}
		})
	}
}
