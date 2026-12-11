package database

import (
	"fmt"
	"go/format"
	"go/token"
	"sort"
	"strings"
	"unicode"
)

// GoOptions says how tables are written as Go.
type GoOptions struct {
	// Package is the package clause; "models" when empty.
	Package string
	// Tags are the struct tags to write, of GoTags; json and db when
	// nil. With gorm each struct also says its table's name.
	Tags []string
}

// GoTags are the struct tags GoStructs knows.
var GoTags = []string{"json", "db", "gorm"}

// goInitialisms are the words Go writes in capitals.
var goInitialisms = map[string]bool{"id": true, "url": true, "uri": true, "api": true, "http": true, "https": true, "uuid": true,
	"sql": true, "ip": true, "html": true, "json": true, "xml": true, "cpu": true, "tls": true, "ssh": true, "ui": true, "utf8": true}

// goName writes a table's or a column's name as an exported Go one.
func goName(name string) string {
	var b strings.Builder
	for _, word := range strings.FieldsFunc(name, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		// orderID and OrderId are words already.
		var parts []string
		start := 0
		runes := []rune(word)
		for i := 1; i < len(runes); i++ {
			if unicode.IsUpper(runes[i]) && !unicode.IsUpper(runes[i-1]) {
				parts = append(parts, string(runes[start:i]))
				start = i
			}
		}
		parts = append(parts, string(runes[start:]))
		for _, p := range parts {
			if goInitialisms[strings.ToLower(p)] {
				b.WriteString(strings.ToUpper(p))
				continue
			}
			r := []rune(p)
			b.WriteString(string(unicode.ToUpper(r[0])) + string(r[1:]))
		}
	}
	out := b.String()
	if out == "" || !unicode.IsLetter([]rune(out)[0]) {
		out = "X" + out
	}
	if token.IsKeyword(out) {
		out += "_"
	}
	return out
}

// singular makes a table's name the name of one of its rows, where
// that is plain: orders is an order, categories a category. A name it
// is not sure of is left as it is.
func singular(name string) string {
	lower := strings.ToLower(name)
	switch {
	case strings.HasSuffix(lower, "ies") && len(name) > 4:
		return name[:len(name)-3] + "y"
	case strings.HasSuffix(lower, "sses"), strings.HasSuffix(lower, "xes"), strings.HasSuffix(lower, "ches"), strings.HasSuffix(lower, "shes"):
		return name[:len(name)-2]
	case strings.HasSuffix(lower, "ss"), strings.HasSuffix(lower, "us"), strings.HasSuffix(lower, "is"), strings.HasSuffix(lower, "news"):
		return name
	case strings.HasSuffix(lower, "s") && len(name) > 2:
		return name[:len(name)-1]
	}
	return name
}

// goType is the Go type for a column's type as the server writes it,
// and the package it needs. What has no better home is a string, which
// every driver can scan into.
func goType(driver, declared string) (typ, pkg string) {
	t := strings.ToLower(declared)
	unsigned := strings.Contains(t, "unsigned")
	array := strings.HasSuffix(t, "[]") || strings.HasPrefix(t, "_")
	base := t
	if i := strings.IndexAny(base, "( "); i >= 0 {
		base = base[:i]
	}
	integer := func(signed, uns string) (string, string) {
		if unsigned {
			return uns, ""
		}
		return signed, ""
	}
	switch {
	case array:
		return "string", ""
	case mysqlLike(driver) && (strings.HasPrefix(t, "tinyint(1)") || t == "bit(1)"):
		return "bool", ""
	case base == "bool" || base == "boolean" || base == "bit" && driver == SQLServer:
		return "bool", ""
	case base == "tinyint":
		if driver == SQLServer {
			return "uint8", ""
		}
		return integer("int8", "uint8")
	case base == "smallint" || base == "int2" || base == "smallserial" || base == "year":
		return integer("int16", "uint16")
	case base == "mediumint" || base == "int4" || base == "serial" || base == "int" && driver != SQLite || base == "integer" && driver != SQLite:
		return integer("int32", "uint32")
	case strings.HasSuffix(base, "int") || base == "integer" || base == "int8" || base == "bigserial":
		// SQLite's INTEGER holds 64 bits whatever it is called.
		return integer("int64", "uint64")
	case base == "real" && driver != SQLite || base == "float4":
		return "float32", ""
	case base == "float" || base == "double" || base == "real" || base == "float8":
		return "float64", ""
	case base == "json" || base == "jsonb":
		return "json.RawMessage", "encoding/json"
	case strings.Contains(base, "blob") || strings.Contains(base, "binary") || base == "bytea" || base == "image" || base == "rowversion":
		return "[]byte", ""
	case base == "date" || strings.HasPrefix(base, "timestamp") || strings.HasPrefix(base, "datetime") || base == "smalldatetime":
		return "time.Time", "time"
	}
	// Decimals stay text so that no digit is lost; times of day,
	// intervals, UUIDs and the rest have no standard Go type.
	return "string", ""
}

