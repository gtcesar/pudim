// Package toolchain reports on the Go installation and the official tools
// the IDE relies on, and installs those tools with "go install".
//
// It never changes the Go installation itself, PATH or any shell
// configuration. Installing a tool writes one binary into the directory
// "go install" uses (GOBIN, or GOPATH/bin), and only when asked to.
package toolchain

import (
	"context"
	"debug/buildinfo"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/gtcesar/pudim/internal/process"
)

// Tool is an external program the IDE uses.
type Tool struct {
	Name string `json:"name"`
	// Package is what "go install" takes, without a version.
	Package string `json:"package"`
	Purpose string `json:"purpose"`
}

// Tools are the tools the IDE knows how to use, all from the Go project
// or, for the debugger, the one the Go project points to.
var Tools = []Tool{
	{"gopls", "golang.org/x/tools/gopls", "completion, diagnostics, navigation and refactoring"},
	{"dlv", "github.com/go-delve/delve/cmd/dlv", "debugger"},
	{"govulncheck", "golang.org/x/vuln/cmd/govulncheck", "known-vulnerability check of dependencies"},
}

// Lookup returns the known tool called name.
func Lookup(name string) (Tool, bool) {
	for _, t := range Tools {
		if t.Name == name {
			return t, true
		}
	}
	return Tool{}, false
}

// ErrNotFound means a tool is not installed anywhere Find looks.
var ErrNotFound = errors.New("toolchain: tool not found")

// Env describes the Go installation in use.
type Env struct {
	// Go is the path of the go command; empty when it is not on PATH.
	Go      string `json:"go"`
	Version string `json:"version"`
	GOROOT  string `json:"goroot"`
	GOPATH  string `json:"gopath"`
	GOOS    string `json:"goos"`
	GOARCH  string `json:"goarch"`
	// BinDir is where "go install" puts binaries.
	BinDir string `json:"binDir"`
	// BinDirOnPath says whether a shell would find tools installed there.
	// The IDE finds them either way.
	BinDirOnPath bool `json:"binDirOnPath"`
}

// Environment asks the go command about itself. dir matters because a
// project's go.mod can select a different toolchain version.
func Environment(ctx context.Context, dir string) (Env, error) {
	var env Env
	goBin, err := exec.LookPath("go")
	if err != nil {
		return env, errors.New("toolchain: the go command is not on PATH; install Go from https://go.dev/dl/")
	}
	env.Go = goBin
	out, err := process.Output(ctx, process.Spec{
		Name: "go", Dir: dir,
		Args: []string{"env", "-json", "GOVERSION", "GOROOT", "GOPATH", "GOBIN", "GOOS", "GOARCH"},
	})
	if err != nil {
		return env, err
	}
	var v struct{ GOVERSION, GOROOT, GOPATH, GOBIN, GOOS, GOARCH string }
	if err := json.Unmarshal(out, &v); err != nil {
		return env, fmt.Errorf("toolchain: go env: %w", err)
	}
	env.Version, env.GOROOT, env.GOPATH, env.GOOS, env.GOARCH = v.GOVERSION, v.GOROOT, v.GOPATH, v.GOOS, v.GOARCH
	env.BinDir = v.GOBIN
	if env.BinDir == "" {
		if first := filepath.SplitList(v.GOPATH); len(first) > 0 {
			env.BinDir = filepath.Join(first[0], "bin")
		}
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir != "" && filepath.Clean(dir) == filepath.Clean(env.BinDir) {
			env.BinDirOnPath = true
		}
	}
	return env, nil
}

// Find locates an executable. PATH is tried first, then the places
// "go install" puts binaries: GOBIN and the bin directory of each GOPATH
// entry. The fallback matters because those directories are often missing
// from PATH, always so for an application launched from a desktop rather
// than a shell.
func Find(ctx context.Context, name string) (string, error) {
	if path, err := exec.LookPath(name); err == nil {
		return path, nil
	}
	file := name
	if runtime.GOOS == "windows" {
		file += ".exe"
	}
	var dirs []string
	if out, err := process.Output(ctx, process.Spec{Name: "go", Args: []string{"env", "-json", "GOBIN", "GOPATH"}}); err == nil {
		var v struct{ GOBIN, GOPATH string }
		if json.Unmarshal(out, &v) == nil {
			if v.GOBIN != "" {
				dirs = append(dirs, v.GOBIN)
			}
			for _, gopath := range filepath.SplitList(v.GOPATH) {
				dirs = append(dirs, filepath.Join(gopath, "bin"))
			}
		}
	}
	if home, err := os.UserHomeDir(); err == nil {
		// The default GOPATH, for when the go command itself is not on PATH.
		dirs = append(dirs, filepath.Join(home, "go", "bin"))
	}
	for _, dir := range dirs {
		candidate := filepath.Join(dir, file)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("%w: %s", ErrNotFound, name)
}

// Status is a tool and what is known about its installed copy.
type Status struct {
	Tool
	Installed bool `json:"installed"`
	// Path is the executable; empty when not installed.
	Path string `json:"path,omitempty"`
	// Version is the module version it was built from, such as v0.24.0,
	// or "(devel)" for a local build. Empty when it cannot be read.
	Version string `json:"version,omitempty"`
	// BuiltWith is the Go version that compiled it.
	BuiltWith string `json:"builtWith,omitempty"`
}

// Inspect reports every known tool. Versions are read from the build
// information inside the binaries; nothing is executed.
func Inspect(ctx context.Context) []Status {
	out := make([]Status, 0, len(Tools))
	for _, t := range Tools {
		out = append(out, inspect(ctx, t))
	}
	return out
}

func inspect(ctx context.Context, t Tool) Status {
	st := Status{Tool: t}
	path, err := Find(ctx, t.Name)
	if err != nil {
		return st
	}
	st.Installed, st.Path = true, path
	if info, err := buildinfo.ReadFile(path); err == nil {
		st.Version, st.BuiltWith = info.Main.Version, info.GoVersion
	}
	return st
}

// ErrBadVersion means a version is not something "go install" should be
// given.
var ErrBadVersion = errors.New("toolchain: invalid version")

// A version query: "latest", or a semantic version with optional
// pre-release. Nothing that could be read as a flag or a path.
var versionQuery = regexp.MustCompile(`^(latest|v[0-9]+(\.[0-9]+){0,2}(-[0-9A-Za-z.]+)?)$`)

// Install runs "go install <package>@<version>" and reports the tool's
// state afterwards. version defaults to "latest". This downloads from the
// network through the user's Go proxy settings and replaces the tool's
// binary in the go bin directory; callers must have the user's consent.
func Install(ctx context.Context, t Tool, version string, onLine func(string)) (Status, error) {
	if version == "" {
		version = "latest"
	}
	if !versionQuery.MatchString(version) {
		return Status{Tool: t}, fmt.Errorf("%w: %q", ErrBadVersion, version)
	}
	var last string
	res, err := process.Run(ctx, process.Spec{Name: "go", Args: []string{"install", t.Package + "@" + version}},
		func(l process.Line) {
			if strings.TrimSpace(l.Text) != "" {
				last = l.Text
			}
			if onLine != nil {
				onLine(l.Text)
			}
		})
	if err != nil {
		return Status{Tool: t}, err
	}
	if res.ExitCode != 0 {
		if last == "" {
			last = fmt.Sprintf("exit code %d", res.ExitCode)
		}
		return inspect(ctx, t), fmt.Errorf("toolchain: go install %s failed: %s", t.Name, last)
	}
	return inspect(ctx, t), nil
}
