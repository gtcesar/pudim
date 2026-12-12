package workspace

import (
	"errors"
	"fmt"
	"io"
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
	return WriteThrough(path, func(w io.Writer) error {
		_, err := w.Write(data)
		return err
	})
}

// WriteThrough is WriteFile for contents that are produced as they are
// written, such as an export: if write fails, the file that was there is
// still there, whole.
func WriteThrough(path string, write func(w io.Writer) error) error {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	mode := os.FileMode(0o644)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}
	return replace(path, mode, write)
}

// WriteFileMode replaces path atomically and gives it mode, whatever it
// had: for the program's own files, some of which must stay private.
func WriteFileMode(path string, data []byte, mode os.FileMode) error {
	return replace(path, mode, func(w io.Writer) error {
		_, err := w.Write(data)
		return err
	})
}

// replace writes beside path and renames. The temporary file's name is
// unique, so two writers of the same file do not share it: the last
// rename wins, and neither reads the other's half.
func replace(path string, mode os.FileMode, write func(w io.Writer) error) error {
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
	if err := write(tmp); err != nil {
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

// Change is one file's contents before and after a change that was
// worked out in advance: a rename, a quick fix, a replacement.
type Change struct {
	Path string
	Old  string // what the change was worked out from
	New  string
}

// ErrChanged means a file is no longer what a change was worked out
// from: somebody else, an agent or another editor, wrote it meanwhile.
var ErrChanged = errors.New("workspace: the file changed since this was worked out")

// Unchanged reports ErrChanged if a file on disk is not what its change
// was worked out from. Nothing is written.
func Unchanged(changes []Change) error {
	for _, c := range changes {
		data, err := os.ReadFile(c.Path)
		if err != nil {
			return err
		}
		if string(data) != c.Old {
			return fmt.Errorf("%w: %s", ErrChanged, c.Path)
		}
	}
	return nil
}

// Apply writes every change or none. All files are compared with what
// the changes were worked out from before the first is touched, and if
// a write fails part way the files already written are put back.
//
// Known limitation: the comparison and the writes are not one step. A
// program that writes a file in the instant between them is overwritten.
func Apply(changes []Change) error {
	if err := Unchanged(changes); err != nil {
		return fmt.Errorf("%w; nothing was written", err)
	}
	for i, c := range changes {
		err := WriteFile(c.Path, []byte(c.New))
		if err == nil {
			continue
		}
		var stuck []string
		for _, done := range changes[:i] {
			if WriteFile(done.Path, []byte(done.Old)) != nil {
				stuck = append(stuck, done.Path)
			}
		}
		if len(stuck) > 0 {
			return fmt.Errorf("%w; these files were changed and could not be put back: %s", err, strings.Join(stuck, ", "))
		}
		return fmt.Errorf("%w; the files already written were put back", err)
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
