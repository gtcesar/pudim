package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
)

// Session is an open connection: a pool per database it was asked about,
// the tunnel they go through, and what was read of the catalogue.
//
// A session is safe for several goroutines. Its methods talk to a
// server, so none of them belongs on a front end's main thread.
type Session struct {
	// Conn is the settings it was opened with.
	Conn Connection

	d      dialect
	open   openOptions
	tunnel *tunnel

	mu    sync.Mutex
	pools map[string]*sql.DB
	// owned are the connections outside the pools; see own.
	owned map[*sql.DB]bool
	cache map[string]any
	// home is the database and schema a query with no names lands in.
	home     [2]string
	homeRead bool
}

// KnownHostsFile replaces ~/.ssh/known_hosts, for tests.
var KnownHostsFile string

// Connect opens a saved connection with its secrets and checks that the
// server answers.
func (s *Store) Connect(ctx context.Context, id string) (*Session, error) {
	c, err := s.Get(id)
	if err != nil {
		return nil, err
	}
	password, err := s.Secret(c, SecretPassword)
	if err != nil {
		return nil, fmt.Errorf("database: reading the password: %w", err)
	}
	sshSecret := ""
	if c.SSH != nil {
		if sshSecret, err = s.Secret(c, SecretSSH); err != nil {
			return nil, fmt.Errorf("database: reading the SSH secret: %w", err)
		}
	}
	return s.ConnectWith(ctx, *c, password, sshSecret)
}

// ConnectReadOnly opens a saved connection as read-only whatever it
// says of itself: where the server can be told, it is the server that
// refuses a change. ReadOnly on the session says whether it could.
func (s *Store) ConnectReadOnly(ctx context.Context, id string) (*Session, error) {
	c, err := s.Get(id)
	if err != nil {
		return nil, err
	}
	password, err := s.Secret(c, SecretPassword)
	if err != nil {
		return nil, fmt.Errorf("database: reading the password: %w", err)
	}
	sshSecret := ""
	if c.SSH != nil {
		if sshSecret, err = s.Secret(c, SecretSSH); err != nil {
			return nil, fmt.Errorf("database: reading the SSH secret: %w", err)
		}
	}
	ro := *c
	ro.ReadOnly = true
	return s.ConnectWith(ctx, ro, password, sshSecret)
}

// ConnectWith opens a connection that need not be saved, with the
// secrets given: what a form's "test" does before anything is kept.
func (s *Store) ConnectWith(ctx context.Context, c Connection, password, sshSecret string) (*Session, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	d, _ := dialectOf(c.Driver)
	resolve := func(p string) string { return s.resolve(&c, p) }
	se := &Session{Conn: c, d: d, pools: map[string]*sql.DB{}, cache: map[string]any{}}
	se.open = openOptions{password: password}
	if c.Driver == SQLite {
		file, err := filepath.Abs(resolve(c.File))
		if err != nil {
			return nil, err
		}
		se.open.file = file
	}
	var err error
	if se.open.tls, err = tlsConfig(&c, resolve); err != nil {
		return nil, err
	}
	if c.SSH != nil {
		if se.tunnel, err = newTunnel(c.SSH, sshSecret, resolve(c.SSH.KeyFile), KnownHostsFile, c.Timeout()); err != nil {
			return nil, err
		}
		se.open.dial = se.tunnel.dial
	}
	if err := se.Ping(ctx); err != nil {
		se.Close()
		return nil, err
	}
	return se, nil
}

// pool is the pool for a database; "" is the connection's own.
func (se *Session) pool(database string) (*sql.DB, error) {
	key := ""
	if se.d.perDatabase() && database != se.Conn.Database {
		key = database
	}
	se.mu.Lock()
	defer se.mu.Unlock()
	if se.pools == nil {
		return nil, errors.New("database: the connection is closed")
	}
	if db := se.pools[key]; db != nil {
		return db, nil
	}
	o := se.open
	o.database = key
	connector, err := se.d.connector(&se.Conn, o)
	if err != nil {
		return nil, err
	}
	db := sql.OpenDB(connector)
	db.SetMaxOpenConns(poolOpen)
	db.SetMaxIdleConns(poolIdle)
	db.SetConnMaxIdleTime(poolLife)
	se.pools[key] = db
	return db, nil
}

