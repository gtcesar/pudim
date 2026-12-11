// Package search finds text in the files of a project.
package search

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Query says what to look for.
type Query struct {
	Text          string
	Regexp        bool // Text is a Go regular expression, matched per line
	CaseSensitive bool
	// MaxResults stops the search early; 0 means DefaultMax.
	MaxResults int
}

// Match is one occurrence. Only the first on each line is reported.
type Match struct {
	File string `json:"file"` // absolute path
	Line int    `json:"line"` // 1-based
	// Column is the 1-based byte offset of the match in its line.
	Column int `json:"column"`
	// Text is the line, with long lines cut around the match.
	Text string `json:"text"`
}

// Result is what a search found.
type Result struct {
	Matches []Match `json:"matches"`
	// Truncated means MaxResults was reached and there may be more.
	Truncated bool `json:"truncated"`
	// Files is how many files were read.
	Files int `json:"files"`
}

const (
	// DefaultMax and HardMax bound the number of matches.
	DefaultMax = 500
	HardMax    = 5000
	// maxFileSize skips files too large to be source code.
	maxFileSize = 2 << 20
	maxLineShow = 240
)

// ErrBadQuery means the query is empty or its regular expression is invalid.
var ErrBadQuery = errors.New("search: invalid query")

// skipDirs are directories whose contents are never the user's own source.
var skipDirs = map[string]bool{"vendor": true, "node_modules": true}

// Text searches the files under root.
//
// Hidden files and directories (names starting with a dot) are not read.
// That keeps .git out of the results and, on purpose, .env files and the
// like: search results reach MCP clients, and those files hold secrets.
// Symbolic links are not followed, so a search never leaves root. Binary
// files and files over 2 MB are skipped.
func Text(ctx context.Context, root string, q Query) (Result, error) {
	match, err := matcher(q)
	if err != nil {
		return Result{}, err
	}
	limit := q.MaxResults
	if limit <= 0 {
		limit = DefaultMax
	}
	limit = min(limit, HardMax)

	var res Result
	err = walk(ctx, root, func(path string, d fs.DirEntry) bool {
		if info, err := d.Info(); err != nil || info.Size() > maxFileSize {
			return false
		}
		res.Files++
		return searchFile(path, match, limit, &res)
	})
	return res, err
}

// walk calls visit for every regular file under root that the rules in
// Text's comment let through, until visit returns true or ctx ends.
func walk(ctx context.Context, root string, visit func(path string, d fs.DirEntry) (stop bool)) error {
	walkErr := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			// An unreadable directory is skipped, not fatal.
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		name := d.Name()
		if path != root && strings.HasPrefix(name, ".") {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if skipDirs[name] {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		if visit(path, d) {
			return fs.SkipAll
		}
		return nil
	})
	if walkErr != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return walkErr
}

// matcher returns a function reporting where in a line the query matches,
// as a byte range, or -1.
func matcher(q Query) (func(line []byte) (int, int), error) {
	if q.Text == "" || strings.ContainsAny(q.Text, "\r\n") {
		return nil, fmt.Errorf("%w: it must be one non-empty line", ErrBadQuery)
	}
	if q.Regexp {
		expr := q.Text
		if !q.CaseSensitive {
			expr = "(?i)" + expr
		}
		re, err := regexp.Compile(expr)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrBadQuery, err)
		}
		return func(line []byte) (int, int) {
			if loc := re.FindIndex(line); loc != nil && loc[1] > loc[0] {
				return loc[0], loc[1]
			}
			return -1, -1
		}, nil
	}
	if q.CaseSensitive {
		needle := []byte(q.Text)
		return func(line []byte) (int, int) {
			if i := bytes.Index(line, needle); i >= 0 {
				return i, i + len(needle)
			}
			return -1, -1
		}, nil
	}
	// Quoting the text and letting regexp fold case handles non-ASCII
	// letters, which lowering both sides byte-wise would get wrong.
	re := regexp.MustCompile("(?i)" + regexp.QuoteMeta(q.Text))
	return func(line []byte) (int, int) {
		if loc := re.FindIndex(line); loc != nil {
			return loc[0], loc[1]
		}
		return -1, -1
	}, nil
}

// searchFile appends the file's matches and reports whether the limit was
// reached.
func searchFile(path string, match func([]byte) (int, int), limit int, res *Result) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()

	r := bufio.NewReaderSize(f, 64*1024)
	// A NUL byte near the start marks a binary file.
	if head, _ := r.Peek(8000); bytes.IndexByte(head, 0) >= 0 {
		return false
	}
	for n := 1; ; n++ {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 {
			line = bytes.TrimRight(line, "\r\n")
			if start, end := match(line); start >= 0 && utf8.Valid(line) {
				if len(res.Matches) >= limit {
					res.Truncated = true
					return true
				}
				res.Matches = append(res.Matches, Match{File: path, Line: n, Column: start + 1, Text: excerpt(line, start, end)})
			}
		}
		if err != nil {
			// End of file, or a read error: either way this file is done.
			return false
		}
	}
}

// excerpt returns the line for display. A long line is cut to a window
// around the match, on rune boundaries.
func excerpt(line []byte, start, end int) string {
	if len(line) <= maxLineShow {
		return strings.TrimSpace(string(line))
	}
	from := max(start-maxLineShow/3, 0)
	to := min(from+maxLineShow, len(line))
	for from > 0 && !utf8.RuneStart(line[from]) {
		from--
	}
	for to < len(line) && !utf8.RuneStart(line[to]) {
		to++
	}
	out := strings.TrimSpace(string(line[from:to]))
	if from > 0 {
		out = "…" + out
	}
	if to < len(line) {
		out += "…"
	}
	return out
}
