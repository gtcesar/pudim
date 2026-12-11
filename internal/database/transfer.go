package database

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Formats rows are written in and read from.
const (
	FormatCSV   = "csv"
	FormatJSON  = "json"  // one array of objects
	FormatJSONL = "jsonl" // one object a line
	FormatSQL   = "sql"   // INSERT statements; written, not read
)

// ExportFormats and ImportFormats are what Export writes and Import
// reads.
var (
	ExportFormats = []string{FormatCSV, FormatJSON, FormatJSONL, FormatSQL}
	ImportFormats = []string{FormatCSV, FormatJSON, FormatJSONL}
)

// FormatOf guesses a format from a file's name; "" when it says none.
func FormatOf(name string) string {
	name = strings.ToLower(name)
	switch {
	case strings.HasSuffix(name, ".csv"), strings.HasSuffix(name, ".tsv"):
		return FormatCSV
	case strings.HasSuffix(name, ".jsonl"), strings.HasSuffix(name, ".ndjson"):
		return FormatJSONL
	case strings.HasSuffix(name, ".json"):
		return FormatJSON
	case strings.HasSuffix(name, ".sql"):
		return FormatSQL
	}
	return ""
}

// Export writes the rows a query selects, all of them unless it has a
// limit, and answers how many. They go from the server to w one at a
// time: nothing here holds the table. Values are whole, not cut as a
// page's are.
//
// In CSV a missing value is an empty field, which is also how an empty
// text is written; bytes that are not text are 0x and hexadecimal, in
// every format but SQL, which writes them as the server reads them. The
// SQL names the table without its database or schema and leaves out the
// columns the server computes.
func (se *Session) Export(ctx context.Context, w io.Writer, q Query, format string) (int64, error) {
	t, err := se.Table(ctx, q.Ref)
	if err != nil {
		return 0, err
	}
	cond, args, order, err := se.selection(t, q)
	if err != nil {
		return 0, err
	}
	query := "SELECT * FROM " + se.d.qualified(t.Ref) + cond
	switch {
	case q.Limit > 0:
		query += se.d.page(order, q.Limit, max(q.Offset, 0))
	case len(order) > 0:
		query += " ORDER BY " + strings.Join(order, ", ")
	}
	db, err := se.pool(t.Database)
	if err != nil {
		return 0, err
	}
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	skip := map[string]bool{}
	for _, c := range t.Columns {
		skip[c.Name] = c.Generated
	}
	return se.write(rows, w, format, t.Name, skip)
}

// ExportQuery writes what one statement answers, in a database of the
// server ("" for the connection's own). table is the name the SQL
// format gives the rows. The statement runs as it is: whether it may
// is the server's to say.
func (se *Session) ExportQuery(ctx context.Context, w io.Writer, database, stmt, format, table string) (int64, error) {
	db, err := se.pool(database)
	if err != nil {
		return 0, err
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		return 0, err
	}
	defer conn.Close()
	if database != "" && !se.d.perDatabase() && se.Conn.Driver != SQLite {
		if _, err := conn.ExecContext(ctx, "USE "+se.d.quote(database)); err != nil {
			return 0, err
		}
	}
	rows, err := conn.QueryContext(ctx, stmt)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	if table == "" {
		table = "result"
	}
	return se.write(rows, w, format, table, nil)
}

// numericType says a column's values are numbers, by the name the
// driver gives its type. Some drivers hand every value over as text,
// and this is what tells 42 from "42".
func numericType(name string) bool {
	name = strings.ToUpper(name)
	for _, part := range []string{"INT", "DEC", "NUMERIC", "FLOAT", "DOUBLE", "REAL", "SERIAL", "MONEY", "NUMBER"} {
		if strings.Contains(name, part) {
			return !strings.Contains(name, "INTERVAL") && !strings.Contains(name, "POINT")
		}
	}
	return false
}

// exported is a value on its way out: one of null, a number or a
// boolean written as they are, text, or bytes.
type exported struct {
	null   bool
	bare   string // a number or true/false
	isBool bool
	text   string
	bytes  []byte
}

