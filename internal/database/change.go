package database

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// Value is what a cell is set to, or what a key's cell holds: text the
// server converts to the column's type, or nothing at all.
type Value struct {
	Text string `json:"text,omitempty"`
	Null bool   `json:"null,omitempty"`
}

// Kinds of change.
const (
	ChangeUpdate = "update"
	ChangeInsert = "insert"
	ChangeDelete = "delete"
)

// Change is one row changed, added or removed.
type Change struct {
	Kind string `json:"kind"`
	// Key says which row an update or a delete is about: the value of
	// every column of the table's identity (Table.Identity), as the row
	// has them now.
	Key map[string]Value `json:"key,omitempty"`
	// Set is the columns an update changes or an insert gives.
	Set map[string]Value `json:"set,omitempty"`
}

// Applied counts what a set of changes did.
type Applied struct {
	Updated  int `json:"updated"`
	Inserted int `json:"inserted"`
	Deleted  int `json:"deleted"`
}

// Identity is the columns that tell one row of the table from every
// other: its primary key, or else the columns of a unique index that
// covers every row and none of whose columns can be missing. It is nil
// for a table with neither, and such a table's rows are not changed
// from here: two rows equal in every column could not be told apart,
// and a change meant for one would reach both.
func (t *Table) Identity() []string {
	if key := t.PrimaryKey(); len(key) > 0 {
		return key
	}
	required := map[string]bool{}
	for _, c := range t.Columns {
		required[c.Name] = !c.Nullable
	}
next:
	for _, ix := range t.Indexes {
		if !ix.Unique || ix.Partial || len(ix.Columns) == 0 {
			continue
		}
		for _, c := range ix.Columns {
			// An index over an expression names no column.
			if !required[c] {
				continue next
			}
		}
		return ix.Columns
	}
	return nil
}

// statement is one change as SQL and its parameters.
type statement struct {
	kind string
	sql  string
	args []any
}

// statements writes the changes as SQL, refusing what could reach a row
// it was not meant for. With literal the values are written into the
// text, for reading; without, they are parameters, for running.
func (se *Session) statements(t *Table, changes []Change, literal bool) ([]statement, error) {
	if t.Kind != KindTable {
		return nil, fmt.Errorf("database: %s is a %s: its rows are changed in the tables it reads", t.Ref, t.Kind)
	}
	columns := map[string]Column{}
	for _, c := range t.Columns {
		columns[c.Name] = c
	}
	identity := t.Identity()
	table := se.d.qualified(t.Ref)
	var out []statement
	for i, ch := range changes {
		n := fmt.Sprintf("change %d", i+1)
		var args []any
		param := func(v Value) string {
			if v.Null {
				return "NULL"
			}
			if literal {
				return "'" + strings.ReplaceAll(v.Text, "'", "''") + "'"
			}
			args = append(args, v.Text)
			return se.d.param(len(args))
		}
		// Maps have no order; the statement should read the same twice.
		names := make([]string, 0, len(ch.Set))
		for name := range ch.Set {
			c, ok := columns[name]
			if !ok {
				return nil, fmt.Errorf("database: %s: %s has no column %q", n, t.Ref, name)
			}
			if c.Generated {
				return nil, fmt.Errorf("database: %s: %s.%s is computed by the server", n, t.Ref, name)
			}
			names = append(names, name)
		}
		sort.Strings(names)

		where := func() (string, error) {
			if len(identity) == 0 {
				return "", fmt.Errorf("database: %s has no primary key and no unique index over required columns: one of its rows cannot be told from another, so none is changed", t.Ref)
			}
			if len(ch.Key) != len(identity) {
				return "", fmt.Errorf("database: %s: the key of %s is %s", n, t.Ref, strings.Join(identity, ", "))
			}
			var parts []string
			for _, name := range identity {
				v, ok := ch.Key[name]
				if !ok {
					return "", fmt.Errorf("database: %s: the key of %s is %s", n, t.Ref, strings.Join(identity, ", "))
				}
				if v.Null {
					return "", fmt.Errorf("database: %s: the key column %s has no value", n, name)
				}
				parts = append(parts, se.d.quote(name)+" = "+param(v))
			}
			return " WHERE " + strings.Join(parts, " AND "), nil
		}

		switch ch.Kind {
		case ChangeUpdate:
			if len(names) == 0 {
				return nil, fmt.Errorf("database: %s changes nothing", n)
			}
			var sets []string
			for _, name := range names {
				sets = append(sets, se.d.quote(name)+" = "+param(ch.Set[name]))
			}
			cond, err := where()
			if err != nil {
				return nil, err
			}
			out = append(out, statement{ch.Kind, "UPDATE " + table + " SET " + strings.Join(sets, ", ") + cond, args})
		case ChangeDelete:
			cond, err := where()
			if err != nil {
				return nil, err
			}
			out = append(out, statement{ch.Kind, "DELETE FROM " + table + cond, args})
		case ChangeInsert:
			if len(names) == 0 {
				out = append(out, statement{ch.Kind, se.d.insertDefaults(table), nil})
				break
			}
			var cols, vals []string
			for _, name := range names {
				cols = append(cols, se.d.quote(name))
				vals = append(vals, param(ch.Set[name]))
			}
			out = append(out, statement{ch.Kind, "INSERT INTO " + table + " (" + strings.Join(cols, ", ") + ") VALUES (" + strings.Join(vals, ", ") + ")", args})
		default:
			return nil, fmt.Errorf("database: %s is %q: a change is an update, an insert or a delete", n, ch.Kind)
		}
	}
	return out, nil
}

