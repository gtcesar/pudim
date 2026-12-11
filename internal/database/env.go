package database

import (
	"bufio"
	"net/url"
	"os"
	"strconv"
	"strings"
)

// Proposal is a connection read out of a file of environment variables.
// It is a suggestion: nothing is saved, and the password goes nowhere,
// until the user says so.
type Proposal struct {
	Connection Connection `json:"connection"`
	// Password is what the file had; it is never written as JSON.
	Password string `json:"-"`
	// From names the variables it was read from.
	From string `json:"from"`
}

// FromEnvFile reads the connections a .env file describes, in the
// spellings projects use: DATABASE_URL, the DB_* group, and the
// POSTGRES_* and MYSQL_* groups of the container images. A file with
// none of them gives none.
func FromEnvFile(path string) ([]Proposal, error) {
	vars, err := readEnv(path)
	if err != nil {
		return nil, err
	}
	var out []Proposal
	add := func(c Connection, password, from string) {
		c.ID, c.Scope = "env-"+c.Driver, ScopeProject
		for _, o := range out {
			if o.Connection.Driver == c.Driver && o.Connection.Host == c.Host && o.Connection.Port == c.Port &&
				o.Connection.Database == c.Database && o.Connection.User == c.User && o.Connection.File == c.File {
				return // the same server, said twice
			}
			if o.Connection.ID == c.ID {
				c.ID += "-" + strconv.Itoa(len(out)+1)
			}
		}
		if c.Validate() == nil {
			out = append(out, Proposal{Connection: c, Password: password, From: from})
		}
	}
	first := func(names ...string) string {
		for _, n := range names {
			if v := vars[n]; v != "" {
				return v
			}
		}
		return ""
	}
	port := func(s string) int { n, _ := strconv.Atoi(s); return n }

	for _, name := range []string{"DATABASE_URL", "DB_URL"} {
		if c, password, ok := fromURL(vars[name]); ok {
			add(c, password, name)
		}
	}

	driver := envDriver(first("DB_CONNECTION", "DB_DRIVER"))
	if driver == "" && vars["DB_HOST"] != "" {
		// No name for the kind of server: its port usually says.
		driver = map[int]string{3306: MySQL, 5432: Postgres, 1433: SQLServer}[port(vars["DB_PORT"])]
	}
	switch driver {
	case "":
	case SQLite:
		add(Connection{Driver: SQLite, File: first("DB_DATABASE", "DB_NAME")}, "", "DB_*")
	default:
		host := first("DB_HOST")
		if host == "" {
			host = "127.0.0.1"
		}
		add(Connection{Driver: driver, Host: host, Port: port(vars["DB_PORT"]), User: first("DB_USERNAME", "DB_USER"),
			Database: first("DB_DATABASE", "DB_NAME")}, first("DB_PASSWORD", "DB_PASS"), "DB_*")
	}

	for _, g := range []struct{ prefix, driver, database string }{
		{"POSTGRES_", Postgres, "POSTGRES_DB"}, {"MYSQL_", MySQL, "MYSQL_DATABASE"}, {"MARIADB_", MariaDB, "MARIADB_DATABASE"},
	} {
		user, database := vars[g.prefix+"USER"], vars[g.database]
		if user == "" && database == "" {
			continue
		}
		host := vars[g.prefix+"HOST"]
		if host == "" {
			host = "127.0.0.1"
		}
		add(Connection{Driver: g.driver, Host: host, Port: port(vars[g.prefix+"PORT"]), User: user, Database: database},
			vars[g.prefix+"PASSWORD"], g.prefix+"*")
	}
	return out, nil
}

// envDriver is the kind of server a project's variable names, in the
// several ways frameworks spell it.
func envDriver(name string) string {
	switch strings.ToLower(name) {
	case "mysql":
		return MySQL
	case "mariadb":
		return MariaDB
	case "pgsql", "postgres", "postgresql", "pgx":
		return Postgres
	case "sqlite", "sqlite3":
		return SQLite
	case "sqlsrv", "sqlserver", "mssql":
		return SQLServer
	}
	return ""
}

func fromURL(raw string) (c Connection, password string, ok bool) {
	u, err := url.Parse(raw)
	if raw == "" || err != nil {
		return c, "", false
	}
	c.Driver = envDriver(u.Scheme)
	switch {
	case c.Driver == "" && u.Scheme != "file":
		return c, "", false
	case c.Driver == SQLite || u.Scheme == "file":
		c.Driver = SQLite
		if c.File = u.Opaque; c.File == "" {
			c.File = u.Host + u.Path
		}
		return c, "", c.File != ""
	}
	c.Host, c.User = u.Hostname(), u.User.Username()
	c.Port, _ = strconv.Atoi(u.Port())
	password, _ = u.User.Password()
	c.Database = strings.TrimPrefix(u.Path, "/")
	if c.Driver == SQLServer && c.Database == "" {
		c.Database = u.Query().Get("database")
	}
	switch mode := u.Query().Get("sslmode"); mode {
	case TLSRequire, TLSVerifyCA, TLSVerifyFull:
		c.TLS = &TLS{Mode: mode}
	}
	return c, password, c.Host != ""
}

// readEnv reads KEY=value lines: comments, "export", quotes, and ${NAME}
// for a variable set earlier in the file. It is not a shell.
func readEnv(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	vars := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
		name, value, found := strings.Cut(line, "=")
		name = strings.TrimSpace(name)
		if !found || name == "" || strings.HasPrefix(name, "#") {
			continue
		}
		value = strings.TrimSpace(value)
		literal := false
		switch {
		case len(value) >= 2 && value[0] == '\'' && value[len(value)-1] == '\'':
			value, literal = value[1:len(value)-1], true
		case len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"':
			value = value[1 : len(value)-1]
		default:
			if i := strings.Index(value, " #"); i >= 0 {
				value = strings.TrimSpace(value[:i])
			}
		}
		if !literal {
			value = os.Expand(value, func(n string) string { return vars[n] })
		}
		vars[name] = value
	}
	return vars, sc.Err()
}
