// Command goforge is the GoForge IDE: the desktop application, the CLI and
// the MCP server in one binary, all on the same internal packages.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"goforge/internal/mcp"
	"goforge/internal/ui"
	"goforge/internal/workspace"
)

// version is overridden at release time with -ldflags "-X main.version=...".
var version = "0.0.0-dev"

const usage = `GoForge IDE — Built in Go. Built for Go.

Usage:
  goforge open <path>            open a project directory, or a file in its project
  goforge project inspect [dir]  describe the Go project in dir (JSON)
  goforge mcp serve [dir]        serve MCP over stdio, confined to dir
  goforge version

dir defaults to the current directory.
`

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	arg := func(i int, def string) string {
		if len(args) > i {
			return args[i]
		}
		return def
	}

	switch {
	case len(args) == 2 && args[0] == "open":
		return ui.Run(args[1])

	case len(args) >= 2 && len(args) <= 3 && args[0] == "project" && args[1] == "inspect":
		p, err := workspace.Inspect(ctx, arg(2, "."))
		if err != nil {
			return fail(err)
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(p); err != nil {
			return fail(err)
		}
		return 0

	case len(args) >= 2 && len(args) <= 3 && args[0] == "mcp" && args[1] == "serve":
		srv, err := mcp.NewServer(arg(2, "."), version)
		if err != nil {
			return fail(err)
		}
		// stdout carries the protocol; nothing else may be written to it.
		if err := srv.Run(ctx); err != nil && ctx.Err() == nil {
			return fail(err)
		}
		return 0

	case len(args) == 1 && args[0] == "version":
		fmt.Println("goforge", version)
		return 0

	case len(args) == 1 && (args[0] == "help" || args[0] == "-h" || args[0] == "--help"):
		fmt.Print(usage)
		return 0
	}

	fmt.Fprint(os.Stderr, usage)
	return 2
}

func fail(err error) int {
	fmt.Fprintln(os.Stderr, "goforge:", err)
	return 1
}
