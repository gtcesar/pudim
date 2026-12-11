package debug

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"

	"github.com/gtcesar/pudim/internal/product"
)

// Breakpoints are one person's, on one machine: they live in the
// project's .pudim/local folder, which Git ignores.
func breakpointsPath(root string) string {
	return product.ProjectPath(root, "local", "breakpoints.json")
}

// LoadBreakpoints reads the saved breakpoints: file, relative to root with
// forward slashes, to its 1-based lines in order. A missing or unreadable
// file is no breakpoints.
func LoadBreakpoints(root string) map[string][]int {
	out := map[string][]int{}
	data, err := os.ReadFile(breakpointsPath(root))
	if err != nil {
		return out
	}
	var saved map[string][]int
	if json.Unmarshal(data, &saved) != nil {
		return out
	}
	for file, lines := range saved {
		if clean := normalize(lines); len(clean) > 0 && filepath.IsLocal(filepath.FromSlash(file)) {
			out[file] = clean
		}
	}
	return out
}

// SaveBreakpoints writes them; with none left the file is removed.
func SaveBreakpoints(root string, breaks map[string][]int) error {
	saved := map[string][]int{}
	for file, lines := range breaks {
		if clean := normalize(lines); len(clean) > 0 {
			saved[file] = clean
		}
	}
	path := breakpointsPath(root)
	if len(saved) == 0 {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	data, err := json.MarshalIndent(saved, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	// The folder ignores itself, so nothing personal is committed.
	if ignore := filepath.Join(filepath.Dir(path), ".gitignore"); !exists(ignore) {
		if err := os.WriteFile(ignore, []byte("*\n"), 0o644); err != nil {
			return err
		}
	}
	return os.WriteFile(path, append(data, '\n'), 0o644)
}

// normalize sorts lines and drops repeats and anything below 1.
func normalize(lines []int) []int {
	seen := map[int]bool{}
	var out []int
	for _, l := range lines {
		if l >= 1 && !seen[l] {
			seen[l] = true
			out = append(out, l)
		}
	}
	sort.Ints(out)
	return out
}

// Toggle adds line to lines, or removes it if it is there.
func Toggle(lines []int, line int) []int {
	for i, l := range lines {
		if l == line {
			return append(append([]int{}, lines[:i]...), lines[i+1:]...)
		}
	}
	return normalize(append(append([]int{}, lines...), line))
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// Conditions are kept beside the breakpoints, in a file of their own so
// that the breakpoints file stays what older versions read: file to
// line to the Go expression that has to be true for the stop.

func conditionsPath(root string) string {
	return product.ProjectPath(root, "local", "breakpoint-conditions.json")
}

// LoadConditions reads the saved conditions. One for a line that has no
// breakpoint is kept and does nothing.
func LoadConditions(root string) map[string]map[int]string {
	out := map[string]map[int]string{}
	data, err := os.ReadFile(conditionsPath(root))
	if err != nil {
		return out
	}
	var saved map[string]map[int]string
	if json.Unmarshal(data, &saved) != nil {
		return out
	}
	for file, lines := range saved {
		if !filepath.IsLocal(filepath.FromSlash(file)) {
			continue
		}
		for line, cond := range lines {
			if line >= 1 && cond != "" {
				if out[file] == nil {
					out[file] = map[int]string{}
				}
				out[file][line] = cond
			}
		}
	}
	return out
}

// SaveConditions writes the conditions of the lines that have a
// breakpoint in breaks, and forgets the others.
func SaveConditions(root string, breaks map[string][]int, conds map[string]map[int]string) error {
	saved := map[string]map[int]string{}
	for file, lines := range breaks {
		for _, l := range lines {
			if c := conds[file][l]; c != "" {
				if saved[file] == nil {
					saved[file] = map[int]string{}
				}
				saved[file][l] = c
			}
		}
	}
	path := conditionsPath(root)
	if len(saved) == 0 {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	data, err := json.MarshalIndent(saved, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if ignore := filepath.Join(filepath.Dir(path), ".gitignore"); !exists(ignore) {
		if err := os.WriteFile(ignore, []byte("*\n"), 0o644); err != nil {
			return err
		}
	}
	return os.WriteFile(path, append(data, '\n'), 0o644)
}

// Spots joins lines and their conditions into what a session is given.
func Spots(lines []int, conds map[int]string) []Spot {
	out := make([]Spot, len(lines))
	for i, l := range lines {
		out[i] = Spot{Line: l, Condition: conds[l]}
	}
	return out
}
