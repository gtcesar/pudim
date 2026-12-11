package workspace

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/gtcesar/pudim/internal/product"
)

// Entry is one item of a directory listing.
type Entry struct {
	Name  string
	Path  string
	IsDir bool
}

// hidden names are never useful in a project tree.
var hidden = map[string]bool{".git": true, ".DS_Store": true, product.ProjectDir: true, product.LegacyProjectDir: true}

// ReadDir lists dir for a project tree: directories first, then files, each
// group sorted case-insensitively. A symlink to a directory counts as a
// directory.
func ReadDir(dir string) ([]Entry, error) {
	des, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	entries := make([]Entry, 0, len(des))
	for _, de := range des {
		if hidden[de.Name()] {
			continue
		}
		e := Entry{Name: de.Name(), Path: filepath.Join(dir, de.Name()), IsDir: de.IsDir()}
		if de.Type()&os.ModeSymlink != 0 {
			// A broken link stays listed, as a file.
			if info, err := os.Stat(e.Path); err == nil {
				e.IsDir = info.IsDir()
			}
		}
		entries = append(entries, e)
	}
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].IsDir != entries[j].IsDir {
			return entries[i].IsDir
		}
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})
	return entries, nil
}

// MaxTextFileSize is the largest file the editor will load.
const MaxTextFileSize = 16 << 20

// ErrNotText means a file cannot be opened in the text editor.
var ErrNotText = errors.New("workspace: not a text file")

// ReadTextFile loads a file for editing. It refuses files that are too large
// or not valid UTF-8, because the editor would corrupt them on save.
func ReadTextFile(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		return "", fmt.Errorf("%w: %s is a directory", ErrNotText, path)
	}
	if info.Size() > MaxTextFileSize {
		return "", fmt.Errorf("%w: %s is larger than %d MB", ErrNotText, path, MaxTextFileSize>>20)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	if !utf8.Valid(data) {
		return "", fmt.Errorf("%w: %s is binary or not UTF-8", ErrNotText, path)
	}
	return string(data), nil
}

// WriteFile replaces the contents of path atomically: the data goes to a
// temporary file in the same directory, which is then renamed over the
// original. A crash mid-save leaves the old file intact. The file's
// permissions are kept, and a symlink is written through, not replaced.
func WriteFile(path string, data []byte) error {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	mode := os.FileMode(0o644)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}

	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"."+product.Command+"-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func(err error) error {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		return cleanup(err)
	}
	if err := tmp.Chmod(mode); err != nil {
		return cleanup(err)
	}
	if err := tmp.Sync(); err != nil {
		return cleanup(err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		os.Remove(tmpName)
		return err
	}
	return nil
}

// FindRoot returns the project root for a file or directory: the nearest
// ancestor holding go.work or go.mod, preferring go.work. With neither, it
// is the directory itself (or the file's directory).
func FindRoot(path string) (string, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	start := path
	if !info.IsDir() {
		start = filepath.Dir(path)
	}
	modRoot := ""
	for dir := start; ; dir = filepath.Dir(dir) {
		if exists(filepath.Join(dir, "go.work")) {
			return dir, nil
		}
		if modRoot == "" && exists(filepath.Join(dir, "go.mod")) {
			modRoot = dir
		}
		if dir == filepath.Dir(dir) {
			break
		}
	}
	if modRoot != "" {
		return modRoot, nil
	}
	return start, nil
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// LocalDir returns the project's directory for state that belongs to this
// machine only, .pudim/local, creating it if needed. The directory
// carries a .gitignore of its own, so what is kept there stays out of
// version control whatever the project's ignore rules say.
func LocalDir(root string) (string, error) {
	dir := product.ProjectPath(root, "local")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	ignore := filepath.Join(dir, ".gitignore")
	if data, err := os.ReadFile(ignore); err != nil || string(data) != "*\n" {
		if err := os.WriteFile(ignore, []byte("*\n"), 0o644); err != nil {
			return "", err
		}
	}
	return dir, nil
}
