package apiclient

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/gtcesar/pudim/internal/product"
	"github.com/gtcesar/pudim/internal/workspace"
)

// Store reads and writes a project's requests. On disk:
//
//	.pudim/api/settings.json
//	.pudim/api/environments/<name>.json
//	.pudim/api/collections/<collection>/collection.json
//	.pudim/api/collections/<collection>/<folder>/folder.json   (optional)
//	.pudim/api/collections/<collection>/<folder>/<request>.json
//	.pudim/local/api-secrets.json     (never shared)
//	.pudim/local/api-history.jsonl    (never shared)
//
// One request per file, so two people editing different requests do not
// conflict and a diff shows exactly what changed.
type Store struct {
	root string
	// guarded is set for a store that acts for somebody other than the
	// user: see OpenGuarded.
	guarded bool
}

// Open returns the store of the project at root. Nothing is created
// until something is saved.
func Open(root string) *Store { return &Store{root: root} }

// OpenGuarded returns a store for a front end that acts for somebody
// other than the user, such as the MCP server. It differs in one thing:
// a request may not upload a hidden file or anything in a hidden folder
// (.env, .git, .ssh). Sent by the user those are the user's business;
// sent by an agent they are a way to carry a credential out.
func OpenGuarded(root string) *Store { return &Store{root: root, guarded: true} }

const (
	collectionFile = "collection.json"
	folderFile     = "folder.json"
)

// ErrNotFound is returned for an id that names nothing.
var ErrNotFound = errors.New("apiclient: not found")

// segment is one part of an id: a file or folder name without surprises.
// Ids come from the user and, over MCP, from agents; this is what keeps
// them inside the store.
var segment = regexp.MustCompile(`^[\pL\pN][\pL\pN ._-]{0,79}$`)

func (s *Store) base() string        { return product.ProjectPath(s.root, "api") }
func (s *Store) collections() string { return filepath.Join(s.base(), "collections") }

// CheckID validates an id such as "shop/users/list": slash-separated
// names, none of them empty, hidden, reserved or climbing out.
func CheckID(id string) error {
	if id == "" {
		return fmt.Errorf("apiclient: empty id")
	}
	for _, part := range strings.Split(id, "/") {
		if !segment.MatchString(part) || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
			return fmt.Errorf("apiclient: %q is not a valid name in %q", part, id)
		}
		if lower := strings.ToLower(part); lower == "collection" || lower == "folder" || strings.HasSuffix(lower, ".json") {
			return fmt.Errorf("apiclient: %q is reserved in %q", part, id)
		}
	}
	return nil
}

// dir is the folder an id names; file is the request file it names.
func (s *Store) dir(id string) (string, error) {
	if err := CheckID(id); err != nil {
		return "", err
	}
	return filepath.Join(s.collections(), filepath.FromSlash(id)), nil
}

func (s *Store) file(id string) (string, error) {
	dir, err := s.dir(id)
	if err != nil {
		return "", err
	}
	if !strings.Contains(id, "/") {
		return "", fmt.Errorf("apiclient: %q names a collection, not a request", id)
	}
	return dir + ".json", nil
}

func readJSON(path string, v any) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, v); err != nil {
		return fmt.Errorf("apiclient: %s is not valid: %w", path, err)
	}
	return nil
}

// writeJSON writes v indented, one field per line, so that diffs stay
// small. The write is atomic.
func writeJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return workspace.WriteFile(path, append(data, '\n'))
}

// Settings returns the project's defaults; a project without the file
// gets the zero value.
func (s *Store) Settings() (Settings, error) {
	var v Settings
	if err := readJSON(filepath.Join(s.base(), "settings.json"), &v); err != nil && !errors.Is(err, ErrNotFound) {
		return v, err
	}
	return v, nil
}

// SaveSettings writes the project's defaults.
func (s *Store) SaveSettings(v Settings) error {
	return writeJSON(filepath.Join(s.base(), "settings.json"), v)
}

// CreateCollection makes a collection. Its id is its name.
func (s *Store) CreateCollection(c Collection) error {
	if strings.Contains(c.Name, "/") {
		return fmt.Errorf("apiclient: a collection name cannot contain a slash")
	}
	dir, err := s.dir(c.Name)
	if err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(dir, collectionFile)); err == nil {
		return fmt.Errorf("apiclient: the collection %q already exists", c.Name)
	}
	if err := c.Auth.validate(); err != nil {
		return err
	}
	return writeJSON(filepath.Join(dir, collectionFile), c)
}

