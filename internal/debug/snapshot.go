package debug

import (
	"context"
	"sort"

	"github.com/gtcesar/pudim/internal/runner"
)

// Snapshot is where a program stood the first time it stopped, or how it
// ended if it never did.
type Snapshot struct {
	// Stopped is false when the program ran to its end.
	Stopped bool   `json:"stopped"`
	Reason  string `json:"reason,omitempty"`
	// Detail carries what came with the stop, such as a panic's message.
	Detail   string `json:"detail,omitempty"`
	ExitCode int    `json:"exitCode"`
	// Breakpoints is the debugger's answer for each file asked about.
	Breakpoints map[string][]Breakpoint `json:"breakpoints,omitempty"`
	Stack       []Frame                 `json:"stack,omitempty"`
	// Locals are the variables of the innermost frame, one level deep.
	Locals []Variable `json:"locals,omitempty"`
}

// RunToStop debugs cfg's package with the given breakpoints (file to
// lines) until it first stops, records where, and ends the session. What
// the program prints goes to onOutput. It is the one-shot form of a
// debugging session, for the command line and for automation.
func RunToStop(ctx context.Context, cfg runner.Config, breaks map[string][]int, onOutput func(text string, stderr bool)) (Snapshot, error) {
	stops := make(chan Event, 8)
	s, err := Start(ctx, cfg, func(e Event) {
		switch e.Kind {
		case Output:
			if onOutput != nil {
				onOutput(e.Text, e.Stderr)
			}
		case Stopped, Exited, Terminated:
			select {
			case stops <- e:
			default:
			}
		}
	})
	if err != nil {
		return Snapshot{}, err
	}
	defer s.Stop()

	snap := Snapshot{Breakpoints: map[string][]Breakpoint{}}
	files := make([]string, 0, len(breaks))
	for f := range breaks {
		files = append(files, f)
	}
	sort.Strings(files)
	for _, f := range files {
		bps, err := s.SetBreakpoints(ctx, f, breaks[f])
		if err != nil {
			return snap, err
		}
		snap.Breakpoints[f] = bps
	}
	if err := s.Run(ctx); err != nil {
		return snap, err
	}
	for {
		select {
		case e := <-stops:
			switch e.Kind {
			case Exited:
				snap.ExitCode = e.ExitCode
				// Terminated follows; nothing more to learn from it.
				return snap, nil
			case Terminated:
				return snap, nil
			}
			snap.Stopped, snap.Reason, snap.Detail = true, e.Reason, e.Text
			if snap.Stack, err = s.Stack(ctx); err != nil {
				return snap, err
			}
			if len(snap.Stack) > 0 {
				snap.Locals, err = s.Locals(ctx, snap.Stack[0].ID)
			}
			return snap, err
		case <-ctx.Done():
			return snap, ctx.Err()
		}
	}
}
