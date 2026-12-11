package database

import (
	"context"
	"sort"
	"strings"
	"unicode/utf8"
)

// Suggestion is something that could be typed next.
type Suggestion struct {
	// Text is what is written: a name quoted if it has to be.
	Text string `json:"text"`
	// Kind is "column", "table", "view", "schema" or "keyword".
	Kind   string `json:"kind"`
	Detail string `json:"detail,omitempty"`
}

// maxSuggestions is how many come back: a list longer than this is not
// read, it is typed past.
const maxSuggestions = 80

// sqlKeywords is what is offered besides names. Not a grammar: the
// words typed most.
var sqlKeywords = strings.Fields(`SELECT FROM WHERE AND OR NOT NULL IS IN LIKE BETWEEN EXISTS AS ON JOIN LEFT RIGHT INNER OUTER FULL CROSS
	GROUP BY ORDER HAVING LIMIT OFFSET DISTINCT UNION ALL INSERT INTO VALUES UPDATE SET DELETE CREATE TABLE VIEW INDEX ALTER DROP
	TRUNCATE PRIMARY KEY FOREIGN REFERENCES DEFAULT UNIQUE CHECK CONSTRAINT CASE WHEN THEN ELSE END ASC DESC COUNT SUM AVG MIN MAX
	COALESCE CAST BEGIN COMMIT ROLLBACK EXPLAIN WITH RETURNING TRUE FALSE`)

// plainName says a name can be written as it is. Capitals are quoted
// too: some servers fold what is not.
func plainName(name string) bool {
	if name == "" {
		return false
	}
	for i, r := range name {
		if !(r == '_' || r >= 'a' && r <= 'z' || i > 0 && r >= '0' && r <= '9') {
			return false
		}
	}
	for _, k := range sqlKeywords {
		if strings.EqualFold(k, name) {
			return false
		}
	}
	return true
}

func (se *Session) written(name string) string {
	if plainName(name) {
		return name
	}
	return se.d.quote(name)
}

// unquote reads a name as a statement wrote it.
func unquote(name string) string {
	if len(name) >= 2 {
		switch name[0] {
		case '"', '`':
			q := name[:1]
			return strings.ReplaceAll(name[1:len(name)-1], q+q, q)
		case '[':
			return name[1 : len(name)-1]
		}
	}
	return name
}

// named is a table a statement reads or writes, and what it calls it.
type named struct{ schema, table, alias string }

// tablesOf lists the tables a statement names after FROM, JOIN, UPDATE
// and INTO, with their aliases. It reads words, not a grammar: a
// subquery's tables are listed with the rest, which for suggesting
// columns is no loss.
func tablesOf(stmt, driver string) []named {
	type tok struct {
		kind tokenKind
		text string
	}
	var toks []tok
	scan(stmt, driver, func(kind tokenKind, start, end int) bool {
		if kind == tokWord || kind == tokQuoted || kind == tokPunct {
			toks = append(toks, tok{kind, stmt[start:end]})
		}
		return true
	})
	name := func(i int) bool { return i < len(toks) && (toks[i].kind == tokWord || toks[i].kind == tokQuoted) }
	keyword := func(s string) bool {
		for _, k := range sqlKeywords {
			if strings.EqualFold(k, s) {
				return true
			}
		}
		return false
	}
	var out []named
	for i := 0; i < len(toks); i++ {
		if toks[i].kind != tokWord {
			continue
		}
		switch strings.ToUpper(toks[i].text) {
		case "FROM", "JOIN", "UPDATE", "INTO":
		default:
			continue
		}
		// One table, or several apart by commas after FROM.
		for j := i + 1; name(j); {
			if toks[j].kind == tokWord && keyword(toks[j].text) {
				break
			}
			n := named{table: unquote(toks[j].text)}
			j++
			if j+1 < len(toks) && toks[j].text == "." && name(j+1) {
				n.schema, n.table = n.table, unquote(toks[j+1].text)
				j += 2
			}
			if j < len(toks) && strings.EqualFold(toks[j].text, "AS") {
				j++
			}
			if name(j) && !(toks[j].kind == tokWord && keyword(toks[j].text)) {
				n.alias = unquote(toks[j].text)
				j++
			}
			out = append(out, n)
			if j < len(toks) && toks[j].text == "," {
				j++
				continue
			}
			break
		}
	}
	return out
}