func export(v any, numeric bool) exported {
	text := func(s string) exported {
		if numeric && json.Valid([]byte(s)) && s != "" && s != "null" && s[0] != '"' && s[0] != 't' && s[0] != 'f' {
			return exported{bare: s}
		}
		return exported{text: s}
	}
	switch v := v.(type) {
	case nil:
		return exported{null: true}
	case []byte:
		if !utf8.Valid(v) || bytes.IndexByte(v, 0) >= 0 {
			return exported{bytes: v}
		}
		return text(string(v))
	case string:
		return text(v)
	case int64:
		return exported{bare: strconv.FormatInt(v, 10)}
	case float64:
		s := strconv.FormatFloat(v, 'g', -1, 64)
		if !json.Valid([]byte(s)) { // NaN, Inf
			return exported{text: s}
		}
		return exported{bare: s}
	case bool:
		return exported{bare: strconv.FormatBool(v), isBool: true}
	case time.Time:
		return exported{text: cellTime(v)}
	}
	return exported{text: fmt.Sprint(v)}
}

// cellTime writes a time as a page shows it.
func cellTime(v time.Time) string {
	layout := "2006-01-02 15:04:05.999999999"
	if _, offset := v.Zone(); offset != 0 {
		layout += " -07:00"
	}
	return v.Format(layout)
}

