package database

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFromEnvFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), ".env")
	read := func(content string) []Proposal {
		t.Helper()
		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := FromEnvFile(file)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	got := read(`# a Laravel project
APP_NAME=Shop
DB_CONNECTION=pgsql
DB_HOST=db.internal
DB_PORT=5433
DB_DATABASE="shop"
DB_USERNAME=app # the application's user
DB_PASSWORD='p@ss ${not}#word'
`)
	if len(got) != 1 {
		t.Fatalf("%+v", got)
	}
	c := got[0].Connection
	if c.ID != "env-postgres" || c.Driver != Postgres || c.Host != "db.internal" || c.Port != 5433 || c.Database != "shop" || c.User != "app" ||
		got[0].Password != "p@ss ${not}#word" || got[0].From != "DB_*" || c.Scope != ScopeProject {
		t.Errorf("%+v", got[0])
	}

	got = read(`export PGPASS=s3cret
DATABASE_URL="postgres://svc:${PGPASS}@pg.test:6432/app?sslmode=verify-full"
MYSQL_USER=root
MYSQL_PASSWORD=toor
MYSQL_DATABASE=legacy
`)
	if len(got) != 2 {
		t.Fatalf("%+v", got)
	}
	pg, my := got[0], got[1]
	if pg.Connection.Host != "pg.test" || pg.Connection.Port != 6432 || pg.Password != "s3cret" || pg.Connection.TLS == nil || pg.Connection.TLS.Mode != TLSVerifyFull || pg.From != "DATABASE_URL" {
		t.Errorf("%+v", pg)
	}
	if my.Connection.Driver != MySQL || my.Connection.Host != "127.0.0.1" || my.Connection.Database != "legacy" || my.Password != "toor" || my.Connection.ID != "env-mysql" {
		t.Errorf("%+v", my)
	}

	// The same server said twice is one; a port tells the kind of server
	// when nothing else does; SQLite is a file.
	got = read("DATABASE_URL=mysql://u:p@h:3306/d\nDB_HOST=h\nDB_PORT=3306\nDB_NAME=d\nDB_USER=u\nDB_PASS=p\n")
	if len(got) != 1 || got[0].Connection.Driver != MySQL {
		t.Errorf("%+v", got)
	}
	got = read("DB_CONNECTION=sqlite\nDB_DATABASE=storage/app.db\n")
	if len(got) != 1 || got[0].Connection.Driver != SQLite || got[0].Connection.File != "storage/app.db" {
		t.Errorf("%+v", got)
	}
	got = read("DATABASE_URL=sqlite:data/dev.db\n")
	if len(got) != 1 || got[0].Connection.File != "data/dev.db" {
		t.Errorf("%+v", got)
	}
	if got = read("APP_KEY=abc\nREDIS_HOST=r\nDATABASE_URL=redis://r:6379\n"); len(got) != 0 {
		t.Errorf("%+v", got)
	}
	if _, err := FromEnvFile(filepath.Join(t.TempDir(), "none")); err == nil {
		t.Error("a file that is not there gave no error")
	}
}
