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
