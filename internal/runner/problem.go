package runner

import (
	"path/filepath"
	"strconv"
	"strings"
)

// Problem is a compiler diagnostic that points at a source location.
type Problem struct {
	File    string // absolute path
	Line    int    // 1-based
	Column  int    // 1-based; 0 when the compiler gave none
	Message string
}

// ParseProblem recognises a "file.go:line:col: message" line as printed by
// the go command, resolving a relative file against dir. Lines that are not
// diagnostics, such as the "# package" headers, report false.
func ParseProblem(dir, text string) (Problem, bool) {
	// The file name ends at ".go:"; searching for that, rather than the
	// first colon, keeps Windows drive letters and odd paths intact.
	i := strings.Index(text, ".go:")
	if i < 0 {
		return Problem{}, false
	}
	file := strings.TrimSpace(text[:i+3])
	rest := text[i+4:]

	lineStr, rest, ok := strings.Cut(rest, ":")
	if !ok {
		return Problem{}, false
	}
	line, err := strconv.Atoi(lineStr)
	if err != nil || line < 1 || file == "" {
		return Problem{}, false
	}

	// The column is optional: "file.go:3: message" is valid too.
	col := 0
	if colStr, after, ok := strings.Cut(rest, ":"); ok {
		if n, err := strconv.Atoi(colStr); err == nil && n > 0 {
			col, rest = n, after
		}
	}

	if !filepath.IsAbs(file) {
		file = filepath.Join(dir, file)
	}
	return Problem{File: filepath.Clean(file), Line: line, Column: col, Message: strings.TrimSpace(rest)}, true
}
