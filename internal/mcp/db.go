package mcp

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/gtcesar/pudim/internal/database"
	"github.com/gtcesar/pudim/internal/permissions"
)

// Databases over MCP.
//
// An agent reaches a database only through a connection the user saved,
// by its id. It never sees how the connection is made: no host, no user,
// no password, and no tool takes one.
//
// Reading (the 'database' class, which starts at "ask") goes through a
// session of its own that is read-only on the server, whatever the
// connection says of itself: PostgreSQL and MySQL are given read-only
// transactions and a SQLite file is opened read-only. That, and not a
// look at the SQL, is what keeps db_query from changing anything. Where
// the server cannot be told (SQL Server), db_query is refused.
//
// Changing (the 'database-write' class) starts at "deny": nothing an
// agent does turns it on. When the user has, a connection marked
// read-only is still refused, production is confirmed call by call even
// under "allow", and so is a statement that drops, empties or alters a
// structure or changes rows with no WHERE.
//
// What comes back is bounded: rows, the length of a value, and the size
// of an answer.

const (
	dbRowsDefault = 50
	// dbRowsMax is the most rows one answer carries.
	dbRowsMax = 200
	// dbAnswerMax is how much text of values one answer carries. Rows
	// past it are left out and the answer says so.
	dbAnswerMax = 256 << 10
	// dbObjectsMax bounds a listing of tables.
	dbObjectsMax = 500
	// dbTimeout is how long one call may keep a server busy.
	dbTimeout = 60 * time.Second
)

func (s *Server) registerDBTools(readOnly func(string) *sdk.ToolAnnotations) {
	register(s, &sdk.Tool{
		Name: "db_connections",
		Description: "List the database connections saved for this project and for the user: id, name, kind of server, " +
			"database, environment (development, staging, production) and whether it is marked read-only. Nothing " +
			"about how to connect is available: no host, no user, no password. Connects to nothing.",
		Annotations: readOnly("List database connections"),
	}, permissions.Read, func(struct{}) request {
		return request{Summary: "list the saved database connections"}
	}, s.dbConnections)

	register(s, &sdk.Tool{
		Name: "db_schema",
		Description: "Read the structure of a database through a saved connection. Without 'table': the databases of " +
			"the server, the schemas, and the tables and views of one schema with the server's own estimate of their " +
			"rows. With 'table': its columns, keys, indexes, foreign keys, constraints and triggers. Reads no rows. " +
			"Needs the 'database' permission.",
		Annotations: readOnly("Read a database's structure"),
	}, permissions.Database, func(in dbSchemaInput) request {
		what := "list the tables"
		if in.Table != "" {
			what = "read the structure of the table " + flat(in.Table, 80)
		}
		return request{Summary: what + " through the database connection " + s.dbLabel(in.Connection),
			Params: map[string]any{"connection": in.Connection, "database": in.Database, "schema": in.Schema, "table": in.Table}}
	}, s.dbSchema)

	register(s, &sdk.Tool{
		Name: "db_rows",
		Description: "Read rows of a table or a view through a saved connection, a page at a time: at most 200 rows " +
			"(50 by default), filtered and ordered by the server. A filter is a column, an op (= != < <= > >= contains " +
			"starts ends null notnull) and a value. Values come as text, cut at 2000 characters; 'more' says there " +
			"are rows after these. The session is read-only. A production connection always needs the user's " +
			"confirmation. Needs the 'database' permission.",
		Annotations: readOnly("Read rows of a table"),
	}, permissions.Database, func(in dbRowsInput) request {
		r := request{Summary: fmt.Sprintf("read rows of the table %s through the database connection %s", flat(in.Table, 80), s.dbLabel(in.Connection)),
			Params: map[string]any{"connection": in.Connection, "database": in.Database, "schema": in.Schema, "table": in.Table,
				"filters": len(in.Filters), "limit": in.Limit, "offset": in.Offset}}
		r.Confirm = s.dbProduction(in.Connection)
		return r
	}, s.dbRows)

	register(s, &sdk.Tool{
		Name: "db_query",
		Description: "Run one SQL statement that reads (a SELECT, a SHOW, an EXPLAIN) through a saved connection and " +
			"return what it answers: at most 200 rows (50 by default), values as text cut at 2000 characters. It runs " +
			"in a session the server itself keeps read-only, so a statement that changes anything fails; where the " +
			"server cannot do that (SQL Server) this tool is refused. A production connection always needs the " +
			"user's confirmation. Needs the 'database' permission.",
		Annotations: readOnly("Run a read-only SQL query"),
	}, permissions.Database, func(in dbQueryInput) request {
		r := request{Summary: fmt.Sprintf("run this read-only query through the database connection %s: %s", s.dbLabel(in.Connection), flat(in.SQL, 300)),
			Params: map[string]any{"connection": in.Connection, "database": in.Database, "sql": dbShape(in.SQL), "maxRows": in.MaxRows}}
		r.Confirm = s.dbProduction(in.Connection)
		return r
	}, s.dbQuery)

	register(s, &sdk.Tool{
		Name: "db_go_structs",
		Description: "Write tables as Go structs through a saved connection: one struct a table, field types from the " +
			"column types, a pointer where the column accepts NULL, and the struct tags asked for (json, db, gorm; " +
			"json and db by default). Without 'tables', every table and view of the schema. Returns the code; it " +
			"writes no file and reads no rows. Needs the 'database' permission.",
		Annotations: readOnly("Write tables as Go structs"),
	}, permissions.Database, func(in dbGoInput) request {
		return request{Summary: "write Go structs for tables of the database connection " + s.dbLabel(in.Connection),
			Params: map[string]any{"connection": in.Connection, "database": in.Database, "schema": in.Schema, "tables": len(in.Tables)}}
	}, s.dbGoStructs)

	register(s, &sdk.Tool{
		Name: "db_execute",
		Description: "Run SQL that changes a database through a saved connection: one statement or several, in one " +
			"transaction that is undone if any of them fails (a server that commits by itself around a statement " +
			"that changes a structure, as MySQL does, still does). Refused on a connection marked read-only. A " +
			"production connection, and any statement that drops, empties or alters a structure or changes rows " +
			"with no WHERE, always needs the user's confirmation. Needs the 'database-write' permission, which is " +
			"denied until the user allows it.",
		Annotations: &sdk.ToolAnnotations{Title: "Run SQL that changes a database", DestructiveHint: ptr(true)},
	}, permissions.DatabaseWrite, func(in dbQueryInput) request {
		r := request{Summary: fmt.Sprintf("run this SQL, which may change data, through the database connection %s: %s", s.dbLabel(in.Connection), flat(in.SQL, 400)),
			Params: map[string]any{"connection": in.Connection, "database": in.Database, "sql": dbShape(in.SQL)}}
		r.Confirm = s.dbProduction(in.Connection)
		if r.Confirm == "" {
			driver := ""
			if c, err := s.dbStore().Get(in.Connection); err == nil {
				driver = c.Driver
			}
			for _, st := range database.Split(in.SQL, driver) {
				if why := database.Risky(st.Text, driver); why != "" {
					r.Confirm = why
					break
				}
			}
		}
		return r
	}, s.dbExecute)
}