// own opens one connection that is nobody else's: it is not one of a
// pool's. A pool has few connections, and the explorer and the grids
// wait for one; something that keeps a connection for as long as a tab
// is open (a console) would leave them waiting for good after a few
// tabs. Whoever asks for it gives it back with disown.
func (se *Session) own(ctx context.Context, database string) (*sql.DB, *sql.Conn, error) {
	key := ""
	if se.d.perDatabase() && database != se.Conn.Database {
		key = database
	}
	se.mu.Lock()
	closed := se.pools == nil
	se.mu.Unlock()
	if closed {
		return nil, nil, errors.New("database: the connection is closed")
	}
	o := se.open
	o.database = key
	connector, err := se.d.connector(&se.Conn, o)
	if err != nil {
		return nil, nil, err
	}
	db := sql.OpenDB(connector)
	db.SetMaxOpenConns(1)
	conn, err := db.Conn(ctx)
	if err != nil {
		db.Close()
		return nil, nil, err
	}
	se.mu.Lock()
	if se.pools == nil {
		se.mu.Unlock()
		conn.Close()
		db.Close()
		return nil, nil, errors.New("database: the connection is closed")
	}
	if se.owned == nil {
		se.owned = map[*sql.DB]bool{}
	}
	se.owned[db] = true
	se.mu.Unlock()
	return db, conn, nil
}

// disown closes a connection own opened.
func (se *Session) disown(db *sql.DB) {
	se.mu.Lock()
	delete(se.owned, db)
	se.mu.Unlock()
	db.Close()
}

// Ping checks that the server answers, within the connection's timeout.
// A pool reconnects by itself, so this is also "reconnect".
func (se *Session) Ping(ctx context.Context) error {
	db, err := se.pool("")
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, se.Conn.Timeout())
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return fmt.Errorf("database: %s did not answer within %s", se.Conn.Address(), se.Conn.Timeout())
		}
		return err
	}
	return nil
}

// Close ends every connection and the tunnel. A closed session is not
// opened again.
func (se *Session) Close() {
	se.mu.Lock()
	pools := se.pools
	owned := se.owned
	se.pools, se.owned = nil, nil
	se.mu.Unlock()
	for _, db := range pools {
		db.Close()
	}
	// A console left open does not keep a connection the tunnel is about
	// to take away.
	for db := range owned {
		db.Close()
	}
	if se.tunnel != nil {
		se.tunnel.close()
	}
}

// ReadOnly says how changes are refused for a read-only connection, in
// words for the user. enforced is false when the server cannot be asked,
// and then only this program's own care stands in the way.
func (se *Session) ReadOnly() (enforced bool, how string) {
	if !se.Conn.ReadOnly {
		return false, ""
	}
	how = se.d.readOnly()
	return how != "", how
}

// HasSchemas says whether there are schemas between a database and its
// tables.
func (se *Session) HasSchemas() bool { return se.d.hasSchemas() }

// HasRoutines says whether the server has stored procedures and
// functions at all; HasSequences, sequences.
func (se *Session) HasRoutines() bool  { return se.d.hasRoutines() }
func (se *Session) HasSequences() bool { return se.d.hasSequences() }

// Quote writes a name the way this server reads names.
func (se *Session) Quote(name string) string { return se.d.quote(name) }

// Refresh forgets what was read of the catalogue. Nothing notices a
// change made elsewhere: whoever changes a structure calls this, and so
// does the user.
func (se *Session) Refresh() {
	se.mu.Lock()
	se.cache = map[string]any{}
	se.homeRead = false
	se.mu.Unlock()
}

// cached reads something of the catalogue once. Two callers asking at
// the same moment may both read; the second answer replaces the first.
func cached[T any](se *Session, key string, load func() (T, error)) (T, error) {
	se.mu.Lock()
	v, ok := se.cache[key]
	se.mu.Unlock()
	if ok {
		return v.(T), nil
	}
	loaded, err := load()
	if err != nil {
		return loaded, err
	}
	se.mu.Lock()
	if se.cache != nil {
		se.cache[key] = loaded
	}
	se.mu.Unlock()
	return loaded, nil
}

func key(parts ...string) string { return strings.Join(parts, "\x00") }