// Collection reads a collection's own file.
func (s *Store) Collection(name string) (Collection, error) {
	var c Collection
	dir, err := s.dir(name)
	if err != nil {
		return c, err
	}
	err = readJSON(filepath.Join(dir, collectionFile), &c)
	if c.Name == "" {
		c.Name = name
	}
	return c, err
}

// SaveCollection rewrites a collection's own file. The name is the
// folder's: renaming goes through Move.
func (s *Store) SaveCollection(c Collection) error {
	dir, err := s.dir(c.Name)
	if err != nil {
		return err
	}
	if err := c.Auth.validate(); err != nil {
		return err
	}
	return writeJSON(filepath.Join(dir, collectionFile), c)
}

// CreateFolder makes a folder inside a collection.
func (s *Store) CreateFolder(id string) error {
	dir, err := s.dir(id)
	if err != nil {
		return err
	}
	if !strings.Contains(id, "/") {
		return fmt.Errorf("apiclient: %q would be a collection; use CreateCollection", id)
	}
	if err := s.requireCollection(id); err != nil {
		return err
	}
	return os.MkdirAll(dir, 0o755)
}

// SaveFolder writes a folder's own settings.
func (s *Store) SaveFolder(id string, f Folder) error {
	if err := s.CreateFolder(id); err != nil {
		return err
	}
	if err := f.Auth.validate(); err != nil {
		return err
	}
	dir, _ := s.dir(id)
	return writeJSON(filepath.Join(dir, folderFile), f)
}

// Folder reads a folder's own settings; a folder that has none gets the
// zero value.
func (s *Store) Folder(id string) (Folder, error) {
	var f Folder
	dir, err := s.dir(id)
	if err != nil {
		return f, err
	}
	if err := readJSON(filepath.Join(dir, folderFile), &f); err != nil && !errors.Is(err, ErrNotFound) {
		return f, err
	}
	return f, nil
}

func (s *Store) requireCollection(id string) error {
	name, _, _ := strings.Cut(id, "/")
	if _, err := os.Stat(filepath.Join(s.collections(), name, collectionFile)); err != nil {
		return fmt.Errorf("apiclient: there is no collection %q: %w", name, ErrNotFound)
	}
	return nil
}

// Request reads one request.
func (s *Store) Request(id string) (*Request, error) {
	path, err := s.file(id)
	if err != nil {
		return nil, err
	}
	var r Request
	if err := readJSON(path, &r); err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, fmt.Errorf("apiclient: no request %q: %w", id, ErrNotFound)
		}
		return nil, err
	}
	if r.Name == "" {
		r.Name = id[strings.LastIndex(id, "/")+1:]
	}
	return &r, nil
}

// SaveRequest writes a request at id, creating the folders on the way.
// The collection must exist.
func (s *Store) SaveRequest(id string, r *Request) error {
	path, err := s.file(id)
	if err != nil {
		return err
	}
	if err := s.requireCollection(id); err != nil {
		return err
	}
	if err := r.validateShape(); err != nil {
		return err
	}
	out := *r
	out.Method = strings.ToUpper(out.Method)
	if out.Name == "" {
		out.Name = id[strings.LastIndex(id, "/")+1:]
	}
	return writeJSON(path, &out)
}

// Delete removes a request, or a folder or collection with everything in
// it. Front ends confirm before calling this for anything but a request.
func (s *Store) Delete(id string) error {
	dir, err := s.dir(id)
	if err != nil {
		return err
	}
	if info, err := os.Stat(dir); err == nil && info.IsDir() {
		return os.RemoveAll(dir)
	}
	if err := os.Remove(dir + ".json"); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("apiclient: nothing called %q: %w", id, ErrNotFound)
		}
		return err
	}
	return nil
}

