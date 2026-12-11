// Package modules manages a project's dependencies by driving the go
// command: go list -m, go get and go mod tidy. It never edits go.mod itself.
package modules

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/gtcesar/pudim/internal/process"
)

// Module is one entry of the build list.
type Module struct {
	Path    string `json:"path"`
	Version string `json:"version,omitempty"`
	// Main is true for the project's own module or modules.
	Main bool `json:"main,omitempty"`
	// Indirect is true when no package of the project imports the module
	// directly.
	Indirect bool `json:"indirect,omitempty"`
	// Replace is what a replace directive substitutes: a module path with a
	// version, or a local directory.
	Replace string `json:"replace,omitempty"`
	// Update is the newer version available, filled in only by Updates.
	Update string `json:"update,omitempty" jsonschema:"newer version available; set only when updates were requested"`
	// Retracted is set when the author withdrew the version in use; filled
	// in only by Updates.
	Retracted bool `json:"retracted,omitempty"`
}

// goModule mirrors the JSON printed by "go list -m -json".
type goModule struct {
	Path, Version string
	Main          bool
	Indirect      bool
	Replace       *struct{ Path, Version, Dir string }
	Update        *struct{ Version string }
	Retracted     []string
	Error         *struct{ Err string }
}

// List returns the project's build list: main modules first, then direct
// dependencies, then indirect ones, each group sorted by path. It does not
// use the network.
func List(ctx context.Context, dir string) ([]Module, error) {
	return list(ctx, dir, false)
}

// Updates is List with the Update and Retracted fields filled in. It asks
// the module proxy about every dependency, so it needs the network and can
// take a while on a large project.
func Updates(ctx context.Context, dir string) ([]Module, error) {
	return list(ctx, dir, true)
}

func list(ctx context.Context, dir string, updates bool) ([]Module, error) {
	args := []string{"list", "-m", "-json"}
	if updates {
		// -e: one unreachable module must not hide the others' updates.
		args = append(args, "-u", "-retracted", "-e")
	}
	args = append(args, "all")
	out, err := process.Output(ctx, process.Spec{Name: "go", Args: args, Dir: dir})
	if err != nil {
		return nil, err
	}

	var mods []Module
	dec := json.NewDecoder(bytes.NewReader(out))
	for {
		var g goModule
		if err := dec.Decode(&g); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, fmt.Errorf("modules: go list: %w", err)
		}
		m := Module{Path: g.Path, Version: g.Version, Main: g.Main, Indirect: g.Indirect, Retracted: len(g.Retracted) > 0}
		if g.Replace != nil {
			m.Replace = g.Replace.Path
			if g.Replace.Version != "" {
				m.Replace += "@" + g.Replace.Version
			}
		}
		if g.Update != nil {
			m.Update = g.Update.Version
		}
		mods = append(mods, m)
	}

	rank := func(m Module) int {
		switch {
		case m.Main:
			return 0
		case !m.Indirect:
			return 1
		}
		return 2
	}
	sort.SliceStable(mods, func(i, j int) bool {
		if ri, rj := rank(mods[i]), rank(mods[j]); ri != rj {
			return ri < rj
		}
		return mods[i].Path < mods[j].Path
	})
	return mods, nil
}

// ErrBadSpec means a module argument is not something to hand to go get.
var ErrBadSpec = errors.New("modules: not a valid module path or path@version")

// CheckSpec validates a "path" or "path@version" argument for Get. It is
// deliberately strict: the value reaches a command line, so anything that
// could be read as a flag or is not shaped like a module path is refused.
func CheckSpec(spec string) error {
	path, version, hasVersion := strings.Cut(spec, "@")
	if path == "" || strings.HasPrefix(path, "-") || (hasVersion && version == "") {
		return fmt.Errorf("%w: %q", ErrBadSpec, spec)
	}
	for _, r := range spec {
		ok := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' ||
			strings.ContainsRune("./-_~+@", r)
		if !ok {
			return fmt.Errorf("%w: %q", ErrBadSpec, spec)
		}
	}
	return nil
}

// Get adds a dependency or changes its version with "go get". spec is a
// module or package path, optionally with @version; "path@none" removes it.
// A non-zero exit code is reported in the result, not as an error.
func Get(ctx context.Context, dir, spec string, onLine func(process.Line)) (process.Result, error) {
	if err := CheckSpec(spec); err != nil {
		return process.Result{}, err
	}
	// "--" ends flag parsing, as a second guard after CheckSpec.
	return process.Run(ctx, process.Spec{Name: "go", Args: []string{"get", "--", spec}, Dir: dir}, onLine)
}

// Tidy runs "go mod tidy": it adds the requirements the code needs and
// drops the ones it no longer uses.
func Tidy(ctx context.Context, dir string, onLine func(process.Line)) (process.Result, error) {
	return process.Run(ctx, process.Spec{Name: "go", Args: []string{"mod", "tidy"}, Dir: dir}, onLine)
}