// dbShape is what the audit log keeps of a statement: its length and
// its first words, not its text, which may carry a customer's data.
func dbShape(sql string) string {
	words := strings.Fields(sql)
	if len(words) > 3 {
		words = words[:3]
	}
	return fmt.Sprintf("%s… (%d characters)", flat(strings.Join(words, " "), 60), len(sql))
}

func (s *Server) dbStore() *database.Store {
	s.dbMu.Lock()
	defer s.dbMu.Unlock()
	if s.db == nil {
		secrets := s.dbSecrets
		if secrets == nil {
			secrets = database.DefaultSecrets()
		}
		s.db = database.Open(s.root, secrets)
	}
	return s.db
}

// dbLabel names a connection in a prompt: what the user called it, and
// its environment. The id comes from the client and is shown quoted.
func (s *Server) dbLabel(id string) string {
	c, err := s.dbStore().Get(id)
	if err != nil {
		return fmt.Sprintf("%q", flat(id, 60))
	}
	label := fmt.Sprintf("%q", flat(c.Label(), 60))
	if c.Environment != "" {
		label += " (" + c.Environment + ")"
	}
	return label
}

// dbProduction says, for a prompt, that a connection is production; ""
// for the others.
func (s *Server) dbProduction(id string) string {
	if c, err := s.dbStore().Get(id); err == nil && c.Environment == database.Production {
		return c.Label() + " is a production database"
	}
	return ""
}