// Suggest lists what could continue a script at offset (in bytes), and
// where the word being typed starts: after "name." the columns of the
// table or alias of that name, or the tables of the schema of that
// name; elsewhere the columns of the tables the statement names, the
// tables and views of the schema, and SQL's own words. It reads the
// catalogue, which is kept once read: the first call on a schema asks
// the server, the rest do not.
func (se *Session) Suggest(ctx context.Context, database, schema, script string, offset int) (start int, out []Suggestion) {
	if offset < 0 || offset > len(script) {
		offset = len(script)
	}
	start = offset
	for start > 0 {
		r, size := utf8.DecodeLastRuneInString(script[:start])
		if !wordPart(r) {
			break
		}
		start -= size
	}
	prefix := strings.ToLower(script[start:offset])

	// The name before a dot, plain or quoted.
	qualifier := ""
	if start > 0 && script[start-1] == '.' {
		end := start - 1
		begin := end
		if begin > 0 && strings.ContainsRune("\"`]", rune(script[begin-1])) {
			open := script[begin-1]
			if open == ']' {
				open = '['
			}
			if i := strings.LastIndexByte(script[:begin-1], open); i >= 0 {
				begin = i
			}
		} else {
			for begin > 0 {
				r, size := utf8.DecodeLastRuneInString(script[:begin])
				if !wordPart(r) {
					break
				}
				begin -= size
			}
		}
		qualifier = unquote(script[begin:end])
		if qualifier == "" {
			return start, nil
		}
	}

	// The statement the cursor is in.
	stmt := script
	for _, s := range Split(script, se.Conn.Driver) {
		if offset >= s.Start && offset <= s.End+1 {
			stmt = s.Text
		}
	}
	tables := tablesOf(stmt, se.Conn.Driver)

	seen := map[string]bool{}
	add := func(name, kind, detail string, quote bool) {
		if !strings.HasPrefix(strings.ToLower(name), prefix) || seen[kind+"\x00"+name] || len(out) >= maxSuggestions {
			return
		}
		seen[kind+"\x00"+name] = true
		text := name
		if quote {
			text = se.written(name)
		}
		out = append(out, Suggestion{Text: text, Kind: kind, Detail: detail})
	}
	columns := func(n named) {
		sch := n.schema
		if sch == "" {
			sch = schema
		}
		t, err := se.Table(ctx, Ref{Database: database, Schema: sch, Name: n.table})
		if err != nil {
			return
		}
		for _, c := range t.Columns {
			add(c.Name, "column", c.Type+" · "+n.table, true)
		}
	}
	objects := func(sch string) {
		list, err := se.Objects(ctx, database, sch)
		if err != nil {
			return
		}
		for _, o := range list {
			kind := "table"
			if o.Kind != KindTable {
				kind = "view"
			}
			add(o.Name, kind, o.Comment, true)
		}
	}

	if qualifier != "" {
		for _, n := range tables {
			if strings.EqualFold(n.alias, qualifier) || n.alias == "" && strings.EqualFold(n.table, qualifier) {
				columns(n)
			}
		}
		if len(out) == 0 {
			// Not something the statement names: a table, or a schema.
			columns(named{table: qualifier})
		}
		if len(out) == 0 && se.d.hasSchemas() {
			objects(qualifier)
		}
		return start, out
	}

	for _, n := range tables {
		columns(n)
	}
	objects(schema)
	if se.d.hasSchemas() {
		if list, err := se.Schemas(ctx, database); err == nil {
			for _, s := range list {
				add(s, "schema", "", true)
			}
		}
	}
	if prefix != "" {
		words := append([]string(nil), sqlKeywords...)
		sort.Strings(words)
		for _, k := range words {
			add(k, "keyword", "", false)
		}
	}
	return start, out
}
