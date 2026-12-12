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

	"github.com/gtcesar/pudim/internal/workspace"
)

// Change is one file's contents after a replacement.
type Change struct {
	Path string // absolute
	Old  string // the contents the change was worked out from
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
		changes = append(changes, Change{Path: path, Old: string(data), Text: text, Count: count})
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

// WriteChanges puts a plan on disk, all of it or none: a file that is no
// longer what the plan was made from stops it before anything is written.
func WriteChanges(changes []Change) error {
	plan := make([]workspace.Change, len(changes))
	for i, c := range changes {
		plan[i] = workspace.Change{Path: c.Path, Old: c.Old, New: c.Text}
	}
	return workspace.Apply(plan)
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
		// Groups are expanded against the line the match was found in:
		// a match taken out of its line no longer satisfies \b or ^.
		var b strings.Builder
		last, n := 0, 0
		for _, loc := range re.FindAllStringSubmatchIndex(line, -1) {
			if loc[1] == loc[0] {
				continue
			}
			b.WriteString(line[last:loc[0]])
			if expand {
				b.Write(re.ExpandString(nil, replacement, line, loc))
			} else {
				b.WriteString(replacement)
			}
			last = loc[1]
			n++
		}
		if n > 0 {
			count += n
			b.WriteString(line[last:])
			line = b.String()
		}
		out.WriteString(line)
		out.WriteString(ending)
	}
	return out.String(), count
}
