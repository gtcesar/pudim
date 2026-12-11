package database

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"
)

// bigRows is how many rows the big table has.
const bigRows = 1000000

// bigTable makes a table of a million rows on a target, once: the server
// writes them, so that making it is not what is measured.
func bigTable(t *testing.T, se *Session, tg target, name string) Ref {
	t.Helper()
	ctx := context.Background()
	table := qualified(se, tg.schema, "big_rows")
	cn, err := se.Console(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	defer cn.Close()
	run := func(stmt string) {
		t.Helper()
		if _, err := cn.Run(ctx, stmt, 1); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	run("DROP TABLE IF EXISTS " + table)
	series := fmt.Sprintf("WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < %d) SELECT i, ", bigRows)
	switch name {
	case "postgres":
		run("CREATE TABLE " + table + " (id bigint PRIMARY KEY, name text NOT NULL, amount numeric(12,2), note text)")
		run(fmt.Sprintf("INSERT INTO %s SELECT i, 'name ' || i, i * 1.5, repeat('x', 60) FROM generate_series(1, %d) AS g(i)", table, bigRows))
	case "mysql":
		run("CREATE TABLE " + table + " (id BIGINT PRIMARY KEY, name VARCHAR(40) NOT NULL, amount DECIMAL(12,2), note TEXT)")
		run(fmt.Sprintf("SET SESSION cte_max_recursion_depth = %d", bigRows+1))
		run("INSERT INTO " + table + " " + series + "CONCAT('name ', i), i * 1.5, REPEAT('x', 60) FROM n")
	default:
		run("CREATE TABLE " + table + " (id INTEGER PRIMARY KEY, name TEXT NOT NULL, amount DECIMAL(12,2), note TEXT)")
		run("INSERT INTO " + table + " " + series + "'name ' || i, i * 1.5, printf('%.*c', 60, 'x') FROM n")
	}
	t.Cleanup(func() {
		if cn, err := se.Console(ctx, ""); err == nil {
			cn.Run(ctx, "DROP TABLE IF EXISTS "+table, 1)
			cn.Close()
		}
	})
	return Ref{Schema: tg.schema, Name: "big_rows"}
}

func heap() uint64 {
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return m.HeapAlloc
}

// TestBig measures the client against a table of a million rows and
// fails where something grows with the table that must not: memory
// while exporting, the wait for a statement whose answer is not read
// to its end. It is slow and makes a large table, so it runs only when
// asked: PUDIM_TEST_BIG=1.
func TestBig(t *testing.T) {
	if os.Getenv("PUDIM_TEST_BIG") == "" {
		t.Skip("set PUDIM_TEST_BIG=1 to measure against a million rows")
	}
	for name, make := range targets {
		t.Run(name, func(t *testing.T) {
			tg := make(t)
			_, se := connect(t, tg)
			ctx := context.Background()
			started := time.Now()
			ref := bigTable(t, se, tg, name)
			t.Logf("making %d rows: %s", bigRows, time.Since(started).Round(time.Millisecond))
			timed := func(what string, do func() error) time.Duration {
				t.Helper()
				started := time.Now()
				if err := do(); err != nil {
					t.Errorf("%s: %v", what, err)
				}
				d := time.Since(started)
				t.Logf("%-46s %s", what, d.Round(100*time.Microsecond))
				return d
			}

			// A page is as quick at the start as the table is long.
			first := timed("first page of 200", func() error {
				p, err := se.Select(ctx, Query{Ref: ref, Limit: 200})
				if err == nil && (len(p.Rows) != 200 || !p.More) {
					err = fmt.Errorf("%d rows", len(p.Rows))
				}
				return err
			})
			if first > 2*time.Second {
				t.Errorf("the first page took %s", first)
			}
			timed("a page 900000 rows in", func() error {
				_, err := se.Select(ctx, Query{Ref: ref, Limit: 200, Offset: 900000})
				return err
			})
			timed("a page by key (id > 900000)", func() error {
				_, err := se.Select(ctx, Query{Ref: ref, Limit: 200, Filters: []Filter{{Column: "id", Op: OpGreater, Value: "900000"}}})
				return err
			})
			timed("a page filtered on a column with no index", func() error {
				_, err := se.Select(ctx, Query{Ref: ref, Limit: 200, Filters: []Filter{{Column: "name", Op: OpEnds, Value: "99999"}}})
				return err
			})
			timed("counting every row", func() error {
				n, err := se.Count(ctx, ref, nil)
				if err == nil && n != bigRows {
					err = fmt.Errorf("%d rows", n)
				}
				return err
			})

			// Exporting holds a row at a time, not the table.
			before := heap()
			var peak uint64
			stop := make2(func() {
				var m runtime.MemStats
				runtime.ReadMemStats(&m)
				if m.HeapAlloc > peak {
					peak = m.HeapAlloc
				}
			})
			var written int64
			timed("exporting every row as CSV", func() error {
				n, err := se.Export(ctx, countWriter{&written}, Query{Ref: ref}, FormatCSV)
				if err == nil && n != bigRows {
					err = fmt.Errorf("%d rows", n)
				}
				return err
			})
			stop()
			grew := int64(peak) - int64(before)
			t.Logf("%-46s %d MB written, heap peaked %d MB above where it was", "", written>>20, grew>>20)
			if grew > 64<<20 {
				t.Errorf("the heap grew %d MB while exporting %d MB", grew>>20, written>>20)
			}

			// A statement that answers with the whole table, of which a
			// console keeps a thousand rows, does not wait for the rest
			// for long.
			cn, err := se.Console(ctx, "")
			if err != nil {
				t.Fatal(err)
			}
			defer cn.Close()
			table := qualified(se, tg.schema, "big_rows")
			var res *Result
			wait := timed("select * of it, keeping 1000 rows", func() error {
				var err error
				res, err = cn.Run(ctx, "SELECT * FROM "+table, 1000)
				return err
			})
			if res != nil {
				t.Logf("%-46s rows=%d more=%v renewed=%v", "", len(res.Rows), res.More, res.Renewed)
			}
			if wait > 5*time.Second {
				t.Errorf("a cut answer took %s", wait)
			}
			timed("the next statement on that console", func() error {
				r, err := cn.Run(ctx, "SELECT COUNT(*) FROM "+table+" WHERE id <= 10", 10)
				if err == nil && r.Rows[0][0].Text != "10" {
					err = fmt.Errorf("%+v", r.Rows)
				}
				return err
			})

			// With no patience for the rows that are not kept, the
			// statement is stopped and the console goes on, on another
			// connection.
			old := drainBudget
			drainBudget = 0
			wait = timed("the same, giving the rest up at once", func() error {
				var err error
				res, err = cn.Run(ctx, "SELECT * FROM "+table, 1000)
				return err
			})
			drainBudget = old
			if res == nil || !res.Renewed || len(res.Rows) != 1000 {
				t.Errorf("a cut answer that was given up: %+v", res != nil && res.Renewed)
			}
			timed("the next statement, on the new connection", func() error {
				r, err := cn.Run(ctx, "SELECT COUNT(*) FROM "+table+" WHERE id <= 10", 10)
				if err == nil && (r.Rows[0][0].Text != "10" || r.Reconnected) {
					err = fmt.Errorf("%+v reconnected=%v", r.Rows, r.Reconnected)
				}
				return err
			})

			// More consoles than the pool has connections.
			var open []*Console
			timed("eight consoles open at once, each used", func() error {
				for i := 0; i < 8; i++ {
					short, cancel := context.WithTimeout(ctx, 5*time.Second)
					c, err := se.Console(short, "")
					if err == nil {
						open = append(open, c)
						_, err = c.Run(short, "SELECT 1", 1)
					}
					cancel()
					if err != nil {
						return fmt.Errorf("console %d: %w", i+1, err)
					}
				}
				short, cancel := context.WithTimeout(ctx, 5*time.Second)
				defer cancel()
				_, err := se.Select(short, Query{Ref: ref, Limit: 1})
				return err
			})
			for _, c := range open {
				c.Close()
			}

			// Importing.
			var file bytes.Buffer
			file.WriteString("id,name,amount,note\n")
			const add = 100000
			for i := 1; i <= add; i++ {
				fmt.Fprintf(&file, "%d,imported %d,%d.25,%s\n", bigRows+i, i, i, strings.Repeat("y", 40))
			}
			d := timed(fmt.Sprintf("importing %d rows from CSV", add), func() error {
				done, err := se.Import(ctx, bytes.NewReader(file.Bytes()), ref, FormatCSV, false)
				if err == nil && done.Rows != add {
					err = fmt.Errorf("%d rows", done.Rows)
				}
				return err
			})
			t.Logf("%-46s %.0f rows a second", "", add/d.Seconds())
			// A refused row is still named by its line, and undoes it all.
			file.Reset()
			file.WriteString("id,name\n")
			for i := 1; i <= 3000; i++ {
				id := bigRows + add + i
				if i == 2500 {
					id = 7 // there already
				}
				fmt.Fprintf(&file, "%d,again %d\n", id, i)
			}
			if _, err := se.Import(ctx, &file, ref, FormatCSV, false); err == nil || !strings.Contains(err.Error(), "line 2501:") {
				t.Errorf("a refused row among many: %v", err)
			}
			if n, _ := se.Count(ctx, ref, nil); n != bigRows+add {
				t.Errorf("after a refused import there are %d rows", n)
			}
		})
	}
}

// countWriter counts what is written and keeps none of it.
type countWriter struct{ n *int64 }

func (w countWriter) Write(p []byte) (int, error) {
	*w.n += int64(len(p))
	return len(p), nil
}

var _ io.Writer = countWriter{}

// make2 calls sample every few milliseconds until the function it
// answers is called.
func make2(sample func()) (stop func()) {
	done := make(chan struct{})
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		tick := time.NewTicker(5 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-tick.C:
				sample()
			}
		}
	}()
	return func() { close(done); <-ended }
}
