package workspace

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Errors of the file operations. Callers show them to the user as they are.
var (
	ErrOutside = errors.New("workspace: path is outside the project")
	ErrBadName = errors.New("workspace: not a valid file name")
	ErrExists  = errors.New("workspace: a file with that name already exists")
)

// CheckName reports whether name can be one element of a path: not empty,
// not "." or "..", free of separators and control characters, and without
// the leading or trailing space that makes a file hard to see or type.
func CheckName(name string) error {
	bad := func(why string) error { return fmt.Errorf("%w: %q %s", ErrBadName, name, why) }
	switch {
	case name == "":
		return fmt.Errorf("%w: it is empty", ErrBadName)
	case name == "." || name == "..":
		return bad("is not a name")
	case len(name) > 255:
		return bad("is too long")
	case strings.TrimSpace(name) != name:
		return bad("starts or ends with a space")
	}
	for _, r := range name {
		if r == '/' || r == '\\' || r == ':' || r < 0x20 || r == 0x7f {
			return bad("contains a character that is not allowed")
		}
	}
	return nil
}

// within reports whether path, which need not exist yet, lies inside root
// once symbolic links in its existing part are resolved. A directory link
// pointing out of the project must not become a way to write out of it.
func within(root, path string) error {
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	// Resolve the deepest ancestor that exists; the rest is plain names.
	existing, rest := filepath.Clean(path), ""
	for {
		if _, err := os.Lstat(existing); err == nil {
			break
		}
		parent := filepath.Dir(existing)
		if parent == existing {
			return fmt.Errorf("%w: %s", ErrOutside, path)
		}
		rest = filepath.Join(filepath.Base(existing), rest)
		existing = parent
	}
	real, err := filepath.EvalSymlinks(existing)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(realRoot, filepath.Join(real, rest))
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("%w: %s", ErrOutside, path)
	}
	return nil
}

// target validates "name inside dir" for a new file or directory. name may
// use slashes to name something in a subdirectory that does not exist yet.
func target(root, dir, name string) (string, error) {
	elems := strings.Split(name, "/")
	for _, e := range elems {
		if err := CheckName(e); err != nil {
			return "", err
		}
	}
	path := filepath.Join(append([]string{dir}, elems...)...)
	if err := within(root, path); err != nil {
		return "", err
	}
	if _, err := os.Lstat(path); err == nil {
		return "", fmt.Errorf("%w: %s", ErrExists, name)
	}
	return path, nil
}

// CreateFile creates an empty file called name in dir and returns its path.
// It never replaces an existing file.
func CreateFile(root, dir, name string) (string, error) {
	path, err := target(root, dir, name)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return "", err
	}
	return path, f.Close()
}

// CreateDir creates a directory called name in dir and returns its path.
func CreateDir(root, dir, name string) (string, error) {
	path, err := target(root, dir, name)
	if err != nil {
		return "", err
	}
	return path, os.MkdirAll(path, 0o755)
}

// Rename gives the file or directory at path a new name in the same
// directory and returns the new path. It never replaces another file.
func Rename(root, path, newName string) (string, error) {
	if err := CheckName(newName); err != nil {
		return "", err
	}
	if err := CheckRemovable(root, path); err != nil {
		return "", err
	}
	old, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	dest := filepath.Join(filepath.Dir(path), newName)
	if err := within(root, dest); err != nil {
		return "", err
	}
	// On a case-insensitive file system "a.go" and "A.go" are one file;
	// changing only the case is a rename, not a collision.
	if other, err := os.Lstat(dest); err == nil && !os.SameFile(old, other) {
		return "", fmt.Errorf("%w: %s", ErrExists, newName)
	}
	return dest, os.Rename(path, dest)
}

// Remove deletes the file or directory at path for good, with everything
// in it. Front ends should prefer the system trash and confirm first.
func Remove(root, path string) error {
	if err := CheckRemovable(root, path); err != nil {
		return err
	}
	return os.RemoveAll(path)
}

// CheckRemovable reports whether path is something inside the project that
// may be renamed or deleted: not the root itself, and not reached through a
// link that leads outside. A link pointing out of the project is refused
// too, a limitation accepted to keep the check simple.
func CheckRemovable(root, path string) error {
	if err := within(root, path); err != nil {
		return err
	}
	if filepath.Clean(path) == filepath.Clean(root) {
		return fmt.Errorf("%w: the project folder itself cannot be changed here", ErrOutside)
	}
	return nil
}
