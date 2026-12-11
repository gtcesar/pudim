// Package goroutes finds the HTTP routes a Go project registers, by
// reading its source.
//
// It works on the syntax tree alone: nothing is type-checked, compiled
// or run, so it is quick, works on a project that does not build, and
// needs no dependency downloaded. The price is that it recognises routes
// by shape — a method called Get, GET, HandleFunc and so on whose first
// argument is a path — rather than by knowing the router's type. The
// shapes cover net/http, chi, gin, echo, fiber, gorilla/mux, httprouter
// and routers written in their manner.
//
// Known limitations: a path built at run time (anything but string
// literals and constants of the same package, joined with +) is not
// found; a prefix is followed through variables, through func literals
// passed to Group or Route, and into a function that receives the
// router as an argument, but not through a router that a function
// builds and returns to be mounted elsewhere; routes registered by
// reflection or from a table are not found.
package goroutes

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Any is the method of a route that answers every method.
const Any = "ANY"

// Route is one registered route.
type Route struct {
	Method string `json:"method"`
	// Path is as the router sees it, group prefixes included:
	// /users/{id}, /users/:id.
	Path string `json:"path"`
	// Handler is the handler as written at the registration.
	Handler string `json:"handler"`
	// File and Line are where the route is registered; File is relative
	// to the project.
	File string `json:"file"`
	Line int    `json:"line"`
	// HandlerFile and HandlerLine are where the handler is declared,
	// when it is a function of the project that could be found.
	HandlerFile string `json:"handlerFile,omitempty"`
	HandlerLine int    `json:"handlerLine,omitempty"`
	// Query lists the query parameters the handler reads by name.
	Query []string `json:"query,omitempty"`
	// Body is a JSON skeleton of what the handler decodes the body
	// into, when that is a struct of the project.
	Body string `json:"body,omitempty"`
}

// Result is what a project's source says about its HTTP server.
type Result struct {
	Routes []Route `json:"routes"`
	// Listen lists the addresses the code listens on, as written:
	// ":8080", "localhost:3000".
	Listen []string `json:"listen,omitempty"`
	// Files is how many Go files were read; Unparsed names the ones
	// with syntax errors, of which only a part may have been read.
	Files    int      `json:"files"`
	Unparsed []string `json:"unparsed,omitempty"`
}

// maxFiles bounds the work in a directory that is not really one
// project.
const maxFiles = 20000

type pkg struct {
	dir     string // relative to the root, "." for the root itself
	files   []*ast.File
	consts  map[string]string
	funcs   map[string]*ast.FuncDecl
	methods map[string][]*ast.FuncDecl
	types   map[string]ast.Expr
}

type discovery struct {
	root   string
	module string
	fset   *token.FileSet
	pkgs   map[string]*pkg
	// seeds holds, per function, the prefix its router parameters were
	// seen to be called with.
	seeds  map[*ast.FuncDecl]map[string]string
	grew   bool
	routes map[string]Route
	listen map[string]bool
}

