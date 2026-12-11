package database

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

// What stage 6 was about: the things that go wrong only with many rows,
// many tabs or many goroutines. TestBig, beside this, measures the same
// against a million rows when asked to.

// TestConsolesAreNotThePools: a console keeps its connection for as
// long as its tab is open, and the pool the explorer and the grids read
// through has four. With consoles taken from it, the fourth one left
// every table of that connection waiting for good.
func TestConsolesAreNotThePools(t *testing.T) {
	for name, make := range targets {
		t.Run(name, func(t *testing.T) {
			tg := make(t)
			_, se := connect(t, tg)
			customers := seven(t, se, tg, name == "postgres")
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			var open []*Console
			for i := 0; i < poolOpen+3; i++ {
				c, err := se.Console(ctx, "")
				if err != nil {
					t.Fatalf("console %d: %v", i+1, err)
				}
				open = append(open, c)
				if _, err := c.Run(ctx, "SELECT 1", 1); err != nil {
					t.Fatalf("console %d: %v", i+1, err)
				}
			}
			// Every reading of a grid at once, with all of them open.
			var wg sync.WaitGroup
			errs := make2Errors(poolOpen * 3)
			for i := 0; i < poolOpen*3; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					p, err := se.Select(ctx, Query{Ref: customers, Limit: 5})
					if err == nil && len(p.Rows) != 5 {
						err = fmt.Errorf("%d rows", len(p.Rows))
					}
					errs <- err
				}()
			}
			wg.Wait()
			close(errs)
			for err := range errs {
				if err != nil {
					t.Errorf("reading beside %d consoles: %v", len(open), err)
				}
			}
			for _, c := range open {
				c.Close()
			}
			se.mu.Lock()
			left := len(se.owned)
			se.mu.Unlock()
			if left != 0 {
				t.Errorf("%d connections of closed consoles are still the session's", left)
			}
			// Closing the session closes what a console forgot to.
			c, err := se.Console(ctx, "")
			if err != nil {
				t.Fatal(err)
			}
			se.Close()
			if _, err := c.Run(ctx, "SELECT 1", 1); err == nil {
				t.Error("a console went on after its session was closed")
			}
			if _, err := se.Console(ctx, ""); err == nil {
				t.Error("a closed session opened a console")
			}
		})
	}
}

func make2Errors(n int) chan error { return make(chan error, n) }

