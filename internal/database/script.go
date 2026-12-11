package database

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// What is here reads SQL only as far as an editor needs: where one
// statement ends and the next begins, and what a statement's first word
// is. It is not a parser and nothing here is a safeguard: whether a
// statement may run is the server's to say (a read-only session, the
// login's rights), never a guess made from its text.

// Statement is one statement of a script.
type Statement struct {
	Text string `json:"text"`
	// Start and End are where it is in the script, in bytes, without the
	// terminator.
	Start int `json:"start"`
	End   int `json:"end"`
}

type tokenKind int

const (
	tokWord    tokenKind = iota // a keyword or a plain name
	tokString                   // '...' or $tag$...$tag$
	tokQuoted                   // "name", `name`, [name]
	tokComment                  // -- ..., # ..., /* ... */
	tokSpace
	tokPunct // one character of anything else
)

func mysqlLike(driver string) bool { return driver == MySQL || driver == MariaDB }

func wordStart(r rune) bool { return r == '_' || unicode.IsLetter(r) }
func wordPart(r rune) bool  { return r == '_' || r == '$' || unicode.IsLetter(r) || unicode.IsDigit(r) }

// scan calls fn for every token of src, in order, until fn answers
// false. What a string or a name is quoted with depends on the server.
func scan(src, driver string, fn func(kind tokenKind, start, end int) bool) {
	n := len(src)
	// closing finds the end of something quoted with q, where the quote
	// doubled (and, with escapes, after a backslash) stands for itself.
	closing := func(i int, q byte, escapes bool) int {
		for i < n {
			switch {
			case escapes && src[i] == '\\' && i+1 < n:
				i += 2
			case src[i] == q && i+1 < n && src[i+1] == q:
				i += 2
			case src[i] == q:
				return i + 1
			default:
				i++
			}
		}
		return n
	}
	for i := 0; i < n; {
		start := i
		c := src[i]
		kind := tokPunct
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			for i < n && (src[i] == ' ' || src[i] == '\t' || src[i] == '\n' || src[i] == '\r') {
				i++
			}
			kind = tokSpace
		case c == '-' && i+1 < n && src[i+1] == '-', c == '#' && mysqlLike(driver):
			for i < n && src[i] != '\n' {
				i++
			}
			kind = tokComment
		case c == '/' && i+1 < n && src[i+1] == '*':
			// PostgreSQL's comments nest.
			depth := 1
			i += 2
			for i < n && depth > 0 {
				switch {
				case src[i] == '*' && i+1 < n && src[i+1] == '/':
					depth--
					i += 2
				case driver == Postgres && src[i] == '/' && i+1 < n && src[i+1] == '*':
					depth++
					i += 2
				default:
					i++
				}
			}
			kind = tokComment
		case c == '\'':
			i = closing(i+1, '\'', mysqlLike(driver))
			kind = tokString
		case c == '"':
			i = closing(i+1, '"', false)
			kind = tokQuoted
			if mysqlLike(driver) {
				// A string there, unless the server was told otherwise.
				kind = tokString
			}
		case c == '`' && (mysqlLike(driver) || driver == SQLite):
			i = closing(i+1, '`', false)
			kind = tokQuoted
		case c == '[' && (driver == SQLServer || driver == SQLite):
			for i < n && src[i] != ']' {
				i++
			}
			if i < n {
				i++
			}
			kind = tokQuoted
		case c == '$' && driver == Postgres:
			// $tag$ ... $tag$: a string that ends where its tag returns.
			j := i + 1
			for j < n && (src[j] == '_' || src[j] >= 'a' && src[j] <= 'z' || src[j] >= 'A' && src[j] <= 'Z' || src[j] >= '0' && src[j] <= '9' && j > i+1) {
				j++
			}
			if j < n && src[j] == '$' {
				tag := src[i : j+1]
				if end := strings.Index(src[j+1:], tag); end >= 0 {
					i = j + 1 + end + len(tag)
				} else {
					i = n
				}
				kind = tokString
			} else {
				i++
			}
		default:
			r, size := utf8.DecodeRuneInString(src[i:])
			if wordStart(r) {
				for i < n {
					r, size = utf8.DecodeRuneInString(src[i:])
					if !wordPart(r) {
						break
					}
					i += size
				}
				kind = tokWord
			} else {
				i += size
			}
		}
		if !fn(kind, start, i) {
			return
		}
	}
}

// words lists a statement's words outside strings, names and comments,
// in capitals.
func words(stmt, driver string) []string {
	var out []string
	scan(stmt, driver, func(kind tokenKind, start, end int) bool {
		if kind == tokWord {
			out = append(out, strings.ToUpper(stmt[start:end]))
		}
		return true
	})
	return out
}

