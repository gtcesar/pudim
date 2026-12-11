package search

import (
	"context"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
)

// maxFilesScanned bounds how much of a huge tree one query looks at.
const maxFilesScanned = 200000

// Files finds files under root by name, for "open file" prompts. It
// returns paths relative to root with forward slashes, best match first,
// at most max of them (0 means 50), and whether there were more.
//
// A file matches when the query's characters appear in its path in order,
// ignoring case; a query that is a piece of the file name ranks above one
// that is a piece of the path, which ranks above scattered letters. The
// same files are left out as in Text: hidden ones, vendor, node_modules.
func Files(ctx context.Context, root, query string, max int) ([]string, bool, error) {
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" || strings.ContainsAny(query, "\r\n") {
		return nil, false, fmt.Errorf("%w: it must be one non-empty line", ErrBadQuery)
	}
	if max <= 0 {
		max = 50
	}
	type hit struct {
		path string
		rank int
	}
	var hits []hit
	scanned := 0
	err := walk(ctx, root, func(path string, _ fs.DirEntry) bool {
		scanned++
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return false
		}
		rel = filepath.ToSlash(rel)
		if rank := fileRank(strings.ToLower(rel), query); rank >= 0 {
			hits = append(hits, hit{rel, rank})
		}
		return scanned >= maxFilesScanned
	})
	if err != nil {
		return nil, false, err
	}
	sort.SliceStable(hits, func(i, j int) bool {
		a, b := hits[i], hits[j]
		if a.rank != b.rank {
			return a.rank < b.rank
		}
		// The closer the file name is to just the query, the better.
		if la, lb := len(a.path)-strings.LastIndexByte(a.path, '/'), len(b.path)-strings.LastIndexByte(b.path, '/'); la != lb {
			return la < lb
		}
		if len(a.path) != len(b.path) {
			return len(a.path) < len(b.path)
		}
		return a.path < b.path
	})
	truncated := len(hits) > max
	if truncated {
		hits = hits[:max]
	}
	out := make([]string, len(hits))
	for i, h := range hits {
		out[i] = h.path
	}
	return out, truncated, nil
}

// fileRank scores a lower-cased relative path against a lower-cased
// query: lower is better, -1 is no match.
func fileRank(rel, query string) int {
	base := rel[strings.LastIndexByte(rel, '/')+1:]
	switch {
	case strings.HasPrefix(base, query):
		return 0
	case strings.Contains(base, query):
		return 1
	case strings.Contains(rel, query):
		return 2
	}
	// Letters in order, anywhere: "uiwin" finds internal/ui/window.go.
	i := 0
	for j := 0; j < len(rel) && i < len(query); j++ {
		if rel[j] == query[i] {
			i++
		}
	}
	if i == len(query) {
		return 3
	}
	return -1
}