// Discover reads the Go files under root.
func Discover(root string) (*Result, error) {
	d := &discovery{root: root, fset: token.NewFileSet(), pkgs: map[string]*pkg{},
		seeds: map[*ast.FuncDecl]map[string]string{}}
	if data, err := os.ReadFile(filepath.Join(root, "go.mod")); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			if rest, ok := strings.CutPrefix(strings.TrimSpace(line), "module "); ok {
				d.module = strings.Trim(strings.TrimSpace(rest), `"`)
				break
			}
		}
	}
	res := &Result{}
	err := filepath.WalkDir(root, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return nil // an unreadable folder is not a reason to give up
		}
		name := e.Name()
		if e.IsDir() {
			if p != root && (strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") ||
				name == "vendor" || name == "node_modules" || name == "testdata") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		if res.Files >= maxFiles {
			return filepath.SkipAll
		}
		res.Files++
		rel, _ := filepath.Rel(root, p)
		file, err := parser.ParseFile(d.fset, p, nil, parser.SkipObjectResolution)
		if err != nil {
			// What could be read of it is still used.
			res.Unparsed = append(res.Unparsed, filepath.ToSlash(rel))
		}
		if file == nil {
			return nil
		}
		d.add(filepath.ToSlash(filepath.Dir(rel)), file)
		return nil
	})
	if err != nil {
		return nil, err
	}

	// A prefix that reaches a function through its parameter is only
	// known once the caller has been read, so the whole is read until
	// nothing new is learnt. Call chains are short; the bound is for a
	// cycle.
	for round := 0; round < 5; round++ {
		d.grew = false
		d.routes, d.listen = map[string]Route{}, map[string]bool{}
		for _, p := range d.pkgs {
			for _, file := range p.files {
				imports := d.imports(file)
				for _, decl := range file.Decls {
					if fn, ok := decl.(*ast.FuncDecl); ok && fn.Body != nil {
						env := map[string]string{}
						for name, prefix := range d.seeds[fn] {
							env[name] = prefix
						}
						(&walker{d: d, p: p, imports: imports, methods: gorillaMethods(fn.Body)}).walk(fn.Body, env)
					}
				}
			}
		}
		if !d.grew {
			break
		}
	}

	for _, r := range d.routes {
		res.Routes = append(res.Routes, r)
	}
	sort.Slice(res.Routes, func(i, j int) bool {
		a, b := res.Routes[i], res.Routes[j]
		if a.File != b.File {
			return a.File < b.File
		}
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		return a.Method < b.Method
	})
	for addr := range d.listen {
		res.Listen = append(res.Listen, addr)
	}
	sort.Strings(res.Listen)
	sort.Strings(res.Unparsed)
	return res, nil
}

func (d *discovery) add(dir string, file *ast.File) {
	p := d.pkgs[dir]
	if p == nil {
		p = &pkg{dir: dir, consts: map[string]string{}, funcs: map[string]*ast.FuncDecl{},
			methods: map[string][]*ast.FuncDecl{}, types: map[string]ast.Expr{}}
		d.pkgs[dir] = p
	}
	p.files = append(p.files, file)
	for _, decl := range file.Decls {
		switch decl := decl.(type) {
		case *ast.FuncDecl:
			if decl.Recv == nil {
				p.funcs[decl.Name.Name] = decl
			} else {
				p.methods[decl.Name.Name] = append(p.methods[decl.Name.Name], decl)
			}
		case *ast.GenDecl:
			for _, spec := range decl.Specs {
				switch spec := spec.(type) {
				case *ast.TypeSpec:
					p.types[spec.Name.Name] = spec.Type
				case *ast.ValueSpec:
					if decl.Tok != token.CONST {
						continue
					}
					for i, name := range spec.Names {
						if i < len(spec.Values) {
							if lit, ok := spec.Values[i].(*ast.BasicLit); ok && lit.Kind == token.STRING {
								if s, err := strconv.Unquote(lit.Value); err == nil {
									p.consts[name.Name] = s
								}
							}
						}
					}
				}
			}
		}
	}
}

// imports maps the names a file knows packages of this module by to
// their folders.
func (d *discovery) imports(file *ast.File) map[string]*pkg {
	out := map[string]*pkg{}
	if d.module == "" {
		return out
	}
	for _, spec := range file.Imports {
		full, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			continue
		}
		dir := "."
		if full != d.module {
			rest, ok := strings.CutPrefix(full, d.module+"/")
			if !ok {
				continue
			}
			dir = rest
		}
		p := d.pkgs[dir]
		if p == nil {
			continue
		}
		name := path.Base(full)
		if len(p.files) > 0 {
			name = p.files[0].Name.Name // the package's name, not the folder's
		}
		if spec.Name != nil {
			name = spec.Name.Name
		}
		out[name] = p
	}
	return out
}

func (d *discovery) position(pos token.Pos) (string, int) {
	at := d.fset.Position(pos)
	rel, err := filepath.Rel(d.root, at.Filename)
	if err != nil {
		rel = at.Filename
	}
	return filepath.ToSlash(rel), at.Line
}

