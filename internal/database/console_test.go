package database

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestSplit(t *testing.T) {
	for _, c := range []struct {
		driver, script string
		want           []string
	}{
		{Postgres, "select 1; select 2", []string{"select 1", "select 2"}},
		{Postgres, "  select ';' as a, \"x;y\" ;\n-- one; two\n/* a; /* b; */ c; */ select 2;;  ", []string{`select ';' as a, "x;y"`, "-- one; two\n/* a; /* b; */ c; */ select 2"}},
		{Postgres, "create function f() returns int language plpgsql as $body$ begin return 1; end $body$; select $$a;b$$", []string{"create function f() returns int language plpgsql as $body$ begin return 1; end $body$", "select $$a;b$$"}},
		{Postgres, "select $1; select 2", []string{"select $1", "select 2"}},
		{MySQL, "select 'it\\'s; fine', `a;b`; # c; d\nselect 2", []string{"select 'it\\'s; fine', `a;b`", "# c; d\nselect 2"}},
		{MySQL, "DELIMITER //\ncreate procedure p() begin select 1; select 2; end//\nDELIMITER ;\nselect 3;", []string{"create procedure p() begin select 1; select 2; end", "select 3"}},
		{MySQL, "create trigger t before insert on x for each row begin if new.a is null then set new.a = 1; end if; end; select 1", []string{"create trigger t before insert on x for each row begin if new.a is null then set new.a = 1; end if; end", "select 1"}},
		{SQLite, "CREATE TRIGGER t AFTER INSERT ON x BEGIN UPDATE x SET a = CASE WHEN a > 1 THEN 1 ELSE 2 END; SELECT 1; END; SELECT 2", []string{"CREATE TRIGGER t AFTER INSERT ON x BEGIN UPDATE x SET a = CASE WHEN a > 1 THEN 1 ELSE 2 END; SELECT 1; END", "SELECT 2"}},
		{SQLite, "select [a;b] from t; begin; commit", []string{"select [a;b] from t", "begin", "commit"}},
		{SQLServer, "select 1\nGO\nselect 2; select 3\n  go  \nselect [go] from t", []string{"select 1", "select 2", "select 3", "select [go] from t"}},
		{Postgres, " \n -- nothing here\n ; ", nil},
		{Postgres, "select 'never closed; select 2", []string{"select 'never closed; select 2"}},
	} {
		got := Split(c.script, c.driver)
		var texts []string
		for _, s := range got {
			texts = append(texts, s.Text)
			if c.script[s.Start:s.End] != s.Text {
				t.Errorf("%q: offsets %d:%d are %q, not %q", c.script, s.Start, s.End, c.script[s.Start:s.End], s.Text)
			}
		}
		if strings.Join(texts, "\n--\n") != strings.Join(c.want, "\n--\n") {
			t.Errorf("%s %q:\n got %q\nwant %q", c.driver, c.script, texts, c.want)
		}
	}
}

func TestReadsOfStatements(t *testing.T) {
	for stmt, want := range map[string][3]any{
		// rows, changes, risky
		"select * from t":                        {true, false, ""},
		"  -- hello\n SELECT 1":                  {true, false, ""},
		"select * into copy from t":              {true, true, ""},
		"insert into t values (1)":               {false, true, ""},
		"insert into t values (1) returning id":  {true, true, ""},
		"update t set a = 1":                     {false, true, "it changes every row: there is no WHERE"},
		"update t set a = 'no where here'":       {false, true, "it changes every row: there is no WHERE"},
		"update t set a = 1 where id = 2":        {false, true, ""},
		"delete from t":                          {false, true, "it deletes every row: there is no WHERE"},
		"DELETE FROM t WHERE id = 1":             {false, true, ""},
		"drop table t":                           {false, true, "it drops table"},
		"truncate t":                             {false, true, "it empties a table"},
		"alter table t add c int":                {false, true, "it changes a structure"},
		"with x as (select 1) select * from x":   {true, false, ""},
		"with x as (select 1) delete from t":     {true, true, ""},
		"explain select 1":                       {true, false, ""},
		"begin":                                  {false, false, ""},
		"":                                       {false, false, ""},
		"create table t (a int)":                 {false, true, ""},
		"/* drop table t */ select 'drop table'": {true, false, ""},
	} {
		if got := returnsRows(stmt, Postgres); got != want[0] {
			t.Errorf("%q answers rows: %v", stmt, got)
		}
		if got := Changes(stmt, Postgres); got != want[1] {
			t.Errorf("%q changes: %v", stmt, got)
		}
		if got := Risky(stmt, Postgres); got != want[2] {
			t.Errorf("%q risky: %q", stmt, got)
		}
	}
}