// dbSession is an open connection, opened once and kept. The read-only
// kind is read-only on the server whatever the connection says.
func (s *Server) dbSession(ctx context.Context, id string, readOnly bool) (*database.Session, error) {
	store := s.dbStore()
	key := "rw\x00" + id
	if readOnly {
		key = "ro\x00" + id
	}
	s.dbMu.Lock()
	se := s.dbSessions[key]
	s.dbMu.Unlock()
	if se != nil {
		if se.Ping(ctx) == nil {
			return se, nil
		}
		s.dbMu.Lock()
		delete(s.dbSessions, key)
		s.dbMu.Unlock()
		se.Close()
	}
	var err error
	if readOnly {
		se, err = store.ConnectReadOnly(ctx, id)
	} else {
		se, err = store.Connect(ctx, id)
	}
	if err != nil {
		return nil, err
	}
	s.dbMu.Lock()
	defer s.dbMu.Unlock()
	if other := s.dbSessions[key]; other != nil {
		se.Close()
		return other, nil
	}
	s.dbSessions[key] = se
	return se, nil
}

type dbConnection struct {
	ID          string `json:"id"`
	Name        string `json:"name,omitempty"`
	Driver      string `json:"driver"`
	Database    string `json:"database,omitempty"`
	Environment string `json:"environment,omitempty"`
	ReadOnly    bool   `json:"readOnly"`
}

type dbConnectionsOutput struct {
	Connections []dbConnection `json:"connections"`
}

func (s *Server) dbConnections(context.Context, struct{}) (outcome[*dbConnectionsOutput], error) {
	list, err := s.dbStore().List()
	if err != nil {
		return outcome[*dbConnectionsOutput]{}, err
	}
	out := &dbConnectionsOutput{Connections: []dbConnection{}}
	for _, c := range list {
		out.Connections = append(out.Connections, dbConnection{ID: c.ID, Name: c.Name, Driver: c.Driver,
			Database: c.Database, Environment: c.Environment, ReadOnly: c.ReadOnly})
	}
	return outcome[*dbConnectionsOutput]{Result: out}, nil
}

type dbSchemaInput struct {
	Connection string `json:"connection" jsonschema:"id of a saved connection, from db_connections"`
	Database   string `json:"database,omitempty" jsonschema:"database of the server; defaults to the connection's own"`
	Schema     string `json:"schema,omitempty" jsonschema:"schema, on servers that have them; defaults to the current one"`
	Table      string `json:"table,omitempty" jsonschema:"a table or view to describe; leave out to list what there is"`
}

type dbSchemaOutput struct {
	Databases []string          `json:"databases,omitempty"`
	Schemas   []string          `json:"schemas,omitempty"`
	Objects   []database.Object `json:"objects,omitempty"`
	// Truncated says there were more tables than are listed.
	Truncated bool            `json:"truncated,omitempty"`
	Table     *database.Table `json:"table,omitempty"`
}

func (s *Server) dbSchema(ctx context.Context, in dbSchemaInput) (outcome[*dbSchemaOutput], error) {
	var none outcome[*dbSchemaOutput]
	ctx, cancel := context.WithTimeout(ctx, dbTimeout)
	defer cancel()
	se, err := s.dbSession(ctx, in.Connection, true)
	if err != nil {
		return none, err
	}
	out := &dbSchemaOutput{}
	if in.Table != "" {
		if out.Table, err = se.Table(ctx, database.Ref{Database: in.Database, Schema: in.Schema, Name: in.Table}); err != nil {
			return none, err
		}
		return outcome[*dbSchemaOutput]{Result: out}, nil
	}
	if out.Databases, err = se.Databases(ctx); err != nil {
		return none, err
	}
	if out.Schemas, err = se.Schemas(ctx, in.Database); err != nil {
		return none, err
	}
	if out.Objects, err = se.Objects(ctx, in.Database, in.Schema); err != nil {
		return none, err
	}
	if len(out.Objects) > dbObjectsMax {
		out.Objects, out.Truncated = out.Objects[:dbObjectsMax], true
	}
	return outcome[*dbSchemaOutput]{Result: out}, nil
}

type dbFilter struct {
	Column string `json:"column"`
	Op     string `json:"op" jsonschema:"one of: = != < <= > >= contains starts ends null notnull"`
	Value  string `json:"value,omitempty"`
}

type dbOrder struct {
	Column string `json:"column"`
	Desc   bool   `json:"desc,omitempty"`
}

type dbRowsInput struct {
	Connection string     `json:"connection" jsonschema:"id of a saved connection, from db_connections"`
	Table      string     `json:"table"`
	Database   string     `json:"database,omitempty"`
	Schema     string     `json:"schema,omitempty"`
	Filters    []dbFilter `json:"filters,omitempty" jsonschema:"conditions a row must meet, all of them"`
	Order      []dbOrder  `json:"order,omitempty"`
	Limit      int        `json:"limit,omitempty" jsonschema:"rows to return, at most 200; 50 by default"`
	Offset     int        `json:"offset,omitempty"`
}

