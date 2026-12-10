//go:build windows

package process

import (
	"os/exec"
	"strconv"
)

// Windows has no process groups in the Unix sense. Until this is moved to
// job objects, the tree is stopped with taskkill, which walks child
// processes. This path is untested: it has not been run on Windows yet.
func setProcessGroup(cmd *exec.Cmd) {}

func terminateTree(cmd *exec.Cmd) { killTree(cmd) }

func killTree(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid)).Run()
	}
}
