package git

import (
	"os"

	"github.com/gtcesar/pudim/internal/process"
)

// withEnv returns spec with an environment in which git cannot stop to ask
// for a password or open an editor, and reads without taking locks that
// would get in the way of a git command the user runs in a terminal.
func withEnv(spec process.Spec) process.Spec {
	spec.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0", "GIT_EDITOR=true", "LC_ALL=C")
	return spec
}
