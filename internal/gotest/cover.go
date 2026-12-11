package gotest

import (
	"bufio"
	"bytes"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Coverage is which statements the tests of a run executed.
type Coverage struct {
	// Percent is the share of statements executed, of every file listed.
	Percent    float64        `json:"percent"`
	Covered    int            `json:"covered"`
	Statements int            `json:"statements"`
	Files      []FileCoverage `json:"files"`
}

// FileCoverage is one source file's part.
type FileCoverage struct {
	// File is the absolute path, or the import path and file name when
	// the package's folder could not be found.
	File       string  `json:"file"`
	Percent    float64 `json:"percent"`
	Covered    int     `json:"covered"`
	Statements int     `json:"statements"`
	Blocks     []Block `json:"blocks,omitempty"`
}

// Block is a run of statements that execute together, and how many
// times they did. Lines and columns start at 1; the end is exclusive.
type Block struct {
	StartLine  int `json:"startLine"`
	StartCol   int `json:"startCol"`
	EndLine    int `json:"endLine"`
	EndCol     int `json:"endCol"`
	Statements int `json:"statements"`
	Count      int `json:"count"`
}

// LineState is what the tests did with a line.
type LineState int

const (
	// Uncounted lines hold no statement: comments, declarations, braces.
	Uncounted LineState = iota
	Hit
	Missed
	// Partly is a line with statements that ran and statements that did
	// not, such as a condition and the branch after it.
	Partly
)

// Lines says, for each line of the file that holds a statement, whether
// the tests ran it. A block covers its lines whole, except that its
// first and last line, which it usually shares with its neighbours, are
// partly covered when another block on them says otherwise.
func (f FileCoverage) Lines() map[int]LineState {
	out := map[int]LineState{}
	for _, b := range f.Blocks {
		state := Missed
		if b.Count > 0 {
			state = Hit
		}
		end := b.EndLine
		// A block that ends at the start of a line does not reach it.
		if b.EndCol <= 1 && end > b.StartLine {
			end--
		}
		for l := b.StartLine; l <= end; l++ {
			if old, seen := out[l]; seen && old != state {
				out[l] = Partly
			} else if !seen {
				out[l] = state
			}
		}
	}
	return out
}

// MissedRanges are the runs of lines no test executed, as [first, last]
// pairs: what there is to say about a file in a few numbers.
func (f FileCoverage) MissedRanges() [][2]int {
	lines := f.Lines()
	var missed []int
	for l, s := range lines {
		if s == Missed {
			missed = append(missed, l)
		}
	}
	sort.Ints(missed)
	var out [][2]int
	for _, l := range missed {
		if n := len(out); n > 0 && out[n-1][1] == l-1 {
			out[n-1][1] = l
		} else {
			out = append(out, [2]int{l, l})
		}
	}
	return out
}

// parseProfile reads what "go test -coverprofile" writes. dirs maps an
// import path to its folder. A file named twice (the same package
// tested from two) keeps, for each block, the larger count.
func parseProfile(data []byte, dirs map[string]string) *Coverage {
	type key struct {
		file           string
		sl, sc, el, ec int
	}
	blocks := map[key]Block{}
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "mode:") {
			continue
		}
		// name.go:12.34,15.2 3 1
		colon := strings.LastIndex(line, ":")
		if colon < 0 {
			continue
		}
		fields := strings.Fields(line[colon+1:])
		if len(fields) != 3 {
			continue
		}
		from, to, ok := strings.Cut(fields[0], ",")
		if !ok {
			continue
		}
		pos := func(s string) (int, int, bool) {
			l, c, ok := strings.Cut(s, ".")
			ln, err1 := strconv.Atoi(l)
			cn, err2 := strconv.Atoi(c)
			return ln, cn, ok && err1 == nil && err2 == nil
		}
		sl, scol, ok1 := pos(from)
		el, ecol, ok2 := pos(to)
		stmts, err1 := strconv.Atoi(fields[1])
		count, err2 := strconv.Atoi(fields[2])
		if !ok1 || !ok2 || err1 != nil || err2 != nil {
			continue
		}
		k := key{line[:colon], sl, scol, el, ecol}
		if old, seen := blocks[k]; !seen || count > old.Count {
			blocks[k] = Block{StartLine: sl, StartCol: scol, EndLine: el, EndCol: ecol, Statements: stmts, Count: count}
		}
	}
	files := map[string]*FileCoverage{}
	for k, b := range blocks {
		name := k.file
		if dir := dirs[path.Dir(name)]; dir != "" {
			name = filepath.Join(dir, path.Base(name))
		}
		f := files[name]
		if f == nil {
			f = &FileCoverage{File: name}
			files[name] = f
		}
		f.Blocks = append(f.Blocks, b)
		f.Statements += b.Statements
		if b.Count > 0 {
			f.Covered += b.Statements
		}
	}
	c := &Coverage{}
	for _, f := range files {
		sort.Slice(f.Blocks, func(i, j int) bool {
			a, b := f.Blocks[i], f.Blocks[j]
			return a.StartLine < b.StartLine || a.StartLine == b.StartLine && a.StartCol < b.StartCol
		})
		f.Percent = percent(f.Covered, f.Statements)
		c.Covered += f.Covered
		c.Statements += f.Statements
		c.Files = append(c.Files, *f)
	}
	sort.Slice(c.Files, func(i, j int) bool { return c.Files[i].File < c.Files[j].File })
	c.Percent = percent(c.Covered, c.Statements)
	return c
}

// percent is covered of total with one decimal; nothing to cover is 0.
func percent(covered, total int) float64 {
	if total == 0 {
		return 0
	}
	return float64(covered*1000/total) / 10
}
