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
	"goforge/internal/modules"
	"goforge/internal/process"
	"goforge/internal/runner"
	"goforge/internal/ui"
	"goforge/internal/workspace"
)

// version is overridden at release time with -ldflags "-X main.version=...".
var version = "0.0.0-dev"

const usage = `GoForge IDE — Built in Go. Built for Go.

Usage:
  goforge open <path>            open a project directory, or a file in its project
  goforge run [pkg] [-- args]    build and run a main package of the project here
  goforge build [pkg]            check that a package compiles
  goforge modules list [-u]      list dependencies (JSON); -u also checks for updates
  goforge modules get <mod[@v]>  add a dependency or change its version (@none removes)
  goforge modules tidy           add missing and drop unused requirements
  goforge project inspect [dir]  describe the Go project in dir (JSON)
  goforge mcp serve [dir]        serve MCP over stdio, confined to dir
  goforge version

dir defaults to the current directory, pkg to ".".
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

	case len(args) >= 1 && args[0] == "run":
		pkg, progArgs, ok := splitRunArgs(args[1:])
		if !ok {
			break
		}
		res, err := runner.Run(ctx, runner.Config{Dir: ".", Package: pkg, Args: progArgs}, printOutput, nil)
		return exitCode(ctx, res, err)

	case (len(args) == 1 || len(args) == 2) && args[0] == "build":
		res, err := runner.Build(ctx, runner.Config{Dir: ".", Package: arg(1, "")}, "", printOutput)
		return exitCode(ctx, res, err)

	case len(args) >= 2 && args[0] == "modules":
		toStderr := func(l process.Line) { fmt.Fprintln(os.Stderr, l.Text) }
		switch {
		case args[1] == "list" && (len(args) == 2 || len(args) == 3 && args[2] == "-u"):
			list := modules.List
			if len(args) == 3 {
				list = modules.Updates
			}
			mods, err := list(ctx, ".")
			if err != nil {
				return fail(err)
			}
			return printJSON(mods)
		case args[1] == "get" && len(args) == 3:
			res, err := modules.Get(ctx, ".", args[2], toStderr)
			if err != nil {
				return fail(err)
			}
			return res.ExitCode
		case args[1] == "tidy" && len(args) == 2:
			res, err := modules.Tidy(ctx, ".", toStderr)
			if err != nil {
				return fail(err)
			}
			return res.ExitCode
		}

	case len(args) >= 2 && len(args) <= 3 && args[0] == "project" && args[1] == "inspect":
		p, err := workspace.Inspect(ctx, arg(2, "."))
		if err != nil {
			return fail(err)
		}
		return printJSON(p)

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

func printJSON(v any) int {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return fail(err)
	}
	return 0
}

func fail(err error) int {
	fmt.Fprintln(os.Stderr, "goforge:", err)
	return 1
}

// splitRunArgs parses "[pkg] [-- args...]".
func splitRunArgs(args []string) (pkg string, progArgs []string, ok bool) {
	for i, a := range args {
		if a == "--" {
			progArgs = args[i+1:]
			args = args[:i]
			break
		}
	}
	switch len(args) {
	case 0:
		return "", progArgs, true
	case 1:
		return args[0], progArgs, true
	}
	return "", nil, false
}

// printOutput sends compiler output and the program's stderr to our stderr,
// and the program's stdout to our stdout, so the command pipes like the
// program itself would.
func printOutput(o runner.Output) {
	if o.Stage == runner.StageRun && o.Stream == process.Stdout {
		fmt.Println(o.Text)
		return
	}
	fmt.Fprintln(os.Stderr, o.Text)
}

func exitCode(ctx context.Context, res runner.Result, err error) int {
	if ctx.Err() != nil {
		return 130 // interrupted
	}
	if err != nil {
		return fail(err)
	}
	return res.ExitCode
}
