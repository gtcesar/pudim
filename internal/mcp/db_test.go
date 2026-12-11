package mcp

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/gtcesar/pudim/internal/database"
	"github.com/gtcesar/pudim/internal/permissions"
)

const dbPassword = "db-pass-value-7731"

// dbProject is a workspace with a SQLite file and connections to it:
// shop (development), prod (production), locked (read-only), and one
// to a server that is never reached, with a password.
func dbProject(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	goModule(t, root, "example.com/shop")
	raw, err := sql.Open("sqlite3", filepath.Join(root, "shop.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	for _, stmt := range []string{
		`CREATE TABLE customers (id INTEGER PRIMARY KEY, email TEXT NOT NULL, note TEXT)`,
		`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 300)
		 INSERT INTO customers (email, note) SELECT printf('c%03d@x.test', i), CASE WHEN i % 2 = 0 THEN NULL ELSE 'odd' END FROM n`,
		`CREATE TABLE big (id INTEGER PRIMARY KEY, body TEXT)`,
		`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 200)
		 INSERT INTO big (body) SELECT printf('%.*c', 3000, 'x') FROM n`,
	} {
		if _, err := raw.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	store := database.Open(root, testSecrets)
	for _, c := range []database.Connection{
		{ID: "shop", Name: "Shop", Driver: database.SQLite, File: "shop.db", Environment: database.Development},
		{ID: "prod", Name: "Shop live", Driver: database.SQLite, File: "shop.db", Environment: database.Production},
		{ID: "locked", Driver: database.SQLite, File: "shop.db", ReadOnly: true},
		{ID: "far", Driver: database.Postgres, Host: "db.internal.test", Port: 6543, User: "app_user", Database: "shop"},
	} {
		c.Scope = database.ScopeProject
		if err := store.Save(c); err != nil {
			t.Fatal(err)
		}
	}
	far, _ := store.Get("far")
	if err := store.SetSecret(far, database.SecretPassword, dbPassword); err != nil {
		t.Fatal(err)
	}
	return root
}

func customers(t *testing.T, root string) int {
	t.Helper()
	raw, err := sql.Open("sqlite3", filepath.Join(root, "shop.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	var n int
	if err := raw.QueryRow("SELECT COUNT(*) FROM customers").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestDBConnectionsShowNothingToConnectWith(t *testing.T) {
	h := connect(t, dbProject(t))
	var out dbConnectionsOutput
	res := h.call(t, "db_connections", nil, &out)
	if res.IsError || len(out.Connections) != 4 {
		t.Fatalf("%s %+v", resultText(res), out)
	}
	raw, _ := json.Marshal(res.StructuredContent)
	for _, hidden := range []string{dbPassword, "db.internal.test", "app_user", "6543", "shop.db"} {
		if strings.Contains(string(raw)+resultText(res), hidden) {
			t.Errorf("the list shows %q: %s", hidden, raw)
		}
	}
	byID := map[string]dbConnection{}
	for _, c := range out.Connections {
		byID[c.ID] = c
	}
	if byID["prod"].Environment != database.Production || !byID["locked"].ReadOnly || byID["far"].Driver != database.Postgres || byID["shop"].Name != "Shop" {
		t.Errorf("%+v", out.Connections)
	}
}

func TestDBReadingAsksUntilAllowed(t *testing.T) {
	root := dbProject(t)
	// Nobody to ask: refused, and nothing connected.
	h := connect(t, root)
	if res := h.call(t, "db_schema", map[string]any{"connection": "shop"}, nil); !res.IsError || !strings.Contains(resultText(res), "database") {
		t.Errorf("reading with nobody to ask: %s", resultText(res))
	}
	if res := h.call(t, "db_rows", map[string]any{"connection": "shop", "table": "customers"}, nil); !res.IsError {
		t.Error("rows were read with nobody to ask")
	}
	// A user who says yes is asked each time, and told which connection.
	h = connectAs(t, root, accept)
	var schema dbSchemaOutput
	if res := h.call(t, "db_schema", map[string]any{"connection": "shop"}, &schema); res.IsError || len(schema.Objects) != 2 {
		t.Fatalf("%s %+v", resultText(res), schema)
	}
	if len(h.prompts) != 1 || !strings.Contains(h.prompts[0], `"Shop" (development)`) {
		t.Errorf("prompts %q", h.prompts)
	}
	var table dbSchemaOutput
	h.call(t, "db_schema", map[string]any{"connection": "shop", "table": "customers"}, &table)
	if table.Table == nil || len(table.Table.Columns) != 3 || table.Table.Columns[0].Primary != 1 {
		t.Errorf("%+v", table.Table)
	}
	// A user who says no.
	h = connectAs(t, root, decline)
	if res := h.call(t, "db_rows", map[string]any{"connection": "shop", "table": "customers"}, nil); !res.IsError {
		t.Error("rows were read though the user declined")
	}
	if e := h.lastEntry(t); e.Outcome != permissions.Declined || e.Class != permissions.Database {
		t.Errorf("the entry says %s %s", e.Outcome, e.Class)
	}
}

func TestDBRowsAreBounded(t *testing.T) {
	h := connectAs(t, dbProject(t), accept)
	allow(t, h, permissions.Database)
	var page dbRowsOutput
	if res := h.call(t, "db_rows", map[string]any{"connection": "shop", "table": "customers"}, &page); res.IsError || len(page.Rows) != 50 || !page.More || len(page.Columns) != 3 {
		t.Fatalf("%s rows=%d more=%v", resultText(res), len(page.Rows), page.More)
	}
	h.call(t, "db_rows", map[string]any{"connection": "shop", "table": "customers", "limit": 100000}, &page)
	if len(page.Rows) != 200 || !page.More {
		t.Errorf("asked for everything: rows=%d more=%v", len(page.Rows), page.More)
	}
	h.call(t, "db_rows", map[string]any{"connection": "shop", "table": "customers", "limit": 5, "offset": 2,
		"filters": []map[string]any{{"column": "note", "op": "null"}}, "order": []map[string]any{{"column": "id", "desc": true}}}, &page)
	if len(page.Rows) != 5 || page.Rows[0][0].Text != "296" || !page.Rows[0][2].Null || page.Offset != 2 {
		t.Errorf("filtered: %+v", page.Rows)
	}
	// Long values are cut, and an answer too big loses rows and says so.
	h.call(t, "db_rows", map[string]any{"connection": "shop", "table": "big", "limit": 200}, &page)
	if len(page.Rows) == 0 || len(page.Rows) >= 200 || !page.More || page.Note == "" || !page.Rows[0][1].Cut || len(page.Rows[0][1].Text) != database.MaxCell {
		t.Errorf("big: rows=%d more=%v note=%q", len(page.Rows), page.More, page.Note)
	}
	if len(h.prompts) != 0 {
		t.Errorf("an allowed read of a development database asked: %q", h.prompts)
	}
	if res := h.call(t, "db_rows", map[string]any{"connection": "shop", "table": "customers",
		"filters": []map[string]any{{"column": "id = 1 OR 1", "op": "="}}}, nil); !res.IsError {
		t.Error("a column that is not one was accepted")
	}
	if res := h.call(t, "db_rows", map[string]any{"connection": "nope", "table": "customers"}, nil); !res.IsError {
		t.Error("a connection that is not saved was read")
	}
	// What the log keeps of the call has no row.
	if e := entryText(h.lastEntry(t)); strings.Contains(e, "x.test") {
		t.Errorf("the log: %s", e)
	}
}

func TestDBQueryCannotChangeAnything(t *testing.T) {
	root := dbProject(t)
	h := connectAs(t, root, accept)
	allow(t, h, permissions.Database)
	var res dbResult
	if r := h.call(t, "db_query", map[string]any{"connection": "shop", "sql": "select count(*) as n, max(id) from customers where note = 'odd'"}, &res); r.IsError ||
		len(res.Rows) != 1 || res.Rows[0][0].Text != "150" || res.Columns[0].Name != "n" {
		t.Fatalf("%s %+v", resultText(r), res)
	}
	h.call(t, "db_query", map[string]any{"connection": "shop", "sql": "select id from customers", "maxRows": 9999}, &res)
	if len(res.Rows) != 200 || !res.More {
		t.Errorf("rows=%d more=%v", len(res.Rows), res.More)
	}
	// The connection is not read-only; the session db_query uses is,
	// and the server is what refuses.
	for _, stmt := range []string{
		"delete from customers",
		"update customers set note = 'x' where id = 1",
		"drop table customers",
		"with gone as (select 1) insert into customers (email) select 'a' from gone",
		"select 1; delete from customers",
		"/* select */ create table t (a int)",
	} {
		if r := h.call(t, "db_query", map[string]any{"connection": "shop", "sql": stmt}, nil); !r.IsError {
			t.Errorf("%q ran", stmt)
		}
	}
	if n := customers(t, root); n != 300 {
		t.Errorf("customers are %d now", n)
	}
	// The log keeps the shape of a statement, not its text.
	h.call(t, "db_query", map[string]any{"connection": "shop", "sql": "select * from customers where email = 'secret@x.test'"}, nil)
	if e := entryText(h.lastEntry(t)); strings.Contains(e, "secret@x.test") || !strings.Contains(e, "select * from") {
		t.Errorf("the log: %s", e)
	}
	// Production asks even where the class is allowed.
	if r := h.call(t, "db_query", map[string]any{"connection": "prod", "sql": "select 1"}, nil); r.IsError {
		t.Fatal(resultText(r))
	}
	if len(h.prompts) != 1 || !strings.Contains(h.prompts[0], "Shop live") || !strings.Contains(h.prompts[0], "production") {
		t.Errorf("prompts %q", h.prompts)
	}
	quiet := connect(t, root)
	allow(t, quiet, permissions.Database)
	if r := quiet.call(t, "db_rows", map[string]any{"connection": "prod", "table": "customers"}, nil); !r.IsError || !strings.Contains(resultText(r), "production") {
		t.Errorf("production read with nobody to ask: %s", resultText(r))
	}
	if r := quiet.call(t, "db_schema", map[string]any{"connection": "prod"}, nil); r.IsError {
		t.Errorf("the structure of production, which has no rows in it: %s", resultText(r))
	}
}

func TestDBExecuteIsDeniedUntilTheUserAllowsIt(t *testing.T) {
	root := dbProject(t)
	insert := map[string]any{"connection": "shop", "sql": "insert into customers (email) values ('new@x.test')"}
	// A client that would approve anything is not even asked.
	h := connectAs(t, root, accept)
	allow(t, h, permissions.Database)
	if r := h.call(t, "db_execute", insert, nil); !r.IsError || !strings.Contains(resultText(r), "database-write") || len(h.prompts) != 0 {
		t.Errorf("the default: %s prompts=%q", resultText(r), h.prompts)
	}
	if e := h.lastEntry(t); e.Outcome != permissions.Denied || e.Class != permissions.DatabaseWrite {
		t.Errorf("the entry says %s %s", e.Outcome, e.Class)
	}
	if n := customers(t, root); n != 300 {
		t.Fatalf("customers are %d", n)
	}

	allow(t, h, permissions.DatabaseWrite)
	var out dbExecuteOutput
	if r := h.call(t, "db_execute", insert, &out); r.IsError || !out.Committed || len(out.Results) != 1 || out.Results[0].Affected != 1 || customers(t, root) != 301 {
		t.Fatalf("%s %+v", resultText(r), out)
	}
	if len(h.prompts) != 0 {
		t.Errorf("an allowed insert in development asked: %q", h.prompts)
	}
	// Several statements are one transaction.
	r := h.call(t, "db_execute", map[string]any{"connection": "shop",
		"sql": "insert into customers (email) values ('a@x.test'); insert into customers (id, email) values (1, 'dup@x.test'); insert into customers (email) values ('c@x.test')"}, &out)
	if !r.IsError && (out.Committed || !strings.Contains(out.Error, "statement 2 of 3")) || customers(t, root) != 301 {
		t.Errorf("a failing script: %s %+v, customers %d", resultText(r), out, customers(t, root))
	}
	// A connection marked read-only stays so.
	locked := map[string]any{"connection": "locked", "sql": "insert into customers (email) values ('l@x.test')"}
	if r := h.call(t, "db_execute", locked, nil); !r.IsError || customers(t, root) != 301 {
		t.Errorf("a read-only connection: %s", resultText(r))
	}
	// No WHERE, and production: asked even under allow.
	if r := h.call(t, "db_execute", map[string]any{"connection": "shop", "sql": "update customers set note = 'all'"}, &out); r.IsError || !out.Committed {
		t.Fatal(resultText(r))
	}
	if len(h.prompts) != 1 || !strings.Contains(h.prompts[0], "update customers set note") {
		t.Errorf("prompts %q", h.prompts)
	}
	h.call(t, "db_execute", map[string]any{"connection": "prod", "sql": "insert into customers (email) values ('p@x.test')"}, &out)
	if len(h.prompts) != 2 || customers(t, root) != 302 {
		t.Errorf("production: prompts %q customers %d", h.prompts, customers(t, root))
	}
	for _, ans := range []answer{noPrompts, decline} {
		q := connectAs(t, root, ans)
		allow(t, q, permissions.DatabaseWrite)
		for _, args := range []map[string]any{
			{"connection": "prod", "sql": "insert into customers (email) values ('q@x.test')"},
			{"connection": "shop", "sql": "delete from customers"},
			{"connection": "shop", "sql": "insert into customers (email) values ('ok@x.test'); drop table customers"},
		} {
			if r := q.call(t, "db_execute", args, nil); !r.IsError {
				t.Errorf("%q: %v ran", ans, args)
			}
		}
		if n := customers(t, root); n != 302 {
			t.Fatalf("%q: customers are %d", ans, n)
		}
	}
}

func TestDBGoStructsOverMCP(t *testing.T) {
	h := connectAs(t, dbProject(t), accept)
	allow(t, h, permissions.Database)
	var out dbGoOutput
	if r := h.call(t, "db_go_structs", map[string]any{"connection": "shop", "tables": []string{"customers"}, "package": "shop", "tags": []string{"json"}}, &out); r.IsError ||
		out.Structs != 1 || !strings.Contains(out.Code, "package shop") || !strings.Contains(out.Code, "type Customer struct") || !strings.Contains(out.Code, "Note  *string `json:\"note\"`") {
		t.Fatalf("%s\n%s", resultText(r), out.Code)
	}
	h.call(t, "db_go_structs", map[string]any{"connection": "shop"}, &out)
	if out.Structs != 2 || !strings.Contains(out.Code, "type Big struct") {
		t.Errorf("every table:\n%s", out.Code)
	}
}

// On the servers at hand, a statement that changes something is refused
// by the server in the session db_query uses, though the connection is
// not marked read-only.
func TestDBQueryIsReadOnlyOnTheServer(t *testing.T) {
	for _, env := range []string{"PUDIM_TEST_POSTGRES", "PUDIM_TEST_MYSQL"} {
		raw := os.Getenv(env)
		if raw == "" {
			continue
		}
		t.Run(env, func(t *testing.T) {
			u, err := url.Parse(raw)
			if err != nil || !strings.Contains(u.Path, "test") {
				t.Skipf("%s is not a test database", env)
			}
			port, _ := strconv.Atoi(u.Port())
			c := database.Connection{ID: "server", Driver: u.Scheme, Host: u.Hostname(), Port: port, User: u.User.Username(),
				Database: strings.TrimPrefix(u.Path, "/"), Scope: database.ScopeProject}
			root := t.TempDir()
			store := database.Open(root, testSecrets)
			if err := store.Save(c); err != nil {
				t.Fatal(err)
			}
			saved, _ := store.Get("server")
			if pw, ok := u.User.Password(); ok {
				store.SetSecret(saved, database.SecretPassword, pw)
			}
			h := connect(t, root)
			allow(t, h, permissions.Database)
			var res dbResult
			if r := h.call(t, "db_query", map[string]any{"connection": "server", "sql": "select 1 as one"}, &res); r.IsError || res.Rows[0][0].Text != "1" {
				t.Fatalf("%s %+v", resultText(r), res)
			}
			for _, stmt := range []string{
				"create table pudim_mcp_probe (a int)",
				"create temporary table pudim_mcp_probe2 as select 1 as a; ",
			} {
				r := h.call(t, "db_query", map[string]any{"connection": "server", "sql": stmt}, nil)
				if !r.IsError {
					// Leave nothing behind before failing.
					if se, err := store.Connect(context.Background(), "server"); err == nil {
						if cn, err := se.Console(context.Background(), ""); err == nil {
							cn.Run(context.Background(), "drop table pudim_mcp_probe", 1)
							cn.Close()
						}
						se.Close()
					}
					t.Errorf("%q ran in the read-only session", stmt)
				} else {
					t.Logf("%q: %s", stmt, resultText(r))
				}
			}
		})
	}
}

func TestDBDDLAndCount(t *testing.T) {
	h := connect(t, dbProject(t))
	if res := h.call(t, "db_count", map[string]any{"connection": "shop", "table": "customers"}, nil); !res.IsError {
		t.Fatal("db_count ran without the database permission")
	}
	h.store.Set(h.root, permissions.Database, permissions.Allow)
	var n dbCountOutput
	if res := h.call(t, "db_count", map[string]any{"connection": "shop", "table": "customers"}, &n); res.IsError || n.Rows != 300 {
		t.Fatalf("db_count: %s %+v", resultText(res), n)
	}
	if res := h.call(t, "db_count", map[string]any{"connection": "shop", "table": "customers",
		"filters": []map[string]any{{"column": "note", "op": "null"}}}, &n); res.IsError || n.Rows != 150 {
		t.Fatalf("db_count filtered: %s %+v", resultText(res), n)
	}
	var ddl dbDDLOutput
	if res := h.call(t, "db_ddl", map[string]any{"connection": "shop", "table": "customers"}, &ddl); res.IsError || !strings.Contains(ddl.SQL, "CREATE TABLE") || !strings.Contains(ddl.SQL, "email") {
		t.Fatalf("db_ddl: %s %+v", resultText(res), ddl)
	}
	if res := h.call(t, "db_ddl", map[string]any{"connection": "shop", "table": "nope"}, nil); !res.IsError {
		t.Error("the DDL of a table that is not there was given")
	}
}
