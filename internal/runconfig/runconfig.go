// Package runconfig stores a project's run configurations: named ways of
// starting one of its programs, with arguments, environment and working
// directory.
//
// A configuration is split across two files. .goforge/run.json is meant to
// be committed and holds everything except the values of environment
// variables, of which it keeps only the names. The values live in
// .goforge/local/run-env.json, which is private to this machine: database
// passwords and API keys are what people put in a run environment, and they
// must not travel with the repository.
package runconfig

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

	"goforge/internal/runner"
)

// Config is one run configuration.
type Config struct {
	Name string
	// Package is the main package, relative to the project: "." or
	// "./cmd/server".
	Package string
	Args    []string
	// WorkDir is where the program runs, relative to the project root;
	// empty means the root.
	WorkDir string
	// Env maps variable names to values. A name whose value is empty is
	// kept in the shared file as a reminder but not set when running.
	Env map[string]string
}

// ErrInvalid means a configuration cannot be saved or run as it is.
var ErrInvalid = errors.New("runconfig: invalid configuration")

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// Validate checks one configuration.
func (c Config) Validate() error {
	bad := func(format string, a ...any) error {
		return fmt.Errorf("%w %q: %s", ErrInvalid, c.Name, fmt.Sprintf(format, a...))
	}
	if strings.TrimSpace(c.Name) != c.Name || c.Name == "" || len(c.Name) > 64 {
		return bad("the name must be 1 to 64 characters with no space at either end")
	}
	for _, r := range c.Name {
		if r < 0x20 || r == 0x7f {
			return bad("the name contains a control character")
		}
	}
	if err := runner.CheckPackage(c.Package, false); err != nil {
		return bad("%v", err)
	}
	if c.WorkDir != "" {
		clean := filepath.ToSlash(filepath.Clean(c.WorkDir))
		if filepath.IsAbs(c.WorkDir) || clean == ".." || strings.HasPrefix(clean, "../") {
			return bad("the working directory must be inside the project")
		}
	}
	for _, a := range c.Args {
		if strings.ContainsRune(a, 0) {
			return bad("an argument contains a NUL byte")
		}
	}
	for k, v := range c.Env {
		if !envName.MatchString(k) {
			return bad("%q is not a valid environment variable name", k)
		}
		if strings.ContainsRune(v, 0) {
			return bad("the value of %s contains a NUL byte", k)
		}
	}
	return nil
}

// Runner turns the configuration into what internal/runner executes.
func (c Config) Runner(root string) (runner.Config, error) {
	if err := c.Validate(); err != nil {
		return runner.Config{}, err
	}
	rc := runner.Config{Dir: root, Package: c.Package, Args: c.Args}
	if c.WorkDir != "" {
		// Resolved now, with links followed: the check in Validate is
		// about the text, this one about where it really leads.
		realRoot, err := filepath.EvalSymlinks(root)
		if err != nil {
			return runner.Config{}, err
		}
		dir, err := filepath.EvalSymlinks(filepath.Join(root, c.WorkDir))
		if err != nil {
			return runner.Config{}, fmt.Errorf("%w %q: working directory: %v", ErrInvalid, c.Name, err)
		}
		if rel, err := filepath.Rel(realRoot, dir); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return runner.Config{}, fmt.Errorf("%w %q: the working directory leads outside the project", ErrInvalid, c.Name)
		}
		rc.WorkDir = dir
	}
	names := make([]string, 0, len(c.Env))
	for k, v := range c.Env {
		if v != "" {
			names = append(names, k)
		}
	}
	sort.Strings(names)
	for _, k := range names {
		rc.Env = append(rc.Env, k+"="+c.Env[k])
	}
	return rc, nil
}

