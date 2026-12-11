// Package runner builds and runs the main packages of a Go project.
//
// Running is always build-then-execute rather than "go run": the compiler's
// output stays separate from the program's, the program's real exit code is
// reported, and stopping kills the program itself instead of a go command
// wrapping it.
package runner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/gtcesar/pudim/internal/process"
	"github.com/gtcesar/pudim/internal/product"
)

// Config says what to build or run.
type Config struct {
	// Dir is the project root; go commands run here.
	Dir string
	// Package is a package pattern relative to Dir, such as "." or
	// "./cmd/server". Empty means ".".
	Package string
	// Args are passed to the program when running.
	Args []string
	// Env holds extra KEY=VALUE entries added to the inherited environment.
	Env []string
	// WorkDir is the directory the program runs in; empty means Dir. The
	// build always happens in Dir.
	WorkDir string
}

func (c Config) workDir() string {
	if c.WorkDir != "" {
		return c.WorkDir
	}
	return c.Dir
}

func (c Config) pkg() string {
	if c.Package == "" {
		return "."
	}
	return c.Package
}

func (c Config) env() []string {
	if len(c.Env) == 0 {
		return nil // inherit
	}
	return append(os.Environ(), c.Env...)
}

// Stage identifies which step produced a line of output.
type Stage int

const (
	StageBuild Stage = iota
	StageRun
)

// Output is one line from the compiler or from the running program.
type Output struct {
	Stage Stage
	process.Line
}

// Result reports how a build or run ended.
type Result struct {
	// BuildFailed is true when compilation failed; the program never ran.
	BuildFailed bool
	// ExitCode is the compiler's when BuildFailed, otherwise the program's.
	ExitCode int
	Duration time.Duration
	// Problems are the compiler diagnostics found in the build output.
	Problems []Problem
}

// MainPackages lists the main packages under dir as patterns relative to it
// ("." or "./cmd/server"), sorted, root first.
func MainPackages(ctx context.Context, dir string) ([]string, error) {
	out, err := process.Output(ctx, process.Spec{
		Name: "go",
		// -e keeps going past packages that do not compile, so a broken
		// project still lists what can be run once fixed.
		Args: []string{"list", "-e", "-f", `{{if eq .Name "main"}}{{.Dir}}{{end}}`, "./..."},
		Dir:  dir,
	})
	if err != nil {
		return nil, err
	}
	// go list prints real paths; compare against the real root.
	root := dir
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		root = real
	}
	var pkgs []string
	for _, line := range strings.Split(string(out), "\n") {
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		rel, err := filepath.Rel(root, line)
		if err != nil {
			continue
		}
		if rel == "." {
			pkgs = append(pkgs, ".")
		} else {
			pkgs = append(pkgs, "./"+filepath.ToSlash(rel))
		}
	}
	sort.Slice(pkgs, func(i, j int) bool {
		if (pkgs[i] == ".") != (pkgs[j] == ".") {
			return pkgs[i] == "."
		}
		return pkgs[i] < pkgs[j]
	})
	return pkgs, nil
}

// Build compiles the package into the file out. An empty out builds without
// keeping the binary, which checks that the package compiles.
func Build(ctx context.Context, cfg Config, out string, onOutput func(Output)) (Result, error) {
	args := []string{"build"}
	if out != "" {
		args = append(args, "-o", out)
	} else {
		args = append(args, "-o", os.DevNull)
	}
	args = append(args, cfg.pkg())

	var problems []Problem
	res, err := process.Run(ctx, process.Spec{Name: "go", Args: args, Dir: cfg.Dir, Env: cfg.env()},
		func(l process.Line) {
			if p, ok := ParseProblem(cfg.Dir, l.Text); ok {
				problems = append(problems, p)
			}
			if onOutput != nil {
				onOutput(Output{Stage: StageBuild, Line: l})
			}
		})
	return Result{
		BuildFailed: res.ExitCode != 0,
		ExitCode:    res.ExitCode,
		Duration:    res.Duration,
		Problems:    problems,
	}, err
}

// Run builds the package and, if that succeeds, executes it in cfg.Dir and
// waits for it to exit. Cancelling ctx stops whichever step is in progress,
// including every process the program started.
//
// onStart, if not nil, is called once the build has succeeded and the
// program is about to be launched; it is the only signal of that transition
// for a program that prints nothing.
func Run(ctx context.Context, cfg Config, onOutput func(Output), onStart func()) (Result, error) {
	bin, err := binaryPath(cfg)
	if err != nil {
		return Result{}, err
	}
	res, err := Build(ctx, cfg, bin, onOutput)
	if err != nil || res.BuildFailed {
		return res, err
	}

	if onStart != nil {
		onStart()
	}
	run, err := process.Run(ctx, process.Spec{Name: bin, Args: cfg.Args, Dir: cfg.workDir(), Env: cfg.env()},
		func(l process.Line) {
			if onOutput != nil {
				onOutput(Output{Stage: StageRun, Line: l})
			}
		})
	res.ExitCode = run.ExitCode
	res.Duration += run.Duration
	return res, err
}

// binaryPath is where Run puts the executable: in the user cache, one stable
// location per project and package, so repeated runs overwrite rather than
// accumulate and nothing is written into the project tree.
func binaryPath(cfg Config) (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	dir, err := filepath.Abs(cfg.Dir)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(dir + "\x00" + cfg.pkg()))
	out := filepath.Join(cache, product.Command, "run", hex.EncodeToString(sum[:8]))
	if err := os.MkdirAll(out, 0o755); err != nil {
		return "", fmt.Errorf("runner: %w", err)
	}

	name := filepath.Base(filepath.Join(dir, filepath.FromSlash(cfg.pkg())))
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(out, name), nil
}