type dbRowsOutput struct {
	Columns []database.ResultColumn `json:"columns"`
	Rows    [][]database.Cell       `json:"rows"`
	Offset  int                     `json:"offset"`
	More    bool                    `json:"more"`
	// Note says when rows were left out for the size of the answer.
	Note string `json:"note,omitempty"`
}

// dbLimit is the number of rows a call gets.
func dbLimit(asked int) int {
	if asked < 1 {
		return dbRowsDefault
	}
	return min(asked, dbRowsMax)
}

// dbBounded cuts rows where the text of their values passes what one
// answer carries, and says whether it did.
func dbBounded(rows [][]database.Cell) ([][]database.Cell, bool) {
	size := 0
	for i, row := range rows {
		for _, c := range row {
			size += len(c.Text) + 8
		}
		if size > dbAnswerMax && i > 0 {
			return rows[:i], true
		}
	}
	return rows, false
}

const dbCutNote = "rows were left out to keep the answer small: ask for fewer columns or fewer rows"

func (s *Server) dbRows(ctx context.Context, in dbRowsInput) (outcome[*dbRowsOutput], error) {
	var none outcome[*dbRowsOutput]
	ctx, cancel := context.WithTimeout(ctx, dbTimeout)
	defer cancel()
	se, err := s.dbSession(ctx, in.Connection, true)
	if err != nil {
		return none, err
	}
	q := database.Query{Ref: database.Ref{Database: in.Database, Schema: in.Schema, Name: in.Table}, Limit: dbLimit(in.Limit), Offset: in.Offset}
	for _, f := range in.Filters {
		q.Filters = append(q.Filters, database.Filter{Column: f.Column, Op: f.Op, Value: f.Value})
	}
	for _, o := range in.Order {
		q.Order = append(q.Order, database.Order{Column: o.Column, Desc: o.Desc})
	}
	page, err := se.Select(ctx, q)
	if err != nil {
		return none, err
	}
	out := &dbRowsOutput{Columns: page.Columns, Rows: page.Rows, Offset: page.Offset, More: page.More}
	if out.Rows == nil {
		out.Rows = [][]database.Cell{}
	}
	if rows, cut := dbBounded(out.Rows); cut {
		out.Rows, out.More, out.Note = rows, true, dbCutNote
	}
	return outcome[*dbRowsOutput]{Result: out}, nil
}

type dbQueryInput struct {
	Connection string `json:"connection" jsonschema:"id of a saved connection, from db_connections"`
	SQL        string `json:"sql"`
	Database   string `json:"database,omitempty" jsonschema:"database of the server; defaults to the connection's own"`
	MaxRows    int    `json:"maxRows,omitempty" jsonschema:"rows to return, at most 200; 50 by default"`
}

type dbResult struct {
	SQL       string                  `json:"sql"`
	Columns   []database.ResultColumn `json:"columns,omitempty"`
	Rows      [][]database.Cell       `json:"rows,omitempty"`
	More      bool                    `json:"more,omitempty"`
	Affected  int64                   `json:"affected"`
	ElapsedMS int64                   `json:"elapsedMs"`
	Note      string                  `json:"note,omitempty"`
}

func dbResultOf(r *database.Result) dbResult {
	out := dbResult{SQL: flat(r.SQL, 200), Columns: r.Columns, Rows: r.Rows, More: r.More, Affected: r.Affected, ElapsedMS: r.ElapsedMS}
	if rows, cut := dbBounded(out.Rows); cut {
		out.Rows, out.More, out.Note = rows, true, dbCutNote
	}
	return out
}

func (s *Server) dbQuery(ctx context.Context, in dbQueryInput) (outcome[*dbResult], error) {
	var none outcome[*dbResult]
	ctx, cancel := context.WithTimeout(ctx, dbTimeout)
	defer cancel()
	se, err := s.dbSession(ctx, in.Connection, true)
	if err != nil {
		return none, err
	}
	// Not a guess from the SQL: the server is the one that refuses.
	if enforced, _ := se.ReadOnly(); !enforced {
		return none, fmt.Errorf("a %s server cannot be told to keep a session read-only, so db_query is not available on this connection; db_rows reads its tables", se.Conn.Driver)
	}
	stmts := database.Split(in.SQL, se.Conn.Driver)
	if len(stmts) != 1 {
		return none, fmt.Errorf("db_query runs one statement and this is %d", len(stmts))
	}
	console, err := se.Console(ctx, in.Database)
	if err != nil {
		return none, err
	}
	defer console.Close()
	res, err := console.Run(ctx, stmts[0].Text, dbLimit(in.MaxRows))
	if err != nil {
		return none, err
	}
	out := dbResultOf(res)
	return outcome[*dbResult]{Result: &out}, nil
}