// Preview writes the changes as the SQL a person would read, the values
// in their places. It is for showing before Apply and is never run:
// Apply sends the values apart from the statements.
func (se *Session) Preview(ctx context.Context, ref Ref, changes []Change) ([]string, error) {
	t, err := se.Table(ctx, ref)
	if err != nil {
		return nil, err
	}
	stmts, err := se.statements(t, changes, true)
	if err != nil {
		return nil, err
	}
	out := make([]string, len(stmts))
	for i, st := range stmts {
		out[i] = st.sql
	}
	return out, nil
}

// Apply makes the changes, all of them or none: they run in one
// transaction, and it is undone when a statement fails or when an
// update or a delete does not find exactly the one row it names
// (somebody else changed or removed it meanwhile).
//
// A connection marked read-only is refused here, before the server is
// asked; where the server can be told, it refuses too.
func (se *Session) Apply(ctx context.Context, ref Ref, changes []Change) (*Applied, error) {
	if se.Conn.ReadOnly {
		return nil, errors.New("database: the connection is read-only")
	}
	t, err := se.Table(ctx, ref)
	if err != nil {
		return nil, err
	}
	stmts, err := se.statements(t, changes, false)
	if err != nil {
		return nil, err
	}
	if len(stmts) == 0 {
		return &Applied{}, nil
	}
	db, err := se.pool(t.Database)
	if err != nil {
		return nil, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	done := &Applied{}
	for i, st := range stmts {
		res, err := tx.ExecContext(ctx, st.sql, st.args...)
		if err != nil {
			return nil, fmt.Errorf("database: change %d: %w; nothing was changed", i+1, err)
		}
		switch st.kind {
		case ChangeInsert:
			done.Inserted++
			continue
		case ChangeUpdate:
			done.Updated++
		case ChangeDelete:
			done.Deleted++
		}
		n, err := res.RowsAffected()
		if err != nil {
			return nil, fmt.Errorf("database: change %d: %w; nothing was changed", i+1, err)
		}
		if n != 1 {
			return nil, fmt.Errorf("database: change %d found %d rows where it names one: the row was changed or removed since it was read; nothing was changed", i+1, n)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return done, nil
}
