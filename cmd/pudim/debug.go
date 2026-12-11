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

// runDebug handles "pudim debug [pkg] [--test regexp] --break file:line
// [--if condition]... [-- args]": it runs the program, or the package's
// tests, under dlv to its first stop and prints where it is (JSON on
// stdout; the program's own output goes to stderr).
func runDebug(ctx context.Context, args []string) (code int, ok bool) {
	var progArgs []string
	for i, a := range args {
		if a == "--" {
			args, progArgs = args[:i], args[i+1:]
			break
		}
	}
	pkg, test := "", ""
	breaks := map[string][]debug.Spot{}
	last := ""
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--test" && i+1 < len(args):
			i++
			test = args[i]
		case args[i] == "--if" && i+1 < len(args):
			// The condition of the breakpoint named just before it.
			i++
			if last == "" {
				return fail(fmt.Errorf("--if comes after the --break it is a condition of")), true
			}
			breaks[last][len(breaks[last])-1].Condition = args[i]
		case args[i] == "--break" && i+1 < len(args):
			i++
			file, line, found := strings.Cut(args[i], ":")
			n, err := strconv.Atoi(line)
			if !found || err != nil || n < 1 || file == "" {
				return fail(fmt.Errorf("--break wants file:line, got %q", args[i])), true
			}
			breaks[file] = append(breaks[file], debug.Spot{Line: n})
			last = file
		case pkg == "" && !strings.HasPrefix(args[i], "-"):
			pkg = args[i]
		default:
			return 0, false
		}
	}
	if test != "" {
		progArgs = append([]string{"-test.run", test}, progArgs...)
	}
	snap, err := debug.RunTo(ctx, debug.Request{Config: runner.Config{Dir: ".", Package: pkg, Args: progArgs}, Test: test != "", Breaks: breaks},
		func(text string, _ bool) { fmt.Fprint(os.Stderr, text) })
	if err != nil {
		return fail(err), true
	}
	return printJSON(snap), true
}
