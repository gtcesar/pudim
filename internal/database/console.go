package database

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// MaxResult is the most rows a statement's answer keeps, whatever is
// asked: the rest is left on the server.
const MaxResult = 10000

// Result is what one statement answered.
type Result struct {
	SQL string `json:"sql"`
	// Columns and Rows are there when the statement answered with rows.
	Columns []ResultColumn `json:"columns,omitempty"`
	Rows    [][]Cell       `json:"rows,omitempty"`
	// More says there were rows after those kept.
	More bool `json:"more,omitempty"`
	// Affected is how many rows it changed; -1 when the server did not
	// say, which is also what a statement read for its rows gets.
	Affected  int64 `json:"affected"`
	ElapsedMS int64 `json:"elapsedMs"`
	// Reconnected says the connection had been lost and another was
	// opened to run this: a transaction that was open, and whatever the
	// session had set, went with the old one.
	Reconnected bool `json:"reconnected,omitempty"`
	// Renewed says the answer was so much longer than what was kept
	// that the connection was given up instead of reading it all, and
	// the next statement runs on a new one: what the session had set
	// (variables, temporary tables) is gone.
	Renewed bool `json:"renewed,omitempty"`
}

// Console is one connection kept for somebody typing SQL: what a
// statement sets (a transaction, the database in use, a variable) is
// still there for the next, which a pool does not promise.
type Console struct {
	se       *Session
	database string

	// mu is held while a statement runs: the connection does one thing
	// at a time.
	mu sync.Mutex
	// db holds conn and nothing else: the console's connection is its
	// own, not one of the session's pool.
	db   *sql.DB
	conn *sql.Conn
	tx   *sql.Tx
}

// drainBudget is how long Run waits for the rows it does not keep. A
// connection is free for the next statement only when the answer to
// this one has been read to its end, and the end of "SELECT * FROM" a
// table of millions, over a network, is minutes away. After this long
// the statement is stopped instead, which costs the connection: Run
// opens another and says so (Result.Renewed). Inside a transaction
// there is no such way out, since the transaction would go with the
// connection, and the rows are read to the end.
var drainBudget = 2 * time.Second

// Console opens a console on a database of the server ("" for the
// connection's own).
func (se *Session) Console(ctx context.Context, database string) (*Console, error) {
	c := &Console{se: se, database: database}
	if err := c.open(ctx); err != nil {
		return nil, err
	}
	return c, nil
}

func (c *Console) open(ctx context.Context) error {
	db, conn, err := c.se.own(ctx, c.database)
	if err != nil {
		return err
	}
	// Where one connection reaches every database, it is told which one
	// names without a database mean.
	if c.database != "" && !c.se.d.perDatabase() && c.se.Conn.Driver != SQLite {
		if _, err := conn.ExecContext(ctx, "USE "+c.se.d.quote(c.database)); err != nil {
			conn.Close()
			c.se.disown(db)
			return err
		}
	}
	c.db, c.conn = db, conn
	return nil
}

// discard gives the connection up for good. Nobody else gets it: what
// was typed may have left it in another database, or with settings
// nobody else expects.
func (c *Console) discard() {
	if c.tx != nil {
		c.tx.Rollback()
		c.tx = nil
	}
	if c.conn != nil {
		c.conn.Raw(func(any) error { return driver.ErrBadConn })
		c.conn.Close()
		c.conn = nil
	}
	if c.db != nil {
		c.se.disown(c.db)
		c.db = nil
	}
}

// Close undoes an open transaction and closes the connection.
func (c *Console) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.discard()
}

// InTx says a transaction opened with Begin is open.
func (c *Console) InTx() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.tx != nil
}

// errLost says the connection was gone and another was opened in its
// place.
var errLost = errors.New("database: the connection was lost and opened again")

// ready makes sure there is a connection that answers. Stopping a
// statement can cost the connection it ran on.
func (c *Console) ready(ctx context.Context) error {
	// Closing a pool does not take away a connection somebody holds, so
	// the console looks for itself.
	c.se.mu.Lock()
	closed := c.se.pools == nil
	c.se.mu.Unlock()
	if closed {
		c.discard()
		return errors.New("database: the connection is closed")
	}
	if c.conn != nil {
		if c.tx != nil {
			return nil
		}
		if err := c.conn.PingContext(ctx); err == nil {
			return nil
		} else if ctx.Err() != nil {
			return err
		}
	}
	lost := c.conn != nil
	c.discard()
	if err := c.open(ctx); err != nil {
		return err
	}
	if lost {
		return errLost
	}
	return nil
}