// GoStructs writes tables as Go structs, one each, formatted as gofmt
// would. A column that accepts NULL is a pointer. It is a starting
// point to be read and adjusted, not a mapping to trust blindly: the
// types follow the column's declared type, and a decimal is a string.
func GoStructs(driver string, tables []*Table, o GoOptions) (string, error) {
	if len(tables) == 0 {
		return "", fmt.Errorf("database: there is no table to write as Go")
	}
	pkg := o.Package
	if pkg == "" {
		pkg = "models"
	}
	if !token.IsIdentifier(pkg) {
		return "", fmt.Errorf("database: %q is not a name a Go package can have", pkg)
	}
	tags := o.Tags
	if tags == nil {
		tags = []string{"json", "db"}
	}
	gorm := false
	for _, tag := range tags {
		known := false
		for _, k := range GoTags {
			known = known || k == tag
		}
		if !known {
			return "", fmt.Errorf("database: the struct tags are %s, not %q", strings.Join(GoTags, ", "), tag)
		}
		gorm = gorm || tag == "gorm"
	}

	imports := map[string]bool{}
	var body strings.Builder
	used := map[string]int{}
	for _, t := range tables {
		name := goName(singular(t.Name))
		if used[name]++; used[name] > 1 {
			name = goName(t.Name) + fmt.Sprint(used[name])
		}
		what := "a row of"
		if t.Kind != KindTable {
			what = "a row of the " + t.Kind
		}
		fmt.Fprintf(&body, "// %s is %s %s.", name, what, t.Name)
		if t.Comment != "" {
			fmt.Fprintf(&body, " %s", strings.Join(strings.Fields(t.Comment), " "))
		}
		fmt.Fprintf(&body, "\ntype %s struct {\n", name)
		fields := map[string]int{}
		for _, c := range t.Columns {
			field := goName(c.Name)
			if fields[field]++; fields[field] > 1 {
				field += fmt.Sprint(fields[field])
			}
			typ, need := goType(driver, c.Type)
			if need != "" {
				imports[need] = true
			}
			if c.Nullable && typ != "[]byte" && typ != "json.RawMessage" {
				typ = "*" + typ
			}
			var parts []string
			for _, tag := range tags {
				switch tag {
				case "json":
					parts = append(parts, fmt.Sprintf(`json:%q`, c.Name))
				case "db":
					parts = append(parts, fmt.Sprintf(`db:%q`, c.Name))
				case "gorm":
					g := "column:" + c.Name
					if c.Primary > 0 {
						g += ";primaryKey"
					}
					if c.Auto {
						g += ";autoIncrement"
					}
					if c.Generated {
						g += ";->"
					}
					parts = append(parts, fmt.Sprintf(`gorm:%q`, g))
				}
			}
			line := fmt.Sprintf("\t%s %s", field, typ)
			if len(parts) > 0 {
				line += " `" + strings.Join(parts, " ") + "`"
			}
			var notes []string
			notes = append(notes, c.Type)
			if c.Comment != "" {
				notes = append(notes, strings.Join(strings.Fields(c.Comment), " "))
			}
			body.WriteString(line + " // " + strings.Join(notes, "; ") + "\n")
		}
		body.WriteString("}\n\n")
		if gorm {
			fmt.Fprintf(&body, "// TableName tells GORM where %s rows are kept.\nfunc (%s) TableName() string { return %q }\n\n", name, name, tableName(t))
		}
	}

	var src strings.Builder
	fmt.Fprintf(&src, "package %s\n\n", pkg)
	if len(imports) > 0 {
		list := make([]string, 0, len(imports))
		for p := range imports {
			list = append(list, p)
		}
		sort.Strings(list)
		src.WriteString("import (\n")
		for _, p := range list {
			fmt.Fprintf(&src, "\t%q\n", p)
		}
		src.WriteString(")\n\n")
	}
	src.WriteString(body.String())
	out, err := format.Source([]byte(src.String()))
	if err != nil {
		return "", fmt.Errorf("database: the Go written does not parse: %w", err)
	}
	return string(out), nil
}

// tableName is a table as GORM wants it named: with its schema where
// there is one that is not the usual.
func tableName(t *Table) string {
	if t.Schema != "" && t.Schema != "public" && t.Schema != "dbo" {
		return t.Schema + "." + t.Name
	}
	return t.Name
}