func TestConsole(t *testing.T) {
	for name, make := range targets {
		t.Run(name, func(t *testing.T) {
			tg := make(t)
			_, se := connect(t, tg)
			ctx := context.Background()
			ref := seven(t, se, tg, name == "postgres")
			table := qualified(se, tg.schema, "customers")
			c, err := se.Console(ctx, "")
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			run := func(stmt string) *Result {
				t.Helper()
				r, err := c.Run(ctx, stmt, 0)
				if err != nil {
					t.Fatalf("%s: %v", stmt, err)
				}
				return r
			}
			count := func() string { return run("SELECT COUNT(*) FROM " + table).Rows[0][0].Text }

			r := run("SELECT id, email, name FROM " + table + " ORDER BY id")
			if len(r.Rows) != 7 || len(r.Columns) != 3 || r.Columns[1].Name != "email" || r.Rows[0][1].Text != "u7@x.test" || !r.Rows[2][2].Null || r.More || r.Affected != -1 {
				t.Errorf("%+v", r)
			}
			if r, err := c.Run(ctx, "SELECT id FROM "+table+" ORDER BY id", 3); err != nil || len(r.Rows) != 3 || !r.More {
				t.Errorf("a cut answer: %+v %v", r, err)
			}
			if r := run("UPDATE " + table + " SET name = 'x' WHERE id <= 2"); r.Affected != 2 || r.Columns != nil {
				t.Errorf("an update: %+v", r)
			}
			if _, err := c.Run(ctx, "SELECT nope FROM "+table, 0); err == nil {
				t.Error("a wrong statement answered")
			}
			// The console is still there after an error.
			if count() != "7" {
				t.Error("count")
			}

			// A transaction stays open between statements, is seen by
			// them and by nobody else, and can be undone.
			if err := c.Begin(ctx); err != nil {
				t.Fatal(err)
			}
			if err := c.Begin(ctx); err == nil {
				t.Error("a second transaction was opened")
			}
			run("DELETE FROM " + table + " WHERE id = 7")
			if !c.InTx() || count() != "6" {
				t.Errorf("inside: tx=%v count=%s", c.InTx(), count())
			}
			if name != "sqlite" { // SQLite's other connections wait for the writer instead.
				if n, err := se.Count(ctx, ref, nil); err != nil || n != 7 {
					t.Errorf("outside the transaction: %d %v", n, err)
				}
			}
			if err := c.Rollback(); err != nil || c.InTx() || count() != "7" {
				t.Errorf("after rollback: %v tx=%v count=%s", err, c.InTx(), count())
			}
			if err := c.Rollback(); err == nil {
				t.Error("nothing to undo was undone")
			}
			c.Begin(ctx)
			run("DELETE FROM " + table + " WHERE id = 7")
			if err := c.Commit(); err != nil || count() != "6" {
				t.Errorf("after commit: %v count=%s", err, count())
			}

			// A statement that takes long is stopped, and the console
			// works after it.
			slow := map[string]string{
				"postgres": "SELECT pg_sleep(20)",
				"mysql":    "SELECT SLEEP(20)",
				"sqlite":   "WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 4000000000) SELECT COUNT(*) FROM n",
			}[name]
			stopping, stop := context.WithCancel(ctx)
			started := time.Now()
			go func() {
				time.Sleep(300 * time.Millisecond)
				stop()
			}()
			_, err = c.Run(stopping, slow, 0)
			if err == nil || time.Since(started) > 8*time.Second {
				t.Errorf("stopping: %v after %s", err, time.Since(started))
			}
			after, err := c.Run(ctx, "SELECT COUNT(*) FROM "+table, 0)
			if err != nil || after.Rows[0][0].Text != "6" {
				t.Errorf("after a stop: %+v %v", after, err)
			}

			// Closing undoes what was left open.
			c.Begin(ctx)
			run("DELETE FROM " + table)
			c.Close()
			if n, err := se.Count(ctx, ref, nil); err != nil || n != 6 {
				t.Errorf("after closing with a transaction open: %d %v", n, err)
			}
			if _, err := c.Run(ctx, "SELECT 1", 0); err != nil {
				t.Errorf("a closed console opens again when used: %v", err)
			}
			c.Close()
		})
	}
}

func TestConsoleReadOnly(t *testing.T) {
	for name, make := range targets {
		t.Run(name, func(t *testing.T) {
			tg := make(t)
			s, se := connect(t, tg)
			ctx := context.Background()
			seven(t, se, tg, name == "postgres")
			conn := tg.conn
			conn.ReadOnly = true
			ro, err := s.ConnectWith(ctx, conn, tg.password, "")
			if err != nil {
				t.Fatal(err)
			}
			defer ro.Close()
			c, err := ro.Console(ctx, "")
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			table := qualified(se, tg.schema, "customers")
			// The server refuses, whatever the statement looks like.
			if _, err := c.Run(ctx, "DELETE FROM "+table, 0); err == nil {
				t.Error("a read-only console deleted")
			}
			if r, err := c.Run(ctx, "SELECT COUNT(*) FROM "+table, 0); err != nil || r.Rows[0][0].Text != "7" {
				t.Errorf("%+v %v", r, err)
			}
		})
	}
}

