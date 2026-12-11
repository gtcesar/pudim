package goroutes

import (
	"bytes"
	"encoding/json"
	"go/ast"
	"go/token"
	"reflect"
	"sort"
	"strconv"
	"strings"
)

// The calls a handler reads a query parameter with, by name, and the
// ones it decodes its body with. They are the usual ones of net/http,
// gin, echo, fiber and chi's render; a handler that goes through a
// helper of its own is not understood.
var (
	queryCalls = map[string]bool{"Query": true, "QueryParam": true, "DefaultQuery": true, "QueryInt": true,
		"QueryBool": true, "QueryFloat": true, "GetQuery": true}
	bodyCalls = map[string]bool{"Decode": true, "BindJSON": true, "ShouldBindJSON": true, "ShouldBind": true,
		"Bind": true, "BodyParser": true, "Unmarshal": true, "DecodeJSON": true}
	// Generic helpers that take the body's type as a type argument.
	genericBodyCalls = map[string]bool{"validate": true, "validated": true, "bind": true, "bindjson": true,
		"decode": true, "decodejson": true, "parse": true, "input": true, "readjson": true}
)

// inspectHandler reads what a handler's body says about its input.
func inspectHandler(body *ast.BlockStmt, p *pkg, d *discovery) (query []string, skeleton string) {
	seen := map[string]bool{}
	// The types of the handler's local variables, as far as the source
	// states them: var in T, in := T{}, in := &T{}, in := new(T).
	locals := map[string]ast.Expr{}
	var decoded ast.Expr
	ast.Inspect(body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.ValueSpec:
			for _, name := range n.Names {
				if n.Type != nil {
					locals[name.Name] = n.Type
				}
			}
		case *ast.AssignStmt:
			if len(n.Lhs) != len(n.Rhs) {
				break
			}
			for i, lhs := range n.Lhs {
				name, ok := lhs.(*ast.Ident)
				if !ok {
					continue
				}
				switch rhs := n.Rhs[i].(type) {
				case *ast.CompositeLit:
					locals[name.Name] = rhs.Type
				case *ast.UnaryExpr:
					if lit, ok := rhs.X.(*ast.CompositeLit); ok && rhs.Op == token.AND {
						locals[name.Name] = lit.Type
					}
				case *ast.CallExpr:
					if fn, ok := rhs.Fun.(*ast.Ident); ok && fn.Name == "new" && len(rhs.Args) == 1 {
						locals[name.Name] = rhs.Args[0]
					}
				}
			}
		case *ast.CallExpr:
			// r.Validate[input](), bind[input](r): the type the body
			// is read into is written in the call.
			if index, ok := n.Fun.(*ast.IndexExpr); ok && decoded == nil {
				name := ""
				switch f := index.X.(type) {
				case *ast.Ident:
					name = f.Name
				case *ast.SelectorExpr:
					name = f.Sel.Name
				}
				if genericBodyCalls[strings.ToLower(name)] {
					decoded = index.Index
				}
			}
			sel, ok := n.Fun.(*ast.SelectorExpr)
			if !ok || len(n.Args) == 0 {
				break
			}
			name := sel.Sel.Name
			first, isText := n.Args[0].(*ast.BasicLit)
			isText = isText && first.Kind == token.STRING
			// r.URL.Query().Get("page")
			if inner, ok := sel.X.(*ast.CallExpr); ok && name == "Get" && isText {
				if innerSel, ok := inner.Fun.(*ast.SelectorExpr); ok && innerSel.Sel.Name == "Query" && len(inner.Args) == 0 {
					name = "Query"
				}
			}
			if queryCalls[name] && isText {
				if s, err := strconv.Unquote(first.Value); err == nil && s != "" && !seen[s] {
					seen[s] = true
					query = append(query, s)
				}
			}
			if bodyCalls[name] && decoded == nil {
				target := n.Args[len(n.Args)-1]
				if u, ok := target.(*ast.UnaryExpr); ok && u.Op == token.AND {
					target = u.X
				}
				if id, ok := target.(*ast.Ident); ok && locals[id.Name] != nil {
					decoded = locals[id.Name]
				}
			}
		}
		return true
	})
	sort.Strings(query)
	if decoded != nil {
		var out bytes.Buffer
		if (&shaper{d: d}).write(&out, decoded, p, 0) {
			var pretty bytes.Buffer
			if json.Indent(&pretty, out.Bytes(), "", "  ") == nil && pretty.Len() > 2 {
				skeleton = pretty.String()
			}
		}
	}
	return query, skeleton
}

