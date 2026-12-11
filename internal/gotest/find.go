package gotest

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
)

// Func is a function "go test" runs by name: a test, a fuzz target or
// an example.
type Func struct {
	Name string `json:"name"`
	// Line and End are the 1-based lines it starts and ends on.
	Line int `json:"line"`
	End  int `json:"end"`
}

// Funcs lists the functions of a _test.go file's source that
// "go test -run" can choose, in the order they are written. Benchmarks
// are left out: they run with -bench and answer with numbers, not with
// pass or fail. Source that does not parse to its end gives what was
// read before the error.
func Funcs(source []byte) []Func {
	fset := token.NewFileSet()
	file, _ := parser.ParseFile(fset, "x_test.go", source, parser.SkipObjectResolution)
	if file == nil {
		return nil
	}
	var out []Func
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || fn.Body == nil {
			continue
		}
		name := fn.Name.Name
		runnable := false
		for _, prefix := range []string{"Test", "Fuzz", "Example"} {
			// TestX and Test, but not Testing: what follows the prefix
			// does not start with a lower-case letter.
			if rest, ok := strings.CutPrefix(name, prefix); ok && (rest == "" || !(rest[0] >= 'a' && rest[0] <= 'z')) {
				runnable = true
			}
		}
		if !runnable || name == "TestMain" {
			continue
		}
		out = append(out, Func{Name: name, Line: fset.Position(fn.Pos()).Line, End: fset.Position(fn.End()).Line})
	}
	return out
}

// At is the test function a line of a _test.go file is in, if any.
func At(source []byte, line int) (Func, bool) {
	for _, f := range Funcs(source) {
		if line >= f.Line && line <= f.End {
			return f, true
		}
	}
	return Func{}, false
}

// Only is the -run pattern that chooses one function and no other.
func Only(name string) string { return "^" + name + "$" }

// ErrNoTestThere means the position is not inside a test function.
var ErrNoTestThere = errors.New("gotest: no test function at that line")

// AtFile is what to run for the test a line of a _test.go file is in:
// that one function, in the file's package.
func AtFile(file string, line int) (Config, Func, error) {
	if !strings.HasSuffix(file, "_test.go") {
		return Config{}, Func{}, fmt.Errorf("%w: %s is not a _test.go file", ErrNoTestThere, filepath.Base(file))
	}
	source, err := os.ReadFile(file)
	if err != nil {
		return Config{}, Func{}, err
	}
	fn, ok := At(source, line)
	if !ok {
		return Config{}, Func{}, fmt.Errorf("%w: %s:%d", ErrNoTestThere, filepath.Base(file), line)
	}
	return Config{Dir: filepath.Dir(file), Packages: []string{"."}, Run: Only(fn.Name)}, fn, nil
}