// The method names routers register routes with.
var verbs = map[string]string{
	"GET": "GET", "POST": "POST", "PUT": "PUT", "PATCH": "PATCH", "DELETE": "DELETE", "HEAD": "HEAD", "OPTIONS": "OPTIONS",
	"Get": "GET", "Post": "POST", "Put": "PUT", "Patch": "PATCH", "Delete": "DELETE", "Head": "HEAD", "Options": "OPTIONS",
	"Any": Any, "All": Any,
}

var httpMethods = map[string]bool{"GET": true, "POST": true, "PUT": true, "PATCH": true, "DELETE": true,
	"HEAD": true, "OPTIONS": true, "CONNECT": true, "TRACE": true}

var listenAddr = regexp.MustCompile(`^[A-Za-z0-9.\-]*:\d{2,5}$`)

type walker struct {
	d       *discovery
	p       *pkg
	imports map[string]*pkg
	// methods holds what a gorilla .Methods(...) said about the
	// HandleFunc call it is chained to.
	methods map[*ast.CallExpr][]string
}

// gorillaMethods finds r.HandleFunc(...).Methods("GET", "POST").
func gorillaMethods(body ast.Node) map[*ast.CallExpr][]string {
	out := map[*ast.CallExpr][]string{}
	ast.Inspect(body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "Methods" {
			return true
		}
		var methods []string
		for _, arg := range call.Args {
			if m, ok := methodOf(arg, nil); ok {
				methods = append(methods, m)
			}
		}
		for x := sel.X; ; {
			inner, ok := x.(*ast.CallExpr)
			if !ok {
				break
			}
			innerSel, ok := inner.Fun.(*ast.SelectorExpr)
			if !ok {
				break
			}
			if innerSel.Sel.Name == "HandleFunc" || innerSel.Sel.Name == "Handle" {
				out[inner] = methods
				break
			}
			x = innerSel.X
		}
		return true
	})
	return out
}

// text resolves an expression to the string it is, when that can be
// told from the source: literals, constants of the package, and those
// joined with +.
func (w *walker) text(e ast.Expr) (string, bool) {
	switch e := e.(type) {
	case *ast.BasicLit:
		if e.Kind == token.STRING {
			s, err := strconv.Unquote(e.Value)
			return s, err == nil
		}
	case *ast.Ident:
		s, ok := w.p.consts[e.Name]
		return s, ok
	case *ast.SelectorExpr:
		if x, ok := e.X.(*ast.Ident); ok {
			if other := w.imports[x.Name]; other != nil {
				s, ok := other.consts[e.Sel.Name]
				return s, ok
			}
		}
	case *ast.ParenExpr:
		return w.text(e.X)
	case *ast.BinaryExpr:
		if e.Op == token.ADD {
			a, ok1 := w.text(e.X)
			b, ok2 := w.text(e.Y)
			return a + b, ok1 && ok2
		}
	}
	return "", false
}

// methodOf reads "GET" or http.MethodGet.
func methodOf(e ast.Expr, w *walker) (string, bool) {
	if sel, ok := e.(*ast.SelectorExpr); ok {
		if m, ok := strings.CutPrefix(sel.Sel.Name, "Method"); ok && httpMethods[strings.ToUpper(m)] {
			return strings.ToUpper(m), true
		}
	}
	if lit, ok := e.(*ast.BasicLit); ok && lit.Kind == token.STRING {
		if s, err := strconv.Unquote(lit.Value); err == nil && httpMethods[strings.ToUpper(s)] {
			return strings.ToUpper(s), true
		}
	}
	if w != nil {
		if s, ok := w.text(e); ok && httpMethods[strings.ToUpper(s)] {
			return strings.ToUpper(s), true
		}
	}
	return "", false
}

func join(prefix, p string) string {
	if p == "" {
		if prefix == "" {
			return "/"
		}
		return prefix
	}
	return strings.TrimRight(prefix, "/") + p
}

func isPath(s string) bool { return s == "" || strings.HasPrefix(s, "/") }

