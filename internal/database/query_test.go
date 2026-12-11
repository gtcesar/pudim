package database

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

var targets = map[string]func(*testing.T) target{"sqlite": sqliteTarget, "mysql": mysqlTarget, "postgres": postgresTarget}

// seven puts seven customers in the fixture: ids 1 to 7, emails u7 down
// to u1, and the third without a name.
func seven(t *testing.T, se *Session, tg target, postgres bool) Ref {
	t.Helper()
	db, _ := se.pool("")
	table := qualified(se, tg.schema, "customers")
	for i := 1; i <= 7; i++ {
		nm := any(fmt.Sprintf("Name %d", i))
		if i == 3 {
			nm = nil
		}
		insert := "INSERT INTO " + table + " (email, name) VALUES (?, ?)"
		if postgres {
			insert = "INSERT INTO " + table + " (email, name) VALUES ($1, $2)"
		}
		if _, err := db.ExecContext(context.Background(), insert, fmt.Sprintf("u%d@x.test", 8-i), nm); err != nil {
			t.Fatal(err)
		}
	}
	return Ref{Schema: tg.schema, Name: "customers"}
}

func column(p *Page, i int) string {
	var out []string
	for _, r := range p.Rows {
		if r[i].Null {
			out = append(out, "NULL")
		} else {
			out = append(out, r[i].Text)
		}
	}
	return strings.Join(out, ",")
}

func TestSelect(t *testing.T) {
	for name, make := range targets {
		t.Run(name, func(t *testing.T) {
			tg := make(t)
			_, se := connect(t, tg)
			ctx := context.Background()
			ref := seven(t, se, tg, name == "postgres")
			ids := func(q Query) string {
				t.Helper()
				q.Ref = ref
				p, err := se.Select(ctx, q)
				if err != nil {
					t.Fatalf("%+v: %v", q, err)
				}
				return column(p, 0)
			}
			for _, c := range []struct {
				what string
				q    Query
				want string
			}{
				{"by email", Query{Order: []Order{{Column: "email"}}}, "7,6,5,4,3,2,1"},
				{"descending", Query{Order: []Order{{Column: "id", Desc: true}}, Limit: 3}, "7,6,5"},
				{"second page", Query{Order: []Order{{Column: "id", Desc: true}}, Limit: 3, Offset: 3}, "4,3,2"},
				{"a number compared as a number", Query{Filters: []Filter{{"id", OpGreaterE, "6"}}}, "6,7"},
				{"equal", Query{Filters: []Filter{{"email", OpEqual, "u6@x.test"}}}, "2"},
				{"not equal leaves the missing out, as SQL does", Query{Filters: []Filter{{"name", OpNotEqual, "Name 1"}}, Limit: 2}, "2,4"},
				{"contains, whatever the case", Query{Filters: []Filter{{"name", OpContains, "AME 5"}}}, "5"},
				{"starts", Query{Filters: []Filter{{"email", OpStarts, "u1"}}}, "7"},
				{"ends", Query{Filters: []Filter{{"name", OpEnds, "2"}}}, "2"},
				{"contains in a number", Query{Filters: []Filter{{"id", OpContains, "4"}}}, "4"},
				{"null", Query{Filters: []Filter{{"name", OpNull, ""}}}, "3"},
				{"not null and less", Query{Filters: []Filter{{"name", OpNotNull, ""}, {"id", OpLess, "4"}}}, "1,2"},
				{"a percent is a percent", Query{Filters: []Filter{{"email", OpContains, "%"}}}, ""},
				{"an underscore is an underscore", Query{Filters: []Filter{{"email", OpContains, "u_@"}}}, ""},
				{"a quote is a value", Query{Filters: []Filter{{"email", OpEqual, "x' OR '1'='1"}}}, ""},
			} {
				if got := ids(c.q); got != c.want {
					t.Errorf("%s: %s, want %s", c.what, got, c.want)
				}
			}
			// Equal names keep the key's order under them.
			p, err := se.Select(ctx, Query{Ref: ref, Order: []Order{{Column: "created_at", Desc: true}}})
			if err != nil || len(p.Rows) != 7 {
				t.Fatalf("%v %v", p, err)
			}
			for _, q := range []Query{
				{Ref: ref, Filters: []Filter{{"nope", OpEqual, "1"}}},
				{Ref: ref, Filters: []Filter{{"id", "LIKE", "1"}}},
				{Ref: ref, Order: []Order{{Column: "id; DROP TABLE customers"}}},
			} {
				if _, err := se.Select(ctx, q); err == nil {
					t.Errorf("%+v was accepted", q)
				}
			}
			if n, err := se.Count(ctx, ref, nil); err != nil || n != 7 {
				t.Errorf("count %d %v", n, err)
			}
			if n, err := se.Count(ctx, ref, []Filter{{"id", OpLessEq, "3"}, {"name", OpNotNull, ""}}); err != nil || n != 2 {
				t.Errorf("filtered count %d %v", n, err)
			}
			stopped, stop := context.WithCancel(ctx)
			stop()
			if _, err := se.Count(stopped, ref, nil); err == nil {
				t.Error("a stopped count answered")
			}
		})
	}
}