// Version is the server's own description of itself.
func (se *Session) Version(ctx context.Context) (string, error) {
	return cached(se, key("version"), func() (string, error) {
		db, err := se.pool("")
		if err != nil {
			return "", err
		}
		return se.d.version(ctx, db)
	})
}

// Current is the database and the schema a query with no names lands in.
func (se *Session) Current(ctx context.Context) (database, schema string, err error) {
	se.mu.Lock()
	home, read := se.home, se.homeRead
	se.mu.Unlock()
	if read {
		return home[0], home[1], nil
	}
	db, err := se.pool("")
	if err != nil {
		return "", "", err
	}
	if database, schema, err = se.d.current(ctx, db); err != nil {
		return "", "", err
	}
	se.mu.Lock()
	se.home, se.homeRead = [2]string{database, schema}, true
	se.mu.Unlock()
	return database, schema, nil
}

// fill puts the connection's own database and schema where a caller left
// them out.
func (se *Session) fill(ctx context.Context, database, schema string) (string, string, error) {
	if database != "" && (schema != "" || !se.d.hasSchemas()) {
		return database, schema, nil
	}
	homeDB, homeSchema, err := se.Current(ctx)
	if err != nil {
		return "", "", err
	}
	if database == "" {
		database = homeDB
	}
	if schema == "" && se.d.hasSchemas() {
		schema = homeSchema
	}
	if database == "" {
		return "", "", errors.New("database: the connection has no database selected; name one")
	}
	return database, schema, nil
}

// Databases lists the databases of the server.
func (se *Session) Databases(ctx context.Context) ([]string, error) {
	return cached(se, key("databases"), func() ([]string, error) {
		db, err := se.pool("")
		if err != nil {
			return nil, err
		}
		return se.d.databases(ctx, db)
	})
}

// Schemas lists the schemas of a database; nil where there are none.
func (se *Session) Schemas(ctx context.Context, database string) ([]string, error) {
	if !se.d.hasSchemas() {
		return nil, nil
	}
	database, _, err := se.fill(ctx, database, "-")
	if err != nil {
		return nil, err
	}
	return cached(se, key("schemas", database), func() ([]string, error) {
		db, err := se.pool(database)
		if err != nil {
			return nil, err
		}
		return se.d.schemas(ctx, db, database)
	})
}

// Objects lists the tables and views of a database, or of a schema.
func (se *Session) Objects(ctx context.Context, database, schema string) ([]Object, error) {
	database, schema, err := se.fill(ctx, database, schema)
	if err != nil {
		return nil, err
	}
	return cached(se, key("objects", database, schema), func() ([]Object, error) {
		db, err := se.pool(database)
		if err != nil {
			return nil, err
		}
		return se.d.objects(ctx, db, database, schema)
	})
}

// Table reads everything about one table or view.
func (se *Session) Table(ctx context.Context, ref Ref) (*Table, error) {
	var err error
	if ref.Database, ref.Schema, err = se.fill(ctx, ref.Database, ref.Schema); err != nil {
		return nil, err
	}
	return cached(se, key("table", ref.Database, ref.Schema, ref.Name), func() (*Table, error) {
		db, err := se.pool(ref.Database)
		if err != nil {
			return nil, err
		}
		return se.d.table(ctx, db, ref)
	})
}

// Routines lists the stored procedures and functions.
func (se *Session) Routines(ctx context.Context, database, schema string) ([]Routine, error) {
	database, schema, err := se.fill(ctx, database, schema)
	if err != nil {
		return nil, err
	}
	return cached(se, key("routines", database, schema), func() ([]Routine, error) {
		db, err := se.pool(database)
		if err != nil {
			return nil, err
		}
		return se.d.routines(ctx, db, database, schema)
	})
}

// Sequences lists the sequences; nil where the server has none.
func (se *Session) Sequences(ctx context.Context, database, schema string) ([]string, error) {
	database, schema, err := se.fill(ctx, database, schema)
	if err != nil {
		return nil, err
	}
	return cached(se, key("sequences", database, schema), func() ([]string, error) {
		db, err := se.pool(database)
		if err != nil {
			return nil, err
		}
		return se.d.sequences(ctx, db, database, schema)
	})
}