// prefixOf says which prefix the router an expression stands for
// carries. known is false for an expression nothing is known about,
// which is not the same as a known router with no prefix.
func (w *walker) prefixOf(e ast.Expr, env map[string]string) (prefix string, known bool) {
	switch e := e.(type) {
	case *ast.Ident, *ast.SelectorExpr:
		prefix, known = env[types.ExprString(e)]
		return prefix, known
	case *ast.ParenExpr:
		return w.prefixOf(e.X, env)
	case *ast.CallExpr:
		sel, ok := e.Fun.(*ast.SelectorExpr)
		if !ok {
			return "", false
		}
		base, known := w.prefixOf(sel.X, env)
		switch sel.Sel.Name {
		case "Group", "PathPrefix", "Route", "Prefix":
			if len(e.Args) > 0 {
				if s, ok := w.text(e.Args[0]); ok && isPath(s) {
					return join(base, s), true
				}
			}
		}
		// Anything else in a chain — Use, With, Middleware, Subrouter —
		// hands on the router it was called on.
		return base, known
	}
	return "", false
}

func (w *walker) walk(node ast.Node, env map[string]string) {
	ast.Inspect(node, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.AssignStmt:
			// api := r.Group("/api")
			if len(n.Lhs) == len(n.Rhs) {
				for i, rhs := range n.Rhs {
					if _, isCall := rhs.(*ast.CallExpr); !isCall {
						continue
					}
					if prefix, known := w.prefixOf(rhs, env); known || prefix != "" {
						env[types.ExprString(n.Lhs[i])] = prefix
					}
				}
			}
		case *ast.KeyValueExpr:
			// http.Server{Addr: ":8080"}
			if key, ok := n.Key.(*ast.Ident); ok && key.Name == "Addr" {
				if s, ok := w.text(n.Value); ok && listenAddr.MatchString(s) {
					w.d.listen[s] = true
				}
			}
		case *ast.CallExpr:
			return w.call(n, env)
		}
		return true
	})
}

// call looks at one call. It returns false when it has walked the
// arguments itself.
func (w *walker) call(call *ast.CallExpr, env map[string]string) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		w.passOn(call, env)
		return true
	}
	name := sel.Sel.Name
	base, _ := w.prefixOf(sel.X, env)
	args := call.Args

	switch name {
	case "ListenAndServe", "ListenAndServeTLS", "Run", "Listen", "Start":
		if len(args) > 0 {
			if s, ok := w.text(args[0]); ok && listenAddr.MatchString(s) {
				w.d.listen[s] = true
			}
		}
	case "Group", "Route":
		// r.Route("/users", func(r chi.Router) { ... }): inside the
		// literal its parameter is the router, under the prefix.
		if len(args) == 0 {
			break
		}
		lit, ok := args[len(args)-1].(*ast.FuncLit)
		if !ok || len(lit.Type.Params.List) == 0 || len(lit.Type.Params.List[0].Names) == 0 {
			break
		}
		prefix := base
		if len(args) > 1 {
			s, ok := w.text(args[0])
			if !ok || !isPath(s) {
				break
			}
			prefix = join(base, s)
		}
		inner := make(map[string]string, len(env)+1)
		for k, v := range env {
			inner[k] = v
		}
		inner[lit.Type.Params.List[0].Names[0].Name] = prefix
		w.walk(lit.Body, inner)
		return false
	case "HandleFunc", "Handle":
		if len(args) == 2 {
			pattern, ok := w.text(args[0])
			if !ok {
				break
			}
			// net/http since Go 1.22: "GET /users/{id}", and a host
			// may come before the path.
			method := Any
			if m, rest, found := strings.Cut(pattern, " "); found && httpMethods[m] {
				method, pattern = m, strings.TrimSpace(rest)
			}
			if i := strings.Index(pattern, "/"); i > 0 {
				pattern = pattern[i:]
			}
			if !strings.HasPrefix(pattern, "/") {
				break
			}
			methods := w.methods[call]
			if len(methods) == 0 {
				methods = []string{method}
			}
			for _, m := range methods {
				w.route(call, m, join(base, pattern), args[1])
			}
			return true
		}
		fallthrough
	case "Method", "MethodFunc", "Add", "Handler":
		// r.Method("GET", "/x", h), gin's Handle("GET", "/x", h).
		if len(args) >= 3 {
			if m, ok := methodOf(args[0], w); ok {
				if s, ok := w.text(args[1]); ok && isPath(s) {
					w.route(call, m, join(base, s), args[len(args)-1])
				}
			}
		}
	default:
		// A path and at least a handler: http.Get(url) and a cache's
		// Get(key) have one argument, or a first one that is no path.
		if method, ok := verbs[name]; ok && len(args) >= 2 {
			if _, literal := args[len(args)-1].(*ast.BasicLit); !literal {
				if s, ok := w.text(args[0]); ok && isPath(s) {
					w.route(call, method, join(base, s), args[len(args)-1])
					return true
				}
			}
		}
		w.passOn(call, env)
	}
	return true
}