// TestAnAnswerNobodyReadsIsGivenUp: the rows beyond those kept are not
// waited for longer than drainBudget, outside a transaction.
func TestAnAnswerNobodyReadsIsGivenUp(t *testing.T) {
	old := drainBudget
	t.Cleanup(func() { drainBudget = old })
	for name, make := range targets {
		t.Run(name, func(t *testing.T) {
			tg := make(t)
			_, se := connect(t, tg)
			seven(t, se, tg, name == "postgres")
			ctx := context.Background()
			table := qualified(se, tg.schema, "customers")
			c, err := se.Console(ctx, "")
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()

			// In time: the same connection goes on.
			drainBudget = time.Minute
			res, err := c.Run(ctx, "SELECT id FROM "+table+" ORDER BY id", 2)
			if err != nil || len(res.Rows) != 2 || !res.More || res.Renewed {
				t.Fatalf("a cut answer read to its end: %+v, %v", res, err)
			}

			// Out of time: the rows kept are still the answer, and the
			// next statement runs, on another connection, without that
			// being reported as a lost one.
			drainBudget = 0
			res, err = c.Run(ctx, "SELECT id FROM "+table+" ORDER BY id", 2)
			if err != nil || len(res.Rows) != 2 || !res.More || !res.Renewed {
				t.Fatalf("a cut answer given up: %+v, %v", res, err)
			}
			res, err = c.Run(ctx, "SELECT COUNT(*) FROM "+table, 5)
			if err != nil || res.Rows[0][0].Text != "7" || res.Reconnected || res.Renewed {
				t.Fatalf("after giving an answer up: %+v, %v", res, err)
			}
			// An answer that fits is never given up.
			res, err = c.Run(ctx, "SELECT id FROM "+table, 7)
			if err != nil || res.More || res.Renewed {
				t.Fatalf("an answer that fits: %+v, %v", res, err)
			}

			// In a transaction the connection is not given up: what the
			// transaction did would go with it.
			if err := c.Begin(ctx); err != nil {
				t.Fatal(err)
			}
			if _, err := c.Run(ctx, "UPDATE "+table+" SET name = 'kept' WHERE id = 1", 1); err != nil {
				t.Fatal(err)
			}
			res, err = c.Run(ctx, "SELECT id FROM "+table+" ORDER BY id", 2)
			if err != nil || !res.More || res.Renewed || !c.InTx() {
				t.Fatalf("a cut answer in a transaction: %+v, %v, in tx %v", res, err, c.InTx())
			}
			res, err = c.Run(ctx, "SELECT name FROM "+table+" WHERE id = 1", 1)
			if err != nil || res.Rows[0][0].Text != "kept" {
				t.Fatalf("the transaction after a cut answer: %+v, %v", res, err)
			}
			if err := c.Rollback(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// TestImportInBatches: rows go many to a statement, and a refused one
// is still named by its own line.
func TestImportInBatches(t *testing.T) {
	for name, make := range targets {
		t.Run(name, func(t *testing.T) {
			tg := make(t)
			_, se := connect(t, tg)
			ctx := context.Background()
			customers := Ref{Schema: tg.schema, Name: "customers"}
			count := func() int64 {
				t.Helper()
				n, err := se.Count(ctx, customers, nil)
				if err != nil {
					t.Fatal(err)
				}
				return n
			}

			// More than two statements' worth, and a last one not full.
			const many = importRows*2 + 203
			var file strings.Builder
			file.WriteString("email,name\n")
			for i := 1; i <= many; i++ {
				fmt.Fprintf(&file, "b%d@x.test,Batch %d\n", i, i)
			}
			done, err := se.Import(ctx, strings.NewReader(file.String()), customers, FormatCSV, false)
			if err != nil || done.Rows != many || count() != many {
				t.Fatalf("imported %+v, %v; %d rows there", done, err, count())
			}
			// In the file's order: the ids the server gave follow it.
			p, err := se.Select(ctx, Query{Ref: customers, Order: []Order{{Column: "id"}}, Limit: 3, Offset: importRows - 1})
			if err != nil || p.Rows[0][1].Text != fmt.Sprintf("b%d@x.test", importRows) || p.Rows[1][1].Text != fmt.Sprintf("b%d@x.test", importRows+1) {
				t.Fatalf("around the end of the first statement: %v, %v", p, err)
			}

			// A row the server refuses (the email is there already), in
			// the middle of the second statement.
			file.Reset()
			file.WriteString("email,name\n")
			bad := importRows + 77
			for i := 1; i <= many; i++ {
				email := fmt.Sprintf("c%d@x.test", i)
				if i == bad {
					email = "b5@x.test"
				}
				fmt.Fprintf(&file, "%s,Again %d\n", email, i)
			}
			_, err = se.Import(ctx, strings.NewReader(file.String()), customers, FormatCSV, false)
			if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("line %d:", bad+1)) || !strings.Contains(err.Error(), "nothing was imported") {
				t.Fatalf("a refused row in a batch: %v", err)
			}
			if count() != many {
				t.Fatalf("a refused import left %d rows", count()-many)
			}

			// Objects with different members: each run of the same
			// members is a statement, and the order is the file's.
			var lines strings.Builder
			for i := 1; i <= 40; i++ {
				if i%10 == 0 {
					fmt.Fprintf(&lines, "{\"email\": \"d%d@x.test\"}\n", i)
				} else {
					fmt.Fprintf(&lines, "{\"email\": \"d%d@x.test\", \"name\": \"D %d\"}\n", i, i)
				}
			}
			done, err = se.Import(ctx, strings.NewReader(lines.String()), customers, FormatJSONL, false)
			if err != nil || done.Rows != 40 || count() != many+40 {
				t.Fatalf("imported %+v, %v", done, err)
			}
			p, err = se.Select(ctx, Query{Ref: customers, Order: []Order{{Column: "id"}}, Limit: 40, Offset: many})
			if err != nil || len(p.Rows) != 40 {
				t.Fatal(p, err)
			}
			for i, row := range p.Rows {
				if row[1].Text != fmt.Sprintf("d%d@x.test", i+1) {
					t.Fatalf("row %d is %s", i+1, row[1].Text)
				}
				// The column left out got the table's default.
				if (i+1)%10 == 0 && row[2].Text != "anonymous" {
					t.Errorf("row %d has the name %q", i+1, row[2].Text)
				}
			}
		})
	}
}

// TestSessionFromManyGoroutines is for the race detector: a window
// reads a tree, several grids and a completion list at once, and closes
// the connection while some of that is still on its way.
func TestSessionFromManyGoroutines(t *testing.T) {
	for name, make := range targets {
		t.Run(name, func(t *testing.T) {
			tg := make(t)
			s, se := connect(t, tg)
			customers := seven(t, se, tg, name == "postgres")
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			table := qualified(se, tg.schema, "customers")
			var wg sync.WaitGroup
			var mu sync.Mutex
			failed := map[string]error{}
			do := func(what string, f func() error) {
				wg.Add(1)
				go func() {
					defer wg.Done()
					for i := 0; i < 6; i++ {
						if err := f(); err != nil {
							mu.Lock()
							failed[what] = err
							mu.Unlock()
							return
						}
					}
				}()
			}
			for w := 0; w < 3; w++ {
				do("table", func() error { _, err := se.Table(ctx, customers); return err })
				do("select", func() error { _, err := se.Select(ctx, Query{Ref: customers, Limit: 3}); return err })
				do("count", func() error { _, err := se.Count(ctx, customers, nil); return err })
				do("objects", func() error { _, err := se.Objects(ctx, "", tg.schema); return err })
				do("suggest", func() error { se.Suggest(ctx, "", tg.schema, "SELECT * FROM cust", 18); return nil })
				do("refresh", func() error { se.Refresh(); return nil })
				do("console", func() error {
					c, err := se.Console(ctx, "")
					if err != nil {
						return err
					}
					defer c.Close()
					_, err = c.Run(ctx, "SELECT COUNT(*) FROM "+table, 1)
					return err
				})
				do("history", func() error {
					if err := s.Remember(&se.Conn, HistoryEntry{SQL: fmt.Sprintf("select %d", time.Now().UnixNano())}); err != nil {
						return err
					}
					s.History(&se.Conn)
					return nil
				})
			}
			wg.Wait()
			for what, err := range failed {
				t.Errorf("%s: %v", what, err)
			}
			if n := len(s.History(&se.Conn)); n != 18 {
				t.Errorf("of 18 statements run at once, the history has %d", n)
			}

			// Closing in the middle: errors, not a crash or a wait.
			failed = map[string]error{}
			for w := 0; w < 4; w++ {
				do("select", func() error { se.Select(ctx, Query{Ref: customers, Limit: 3}); return nil })
				do("console", func() error {
					if c, err := se.Console(ctx, ""); err == nil {
						c.Run(ctx, "SELECT 1", 1)
						c.Close()
					}
					return nil
				})
			}
			se.Close()
			ended := make2Errors(1)
			go func() { wg.Wait(); ended <- nil }()
			select {
			case <-ended:
			case <-time.After(20 * time.Second):
				t.Fatal("readings did not end after the session was closed")
			}
		})
	}
}
