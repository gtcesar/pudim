package search

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Change is one file's contents after a replacement.
type Change struct {
	Path string // absolute
	Text string // the whole new contents
	// Count is how many occurrences were replaced in this file.
	Count int
}

// maxChangedFiles stops a replacement that is clearly a mistake, such as
// replacing "e", before it holds the whole project in memory twice.
const maxChangedFiles = 2000

// PlanReplace works out what replacing every match of q with replacement
// would do, without changing anything: the caller shows the plan, gets the
// user's consent and writes the files.
//
// The same files are considered as in Text. Unlike Text, every match on a
// line counts, not only the first. With q.Regexp the replacement may refer
// to groups as $1 or ${name}; otherwise it is taken literally. Matching is
// per line, so a match never spans lines and line endings are kept.
//
// overlay, if not nil, supplies the text of files held in memory, so
// unsaved editor buffers are what gets replaced, not their stale copies
// on disk.
func PlanReplace(ctx context.Context, root string, q Query, replacement string, overlay func(path string) (string, bool)) ([]Change, error) {
	if strings.ContainsAny(replacement, "\r\n") {
		return nil, fmt.Errorf("%w: the replacement must be one line", ErrBadQuery)
	}
	if _, err := matcher(q); err != nil { // the same validation as a search
		return nil, err
	}
	expr := q.Text
	if !q.Regexp {
		expr = regexp.QuoteMeta(expr)
	}
	if !q.CaseSensitive {
		expr = "(?i)" + expr
	}
	re, err := regexp.Compile(expr)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadQuery, err)
	}

	var changes []Change
	var tooMany bool
	err = walk(ctx, root, func(path string, d fs.DirEntry) bool {
		var data []byte
		if text, ok := "", false; overlay != nil {
			if text, ok = overlay(path); ok {
				data = []byte(text)
			}
		}
		if data == nil {
			if info, err := d.Info(); err != nil || info.Size() > maxFileSize {
				return false
			}
			if data, err = os.ReadFile(path); err != nil {
				return false
			}
		}
		if bytes.IndexByte(data[:min(len(data), 8000)], 0) >= 0 || !utf8.Valid(data) {
			return false
		}
		text, count := replaceLines(string(data), re, replacement, q.Regexp)
		if count == 0 || text == string(data) {
			return false
		}
		if len(changes) == maxChangedFiles {
			tooMany = true
			return true
		}
		changes = append(changes, Change{Path: path, Text: text, Count: count})
		return false
	})
	if err != nil {
		return nil, err
	}
	if tooMany {
		return nil, fmt.Errorf("%w: it would change more than %d files; narrow it down", ErrBadQuery, maxChangedFiles)
	}
	return changes, nil
}

// replaceLines replaces within each line of text separately.
func replaceLines(text string, re *regexp.Regexp, replacement string, expand bool) (string, int) {
	var out strings.Builder
	count := 0
	for len(text) > 0 {
		line, ending := text, ""
		if nl := strings.IndexByte(text, '\n'); nl >= 0 {
			line, ending = text[:nl], "\n"
			text = text[nl+1:]
		} else {
			text = ""
		}
		if strings.HasSuffix(line, "\r") {
			line, ending = line[:len(line)-1], "\r"+ending
		}
		// An empty match (from a pattern like "x*") is not an occurrence.
		n := 0
		for _, loc := range re.FindAllStringIndex(line, -1) {
			if loc[1] > loc[0] {
				n++
			}
		}
		if n > 0 {
			count += n
			replace := func(m string) string {
				if m == "" {
					return m
				}
				if !expand {
					return replacement
				}
				// Expand against this match alone, so $1 is its group.
				sub := re.FindStringSubmatchIndex(m)
				if sub == nil {
					return replacement
				}
				return string(re.ExpandString(nil, replacement, m, sub))
			}
			line = re.ReplaceAllStringFunc(line, replace)
		}
		out.WriteString(line)
		out.WriteString(ending)
	}
	return out.String(), count
}
