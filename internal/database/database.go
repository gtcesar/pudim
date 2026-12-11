// Package database is the IDE's database client: the connections a
// developer keeps, opening them, and reading what a server holds. It has
// no GTK in it; the window, the command line and the MCP server are
// front ends of it.
//
// A connection's settings are a file anybody may read: the project's in
// the project folder, where a team shares them, and the user's own in the
// user's configuration directory. Passwords are in neither. They go to
// the operating system's credential store (see Secrets), and where there
// is none they last as long as the program runs.
//
// Each kind of server has a dialect (dialect.go): how it is opened, how
// names are quoted and how its catalogue is read. Nothing outside the
// dialects knows one server from another.
package database

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// The servers a connection can be to. MariaDB is its own driver name and
// not an alias: the two have drifted apart in what their catalogues
// hold.
const (
	MySQL     = "mysql"
	MariaDB   = "mariadb"
	Postgres  = "postgres"
	SQLite    = "sqlite"
	SQLServer = "sqlserver"
)

// Drivers lists them in the order a front end shows them.
var Drivers = []string{MySQL, MariaDB, Postgres, SQLite, SQLServer}

// What a connection is to its user. A front end colours it, and asks
// before changing anything in Production.
const (
	Development = "development"
	Staging     = "staging"
	Production  = "production"
)

var Environments = []string{Development, Staging, Production}

// Where a connection is kept.
const (
	ScopeProject = "project"
	ScopeGlobal  = "global"
)

// TLS modes, named as PostgreSQL names them because those names say what
// is checked.
const (
	TLSRequire    = "require"     // encrypted; the certificate is not checked
	TLSVerifyCA   = "verify-ca"   // and signed by a known authority
	TLSVerifyFull = "verify-full" // and issued for this host
)

// DefaultTimeout is how long connecting may take when a connection does
// not say.
const DefaultTimeout = 10 * time.Second

// Connection is one saved connection. Nothing in it is a secret.
type Connection struct {
	ID     string `json:"id"`
	Name   string `json:"name,omitempty"`
	Driver string `json:"driver"`

	Host     string `json:"host,omitempty"`
	Port     int    `json:"port,omitempty"`
	User     string `json:"user,omitempty"`
	Database string `json:"database,omitempty"`
	// File is the database of a SQLite connection. A relative path of a
	// project's connection is relative to the project.
	File string `json:"file,omitempty"`

	Environment string `json:"environment,omitempty"`
	// ReadOnly asks the server itself to refuse changes, where it can:
	// see Session.ReadOnlyBy.
	ReadOnly       bool `json:"readOnly,omitempty"`
	TimeoutSeconds int  `json:"timeoutSeconds,omitempty"`

	TLS *TLS `json:"tls,omitempty"`
	SSH *SSH `json:"ssh,omitempty"`

	// Scope is where it was read from; it is not written.
	Scope string `json:"-"`
}

// TLS is how the conversation with the server is encrypted. The files
// are paths, never contents: a key stays where its owner put it.
type TLS struct {
	Mode string `json:"mode"`
	// CAFile holds the authorities to trust instead of the system's.
	CAFile string `json:"caFile,omitempty"`
	// CertFile and KeyFile are the client's own certificate.
	CertFile string `json:"certFile,omitempty"`
	KeyFile  string `json:"keyFile,omitempty"`
	// ServerName is the name the certificate must be for, when it is not
	// the host (always the case through a tunnel to an address).
	ServerName string `json:"serverName,omitempty"`
}

// SSH is a machine to go through to reach the server. Its password, or
// its key's passphrase, is a secret like the database's.
type SSH struct {
	Host string `json:"host"`
	Port int    `json:"port,omitempty"`
	User string `json:"user"`
	// KeyFile is a private key. Without one, and without a password,
	// the keys of the running SSH agent are used.
	KeyFile string `json:"keyFile,omitempty"`
}

// The secrets a connection may have.
const (
	SecretPassword = "password"
	// SecretSSH is the SSH user's password, or the passphrase of KeyFile.
	SecretSSH = "ssh"
)

var idPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,62}$`)

// ErrNotFound is returned for a connection that is not saved.
var ErrNotFound = errors.New("database: no such connection")

// Label is what a front end calls the connection.
func (c *Connection) Label() string {
	if c.Name != "" {
		return c.Name
	}
	return c.ID
}

// Timeout is how long connecting may take.
func (c *Connection) Timeout() time.Duration {
	if c.TimeoutSeconds > 0 {
		return time.Duration(c.TimeoutSeconds) * time.Second
	}
	return DefaultTimeout
}

// Address is where the server is, for showing: never with a user or a
// password in it.
func (c *Connection) Address() string {
	if c.Driver == SQLite {
		return c.File
	}
	d, _ := dialectOf(c.Driver)
	port := c.Port
	if port == 0 && d != nil {
		port = d.defaultPort()
	}
	return fmt.Sprintf("%s:%d", c.Host, port)
}

// Validate says what is wrong with a connection's settings, before
// anything is opened.
func (c *Connection) Validate() error {
	if !idPattern.MatchString(c.ID) {
		return fmt.Errorf("database: %q is not a connection id: use lower-case letters, digits, '.', '_' and '-'", c.ID)
	}
	if _, err := dialectOf(c.Driver); err != nil {
		return err
	}
	if c.Environment != "" && !contains(Environments, c.Environment) {
		return fmt.Errorf("database: the environment is one of %s, not %q", strings.Join(Environments, ", "), c.Environment)
	}
	if c.TimeoutSeconds < 0 || c.Port < 0 || c.Port > 65535 {
		return errors.New("database: the timeout and the port cannot be negative, and a port goes up to 65535")
	}
	if c.Driver == SQLite {
		if c.File == "" {
			return errors.New("database: a SQLite connection needs the file of the database")
		}
		if c.SSH != nil || c.TLS != nil || c.Host != "" {
			return errors.New("database: a SQLite connection is a file on this machine: it has no host, TLS or SSH tunnel")
		}
		return nil
	}
	if c.Host == "" {
		return errors.New("database: the connection needs a host")
	}
	if c.File != "" {
		return errors.New("database: only a SQLite connection has a file")
	}
	if t := c.TLS; t != nil {
		if !contains([]string{TLSRequire, TLSVerifyCA, TLSVerifyFull}, t.Mode) {
			return fmt.Errorf("database: the TLS mode is one of %s, %s, %s, not %q", TLSRequire, TLSVerifyCA, TLSVerifyFull, t.Mode)
		}
		if (t.CertFile == "") != (t.KeyFile == "") {
			return errors.New("database: a client certificate needs both its certificate and its key")
		}
	}
	if s := c.SSH; s != nil && (s.Host == "" || s.User == "") {
		return errors.New("database: an SSH tunnel needs a host and a user")
	}
	return nil
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
