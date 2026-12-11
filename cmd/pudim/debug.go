package main

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/gtcesar/pudim/internal/debug"
	"github.com/gtcesar/pudim/internal/runner"
)

// runDebug handles "pudim debug [pkg] --break file:line... [-- args]":
// it runs the program under dlv to its first stop and prints where it is
// (JSON on stdout; the program's own output goes to stderr).
func runDebug(ctx context.Context, args []string) (code int, ok bool) {
	var progArgs []string
	for i, a := range args {
		if a == "--" {
			args, progArgs = args[:i], args[i+1:]
			break
		}
	}
	pkg := ""
	breaks := map[string][]int{}
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--break" && i+1 < len(args):
			i++
			file, line, found := strings.Cut(args[i], ":")
			n, err := strconv.Atoi(line)
			if !found || err != nil || n < 1 || file == "" {
				return fail(fmt.Errorf("--break wants file:line, got %q", args[i])), true
			}
			breaks[file] = append(breaks[file], n)
		case pkg == "" && !strings.HasPrefix(args[i], "-"):
			pkg = args[i]
		default:
			return 0, false
		}
	}
	snap, err := debug.RunToStop(ctx, runner.Config{Dir: ".", Package: pkg, Args: progArgs}, breaks,
		func(text string, _ bool) { fmt.Fprint(os.Stderr, text) })
	if err != nil {
		return fail(err), true
	}
	return printJSON(snap), true
}