// Unset lists the variables the configuration names but has no value for
// on this machine, sorted.
func (c Config) Unset() []string {
	var out []string
	for k, v := range c.Env {
		if v == "" {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

// Find returns the configuration called name.
func Find(configs []Config, name string) (Config, bool) {
	for _, c := range configs {
		if c.Name == name {
			return c, true
		}
	}
	return Config{}, false
}

type sharedFile struct {
	Configurations []sharedConfig `json:"configurations"`
}

type sharedConfig struct {
	Name    string   `json:"name"`
	Package string   `json:"package"`
	Args    []string `json:"args,omitempty"`
	WorkDir string   `json:"workDir,omitempty"`
	// Env lists variable names only. Values are never written here.
	Env []string `json:"env,omitempty"`
}

func sharedPath(root string) string { return filepath.Join(root, ".goforge", "run.json") }
func localPath(root string) string  { return filepath.Join(root, ".goforge", "local", "run-env.json") }

func readJSON(path string, v any) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, v); err != nil {
		return fmt.Errorf("runconfig: %s is not valid: %w", path, err)
	}
	return nil
}

// Load reads the project's configurations, with the environment values
// this machine has for them. A project without any yields none.
func Load(root string) ([]Config, error) {
	configs, err := LoadShared(root)
	if err != nil {
		return nil, err
	}
	values := map[string]map[string]string{}
	if err := readJSON(localPath(root), &values); err != nil {
		return nil, err
	}
	for i := range configs {
		for k := range configs[i].Env {
			configs[i].Env[k] = values[configs[i].Name][k]
		}
	}
	return configs, nil
}

// LoadShared reads only the committed file: every Env value is empty. It
// is what to use when the result leaves the machine's trust, as over MCP.
func LoadShared(root string) ([]Config, error) {
	var f sharedFile
	if err := readJSON(sharedPath(root), &f); err != nil {
		return nil, err
	}
	configs := make([]Config, 0, len(f.Configurations))
	for _, s := range f.Configurations {
		c := Config{Name: s.Name, Package: s.Package, Args: s.Args, WorkDir: s.WorkDir, Env: map[string]string{}}
		for _, k := range s.Env {
			c.Env[k] = ""
		}
		// The file is hand-editable and comes from the repository:
		// drop what does not validate rather than run it.
		if c.Validate() == nil {
			configs = append(configs, c)
		}
	}
	return configs, nil
}

// Save replaces the project's configurations.
func Save(root string, configs []Config) error {
	seen := map[string]bool{}
	f := sharedFile{Configurations: []sharedConfig{}}
	values := map[string]map[string]string{}
	for _, c := range configs {
		if err := c.Validate(); err != nil {
			return err
		}
		if seen[c.Name] {
			return fmt.Errorf("%w %q: the name is used twice", ErrInvalid, c.Name)
		}
		seen[c.Name] = true
		s := sharedConfig{Name: c.Name, Package: c.Package, Args: c.Args, WorkDir: c.WorkDir}
		for k, v := range c.Env {
			s.Env = append(s.Env, k)
			if v != "" {
				if values[c.Name] == nil {
					values[c.Name] = map[string]string{}
				}
				values[c.Name][k] = v
			}
		}
		sort.Strings(s.Env)
		f.Configurations = append(f.Configurations, s)
	}

	local := filepath.Dir(localPath(root))
	if err := os.MkdirAll(local, 0o700); err != nil {
		return err
	}
	// Whatever the project's own .gitignore says, this directory keeps
	// itself out of version control.
	if err := os.WriteFile(filepath.Join(local, ".gitignore"), []byte("*\n"), 0o644); err != nil {
		return err
	}
	if err := writeJSON(localPath(root), values, 0o600); err != nil {
		return err
	}
	return writeJSON(sharedPath(root), f, 0o644)
}

func writeJSON(path string, v any, mode os.FileMode) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), mode); err != nil {
		return err
	}
	if err := os.Chmod(tmp, mode); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// SplitArgs splits a command line the way a shell would for simple cases:
// whitespace separates, single and double quotes group, and a backslash
// takes the next character literally outside single quotes. Nothing is
// expanded: no variables, globs or substitutions.
func SplitArgs(line string) ([]string, error) {
	var args []string
	var cur strings.Builder
	inArg := false
	quote := rune(0)
	escaped := false
	for _, r := range line {
		switch {
		case escaped:
			cur.WriteRune(r)
			escaped = false
		case r == '\\' && quote != '\'':
			escaped, inArg = true, true
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '"' || r == '\'':
			quote, inArg = r, true
		case r == ' ' || r == '\t' || r == '\n':
			if inArg {
				args = append(args, cur.String())
				cur.Reset()
				inArg = false
			}
		default:
			cur.WriteRune(r)
			inArg = true
		}
	}
	if quote != 0 {
		return nil, fmt.Errorf("%w: a %c quote is not closed", ErrInvalid, quote)
	}
	if escaped {
		return nil, fmt.Errorf("%w: a backslash at the end escapes nothing", ErrInvalid)
	}
	if inArg {
		args = append(args, cur.String())
	}
	return args, nil
}

// JoinArgs is the inverse of SplitArgs: a line that splits back into args.
func JoinArgs(args []string) string {
	quoted := make([]string, len(args))
	for i, a := range args {
		if a != "" && !strings.ContainsAny(a, " \t\n\"'\\") {
			quoted[i] = a
			continue
		}
		quoted[i] = `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(a) + `"`
	}
	return strings.Join(quoted, " ")
}
