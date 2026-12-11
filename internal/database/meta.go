package database

// What a server holds, as every front end reads it and as a diagram of
// the relationships will. The shapes are the same for every server; what
// one of them does not have stays empty.

// Kinds of object that hold rows.
const (
	KindTable = "table"
	KindView  = "view"
	// KindMaterialized is a view whose rows are stored (PostgreSQL).
	KindMaterialized = "materialized view"
)

// Ref names a table or a view. Database and Schema are empty where the
// server has no such level, and may be empty for the connection's own.
type Ref struct {
	Database string `json:"database,omitempty"`
	Schema   string `json:"schema,omitempty"`
	Name     string `json:"name"`
}

// Object is a table or a view in a list.
type Object struct {
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	Comment string `json:"comment,omitempty"`
	// Rows is the server's own estimate, which costs nothing to read and
	// may be far off; -1 when it has none. Nothing here counts rows.
	Rows int64 `json:"rows"`
}

// Column is one column of a table or a view.
type Column struct {
	Name string `json:"name"`
	// Type is as the server writes it: varchar(120), numeric(10,2).
	Type     string `json:"type"`
	Nullable bool   `json:"nullable"`
	// Default is the expression, nil when there is none.
	Default *string `json:"default,omitempty"`
	// Primary is the column's place in the primary key, from 1; 0 when
	// it is not part of it.
	Primary int `json:"primary,omitempty"`
	// Auto says the server fills it in: an identity, a serial, an
	// auto-increment.
	Auto bool `json:"auto,omitempty"`
	// Generated says it is computed from other columns and cannot be
	// written.
	Generated bool   `json:"generated,omitempty"`
	Comment   string `json:"comment,omitempty"`
}

// Index is an index of a table. A column that is an expression shows as
// the expression.
type Index struct {
	Name    string   `json:"name"`
	Columns []string `json:"columns"`
	Unique  bool     `json:"unique"`
	Primary bool     `json:"primary,omitempty"`
	Method  string   `json:"method,omitempty"`
	// Partial says the index covers only some rows, so that being
	// unique in it says nothing about the others.
	Partial bool `json:"partial,omitempty"`
}

// ForeignKey says some columns of a table point at another's.
type ForeignKey struct {
	Name    string   `json:"name,omitempty"`
	Columns []string `json:"columns"`
	// RefDatabase is set by servers where a key may cross databases
	// (MySQL); RefSchema by those with schemas.
	RefDatabase string   `json:"refDatabase,omitempty"`
	RefSchema   string   `json:"refSchema,omitempty"`
	RefTable    string   `json:"refTable"`
	RefColumns  []string `json:"refColumns"`
	OnUpdate    string   `json:"onUpdate,omitempty"`
	OnDelete    string   `json:"onDelete,omitempty"`
}

// Kinds of constraint.
const (
	ConstraintPrimary = "primary key"
	ConstraintUnique  = "unique"
	ConstraintForeign = "foreign key"
	ConstraintCheck   = "check"
	ConstraintExclude = "exclude"
	ConstraintNotNull = "not null"
)

// Constraint is a rule a table keeps. Keys are here too, by name; their
// detail is in Indexes and ForeignKeys.
type Constraint struct {
	Name       string   `json:"name"`
	Kind       string   `json:"kind"`
	Columns    []string `json:"columns,omitempty"`
	Definition string   `json:"definition,omitempty"`
}

// Trigger is a trigger of a table.
type Trigger struct {
	Name string `json:"name"`
	// Timing is BEFORE, AFTER or INSTEAD OF; Event what fires it. Both
	// are empty where only the definition says (SQLite).
	Timing     string `json:"timing,omitempty"`
	Event      string `json:"event,omitempty"`
	Definition string `json:"definition,omitempty"`
}

// Table is everything about one table or view.
type Table struct {
	Ref
	Kind        string       `json:"kind"`
	Comment     string       `json:"comment,omitempty"`
	Columns     []Column     `json:"columns"`
	Indexes     []Index      `json:"indexes,omitempty"`
	ForeignKeys []ForeignKey `json:"foreignKeys,omitempty"`
	Constraints []Constraint `json:"constraints,omitempty"`
	Triggers    []Trigger    `json:"triggers,omitempty"`
}

// PrimaryKey is the columns of the primary key, in its order; nil for a
// table that has none.
func (t *Table) PrimaryKey() []string {
	var key []string
	for n := 1; ; n++ {
		found := false
		for _, c := range t.Columns {
			if c.Primary == n {
				key, found = append(key, c.Name), true
			}
		}
		if !found {
			return key
		}
	}
}

// Kinds of routine.
const (
	KindProcedure = "procedure"
	KindFunction  = "function"
)

// Routine is a stored procedure or function.
type Routine struct {
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Arguments string `json:"arguments,omitempty"`
	Returns   string `json:"returns,omitempty"`
}