// Move renames or moves a request, a folder or a collection. It never
// overwrites.
func (s *Store) Move(from, to string) error {
	src, err := s.dir(from)
	if err != nil {
		return err
	}
	dst, err := s.dir(to)
	if err != nil {
		return err
	}
	isCollection := !strings.Contains(from, "/")
	if isCollection != !strings.Contains(to, "/") {
		return fmt.Errorf("apiclient: a collection stays a collection, and only a collection can be one")
	}
	if info, err := os.Stat(src); err != nil || !info.IsDir() {
		src, dst = src+".json", dst+".json"
		if _, err := os.Stat(src); err != nil {
			return fmt.Errorf("apiclient: nothing called %q: %w", from, ErrNotFound)
		}
	}
	if !isCollection {
		if err := s.requireCollection(to); err != nil {
			return err
		}
	}
	if _, err := os.Lstat(dst); err == nil {
		return fmt.Errorf("apiclient: %q already exists", to)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if err := os.Rename(src, dst); err != nil {
		return err
	}
	if isCollection {
		// The collection's file carries its name.
		if c, err := s.Collection(to); err == nil {
			c.Name = to
			return s.SaveCollection(c)
		}
	}
	return nil
}

// Duplicate copies a request next to itself and returns the copy's id.
func (s *Store) Duplicate(id string) (string, error) {
	r, err := s.Request(id)
	if err != nil {
		return "", err
	}
	for n := 2; n < 1000; n++ {
		copyID := fmt.Sprintf("%s %d", id, n)
		path, err := s.file(copyID)
		if err != nil {
			return "", err
		}
		if _, err := os.Stat(path); err == nil {
			continue
		}
		dup := *r
		dup.Name = fmt.Sprintf("%s %d", r.Name, n)
		return copyID, s.SaveRequest(copyID, &dup)
	}
	return "", fmt.Errorf("apiclient: too many copies of %q", id)
}

// Tree lists every collection with its folders and requests, sorted by
// name, folders first.
func (s *Store) Tree() ([]*Node, error) {
	entries, err := os.ReadDir(s.collections())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []*Node
	for _, e := range entries {
		if !e.IsDir() || CheckID(e.Name()) != nil {
			continue
		}
		if _, err := os.Stat(filepath.Join(s.collections(), e.Name(), collectionFile)); err != nil {
			continue
		}
		node := &Node{ID: e.Name(), Name: e.Name(), Kind: "collection"}
		node.Children = s.children(e.Name())
		out = append(out, node)
	}
	return out, nil
}

func (s *Store) children(id string) []*Node {
	entries, err := os.ReadDir(filepath.Join(s.collections(), filepath.FromSlash(id)))
	if err != nil {
		return nil
	}
	var folders, requests []*Node
	for _, e := range entries {
		name := e.Name()
		switch {
		case e.IsDir():
			if CheckID(name) != nil {
				continue
			}
			child := id + "/" + name
			folders = append(folders, &Node{ID: child, Name: name, Kind: "folder", Children: s.children(child)})
		case strings.HasSuffix(name, ".json") && name != collectionFile && name != folderFile:
			child := id + "/" + strings.TrimSuffix(name, ".json")
			// A file somebody edited by hand into something unreadable
			// is left out rather than failing the whole tree.
			r, err := s.Request(child)
			if err != nil {
				continue
			}
			requests = append(requests, &Node{ID: child, Name: r.Name, Kind: "request", Method: r.Method, URL: r.URL})
		}
	}
	byName := func(n []*Node) {
		sort.Slice(n, func(i, j int) bool { return strings.ToLower(n[i].Name) < strings.ToLower(n[j].Name) })
	}
	byName(folders)
	byName(requests)
	return append(folders, requests...)
}

// RequestIDs lists every request under id (a collection or folder), in
// tree order: what a runner goes through.
func (s *Store) RequestIDs(id string) ([]string, error) {
	if _, err := s.dir(id); err != nil {
		return nil, err
	}
	var out []string
	var walk func(nodes []*Node)
	walk = func(nodes []*Node) {
		for _, n := range nodes {
			if n.Kind == "request" {
				out = append(out, n.ID)
			}
			walk(n.Children)
		}
	}
	walk(s.children(id))
	return out, nil
}

// InheritedAuth finds the authentication a request uses when its own
// says inherit: the nearest folder that sets one, then the collection.
// It returns nil when nothing sets any.
func (s *Store) InheritedAuth(id string) *Auth {
	parts := strings.Split(id, "/")
	for n := len(parts) - 1; n >= 1; n-- {
		dir := filepath.Join(s.collections(), filepath.Join(parts[:n]...))
		var auth *Auth
		if n == 1 {
			var c Collection
			if readJSON(filepath.Join(dir, collectionFile), &c) == nil {
				auth = c.Auth
			}
		} else {
			var f Folder
			if readJSON(filepath.Join(dir, folderFile), &f) == nil {
				auth = f.Auth
			}
		}
		if auth != nil && auth.Type != "" && auth.Type != AuthInherit {
			return auth
		}
	}
	return nil
}
