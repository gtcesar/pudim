package ui

import (
	"sort"

	"github.com/gtcesar/pudim/internal/lsp"
	"github.com/gtcesar/pudim/internal/runner"
)

// problem is one row of the Problems list, whatever reported it.
type problem struct {
	File    string
	Line    int // 1-based
	Column  int // 1-based; 0 when unknown
	Message string
	Warning bool
	// ColumnUTF16 says Column counts UTF-16 units (gopls) rather than
	// bytes (the compiler).
	ColumnUTF16 bool
}

// problemSet merges the two sources of problems: gopls, which reports
// continuously as the user types, and the compiler, which reports once per
// build. gopls is the fresher of the two, so wherever it has spoken about a
// file since the last build, the build's problems for that file are dropped.
type problemSet struct {
	live  map[string][]problem
	build []problem
}

// setLive replaces gopls's diagnostics for one file.
func (s *problemSet) setLive(file string, diags []lsp.Diagnostic) {
	if s.live == nil {
		s.live = map[string][]problem{}
	}
	var list []problem
	for _, d := range diags {
		// Hints and informational notes are editor decoration, not problems.
		if d.Severity != lsp.SeverityError && d.Severity != lsp.SeverityWarning {
			continue
		}
		list = append(list, problem{
			File:        file,
			Line:        d.Range.Start.Line + 1,
			Column:      d.Range.Start.Character + 1,
			Message:     d.Message,
			Warning:     d.Severity == lsp.SeverityWarning,
			ColumnUTF16: true,
		})
	}
	if len(list) == 0 {
		delete(s.live, file)
	} else {
		s.live[file] = list
	}

	kept := s.build[:0]
	for _, p := range s.build {
		if p.File != file {
			kept = append(kept, p)
		}
	}
	s.build = kept
}

// setBuild replaces the compiler's problems with those of a new build.
func (s *problemSet) setBuild(problems []runner.Problem) {
	s.build = nil
	for _, p := range problems {
		s.build = append(s.build, problem{File: p.File, Line: p.Line, Column: p.Column, Message: p.Message})
	}
}

// list returns every problem to show: errors before warnings, then by file
// and position. A build problem on a line gopls already reports is omitted.
func (s *problemSet) list() []problem {
	type key struct {
		file string
		line int
	}
	seen := map[key]bool{}
	var out []problem
	for _, list := range s.live {
		for _, p := range list {
			seen[key{p.File, p.Line}] = true
			out = append(out, p)
		}
	}
	for _, p := range s.build {
		if !seen[key{p.File, p.Line}] {
			out = append(out, p)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		switch {
		case a.Warning != b.Warning:
			return !a.Warning
		case a.File != b.File:
			return a.File < b.File
		case a.Line != b.Line:
			return a.Line < b.Line
		}
		return a.Column < b.Column
	})
	return out
}