// sqlLiteral writes a value as this server reads it in a statement.
func (se *Session) sqlLiteral(e exported) string {
	driver := se.Conn.Driver
	switch {
	case e.null:
		return "NULL"
	case e.isBool:
		if driver == SQLServer || driver == SQLite {
			if e.bare == "true" {
				return "1"
			}
			return "0"
		}
		return strings.ToUpper(e.bare)
	case e.bare != "":
		return e.bare
	case e.bytes != nil:
		h := hex.EncodeToString(e.bytes)
		switch driver {
		case Postgres:
			return `'\x` + h + `'`
		case SQLServer:
			return "0x" + h
		}
		return "X'" + h + "'"
	}
	s := strings.ReplaceAll(e.text, "'", "''")
	if mysqlLike(driver) {
		// A backslash starts an escape there.
		s = strings.ReplaceAll(s, `\`, `\\`)
	}
	return "'" + s + "'"
}

// write sends rows to w in a format.
func (se *Session) write(rows *sql.Rows, w io.Writer, format, table string, skip map[string]bool) (int64, error) {
	types, err := rows.ColumnTypes()
	if err != nil {
		return 0, err
	}
	names := make([]string, len(types))
	numeric := make([]bool, len(types))
	for i, ct := range types {
		names[i] = ct.Name()
		numeric[i] = numericType(ct.DatabaseTypeName())
	}
	values := make([]any, len(types))
	into := make([]any, len(types))
	for i := range values {
		into[i] = &values[i]
	}
	out := bufio.NewWriterSize(w, 64<<10)
	plain := func(e exported) string {
		switch {
		case e.bytes != nil:
			return "0x" + hex.EncodeToString(e.bytes)
		case e.bare != "":
			return e.bare
		}
		return e.text
	}
	object := func() error {
		out.WriteByte('{')
		for i, v := range values {
			if i > 0 {
				out.WriteByte(',')
			}
			key, _ := json.Marshal(names[i])
			out.Write(key)
			out.WriteByte(':')
			switch e := export(v, numeric[i]); {
			case e.null:
				out.WriteString("null")
			case e.bare != "":
				out.WriteString(e.bare)
			default:
				val, err := json.Marshal(plain(e))
				if err != nil {
					return err
				}
				out.Write(val)
			}
		}
		out.WriteByte('}')
		return nil
	}

	var row func() error
	var end func()
	switch format {
	case FormatCSV:
		cw := csv.NewWriter(out)
		if err := cw.Write(names); err != nil {
			return 0, err
		}
		record := make([]string, len(names))
		row = func() error {
			for i, v := range values {
				record[i] = plain(export(v, numeric[i]))
			}
			return cw.Write(record)
		}
		end = cw.Flush
	case FormatJSON:
		out.WriteString("[")
		first := true
		row = func() error {
			if !first {
				out.WriteByte(',')
			}
			first = false
			out.WriteString("\n  ")
			return object()
		}
		end = func() { out.WriteString("\n]\n") }
	case FormatJSONL:
		row = func() error {
			if err := object(); err != nil {
				return err
			}
			return out.WriteByte('\n')
		}
	case FormatSQL:
		var cols []string
		for _, n := range names {
			if !skip[n] {
				cols = append(cols, se.d.quote(n))
			}
		}
		head := "INSERT INTO " + se.d.quote(table) + " (" + strings.Join(cols, ", ") + ") VALUES ("
		row = func() error {
			out.WriteString(head)
			first := true
			for i, v := range values {
				if skip[names[i]] {
					continue
				}
				if !first {
					out.WriteString(", ")
				}
				first = false
				out.WriteString(se.sqlLiteral(export(v, numeric[i])))
			}
			_, err := out.WriteString(");\n")
			return err
		}
	default:
		return 0, fmt.Errorf("database: rows are written as %s, not %q", strings.Join(ExportFormats, ", "), format)
	}

	var n int64
	for rows.Next() {
		if err := rows.Scan(into...); err != nil {
			return n, err
		}
		if err := row(); err != nil {
			return n, err
		}
		n++
	}
	if err := rows.Err(); err != nil {
		return n, err
	}
	if end != nil {
		end()
	}
	return n, out.Flush()
}

// Imported is what an import did, or would do.
type Imported struct {
	Rows int64 `json:"rows"`
	// Columns are the table's columns the file gives values for.
	Columns []string `json:"columns"`
	// Dry says nothing was written: the file was only read and checked.
	Dry bool `json:"dry,omitempty"`
}

// record is one row read from a file: values by column. A value is nil,
// a string, a bool, or a json.Number kept as its text.
type record map[string]any

// Import adds the rows of a file to a table, all of them or none: they
// are inserted in one transaction, and it is undone at the first row
// the server refuses. With dry nothing is written; the file is read to
// its end and checked against the table.
//
// CSV wants a first line naming the columns, and may be separated by
// commas, semicolons or tabs. An empty field is NULL where the column
// accepts it and an empty text where it does not. JSON is an array of
// objects, JSONL an object a line; an object or an array inside one is
// stored as its JSON text. A name that is not a column of the table, or
// is one the server computes, is refused before anything is written.
// Rows that are already there are not updated: a key that repeats is
// the server's error, and undoes the import.
func (se *Session) Import(ctx context.Context, r io.Reader, ref Ref, format string, dry bool) (*Imported, error) {
	if se.Conn.ReadOnly && !dry {
		return nil, errors.New("database: the connection is read-only")
	}
	t, err := se.Table(ctx, ref)
	if err != nil {
		return nil, err
	}
	if t.Kind != KindTable {
		return nil, fmt.Errorf("database: %s is a %s: rows are added to the tables it reads", t.Ref, t.Kind)
	}
	columns := map[string]Column{}
	for _, c := range t.Columns {
		columns[c.Name] = c
	}
	next, err := reader(r, format)
	if err != nil {
		return nil, err
	}

	done := &Imported{Dry: dry}
	seen := map[string]bool{}
	var tx *sql.Tx
	if !dry {
		db, err := se.pool(t.Database)
		if err != nil {
			return nil, err
		}
		if tx, err = db.BeginTx(ctx, nil); err != nil {
			return nil, err
		}
		defer tx.Rollback()
	}
	// One prepared statement for each set of columns rows come with: a
	// CSV file has one, JSON objects may differ.
	prepared := map[string]*sql.Stmt{}
	defer func() {
		for _, st := range prepared {
			st.Close()
		}
	}()
	table := se.d.qualified(t.Ref)
	for {
		rec, where, err := next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("database: %s: %w; nothing was imported", where, err)
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		names := make([]string, 0, len(rec))
		for name := range rec {
			c, ok := columns[name]
			if !ok {
				return nil, fmt.Errorf("database: %s: %s has no column %q; nothing was imported", where, t.Ref, name)
			}
			if c.Generated {
				return nil, fmt.Errorf("database: %s: %s.%s is computed by the server; nothing was imported", where, t.Ref, name)
			}
			names = append(names, name)
			seen[name] = true
		}
		sort.Strings(names)
		done.Rows++
		if dry {
			continue
		}
		key := strings.Join(names, "\x00")
		st := prepared[key]
		if st == nil {
			query := se.d.insertDefaults(table)
			if len(names) > 0 {
				cols := make([]string, len(names))
				params := make([]string, len(names))
				for i, name := range names {
					cols[i], params[i] = se.d.quote(name), se.d.param(i+1)
				}
				query = "INSERT INTO " + table + " (" + strings.Join(cols, ", ") + ") VALUES (" + strings.Join(params, ", ") + ")"
			}
			if st, err = tx.PrepareContext(ctx, query); err != nil {
				return nil, fmt.Errorf("database: %s: %w; nothing was imported", where, err)
			}
			prepared[key] = st
		}
		args := make([]any, len(names))
		for i, name := range names {
			v := rec[name]
			if s, ok := v.(string); ok && s == "" && format == FormatCSV && columns[name].Nullable {
				v = nil
			}
			args[i] = v
		}
		if _, err := st.ExecContext(ctx, args...); err != nil {
			return nil, fmt.Errorf("database: %s: %w; nothing was imported", where, err)
		}
	}
	for _, c := range t.Columns {
		if seen[c.Name] {
			done.Columns = append(done.Columns, c.Name)
		}
	}
	if !dry {
		if err := tx.Commit(); err != nil {
			return nil, err
		}
	}
	return done, nil
}

// reader answers a function that gives a file's rows one at a time,
// with where each is for a message, and io.EOF after the last.
func reader(r io.Reader, format string) (func() (record, string, error), error) {
	br := bufio.NewReaderSize(r, 64<<10)
	// A byte order mark is not part of the first name.
	if head, _ := br.Peek(3); bytes.Equal(head, []byte{0xEF, 0xBB, 0xBF}) {
		br.Discard(3)
	}
	plain := func(v any) (any, error) {
		switch v := v.(type) {
		case nil, string, bool:
			return v, nil
		case json.Number:
			return v.String(), nil
		}
		text, err := json.Marshal(v)
		return string(text), err
	}
	object := func(dec *json.Decoder) (record, error) {
		var raw map[string]any
		if err := dec.Decode(&raw); err != nil {
			return nil, err
		}
		rec := make(record, len(raw))
		for k, v := range raw {
			p, err := plain(v)
			if err != nil {
				return nil, err
			}
			rec[k] = p
		}
		return rec, nil
	}
	n := 0
	switch format {
	case FormatCSV:
		// The separator is whichever of the usual three the first line
		// has most of.
		first, _ := br.Peek(8 << 10)
		if i := bytes.IndexByte(first, '\n'); i >= 0 {
			first = first[:i]
		}
		comma := ','
		for _, c := range []rune{';', '\t'} {
			if bytes.Count(first, []byte(string(c))) > bytes.Count(first, []byte(string(comma))) {
				comma = c
			}
		}
		cr := csv.NewReader(br)
		cr.Comma = comma
		cr.LazyQuotes = true
		cr.ReuseRecord = true
		header, err := cr.Read()
		if err == io.EOF {
			return nil, errors.New("database: the file is empty: its first line names the columns")
		}
		if err != nil {
			return nil, fmt.Errorf("database: the first line: %w", err)
		}
		names := make([]string, len(header))
		for i, h := range header {
			names[i] = strings.TrimSpace(h)
			if names[i] == "" {
				return nil, fmt.Errorf("database: the first line names the columns, and its field %d is empty", i+1)
			}
		}
		return func() (record, string, error) {
			fields, err := cr.Read()
			line, _ := cr.FieldPos(0)
			where := fmt.Sprintf("line %d", line)
			if err != nil {
				return nil, where, err
			}
			rec := make(record, len(names))
			for i, name := range names {
				rec[name] = fields[i]
			}
			return rec, where, nil
		}, nil
	case FormatJSON:
		dec := json.NewDecoder(br)
		dec.UseNumber()
		if tok, err := dec.Token(); err != nil || tok != json.Delim('[') {
			return nil, errors.New("database: a JSON file to import is an array of objects, one for each row")
		}
		return func() (record, string, error) {
			n++
			where := fmt.Sprintf("row %d", n)
			if !dec.More() {
				return nil, where, io.EOF
			}
			rec, err := object(dec)
			return rec, where, err
		}, nil
	case FormatJSONL:
		dec := json.NewDecoder(br)
		dec.UseNumber()
		return func() (record, string, error) {
			n++
			where := fmt.Sprintf("row %d", n)
			rec, err := object(dec)
			return rec, where, err
		}, nil
	}
	return nil, fmt.Errorf("database: rows are read from %s, not %q", strings.Join(ImportFormats, ", "), format)
}