// Begin opens a transaction that stays open until Commit or Rollback:
// what runs meanwhile can still be undone.
func (c *Console) Begin(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.tx != nil {
		return errors.New("database: a transaction is already open")
	}
	if err := c.ready(ctx); err != nil && !errors.Is(err, errLost) {
		return err
	}
	// Not the caller's context: database/sql undoes a transaction when
	// the context it was opened with ends, and this one outlives the
	// call.
	tx, err := c.conn.BeginTx(context.Background(), nil)
	if err != nil {
		return err
	}
	c.tx = tx
	return nil
}

func (c *Console) end(commit bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.tx == nil {
		return errors.New("database: no transaction is open")
	}
	tx := c.tx
	c.tx = nil
	if commit {
		return tx.Commit()
	}
	return tx.Rollback()
}

// Commit keeps what the open transaction did.
func (c *Console) Commit() error { return c.end(true) }

// Rollback undoes it.
func (c *Console) Rollback() error { return c.end(false) }

// Run runs one statement and reads at most maxRows rows of its answer.
// Ending ctx stops it; the server is told to stop too, where the driver
// can tell it.
func (c *Console) Run(ctx context.Context, stmt string, maxRows int) (*Result, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if maxRows < 1 || maxRows > MaxResult {
		maxRows = MaxResult
	}
	lost := false
	if err := c.ready(ctx); errors.Is(err, errLost) {
		lost = true
	} else if err != nil {
		return nil, err
	}
	var q interface {
		QueryContext(context.Context, string, ...any) (*sql.Rows, error)
		ExecContext(context.Context, string, ...any) (sql.Result, error)
	} = c.conn
	if c.tx != nil {
		q = c.tx
	}
	res := &Result{SQL: stmt, Affected: -1, Reconnected: lost}
	started := time.Now()
	err := func() error {
		if !returnsRows(stmt, c.se.Conn.Driver) {
			done, err := q.ExecContext(ctx, stmt)
			if err != nil {
				return err
			}
			if n, err := done.RowsAffected(); err == nil {
				res.Affected = n
			}
			return nil
		}
		// Its own context, so that an answer much longer than what is
		// kept can be stopped without stopping the caller's.
		qctx, stop := context.WithCancel(ctx)
		defer stop()
		rows, err := q.QueryContext(qctx, stmt)
		if err != nil {
			return err
		}
		defer rows.Close()
		types, err := rows.ColumnTypes()
		if err != nil {
			return err
		}
		for _, ct := range types {
			res.Columns = append(res.Columns, ResultColumn{Name: ct.Name(), Type: strings.ToLower(ct.DatabaseTypeName())})
		}
		values := make([]any, len(types))
		into := make([]any, len(types))
		for i := range values {
			into[i] = &values[i]
		}
		for rows.Next() {
			if len(res.Rows) == maxRows {
				res.More = true
				if c.tx != nil {
					break
				}
				// Closing reads what is left. If that takes too long the
				// statement is stopped, and the connection with it.
				var gaveUp atomic.Bool
				timer := time.AfterFunc(drainBudget, func() {
					gaveUp.Store(true)
					stop()
				})
				if drainBudget <= 0 {
					gaveUp.Store(true)
					stop()
				}
				rows.Close()
				timer.Stop()
				if gaveUp.Load() {
					res.Renewed = true
				}
				return nil
			}
			if err := rows.Scan(into...); err != nil {
				return err
			}
			row := make([]Cell, len(values))
			for i, v := range values {
				row[i] = cell(v)
			}
			res.Rows = append(res.Rows, row)
		}
		return rows.Err()
	}()
	res.ElapsedMS = time.Since(started).Milliseconds()
	if err != nil {
		return nil, err
	}
	if res.Renewed {
		// The old connection may be half way through an answer nobody
		// will read. The next statement finds a new one.
		c.discard()
	}
	return res, nil
}
