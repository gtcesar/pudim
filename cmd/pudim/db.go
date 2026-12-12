package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/gtcesar/pudim/internal/database"
	"github.com/gtcesar/pudim/internal/workspace"
)

// dbConnection is a connection as the command line prints it: what the
// file has, where it is kept, and whether a password is kept for it.
// Never the password.
type dbConnection struct {
	database.Connection
	Scope       string `json:"scope"`
	Address     string `json:"address"`
	HasPassword bool   `json:"hasPassword"`
}

// runDB handles "pudim db ...". ok is false when the arguments match no
// command, and the caller prints the usage.
func runDB(ctx context.Context, args []string) (code int, ok bool) {
	root, err := workspace.FindRoot(".")
	if err != nil {
		root = ""
	}
	store := database.Open(root, database.DefaultSecrets())
	done := func(err error) (int, bool) {
		if err != nil {
			return fail(err), true
		}
		return 0, true
	}
	describe := func(c database.Connection) dbConnection {
		pw, _ := store.Secret(&c, database.SecretPassword)
		return dbConnection{Connection: c, Scope: c.Scope, Address: c.Address(), HasPassword: pw != ""}
	}
	// flags reads "-d database" and "-s schema" after the fixed arguments.
	flags := func(rest []string) (db, schema string, ok bool) {
		for i := 0; i < len(rest); i++ {
			switch {
			case rest[i] == "-d" && i+1 < len(rest):
				i++
				db = rest[i]
			case rest[i] == "-s" && i+1 < len(rest):
				i++
				schema = rest[i]
			default:
				return "", "", false
			}
		}
		return db, schema, true
	}
	// with opens a connection for one question.
	with := func(id string, ask func(*database.Session) (any, error)) (int, bool) {
		se, err := store.Connect(ctx, id)
		if err != nil {
			return fail(err), true
		}
		defer se.Close()
		v, err := ask(se)
		if err != nil {
			return fail(err), true
		}
		return printJSON(v), true
	}

	switch {
	case len(args) == 1 && args[0] == "list":
		list, err := store.List()
		if err != nil {
			return fail(err), true
		}
		out := make([]dbConnection, 0, len(list))
		for _, c := range list {
			out = append(out, describe(c))
		}
		return printJSON(out), true

	case len(args) >= 2 && args[0] == "add":
		c, password, err := dbFromFlags(args[1], args[2:])
		if err != nil {
			return fail(err), true
		}
		if c.Scope == database.ScopeProject && root == "" {
			return fail(errors.New("there is no Go project here; add --global to keep the connection with your own")), true
		}
		if err := store.Save(c); err != nil {
			return fail(err), true
		}
		if password != "" {
			if err := store.SetSecret(&c, database.SecretPassword, password); err != nil {
				return fail(err), true
			}
			warnSecrets(store)
		}
		return printJSON(describe(c)), true

	case (len(args) == 2 || len(args) == 3 && args[2] == "--ssh") && args[0] == "password":
		c, err := store.Get(args[1])
		if err != nil {
			return fail(err), true
		}
		kind := database.SecretPassword
		if len(args) == 3 {
			kind = database.SecretSSH
		}
		value, err := readSecret()
		if err != nil {
			return fail(err), true
		}
		if err := store.SetSecret(c, kind, value); err != nil {
			return fail(err), true
		}
		if value == "" {
			fmt.Fprintln(os.Stderr, "forgotten")
		} else {
			warnSecrets(store)
		}
		return 0, true

	case len(args) == 2 && args[0] == "remove":
		return done(store.Delete(args[1]))

	case len(args) == 3 && args[0] == "copy":
		return done(store.Duplicate(args[1], args[2]))

	case len(args) == 2 && args[0] == "test":
		return with(args[1], func(se *database.Session) (any, error) {
			version, err := se.Version(ctx)
			if err != nil {
				return nil, err
			}
			db, schema, err := se.Current(ctx)
			if err != nil {
				return nil, err
			}
			enforced, how := se.ReadOnly()
			return struct {
				OK       bool   `json:"ok"`
				Version  string `json:"version"`
				Database string `json:"database,omitempty"`
				Schema   string `json:"schema,omitempty"`
				ReadOnly bool   `json:"readOnly"`
				// ReadOnlyBy is how the server refuses changes; empty
				// for a read-only connection means it does not.
				ReadOnlyBy string `json:"readOnlyBy,omitempty"`
			}{true, version, db, schema, se.Conn.ReadOnly && enforced, how}, nil
		})

	case (len(args) == 1 || len(args) == 2 && args[1] == "--save") && args[0] == "import-env":
		if root == "" {
			return fail(errors.New("there is no Go project here to read a .env from")), true
		}
		proposals, err := database.FromEnvFile(filepath.Join(root, ".env"))
		if err != nil {
			return fail(err), true
		}
		type proposal struct {
			database.Proposal
			HasPassword bool `json:"hasPassword"`
			Saved       bool `json:"saved"`
		}
		out := make([]proposal, 0, len(proposals))
		for _, p := range proposals {
			item := proposal{Proposal: p, HasPassword: p.Password != ""}
			if len(args) == 2 {
				if err := store.Save(p.Connection); err != nil {
					return fail(err), true
				}
				if err := store.SetSecret(&p.Connection, database.SecretPassword, p.Password); err != nil {
					return fail(err), true
				}
				item.Saved = true
			}
			out = append(out, item)
		}
		if len(args) == 2 && len(out) > 0 {
			warnSecrets(store)
		}
		return printJSON(out), true

	case len(args) == 2 && args[0] == "databases":
		return with(args[1], func(se *database.Session) (any, error) { return se.Databases(ctx) })

	case len(args) >= 2 && (args[0] == "schemas" || args[0] == "tables" || args[0] == "routines" || args[0] == "sequences"):
		db, schema, ok := flags(args[2:])
		if !ok {
			return 0, false
		}
		return with(args[1], func(se *database.Session) (any, error) {
			switch args[0] {
			case "schemas":
				return se.Schemas(ctx, db)
			case "routines":
				return se.Routines(ctx, db, schema)
			case "sequences":
				return se.Sequences(ctx, db, schema)
			}
			return se.Objects(ctx, db, schema)
		})

	case len(args) >= 3 && (args[0] == "describe" || args[0] == "ddl" || args[0] == "rows" || args[0] == "count" || args[0] == "apply"):
		// What only some of these take is read here; what is left is -d
		// and -s, as everywhere.
		q := database.Query{Limit: 50}
		var yes, production bool
		var rest []string
		rows, filtered := args[0] == "rows", args[0] == "rows" || args[0] == "count"
		for i := 3; i < len(args); i++ {
			switch a := args[i]; {
			case rows && (a == "--limit" || a == "--offset") && i+1 < len(args):
				n, err := strconv.Atoi(args[i+1])
				if err != nil || n < 0 {
					return fail(fmt.Errorf("%s wants a number, not %q", a, args[i+1])), true
				}
				if a == "--limit" {
					q.Limit = n
				} else {
					q.Offset = n
				}
				i++
			case rows && a == "--order" && i+1 < len(args):
				o := database.Order{Column: args[i+1]}
				if name, ok := strings.CutSuffix(o.Column, ":desc"); ok {
					o.Column, o.Desc = name, true
				}
				q.Order = append(q.Order, o)
				i++
			case filtered && a == "--where" && i+2 < len(args):
				f := database.Filter{Column: args[i+1], Op: args[i+2]}
				i += 2
				if database.NeedsValue(f.Op) {
					if i+1 >= len(args) {
						return fail(fmt.Errorf("--where %s %s wants a value", f.Column, f.Op)), true
					}
					i++
					f.Value = args[i]
				}
				q.Filters = append(q.Filters, f)
			case args[0] == "apply" && a == "--yes":
				yes = true
			case args[0] == "apply" && a == "--production":
				production = true
			default:
				rest = append(rest, a)
			}
		}
		db, schema, ok := flags(rest)
		if !ok {
			return 0, false
		}
		q.Ref = database.Ref{Database: db, Schema: schema, Name: args[2]}
		var changes []database.Change
		if args[0] == "apply" {
			if err := json.NewDecoder(os.Stdin).Decode(&changes); err != nil {
				return fail(fmt.Errorf("the changes are a JSON list on standard input: %w", err)), true
			}
		}
		return with(args[1], func(se *database.Session) (any, error) {
			switch args[0] {
			case "ddl":
				text, err := se.DDL(ctx, q.Ref)
				return map[string]string{"sql": text}, err
			case "rows":
				return se.Select(ctx, q)
			case "count":
				n, err := se.Count(ctx, q.Ref, q.Filters)
				return map[string]int64{"rows": n}, err
			case "apply":
				// Without --yes this only says what would run. A
				// connection to production wants to be told twice.
				sql, err := se.Preview(ctx, q.Ref, changes)
				if err != nil {
					return nil, err
				}
				out := map[string]any{"sql": sql, "applied": false}
				if !yes {
					out["note"] = "nothing was changed: --yes applies this"
					return out, nil
				}
				if se.Conn.Environment == database.Production && !production {
					return nil, errors.New("this connection is production: add --production to change it")
				}
				done, err := se.Apply(ctx, q.Ref, changes)
				if err != nil {
					return nil, err
				}
				out["applied"], out["done"] = true, done
				return out, nil
			}
			return se.Table(ctx, q.Ref)
		})
	}
	switch {
	case len(args) >= 2 && args[0] == "export":
		// Rows go to standard output, or to the file -o names; how many
		// there were goes to standard error, so that the rows can be
		// piped.
		q := database.Query{}
		var stmt, format, file, name string
		var rest []string
		for i := 2; i < len(args); i++ {
			switch a := args[i]; {
			case a == "-e" && i+1 < len(args):
				i++
				stmt = args[i]
			case a == "--format" && i+1 < len(args):
				i++
				format = args[i]
			case a == "-o" && i+1 < len(args):
				i++
				file = args[i]
			case a == "--name" && i+1 < len(args):
				i++
				name = args[i]
			case (a == "--limit" || a == "--offset") && i+1 < len(args):
				n, err := strconv.Atoi(args[i+1])
				if err != nil || n < 0 {
					return fail(fmt.Errorf("%s wants a number, not %q", a, args[i+1])), true
				}
				if a == "--limit" {
					q.Limit = n
				} else {
					q.Offset = n
				}
				i++
			case a == "--order" && i+1 < len(args):
				o := database.Order{Column: args[i+1]}
				if col, ok := strings.CutSuffix(o.Column, ":desc"); ok {
					o.Column, o.Desc = col, true
				}
				q.Order = append(q.Order, o)
				i++
			case a == "--where" && i+2 < len(args):
				f := database.Filter{Column: args[i+1], Op: args[i+2]}
				i += 2
				if database.NeedsValue(f.Op) {
					if i+1 >= len(args) {
						return fail(fmt.Errorf("--where %s %s wants a value", f.Column, f.Op)), true
					}
					i++
					f.Value = args[i]
				}
				q.Filters = append(q.Filters, f)
			case (a == "-d" || a == "-s") && i+1 < len(args):
				rest = append(rest, a, args[i+1])
				i++
			case !strings.HasPrefix(a, "-") && q.Ref.Name == "":
				q.Ref.Name = a
			default:
				rest = append(rest, a)
			}
		}
		db, schema, ok := flags(rest)
		if !ok || (q.Ref.Name == "") == (stmt == "") {
			return 0, false // a table or -e, and not both
		}
		q.Ref.Database, q.Ref.Schema = db, schema
		if format == "" {
			if format = database.FormatOf(file); format == "" {
				format = database.FormatCSV
			}
		}
		se, err := store.Connect(ctx, args[1])
		if err != nil {
			return fail(err), true
		}
		defer se.Close()
		var n int64
		export := func(out io.Writer) error {
			var err error
			if stmt != "" {
				n, err = se.ExportQuery(ctx, out, db, stmt, format, name)
			} else {
				n, err = se.Export(ctx, out, q, format)
			}
			return err
		}
		if file == "" {
			err = export(os.Stdout)
		} else {
			// Written beside and renamed: an export that fails leaves a
			// file that was already there as it was.
			err = workspace.WriteThrough(file, export)
		}
		if err != nil {
			return fail(err), true
		}
		fmt.Fprintf(os.Stderr, "%d rows written as %s\n", n, format)
		return 0, true

	case len(args) >= 4 && args[0] == "import":
		// Without --yes the file is read and checked against the table
		// and nothing is written.
		var format string
		var yes, production bool
		var rest []string
		for i := 4; i < len(args); i++ {
			switch a := args[i]; {
			case a == "--format" && i+1 < len(args):
				i++
				format = args[i]
			case a == "--yes":
				yes = true
			case a == "--production":
				production = true
			default:
				rest = append(rest, a)
			}
		}
		db, schema, ok := flags(rest)
		if !ok {
			return 0, false
		}
		if format == "" {
			if format = database.FormatOf(args[3]); format == "" {
				return fail(errors.New("say what the file is with --format: " + strings.Join(database.ImportFormats, ", "))), true
			}
		}
		in := io.Reader(os.Stdin)
		if args[3] != "-" {
			f, err := os.Open(args[3])
			if err != nil {
				return fail(err), true
			}
			defer f.Close()
			in = f
		}
		return with(args[1], func(se *database.Session) (any, error) {
			if yes && se.Conn.Environment == database.Production && !production {
				return nil, errors.New("this connection is production: add --production to change it")
			}
			done, err := se.Import(ctx, in, database.Ref{Database: db, Schema: schema, Name: args[2]}, format, !yes)
			if err != nil {
				return nil, err
			}
			out := map[string]any{"rows": done.Rows, "columns": done.Columns, "imported": yes}
			if !yes {
				out["note"] = "nothing was written: the file was read and fits the table; --yes imports it"
			}
			return out, nil
		})

	case len(args) >= 2 && args[0] == "gen":
		// Go structs for the tables named, or for every table and view
		// of the schema.
		var opts database.GoOptions
		var file string
		var tables, rest []string
		for i := 2; i < len(args); i++ {
			switch a := args[i]; {
			case a == "--package" && i+1 < len(args):
				i++
				opts.Package = args[i]
			case a == "--tags" && i+1 < len(args):
				i++
				opts.Tags = []string{}
				if args[i] != "" && args[i] != "none" {
					opts.Tags = strings.Split(args[i], ",")
				}
			case a == "-o" && i+1 < len(args):
				i++
				file = args[i]
			case (a == "-d" || a == "-s") && i+1 < len(args):
				rest = append(rest, a, args[i+1])
				i++
			case !strings.HasPrefix(a, "-"):
				tables = append(tables, a)
			default:
				rest = append(rest, a)
			}
		}
		db, schema, ok := flags(rest)
		if !ok {
			return 0, false
		}
		se, err := store.Connect(ctx, args[1])
		if err != nil {
			return fail(err), true
		}
		defer se.Close()
		if len(tables) == 0 {
			objects, err := se.Objects(ctx, db, schema)
			if err != nil {
				return fail(err), true
			}
			for _, o := range objects {
				tables = append(tables, o.Name)
			}
		}
		var read []*database.Table
		for _, name := range tables {
			t, err := se.Table(ctx, database.Ref{Database: db, Schema: schema, Name: name})
			if err != nil {
				return fail(err), true
			}
			read = append(read, t)
		}
		code, err := database.GoStructs(se.Conn.Driver, read, opts)
		if err != nil {
			return fail(err), true
		}
		if file == "" {
			fmt.Print(code)
			return 0, true
		}
		if err := os.WriteFile(file, []byte(code), 0o644); err != nil {
			return fail(err), true
		}
		return printJSON(map[string]any{"file": file, "structs": len(read)}), true

	case len(args) >= 2 && args[0] == "history":
		c, err := store.Get(args[1])
		if err != nil {
			return fail(err), true
		}
		if len(args) == 3 && args[2] == "--clear" {
			if err := store.ForgetHistory(c); err != nil {
				return fail(err), true
			}
			return printJSON(map[string]bool{"cleared": true}), true
		}
		if len(args) != 2 {
			return 0, false
		}
		list := store.History(c)
		if list == nil {
			list = []database.HistoryEntry{}
		}
		return printJSON(list), true

	case len(args) >= 2 && args[0] == "query":
		// The SQL comes from -e or from standard input, and may be
		// several statements; they run in order on one connection and
		// stop at the first that fails.
		var script string
		var given, yes, production bool
		max := 200
		var rest []string
		for i := 2; i < len(args); i++ {
			switch a := args[i]; {
			case a == "-e" && i+1 < len(args):
				script, given = args[i+1], true
				i++
			case a == "--max" && i+1 < len(args):
				n, err := strconv.Atoi(args[i+1])
				if err != nil || n < 1 {
					return fail(fmt.Errorf("--max wants a number, not %q", args[i+1])), true
				}
				max = n
				i++
			case a == "--yes":
				yes = true
			case a == "--production":
				production = true
			default:
				rest = append(rest, a)
			}
		}
		db, _, ok := flags(rest)
		if !ok {
			return 0, false
		}
		if !given {
			data, err := io.ReadAll(os.Stdin)
			if err != nil {
				return fail(err), true
			}
			script = string(data)
		}
		return with(args[1], func(se *database.Session) (any, error) {
			stmts := database.Split(script, se.Conn.Driver)
			if len(stmts) == 0 {
				return nil, errors.New("there is no statement to run: give one with -e or on standard input")
			}
			// Asked before anything runs, so that a script is not left
			// half done for want of a flag. These are courtesies; what
			// may run is the server's to say.
			for _, st := range stmts {
				if why := database.Risky(st.Text, se.Conn.Driver); why != "" && !yes {
					return nil, fmt.Errorf("%q: %s; add --yes to run it", firstLine(st.Text), why)
				}
				if se.Conn.Environment == database.Production && database.Changes(st.Text, se.Conn.Driver) && !production {
					return nil, fmt.Errorf("%q changes something and this connection is production: add --production", firstLine(st.Text))
				}
			}
			console, err := se.Console(ctx, db)
			if err != nil {
				return nil, err
			}
			defer console.Close()
			type answer struct {
				*database.Result
				Error string `json:"error,omitempty"`
			}
			var out []answer
			var failed error
			for _, st := range stmts {
				res, err := console.Run(ctx, st.Text, max)
				entry := database.HistoryEntry{SQL: st.Text}
				if err != nil {
					entry.Error = err.Error()
					out = append(out, answer{Result: &database.Result{SQL: st.Text, Affected: -1}, Error: err.Error()})
					failed = err
				} else {
					entry.ElapsedMS = res.ElapsedMS
					out = append(out, answer{Result: res})
				}
				store.Remember(&se.Conn, entry)
				if failed != nil {
					break
				}
			}
			if failed != nil {
				// What ran is printed; the exit status says it stopped.
				printJSON(out)
				return nil, fmt.Errorf("statement %d of %d failed: %w", len(out), len(stmts), failed)
			}
			return out, nil
		})
	}
	return 0, false
}