// shaper writes the JSON a Go type decodes from, with empty values.
type shaper struct{ d *discovery }

// write reports false when the type is not one it can describe.
func (s *shaper) write(out *bytes.Buffer, t ast.Expr, p *pkg, depth int) bool {
	if depth > 4 {
		out.WriteString("null") // a type that contains itself, or deeper than is useful
		return true
	}
	switch t := t.(type) {
	case *ast.StarExpr:
		return s.write(out, t.X, p, depth)
	case *ast.ParenExpr:
		return s.write(out, t.X, p, depth)
	case *ast.ArrayType:
		out.WriteString("[")
		if _, plain := t.Elt.(*ast.Ident); !plain || p.types[t.Elt.(*ast.Ident).Name] != nil {
			// One element shows the shape of a list of objects.
			var item bytes.Buffer
			if s.write(&item, t.Elt, p, depth) && item.String() != "null" {
				out.Write(item.Bytes())
			}
		}
		out.WriteString("]")
		return true
	case *ast.MapType:
		out.WriteString("{}")
		return true
	case *ast.InterfaceType:
		out.WriteString("null")
		return true
	case *ast.Ident:
		switch t.Name {
		case "string":
			out.WriteString(`""`)
		case "bool":
			out.WriteString("false")
		case "int", "int8", "int16", "int32", "int64", "uint", "uint8", "uint16", "uint32", "uint64",
			"float32", "float64", "byte", "rune":
			out.WriteString("0")
		case "any":
			out.WriteString("null")
		default:
			declared := p.types[t.Name]
			if declared == nil {
				return false
			}
			return s.write(out, declared, p, depth+1)
		}
		return true
	case *ast.SelectorExpr:
		x, ok := t.X.(*ast.Ident)
		if !ok {
			return false
		}
		if x.Name == "time" && t.Sel.Name == "Time" {
			out.WriteString(`""`)
			return true
		}
		// A type of another package of the project. Which package the
		// name stands for depends on the file's imports, which are not
		// at hand here; the folder's name is tried, as is usual.
		for _, other := range s.d.pkgs {
			if len(other.files) > 0 && other.files[0].Name.Name == x.Name && other.types[t.Sel.Name] != nil {
				return s.write(out, other.types[t.Sel.Name], other, depth+1)
			}
		}
		out.WriteString("null")
		return true
	case *ast.StructType:
		out.WriteString("{")
		n := 0
		for _, field := range t.Fields.List {
			tag := ""
			if field.Tag != nil {
				if raw, err := strconv.Unquote(field.Tag.Value); err == nil {
					tag = reflect.StructTag(raw).Get("json")
				}
			}
			name, _, _ := strings.Cut(tag, ",")
			if name == "-" {
				continue
			}
			if len(field.Names) == 0 {
				// An embedded struct's fields are the outer one's.
				var inner bytes.Buffer
				if name == "" && s.write(&inner, field.Type, p, depth) && strings.HasPrefix(inner.String(), "{") && inner.Len() > 2 {
					if n > 0 {
						out.WriteString(",")
					}
					out.Write(inner.Bytes()[1 : inner.Len()-1])
					n++
				}
				continue
			}
			for _, id := range field.Names {
				if !id.IsExported() {
					continue
				}
				key := name
				if key == "" {
					key = id.Name
				}
				var value bytes.Buffer
				if !s.write(&value, field.Type, p, depth) {
					value.Reset()
					value.WriteString("null")
				}
				if n > 0 {
					out.WriteString(",")
				}
				quoted, _ := json.Marshal(key)
				out.Write(quoted)
				out.WriteString(":")
				out.Write(value.Bytes())
				n++
			}
		}
		out.WriteString("}")
		return true
	}
	return false
}
