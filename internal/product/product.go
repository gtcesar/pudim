// Package product is the one place that says what this program is called.
// Every name a user, an operating system or an MCP client sees comes from
// here, so renaming the product again means editing this file (and the
// module path and cmd directory, which Go fixes in source).
//
// Internal identifiers that nobody outside the code sees, such as CSS
// class names and C helper names, carry the technical name as plain text
// and are not routed through this package.
package product

import (
	"os"
	"path/filepath"
)

const (
	// Name is the product as people read it.
	Name = "Pudim"
	// Command is the technical name: the executable, the folder under the
	// user's configuration and cache directories, and the prefix of
	// temporary files.
	Command = "pudim"
	// MCPServer is the name the MCP server announces to its clients.
	MCPServer = "pudim-mcp"
	// AppID identifies the application to the desktop: the GTK
	// application id on Linux, the bundle identifier on macOS, the
	// AppUserModelID on Windows.
	AppID = "br.com.tibras.pudim"

	Publisher = "TIBRAS"
	Website   = "https://github.com/gtcesar/pudim"
	License   = "MIT"
	// Tagline is the short line under the name; Slogan the longer one.
	Tagline     = "Native Go IDE"
	Slogan      = "Built in Go. Built for Go."
	Description = "A lightweight, native, open-source IDE built exclusively for Go developers."

	// ProjectDir is the folder the IDE keeps inside each project.
	ProjectDir = ".pudim"

	envPrefix = "PUDIM_"
)

// Getenv reads one of the program's own environment variables, named
// without the prefix: Getenv("NO_SPLASH") reads PUDIM_NO_SPLASH.
func Getenv(name string) string { return os.Getenv(envPrefix + name) }

// EnvName is the full name of one of the program's environment variables.
func EnvName(name string) string { return envPrefix + name }

// UserConfigDir is where the program keeps per-user state.
func UserConfigDir() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, Command), nil
}

// ProjectPath is a path inside the project's own folder:
// ProjectPath(root, "local", "session.json").
//
// A project last opened under the product's earlier name still has its
// folder under that name; the first call for such a project renames it,
// so run configurations, breakpoints and the session carry over. See
// legacy.go.
func ProjectPath(root string, elem ...string) string {
	dir := filepath.Join(root, ProjectDir)
	adopt(filepath.Join(root, LegacyProjectDir), dir)
	return filepath.Join(append([]string{dir}, elem...)...)
}