func text(s string) Value { return Value{Text: s} }

func TestApply(t *testing.T) {
	for name, make := range targets {
		t.Run(name, func(t *testing.T) {
			tg := make(t)
			_, se := connect(t, tg)
			ctx := context.Background()
			ref := seven(t, se, tg, name == "postgres")
			key := func(id string) map[string]Value { return map[string]Value{"id": text(id)} }
			state := func() string {
				t.Helper()
				p, err := se.Select(ctx, Query{Ref: ref})
				if err != nil {
					t.Fatal(err)
				}
				return column(p, 0) + " | " + column(p, 2)
			}

			changes := []Change{
				{Kind: ChangeUpdate, Key: key("1"), Set: map[string]Value{"name": text("O'Brien"), "email": text("first@x.test")}},
				{Kind: ChangeUpdate, Key: key("2"), Set: map[string]Value{"name": {Null: true}}},
				// What it already was: still the one row it names.
				{Kind: ChangeUpdate, Key: key("4"), Set: map[string]Value{"name": text("Name 4")}},
				{Kind: ChangeDelete, Key: key("7")},
				{Kind: ChangeInsert, Set: map[string]Value{"email": text("new@x.test"), "name": text("")}},
			}
			preview, err := se.Preview(ctx, ref, changes)
			if err != nil || len(preview) != 5 {
				t.Fatalf("%v %v", preview, err)
			}
			if !strings.HasPrefix(preview[0], "UPDATE ") || !strings.Contains(preview[0], "'O''Brien'") || !strings.Contains(preview[0], "'first@x.test'") ||
				!strings.Contains(preview[1], "= NULL") || !strings.HasPrefix(preview[3], "DELETE FROM ") || !strings.Contains(preview[4], "VALUES ('new@x.test', '')") {
				t.Errorf("preview:\n%s", strings.Join(preview, "\n"))
			}
			if got := state(); got != "1,2,3,4,5,6,7 | Name 1,Name 2,NULL,Name 4,Name 5,Name 6,Name 7" {
				t.Fatalf("a preview changed something: %s", got)
			}
			done, err := se.Apply(ctx, ref, changes)
			if err != nil {
				t.Fatal(err)
			}
			if *done != (Applied{Updated: 3, Inserted: 1, Deleted: 1}) {
				t.Errorf("%+v", done)
			}
			// SQLite gives the number of the row just deleted again.
			newID := "8"
			if name == "sqlite" {
				newID = "7"
			}
			if got := state(); got != "1,2,3,4,5,6,"+newID+" | O'Brien,NULL,NULL,Name 4,Name 5,Name 6," {
				t.Errorf("after: %s", got)
			}

			// All or none: the second change names a row that is gone.
			before := state()
			_, err = se.Apply(ctx, ref, []Change{
				{Kind: ChangeUpdate, Key: key("3"), Set: map[string]Value{"name": text("three")}},
				{Kind: ChangeDelete, Key: key("99")},
			})
			if err == nil || !strings.Contains(err.Error(), "found 0 rows") || state() != before {
				t.Errorf("a missing row: %v; %s", err, state())
			}
			// And a statement the server refuses: a second u1@x.test.
			_, err = se.Apply(ctx, ref, []Change{
				{Kind: ChangeDelete, Key: key("6")},
				{Kind: ChangeUpdate, Key: key("5"), Set: map[string]Value{"email": text("first@x.test")}},
			})
			if err == nil || state() != before {
				t.Errorf("a refused statement: %v; %s", err, state())
			}

			for what, bad := range map[string][]Change{
				"no key":          {{Kind: ChangeDelete}},
				"another key":     {{Kind: ChangeDelete, Key: map[string]Value{"email": text("u2@x.test")}}},
				"a key and more":  {{Kind: ChangeDelete, Key: map[string]Value{"id": text("1"), "email": text("x")}}},
				"a missing key":   {{Kind: ChangeDelete, Key: map[string]Value{"id": {Null: true}}}},
				"no column":       {{Kind: ChangeUpdate, Key: key("1"), Set: map[string]Value{"nope": text("x")}}},
				"nothing to set":  {{Kind: ChangeUpdate, Key: key("1")}},
				"an unknown kind": {{Kind: "truncate"}},
			} {
				if _, err := se.Apply(ctx, ref, bad); err == nil {
					t.Errorf("%s was applied", what)
				}
			}
			if state() != before {
				t.Errorf("refused changes changed something: %s", state())
			}

			orders := Ref{Schema: tg.schema, Name: "orders"}
			if _, err := se.Apply(ctx, orders, []Change{{Kind: ChangeInsert, Set: map[string]Value{"customer_id": text("1"), "total": text("12.50")}}}); err != nil {
				t.Errorf("a number and a decimal given as text: %v", err)
			}
			if p, err := se.Select(ctx, Query{Ref: orders}); err != nil || len(p.Rows) != 1 || !strings.HasPrefix(p.Rows[0][2].Text, "12.5") || !strings.HasPrefix(p.Rows[0][3].Text, "25") {
				t.Errorf("the order: %+v %v", p, err)
			}
			if _, err := se.Apply(ctx, orders, []Change{{Kind: ChangeUpdate, Key: key("1"), Set: map[string]Value{"doubled": text("1")}}}); err == nil || !strings.Contains(err.Error(), "computed") {
				t.Errorf("a generated column: %v", err)
			}
			if _, err := se.Apply(ctx, Ref{Schema: tg.schema, Name: "big_orders"}, []Change{{Kind: ChangeInsert}}); err == nil || !strings.Contains(err.Error(), "view") {
				t.Errorf("a view: %v", err)
			}

			// A two-column key.
			items := Ref{Schema: tg.schema, Name: "order_items"}
			if _, err := se.Apply(ctx, items, []Change{
				{Kind: ChangeInsert, Set: map[string]Value{"order_id": text("1"), "line": text("1"), "sku": text("a")}},
				{Kind: ChangeInsert, Set: map[string]Value{"order_id": text("1"), "line": text("2"), "sku": text("b")}},
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := se.Apply(ctx, items, []Change{{Kind: ChangeUpdate, Key: map[string]Value{"order_id": text("1"), "line": text("2")}, Set: map[string]Value{"sku": text("B")}}}); err != nil {
				t.Error(err)
			}
			if p, _ := se.Select(ctx, Query{Ref: items}); p == nil || column(p, 2) != "a,B" {
				t.Errorf("items: %+v", p)
			}

			// No key at all: nothing is changed, and nothing is added
			// either would be wrong: an insert names no row.
			odd := Ref{Schema: tg.schema, Name: `odd "name`}
			if name == "mysql" {
				odd.Name = "odd `name"
			}
			if _, err := se.Apply(ctx, odd, []Change{{Kind: ChangeInsert, Set: map[string]Value{"a b": text("1")}}, {Kind: ChangeInsert}}); err != nil {
				t.Errorf("inserting where there is no key: %v", err)
			}
			if _, err := se.Apply(ctx, odd, []Change{{Kind: ChangeDelete, Key: map[string]Value{"a b": text("1")}}}); err == nil || !strings.Contains(err.Error(), "no primary key") {
				t.Errorf("a table without a key: %v", err)
			}
			if p, _ := se.Select(ctx, Query{Ref: odd}); p == nil || len(p.Rows) != 2 || column(p, 0) != "1,NULL" && column(p, 0) != "NULL,1" {
				t.Errorf("odd: %+v", p)
			}

			// A unique index over required columns stands in for a key;
			// one that covers some rows only, or a column that may be
			// missing, does not.
			db, _ := se.pool("")
			tagged, loose := qualified(se, tg.schema, "tagged"), qualified(se, tg.schema, "loose")
			stmts := []string{
				"DROP TABLE IF EXISTS " + tagged, "DROP TABLE IF EXISTS " + loose,
				"CREATE TABLE " + tagged + " (code VARCHAR(20) NOT NULL, label VARCHAR(40))",
				"CREATE TABLE " + loose + " (code VARCHAR(20), part VARCHAR(20) NOT NULL)",
			}
			if name == "postgres" {
				stmts = append(stmts, "CREATE UNIQUE INDEX tagged_code ON "+tagged+" (code)", "CREATE UNIQUE INDEX loose_code ON "+loose+" (code)",
					"CREATE UNIQUE INDEX loose_part ON "+loose+" (part) WHERE part <> ''")
			} else {
				stmts = append(stmts, "CREATE UNIQUE INDEX tagged_code ON tagged (code)", "CREATE UNIQUE INDEX loose_code ON loose (code)")
				if name == "sqlite" {
					stmts = append(stmts, "CREATE UNIQUE INDEX loose_part ON loose (part) WHERE part <> ''")
				}
			}
			stmts = append(stmts, "INSERT INTO "+tagged+" (code, label) VALUES ('a', 'one'), ('b', 'two')", "INSERT INTO "+loose+" (code, part) VALUES ('a', 'x')")
			for _, s := range stmts {
				if _, err := db.ExecContext(ctx, s); err != nil {
					t.Fatalf("%s: %v", s, err)
				}
			}
			se.Refresh()
			tref, lref := Ref{Schema: tg.schema, Name: "tagged"}, Ref{Schema: tg.schema, Name: "loose"}
			if tt, err := se.Table(ctx, tref); err != nil || strings.Join(tt.Identity(), ",") != "code" {
				t.Errorf("identity of tagged: %v %v", tt, err)
			}
			if _, err := se.Apply(ctx, tref, []Change{{Kind: ChangeUpdate, Key: map[string]Value{"code": text("b")}, Set: map[string]Value{"label": text("TWO")}}}); err != nil {
				t.Error(err)
			}
			if p, _ := se.Select(ctx, Query{Ref: tref, Order: []Order{{Column: "code"}}}); p == nil || column(p, 1) != "one,TWO" {
				t.Errorf("tagged: %+v", p)
			}
			if lt, err := se.Table(ctx, lref); err != nil || lt.Identity() != nil {
				t.Errorf("identity of loose: %v %v", lt.Identity(), err)
			}
			for _, s := range []string{"DROP TABLE " + tagged, "DROP TABLE " + loose} {
				db.ExecContext(ctx, s)
			}
		})
	}
}

func TestApplyReadOnly(t *testing.T) {
	for name, make := range targets {
		t.Run(name, func(t *testing.T) {
			tg := make(t)
			s, se := connect(t, tg)
			ctx := context.Background()
			ref := seven(t, se, tg, name == "postgres")
			conn := tg.conn
			conn.ReadOnly = true
			ro, err := s.ConnectWith(ctx, conn, tg.password, "")
			if err != nil {
				t.Fatal(err)
			}
			defer ro.Close()
			if _, err := ro.Apply(ctx, ref, []Change{{Kind: ChangeDelete, Key: map[string]Value{"id": text("1")}}}); err == nil || !strings.Contains(err.Error(), "read-only") {
				t.Errorf("a read-only connection: %v", err)
			}
			// Reading is what it is for.
			if p, err := ro.Select(ctx, Query{Ref: ref, Filters: []Filter{{"id", OpEqual, "1"}}}); err != nil || len(p.Rows) != 1 {
				t.Errorf("%+v %v", p, err)
			}
		})
	}
}