// firstLine is the beginning of a statement, for a message.
func firstLine(stmt string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(stmt), "\n")
	if len(line) > 60 {
		line = line[:60] + "…"
	}
	return line
}

// warnSecrets says so when a password just given will not be there the
// next time.
func warnSecrets(store *database.Store) {
	if !store.SecretsLast() {
		fmt.Fprintln(os.Stderr, "note: this machine has no credential store that answers; the password is not kept, and is asked for again")
	}
}

// readSecret reads a secret from the standard input: one line. It is not
// an argument because arguments are seen by every process of the user
// and kept in the shell's history.
func readSecret() (string, error) {
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && line == "" {
		return "", nil // nothing piped in: the secret is forgotten
	}
	return strings.TrimRight(line, "\r\n"), nil
}

// dbFromFlags reads the settings of "db add".
func dbFromFlags(id string, args []string) (c database.Connection, password string, err error) {
	c = database.Connection{ID: id, Scope: database.ScopeProject}
	tls, ssh := database.TLS{}, database.SSH{}
	number := func(s, what string) int {
		n, convErr := strconv.Atoi(s)
		if convErr != nil && err == nil {
			err = fmt.Errorf("%s is a number, not %q", what, s)
		}
		return n
	}
	for i := 0; i < len(args); i++ {
		flag := args[i]
		switch flag {
		case "--read-only":
			c.ReadOnly = true
			continue
		case "--global":
			c.Scope = database.ScopeGlobal
			continue
		case "--password-stdin":
			if password, err = readSecret(); err != nil {
				return c, "", err
			}
			continue
		}
		if i+1 >= len(args) {
			return c, "", fmt.Errorf("%s is not an option of db add, or lacks its value", flag)
		}
		i++
		v := args[i]
		switch flag {
		case "--driver":
			c.Driver = v
		case "--name":
			c.Name = v
		case "--host":
			c.Host = v
		case "--port":
			c.Port = number(v, "the port")
		case "--user":
			c.User = v
		case "--database":
			c.Database = v
		case "--file":
			c.File = v
		case "--env":
			c.Environment = v
		case "--timeout":
			c.TimeoutSeconds = number(v, "the timeout")
		case "--tls":
			tls.Mode = v
		case "--tls-ca":
			tls.CAFile = v
		case "--tls-cert":
			tls.CertFile = v
		case "--tls-key":
			tls.KeyFile = v
		case "--tls-name":
			tls.ServerName = v
		case "--ssh":
			// user@host[:port]
			user, host, found := strings.Cut(v, "@")
			if !found {
				return c, "", fmt.Errorf("--ssh is user@host or user@host:port, not %q", v)
			}
			ssh.User, ssh.Host = user, host
			if h, p, cut := strings.Cut(host, ":"); cut {
				ssh.Host, ssh.Port = h, number(p, "the SSH port")
			}
		case "--ssh-key":
			ssh.KeyFile = v
		default:
			return c, "", fmt.Errorf("%s is not an option of db add", flag)
		}
	}
	if err != nil {
		return c, "", err
	}
	if tls != (database.TLS{}) {
		c.TLS = &tls
	}
	if ssh != (database.SSH{}) {
		c.SSH = &ssh
	}
	return c, password, nil
}