// Split cuts a script into its statements at the semicolons that end
// them: not those inside a string, a name, a comment or, for the
// statements that have one, a BEGIN ... END body. On SQL Server a line
// that says GO ends a batch; for MySQL a line that says DELIMITER
// changes what ends a statement, as its own client reads it. Statements
// with nothing but space and comments are left out.
func Split(script, driver string) []Statement {
	var out []Statement
	delimiter := ";"
	begin := 0 // where the current statement starts
	body := false
	depth := 0
	var seen []string // the statement's words so far
	emit := func(end int) {
		text := script[begin:end]
		lead := len(text) - len(strings.TrimLeftFunc(text, unicode.IsSpace))
		trimmed := strings.TrimSpace(text)
		if len(words(trimmed, driver)) > 0 {
			out = append(out, Statement{Text: trimmed, Start: begin + lead, End: begin + lead + len(trimmed)})
		}
		seen, body, depth = seen[:0], false, 0
	}
	lineStart := func(i int) bool {
		return strings.TrimSpace(script[strings.LastIndexByte(script[:i], '\n')+1:i]) == ""
	}
	lineEnd := func(i int) int {
		if j := strings.IndexByte(script[i:], '\n'); j >= 0 {
			return i + j
		}
		return len(script)
	}
	skip := 0
	scan(script, driver, func(kind tokenKind, start, end int) bool {
		if start < skip {
			return true
		}
		switch kind {
		case tokWord:
			w := strings.ToUpper(script[start:end])
			switch {
			case mysqlLike(driver) && w == "DELIMITER" && len(seen) == 0 && lineStart(start):
				// The rest of the line is the new terminator.
				stop := lineEnd(end)
				if d := strings.TrimSpace(script[end:stop]); d != "" {
					delimiter = d
				}
				skip, begin = stop, stop
				return true
			case driver == SQLServer && w == "GO" && lineStart(start) && strings.TrimSpace(script[end:lineEnd(end)]) == "":
				emit(start)
				skip, begin = end, end
				return true
			}
			// A trigger's or a routine's body has semicolons of its
			// own; it ends at the END that closes its BEGIN.
			if len(seen) < 8 && (w == "TRIGGER" || w == "PROCEDURE" || w == "FUNCTION" || w == "EVENT") && len(seen) > 0 && seen[0] == "CREATE" {
				body = driver != Postgres
			}
			if body {
				prev := ""
				if len(seen) > 0 {
					prev = seen[len(seen)-1]
				}
				switch {
				case w == "BEGIN" || w == "CASE" && prev != "END":
					depth++
				case w == "END":
					depth--
				case prev == "END" && (w == "IF" || w == "LOOP" || w == "WHILE" || w == "REPEAT"):
					// That END closed something that was not counted.
					depth++
				}
			}
			seen = append(seen, w)
		case tokPunct:
			if delimiter == ";" && script[start] == ';' && depth <= 0 {
				emit(start)
				begin = end
			}
		}
		if delimiter != ";" && kind != tokString && kind != tokComment && strings.HasPrefix(script[start:], delimiter) {
			emit(start)
			skip, begin = start+len(delimiter), start+len(delimiter)
		}
		return true
	})
	if begin < len(script) {
		emit(len(script))
	}
	return out
}

// returnsRows guesses whether a statement answers with rows, which is
// how it has to be sent to be read. A wrong guess loses nothing but the
// rows or the count of rows changed.
func returnsRows(stmt, driver string) bool {
	ws := words(stmt, driver)
	if len(ws) == 0 {
		return false
	}
	switch ws[0] {
	case "SELECT", "SHOW", "EXPLAIN", "DESCRIBE", "DESC", "PRAGMA", "VALUES", "TABLE", "WITH", "CALL", "EXEC", "EXECUTE", "FETCH", "ANALYZE", "CHECK", "OPTIMIZE", "REPAIR":
		// WITH ... INSERT without RETURNING answers no rows, and is
		// then read as none.
		return true
	}
	for _, w := range ws {
		if w == "RETURNING" || w == "OUTPUT" && driver == SQLServer {
			return true
		}
	}
	return false
}

// Changes guesses whether a statement changes something. It is for
// asking "are you sure" in the right places and for nothing else: a
// function called from a SELECT can change anything, and only the
// server can refuse it.
func Changes(stmt, driver string) bool {
	ws := words(stmt, driver)
	if len(ws) == 0 {
		return false
	}
	switch ws[0] {
	case "SELECT", "SHOW", "EXPLAIN", "DESCRIBE", "DESC", "VALUES", "TABLE", "USE", "SET", "BEGIN", "START", "COMMIT", "ROLLBACK", "SAVEPOINT", "RELEASE", "FETCH":
		for _, w := range ws[1:] {
			if w == "INTO" && ws[0] == "SELECT" {
				return true
			}
		}
		return false
	case "WITH":
		for _, w := range ws {
			if w == "INSERT" || w == "UPDATE" || w == "DELETE" || w == "MERGE" {
				return true
			}
		}
		return false
	case "PRAGMA":
		return strings.Contains(stmt, "=")
	}
	return true
}

// Risky says, in words, why a statement deserves a second look before
// it runs: it removes a structure, or it changes or deletes rows with
// no condition. "" for the rest. Like Changes, this is a courtesy.
func Risky(stmt, driver string) string {
	ws := words(stmt, driver)
	if len(ws) == 0 {
		return ""
	}
	where := false
	for _, w := range ws {
		where = where || w == "WHERE"
	}
	switch {
	case ws[0] == "DROP":
		return "it drops " + strings.ToLower(strings.Join(ws[1:min(len(ws), 2)], " "))
	case ws[0] == "TRUNCATE":
		return "it empties a table"
	case ws[0] == "ALTER":
		return "it changes a structure"
	case ws[0] == "DELETE" && !where:
		return "it deletes every row: there is no WHERE"
	case ws[0] == "UPDATE" && !where:
		return "it changes every row: there is no WHERE"
	}
	return ""
}
