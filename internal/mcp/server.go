// Package mcp exposes GoForge's internal services as a Model Context
// Protocol server. Tools here are thin adapters: the work is done by the
// same packages the GUI and the CLI call.
package mcp

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"goforge/internal/modules"
	"goforge/internal/workspace"
)

// Server is an MCP server confined to one workspace root. Every path a
// client supplies is resolved and checked against the root before any tool
// touches the file system; the check lives here, in the backend, so no
// client or UI setting can bypass it.
type Server struct {
	root string
	sdk  *sdk.Server
}

// NewServer returns a server that may only operate inside root.
func NewServer(root, version string) (*Server, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	// Resolve symlinks once so later containment checks compare real paths.
	if root, err = filepath.EvalSymlinks(root); err != nil {
		return nil, fmt.Errorf("mcp: workspace root: %w", err)
	}
	if info, err := os.Stat(root); err != nil || !info.IsDir() {
		return nil, fmt.Errorf("mcp: workspace root %s is not a directory", root)
	}

	s := &Server{
		root: root,
		sdk:  sdk.NewServer(&sdk.Implementation{Name: "goforge", Version: version}, nil),
	}
	sdk.AddTool(s.sdk, &sdk.Tool{
		Name: "project_inspect",
		Description: "Describe the Go project in the workspace: its modules, their go directives, " +
			"the Go toolchain that would build it, and the relevant go env values.",
		Annotations: &sdk.ToolAnnotations{Title: "Inspect Go project", ReadOnlyHint: true, IdempotentHint: true},
	}, s.projectInspect)
	sdk.AddTool(s.sdk, &sdk.Tool{
		Name: "module_list",
		Description: "List the Go modules the project depends on, with versions, whether each is a direct " +
			"or indirect dependency, and any replace directive. With updates=true it also reports newer " +
			"versions and retractions, which contacts the module proxy and is slower.",
		Annotations: &sdk.ToolAnnotations{Title: "List Go module dependencies", ReadOnlyHint: true, IdempotentHint: true},
	}, s.moduleList)
	return s, nil
}

// Run serves over stdio until the client disconnects or ctx is cancelled.
func (s *Server) Run(ctx context.Context) error {
	return s.sdk.Run(ctx, &sdk.StdioTransport{})
}

// resolve maps a client-supplied path to a real path inside the workspace
// root. An empty path means the root itself. Relative paths are taken from
// the root. Anything that lands outside the root, including through a
// symlink, is refused.
func (s *Server) resolve(path string) (string, error) {
	if path == "" {
		return s.root, nil
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(s.root, path)
	}
	real, err := filepath.EvalSymlinks(filepath.Clean(path))
	if err != nil {
		return "", fmt.Errorf("path %q: %w", path, err)
	}
	rel, err := filepath.Rel(s.root, real)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path %q is outside the authorized workspace %s", path, s.root)
	}
	return real, nil
}

type projectInspectInput struct {
	Dir string `json:"dir,omitempty" jsonschema:"directory to inspect, absolute or relative to the workspace root; defaults to the root"`
}

func (s *Server) projectInspect(ctx context.Context, _ *sdk.CallToolRequest, in projectInspectInput) (*sdk.CallToolResult, *workspace.Project, error) {
	dir, err := s.resolve(in.Dir)
	if err != nil {
		return nil, nil, err
	}
	p, err := workspace.Inspect(ctx, dir)
	if err != nil {
		return nil, nil, err
	}
	return nil, p, nil
}

type moduleListInput struct {
	Dir     string `json:"dir,omitempty" jsonschema:"module directory, absolute or relative to the workspace root; defaults to the root"`
	Updates bool   `json:"updates,omitempty" jsonschema:"also check the module proxy for newer versions and retractions"`
}

type moduleListOutput struct {
	Modules []modules.Module `json:"modules"`
}

func (s *Server) moduleList(ctx context.Context, _ *sdk.CallToolRequest, in moduleListInput) (*sdk.CallToolResult, *moduleListOutput, error) {
	dir, err := s.resolve(in.Dir)
	if err != nil {
		return nil, nil, err
	}
	list := modules.List
	if in.Updates {
		list = modules.Updates
	}
	mods, err := list(ctx, dir)
	if err != nil {
		return nil, nil, err
	}
	return nil, &moduleListOutput{Modules: mods}, nil
}
