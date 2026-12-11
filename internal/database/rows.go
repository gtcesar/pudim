package database

import (
	"context"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// MaxCell is how much of a value a page carries. A longer one is cut and
// says so: a page of rows is for looking at, and one long text per row
// would make it megabytes.
const MaxCell = 2000

// MaxPage is the most rows one page has, whatever is asked.
const MaxPage = 5000

// Cell is one value as text.
type Cell struct {
	Text string `json:"text"`
	// Null tells a missing value from an empty text.
	Null bool `json:"null,omitempty"`
	// Binary says the value is bytes that are not text; Text is then a
	// few of them in hexadecimal and how many there are.
	Binary bool `json:"binary,omitempty"`
	// Cut says Text is the beginning of something longer.
	Cut bool `json:"cut,omitempty"`
}

// ResultColumn is a column of a result.
type ResultColumn struct {
	Name string `json:"name"`
	// Type is as the driver names it, which is not always how the table
	// declares it.
	Type string `json:"type,omitempty"`
}

// Page is some rows of a table.
type Page struct {
	Columns []ResultColumn `json:"columns"`
	Rows    [][]Cell       `json:"rows"`
	Offset  int            `json:"offset"`
	// More says there are rows after these. How many is not known:
	// counting a table can cost more than reading a page of it.
	More bool `json:"more"`
}

// Rows reads one page of a table or a view: limit rows after the first
// offset. The rows are in the order of the primary key when there is
// one, so that the pages do not overlap; without one the order is the
// server's, which it is free to change between two pages.
func (se *Session) Rows(ctx context.Context, ref Ref, limit, offset int) (*Page, error) {
	t, err := se.Table(ctx, ref)
	if err != nil {
		return nil, err
	}
	if limit < 1 || limit > MaxPage {
		limit = MaxPage
	}
	if offset < 0 {
		offset = 0
	}
	var order []string
	for _, c := range t.PrimaryKey() {
		order = append(order, se.d.quote(c))
	}
	db, err := se.pool(t.Database)
	if err != nil {
		return nil, err
	}
	// One more than asked, to know whether there is a next page.
	query := "SELECT * FROM " + se.d.qualified(t.Ref) + se.d.page(order, limit+1, offset)
	rows, err := db.QueryContext(ctx, query)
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

// cell writes a value the driver gave as text.
func cell(v any) Cell {
	var c Cell
	switch v := v.(type) {
	case nil:
		return Cell{Null: true}
	case []byte:
		if !utf8.Valid(v) || strings.IndexByte(string(v), 0) >= 0 {
			head := v
			if len(head) > 16 {
				head = head[:16]
			}
			c.Text, c.Binary = "0x"+hex.EncodeToString(head), true
			if len(v) > len(head) {
				c.Text += fmt.Sprintf("… (%d bytes)", len(v))
			}
			return c
		}
		c.Text = string(v)
	case string:
		c.Text = v
	case int64:
		c.Text = strconv.FormatInt(v, 10)
	case float64:
		c.Text = strconv.FormatFloat(v, 'g', -1, 64)
	case bool:
		c.Text = strconv.FormatBool(v)
	case time.Time:
		layout := "2006-01-02 15:04:05.999999999"
		if _, offset := v.Zone(); offset != 0 {
			layout += " -07:00"
		}
		c.Text = v.Format(layout)
	default:
		c.Text = fmt.Sprint(v)
	}
	if len(c.Text) > MaxCell {
		cut := MaxCell
		for cut > 0 && !utf8.RuneStart(c.Text[cut]) {
			cut--
		}
		c.Text, c.Cut = c.Text[:cut], true
	}
	return c
}

// limitOffset is the paging clause most servers share.
func limitOffset(order []string, limit, offset int) string {
	s := ""
	if len(order) > 0 {
		s = " ORDER BY " + strings.Join(order, ", ")
	}
	return s + fmt.Sprintf(" LIMIT %d OFFSET %d", limit, offset)
}

func (d mysqlDialect) qualified(r Ref) string { return d.quote(r.Database) + "." + d.quote(r.Name) }
func (mysqlDialect) page(order []string, limit, offset int) string {
	return limitOffset(order, limit, offset)
}

// A PostgreSQL pool is already on the database.
func (d postgresDialect) qualified(r Ref) string { return d.quote(r.Schema) + "." + d.quote(r.Name) }
func (postgresDialect) page(order []string, limit, offset int) string {
	return limitOffset(order, limit, offset)
}

func (d sqliteDialect) qualified(r Ref) string { return d.quote(r.Database) + "." + d.quote(r.Name) }
func (sqliteDialect) page(order []string, limit, offset int) string {
	return limitOffset(order, limit, offset)
}

func (d sqlserverDialect) qualified(r Ref) string {
	return d.quote(r.Database) + "." + d.quote(r.Schema) + "." + d.quote(r.Name)
}

// SQL Server pages only what is ordered; with no key to order by, it is
// told that any order will do.
func (sqlserverDialect) page(order []string, limit, offset int) string {
	by := "(SELECT NULL)"
	if len(order) > 0 {
		by = strings.Join(order, ", ")
	}
	return fmt.Sprintf(" ORDER BY %s OFFSET %d ROWS FETCH NEXT %d ROWS ONLY", by, offset, limit)
}