// passOn notes the prefix of a router handed to another function of the
// project: registerUsers(api), where api is r.Group("/api").
func (w *walker) passOn(call *ast.CallExpr, env map[string]string) {
	var fn *ast.FuncDecl
	switch f := call.Fun.(type) {
	case *ast.Ident:
		fn = w.p.funcs[f.Name]
	case *ast.SelectorExpr:
		if x, ok := f.X.(*ast.Ident); ok && w.imports[x.Name] != nil {
			fn = w.imports[x.Name].funcs[f.Sel.Name]
		} else if list := w.p.methods[f.Sel.Name]; len(list) == 1 {
			fn = list[0]
		}
	}
	if fn == nil {
		return
	}
	var params []string
	for _, field := range fn.Type.Params.List {
		if len(field.Names) == 0 {
			params = append(params, "_")
		}
		for _, name := range field.Names {
			params = append(params, name.Name)
		}
	}
	for i, arg := range call.Args {
		if i >= len(params) || params[i] == "_" {
			break
		}
		prefix, _ := w.prefixOf(arg, env)
		if prefix == "" {
			continue
		}
		if w.d.seeds[fn] == nil {
			w.d.seeds[fn] = map[string]string{}
		}
		// Called with two different prefixes, the first seen stays:
		// one answer that is right for some callers beats none.
		if _, seen := w.d.seeds[fn][params[i]]; !seen {
			w.d.seeds[fn][params[i]] = prefix
			w.d.grew = true
		}
	}
}

func (w *walker) route(call *ast.CallExpr, method, routePath string, handler ast.Expr) {
	r := Route{Method: method, Path: routePath, Handler: "func literal"}
	r.File, r.Line = w.d.position(call.Pos())

	// http.HandlerFunc(list), auth(list): what is wrapped is the handler.
	inner := handler
	for {
		c, ok := inner.(*ast.CallExpr)
		if !ok || len(c.Args) != 1 {
			break
		}
		inner = c.Args[0]
	}
	if _, isLit := inner.(*ast.FuncLit); !isLit {
		r.Handler = types.ExprString(handler)
		if len(r.Handler) > 80 {
			r.Handler = r.Handler[:80] + "…"
		}
	}

	var body *ast.BlockStmt
	in := w.p
	switch h := inner.(type) {
	case *ast.FuncLit:
		body = h.Body
		r.HandlerFile, r.HandlerLine = w.d.position(h.Pos())
	case *ast.Ident:
		if fn := w.p.funcs[h.Name]; fn != nil {
			body = fn.Body
			r.HandlerFile, r.HandlerLine = w.d.position(fn.Name.Pos())
		}
	case *ast.SelectorExpr:
		var fn *ast.FuncDecl
		if x, ok := h.X.(*ast.Ident); ok && w.imports[x.Name] != nil {
			in = w.imports[x.Name]
			fn = in.funcs[h.Sel.Name]
		} else if list := w.p.methods[h.Sel.Name]; len(list) == 1 {
			// h.List, where h is a value: found by the method's name
			// when only one type of the package has it.
			fn = list[0]
		}
		if fn != nil {
			body = fn.Body
			r.HandlerFile, r.HandlerLine = w.d.position(fn.Name.Pos())
		}
	}
	if body != nil {
		r.Query, r.Body = inspectHandler(body, in, w.d)
	}
	w.d.routes[r.File+":"+strconv.Itoa(r.Line)+":"+method+":"+routePath] = r
}
