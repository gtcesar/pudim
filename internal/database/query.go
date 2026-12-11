package database

import (
	"context"
	"fmt"
	"strings"
)

// Filter keeps the rows whose column answers a comparison. The value is
// text, sent to the server apart from the SQL: nothing typed in a filter
// is ever part of a statement.
type Filter struct {
	Column string `json:"column"`
	// Op is one of FilterOps.
	Op    string `json:"op"`
	Value string `json:"value,omitempty"`
}

// The comparisons a filter knows.
const (
	OpEqual    = "="
	OpNotEqual = "!="
	OpLess     = "<"
	OpLessEq   = "<="
	OpGreater  = ">"
	OpGreaterE = ">="
	OpContains = "contains"
	OpStarts   = "starts"
	OpEnds     = "ends"
	OpNull     = "null"
	OpNotNull  = "notnull"
)

// FilterOps lists them, in the order a menu shows them.
var FilterOps = []string{OpEqual, OpNotEqual, OpLess, OpLessEq, OpGreater, OpGreaterE, OpContains, OpStarts, OpEnds, OpNull, OpNotNull}

// NeedsValue says a comparison compares with something.
func NeedsValue(op string) bool { return op != OpNull && op != OpNotNull }

// Order is a column rows are sorted by.
type Order struct {
	Column string `json:"column"`
	Desc   bool   `json:"desc,omitempty"`
}

// Query asks for rows of a table: which, in what order, how many.
type Query struct {
	Ref     Ref      `json:"ref"`
	Filters []Filter `json:"filters,omitempty"`
	Order   []Order  `json:"order,omitempty"`
	Limit   int      `json:"limit,omitempty"`
	Offset  int      `json:"offset,omitempty"`
}

// likeEscape is the character that makes a '%' or a '_' of a filter's
// value mean itself. It is not the backslash, which MySQL also reads
// inside the string that names the escape.
const likeEscape = "!"

func likePattern(value string) string {
	return strings.NewReplacer(likeEscape, likeEscape+likeEscape, "%", likeEscape+"%", "_", likeEscape+"_", "[", likeEscape+"[").Replace(value)
}

// where writes the filters as a condition and its parameters. Every
// column has to be one of the table's: a name that is not is an error,
// not something to quote and send.
func (se *Session) where(t *Table, filters []Filter, args []any) (string, []any, error) {
	known := map[string]bool{}
	for _, c := range t.Columns {
		known[c.Name] = true
	}
	var parts []string
	for _, f := range filters {
		if !known[f.Column] {
			return "", nil, fmt.Errorf("database: %s has no column %q", t.Ref, f.Column)
		}
		col := se.d.quote(f.Column)
		param := func(v string) string {
			args = append(args, v)
			return se.d.param(len(args))
		}
		switch f.Op {
		case OpEqual, OpLess, OpLessEq, OpGreater, OpGreaterE:
			parts = append(parts, col+" "+f.Op+" "+param(f.Value))
		case OpNotEqual:
			parts = append(parts, col+" <> "+param(f.Value))
		case OpContains, OpStarts, OpEnds:
			pattern := likePattern(f.Value)
			if f.Op != OpStarts {
				pattern = "%" + pattern
			}
			if f.Op != OpEnds {
				pattern += "%"
			}
			// A number or a date is searched as it is written.
			parts = append(parts, se.d.asText(col)+" "+se.d.like()+" "+param(pattern)+" ESCAPE '"+likeEscape+"'")
		case OpNull:
			parts = append(parts, col+" IS NULL")
		case OpNotNull:
			parts = append(parts, col+" IS NOT NULL")
		default:
			return "", nil, fmt.Errorf("database: a filter compares with one of %s, not %q", strings.Join(FilterOps, " "), f.Op)
		}
	}
	if len(parts) == 0 {
		return "", args, nil
	}
	return " WHERE " + strings.Join(parts, " AND "), args, nil
}

// selection is the condition and the order a query asks for, checked
// against the table: the primary key always closes the order, so that
// pages do not overlap.
func (se *Session) selection(t *Table, q Query) (cond string, args []any, order []string, err error) {
	cond, args, err = se.where(t, q.Filters, nil)
	if err != nil {
		return "", nil, nil, err
	}
	known := map[string]bool{}
	for _, c := range t.Columns {
		known[c.Name] = true
	}
	ordered := map[string]bool{}
	for _, o := range q.Order {
		if !known[o.Column] {
			return "", nil, nil, fmt.Errorf("database: %s has no column %q", t.Ref, o.Column)
		}
		if ordered[o.Column] {
			continue
		}
		ordered[o.Column] = true
		by := se.d.quote(o.Column)
		if o.Desc {
			by += " DESC"
		}
		order = append(order, by)
	}
	for _, c := range t.PrimaryKey() {
		if !ordered[c] {
			order = append(order, se.d.quote(c))
		}
	}
	return cond, args, order, nil
}

// Select reads one page of a table or a view, filtered and ordered by
// the server. The primary key always ends the order, so that two rows
// equal in what was asked keep their places from one page to the next;
// a table without one is in the server's order, which it may change
// between two pages.
func (se *Session) Select(ctx context.Context, q Query) (*Page, error) {
	t, err := se.Table(ctx, q.Ref)
	if err != nil {
		return nil, err
	}
	limit, offset := q.Limit, q.Offset
	if limit < 1 || limit > MaxPage {
		limit = MaxPage
	}
	if offset < 0 {
		offset = 0
	}
	cond, args, order, err := se.selection(t, q)
	if err != nil {
		return nil, err
	}
	db, err := se.pool(t.Database)
	if err != nil {
		return nil, err
	}
	// One more than asked, to know whether there is a next page.
	query := "SELECT * FROM " + se.d.qualified(t.Ref) + cond + se.d.page(order, limit+1, offset)
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	types, err := rows.ColumnTypes()
	if err != nil {
		return nil, err
	}
	page := &Page{Offset: offset}
	for _, ct := range types {
		page.Columns = append(page.Columns, ResultColumn{Name: ct.Name(), Type: strings.ToLower(ct.DatabaseTypeName())})
	}
	values := make([]any, len(types))
	into := make([]any, len(types))
	for i := range values {
		into[i] = &values[i]
	}
	for rows.Next() {
		if len(page.Rows) == limit {
			page.More = true
			break
		}
		if err := rows.Scan(into...); err != nil {
			return nil, err
		}
		row := make([]Cell, len(values))
		for i, v := range values {
			row[i] = cell(v)
		}
		page.Rows = append(page.Rows, row)
	}
	return page, rows.Err()
}

// Count counts the rows the filters keep. It reads the whole table, or
// as much of it as the filters leave no index for, so nothing calls it
// unasked; the context stops it.
func (se *Session) Count(ctx context.Context, ref Ref, filters []Filter) (int64, error) {
	t, err := se.Table(ctx, ref)
	if err != nil {
		return 0, err
	}
	cond, args, err := se.where(t, filters, nil)
	if err != nil {
		return 0, err
	}
	db, err := se.pool(t.Database)
	if err != nil {
		return 0, err
	}
	var n int64
	err = db.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+se.d.qualified(t.Ref)+cond, args...).Scan(&n)
	return n, err
}