type dbExecuteOutput struct {
	Results []dbResult `json:"results"`
	// Committed says the transaction was kept. When false, nothing the
	// statements did remains, except what the server commits by itself.
	Committed bool   `json:"committed"`
	Error     string `json:"error,omitempty"`
}

func (s *Server) dbExecute(ctx context.Context, in dbQueryInput) (outcome[*dbExecuteOutput], error) {
	var none outcome[*dbExecuteOutput]
	ctx, cancel := context.WithTimeout(ctx, dbTimeout)
	defer cancel()
	c, err := s.dbStore().Get(in.Connection)
	if err != nil {
		return none, err
	}
	if c.ReadOnly {
		return none, errors.New("this connection is marked read-only: only the user can change that")
	}
	stmts := database.Split(in.SQL, c.Driver)
	if len(stmts) == 0 {
		return none, errors.New("there is no statement to run")
	}
	se, err := s.dbSession(ctx, in.Connection, false)
	if err != nil {
		return none, err
	}
	console, err := se.Console(ctx, in.Database)
	if err != nil {
		return none, err
	}
	// Closing undoes a transaction that was not committed.
	defer console.Close()
	if err := console.Begin(ctx); err != nil {
		return none, err
	}
	out := &dbExecuteOutput{Results: []dbResult{}}
	for i, st := range stmts {
		res, err := console.Run(ctx, st.Text, dbRowsDefault)
		if err != nil {
			console.Rollback()
			out.Error = fmt.Sprintf("statement %d of %d: %v; the transaction was undone", i+1, len(stmts), err)
			return outcome[*dbExecuteOutput]{Result: out, Failed: true}, nil
		}
		out.Results = append(out.Results, dbResultOf(res))
	}
	if err := console.Commit(); err != nil {
		return none, err
	}
	out.Committed = true
	// What the read-only session knows of the structure may be old now.
	s.dbMu.Lock()
	for _, other := range s.dbSessions {
		if other.Conn.ID == c.ID {
			other.Refresh()
		}
	}
	s.dbMu.Unlock()
	return outcome[*dbExecuteOutput]{Result: out}, nil
}

type dbGoInput struct {
	Connection string   `json:"connection" jsonschema:"id of a saved connection, from db_connections"`
	Database   string   `json:"database,omitempty"`
	Schema     string   `json:"schema,omitempty"`
	Tables     []string `json:"tables,omitempty" jsonschema:"tables and views to write; all of the schema when left out"`
	Package    string   `json:"package,omitempty" jsonschema:"the package clause; models by default"`
	Tags       []string `json:"tags,omitempty" jsonschema:"struct tags: json, db, gorm; json and db by default"`
}

type dbGoOutput struct {
	Code    string `json:"code"`
	Structs int    `json:"structs"`
}

func (s *Server) dbGoStructs(ctx context.Context, in dbGoInput) (outcome[*dbGoOutput], error) {
	var none outcome[*dbGoOutput]
	ctx, cancel := context.WithTimeout(ctx, dbTimeout)
	defer cancel()
	se, err := s.dbSession(ctx, in.Connection, true)
	if err != nil {
		return none, err
	}
	names := in.Tables
	if len(names) == 0 {
		objects, err := se.Objects(ctx, in.Database, in.Schema)
		if err != nil {
			return none, err
		}
		for _, o := range objects {
			names = append(names, o.Name)
		}
	}
	if len(names) > dbObjectsMax {
		return none, fmt.Errorf("that is %d tables: name at most %d", len(names), dbObjectsMax)
	}
	var tables []*database.Table
	for _, name := range names {
		t, err := se.Table(ctx, database.Ref{Database: in.Database, Schema: in.Schema, Name: name})
		if err != nil {
			return none, err
		}
		tables = append(tables, t)
	}
	var tags []string
	if len(in.Tags) > 0 {
		tags = in.Tags
	}
	code, err := database.GoStructs(se.Conn.Driver, tables, database.GoOptions{Package: in.Package, Tags: tags})
	if err != nil {
		return none, err
	}
	return outcome[*dbGoOutput]{Result: &dbGoOutput{Code: code, Structs: len(tables)}}, nil
}
