// Package workspace answers questions about a Go project on disk by asking
// the go command, never by parsing go.mod itself.
package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/gtcesar/pudim/internal/process"
)

// Module is one module of a project. A project has more than one only when
// it is a go.work workspace.
type Module struct {
	Path      string `json:"path"`
	Dir       string `json:"dir"`
	GoMod     string `json:"goMod"`
	GoVersion string `json:"goVersion" jsonschema:"the go directive of go.mod"`
}

// Project describes a Go project and the toolchain that would build it.
type Project struct {
	Dir     string   `json:"dir"`
	Modules []Module `json:"modules"`
	// Toolchain is the Go version that actually runs in Dir, after the go
	// and toolchain directives and GOTOOLCHAIN are applied.
	Toolchain string            `json:"toolchain"`
	Env       map[string]string `json:"env" jsonschema:"selected go env values in effect for this project"`
}

// envKeys are the go env values reported by Inspect. GOPROXY, GOPRIVATE and
// GOFLAGS are left out on purpose: proxy URLs and flags can embed
// credentials, and this result is handed to MCP clients.
var envKeys = []string{
	"GOVERSION", "GOROOT", "GOPATH", "GOMODCACHE", "GOOS", "GOARCH",
	"CGO_ENABLED", "GOTOOLCHAIN", "GOMOD", "GOWORK",
}

// ErrNotGoProject means dir is not inside a Go module or workspace.
var ErrNotGoProject = errors.New("workspace: not a Go module or workspace")

// Inspect reports the modules and toolchain of the Go project at dir.
func Inspect(ctx context.Context, dir string) (*Project, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}

	envOut, err := process.Output(ctx, process.Spec{
		Name: "go", Args: append([]string{"env", "-json"}, envKeys...), Dir: dir,
	})
	if err != nil {
		return nil, err
	}
	env := map[string]string{}
	if err := json.Unmarshal(envOut, &env); err != nil {
		return nil, fmt.Errorf("workspace: go env: %w", err)
	}

	// GOMOD is empty or os.DevNull outside a module; a workspace root has no
	// go.mod of its own but sets GOWORK.
	if gomod := env["GOMOD"]; (gomod == "" || gomod == os.DevNull) && env["GOWORK"] == "" {
		return nil, fmt.Errorf("%w: %s", ErrNotGoProject, dir)
	}

	// In a workspace this prints one JSON object per module, concatenated.
	listOut, err := process.Output(ctx, process.Spec{
		Name: "go", Args: []string{"list", "-m", "-json"}, Dir: dir,
	})
	if err != nil {
		return nil, err
	}
	p := &Project{Dir: dir, Toolchain: env["GOVERSION"], Env: env}
	dec := json.NewDecoder(bytes.NewReader(listOut))
	for {
		var m struct{ Path, Dir, GoMod, GoVersion string }
		if err := dec.Decode(&m); err == io.EOF {
			break
		} else if err != nil {
			return nil, fmt.Errorf("workspace: go list: %w", err)
		}
		p.Modules = append(p.Modules, Module(m))
	}
	return p, nil
}
