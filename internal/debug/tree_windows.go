//go:build windows

package debug

import "os/exec"

// Known limitation: on Windows only dlv itself is killed; a debugged
// program that outlives it is not reached.
func ownGroup(cmd *exec.Cmd) {}

func killGroup(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}