func TestHistory(t *testing.T) {
	s, _ := newStore(t)
	c := &Connection{ID: "shop", Driver: SQLite, File: "x", Scope: ScopeProject}
	other := &Connection{ID: "other", Driver: SQLite, File: "x", Scope: ScopeProject}
	for i := 1; i <= 3; i++ {
		if err := s.Remember(c, HistoryEntry{SQL: fmt.Sprintf("select %d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	s.Remember(c, HistoryEntry{SQL: "select 3", Error: "again"})
	s.Remember(c, HistoryEntry{SQL: "ALTER USER app IDENTIFIED BY 'hunter2'"})
	s.Remember(c, HistoryEntry{SQL: "create user app password 'hunter2'"})
	s.Remember(c, HistoryEntry{SQL: strings.Repeat("x", historyMax+1)})
	s.Remember(other, HistoryEntry{SQL: "select 'other'"})
	h := s.History(c)
	if len(h) != 3 || h[0].SQL != "select 3" || h[0].Error != "again" || h[2].SQL != "select 1" || h[0].At.IsZero() {
		t.Errorf("%+v", h)
	}
	for i := 0; i < historyKeep+20; i++ {
		s.Remember(c, HistoryEntry{SQL: fmt.Sprintf("select %d", 100+i)})
	}
	if h := s.History(c); len(h) != historyKeep || h[0].SQL != fmt.Sprintf("select %d", 100+historyKeep+19) {
		t.Errorf("kept %d, newest %q", len(h), h[0].SQL)
	}
	if err := s.ForgetHistory(c); err != nil || len(s.History(c)) != 0 || len(s.History(other)) != 1 {
		t.Errorf("forgetting: %v %d %d", err, len(s.History(c)), len(s.History(other)))
	}
}

func TestSuggest(t *testing.T) {
	for name, make := range targets {
		t.Run(name, func(t *testing.T) {
			tg := make(t)
			_, se := connect(t, tg)
			ctx := context.Background()
			at := func(script string) string {
				t.Helper()
				offset := strings.Index(script, "|")
				script = strings.Replace(script, "|", "", 1)
				start, list := se.Suggest(ctx, "", tg.schema, script, offset)
				var out []string
				for _, s := range list {
					out = append(out, s.Kind+":"+s.Text)
				}
				return script[start:offset] + " → " + strings.Join(out, " ")
			}
			has := func(got string, wants ...string) bool {
				for _, w := range wants {
					if !strings.Contains(got+" ", " "+w+" ") {
						return false
					}
				}
				return true
			}
			if got := at("select * from cu|"); !has(got, "table:customers") || strings.Contains(got, "orders") {
				t.Errorf("a table: %s", got)
			}
			if got := at("select | from orders"); !has(got, "column:id", "column:customer_id", "column:total", "table:customers", "view:big_orders") || strings.Contains(got, "keyword:") {
				t.Errorf("after select: %s", got)
			}
			if got := at("select o.| from orders o join customers c on c.id = o.customer_id"); !has(got, "column:customer_id", "column:total") || strings.Contains(got, "email") || strings.Contains(got, "table:") {
				t.Errorf("an alias: %s", got)
			}
			if got := at("select c.em| from orders o join customers as c on c.id = o.customer_id"); !strings.HasPrefix(got, "em → column:email") || strings.Contains(got, " column:id") {
				t.Errorf("an alias and a prefix: %s", got)
			}
			if got := at("select customers.| from customers"); !has(got, "column:email", "column:name") {
				t.Errorf("a table's name: %s", got)
			}
			if got := at("select 1; select order_items.s| from nothing; select 3"); !strings.HasSuffix(got, "→ column:sku") {
				t.Errorf("a table the statement does not name: %s", got)
			}
			if got := at("sel|"); !has(got, "keyword:SELECT") {
				t.Errorf("a keyword: %s", got)
			}
			// A name that needs quotes is written with them.
			quoted := se.Quote(`odd "name`)
			if name == "mysql" {
				quoted = se.Quote("odd `name")
			}
			if got := at("select * from od|"); !has(got, "table:"+quoted) {
				t.Errorf("a quoted name: %s (want %s)", got, quoted)
			}
			if tg.schema != "" {
				if got := at("select * from pudim_meta.orders|"); !strings.HasSuffix(got, "→ table:orders") {
					t.Errorf("a schema's tables: %s", got)
				}
				if got := at("select * from pudim_m|"); !has(got, "schema:pudim_meta") {
					t.Errorf("a schema: %s", got)
				}
			}
		})
	}
}
