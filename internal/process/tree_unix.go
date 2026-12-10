//go:build unix

package process

import (
	"os/exec"
	"syscall"
)

// setProcessGroup puts the command in its own process group, so signalling
// the group reaches every descendant that has not deliberately left it.
func setProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func terminateTree(cmd *exec.Cmd) { signalGroup(cmd, syscall.SIGTERM) }

func killTree(cmd *exec.Cmd) { signalGroup(cmd, syscall.SIGKILL) }

func signalGroup(cmd *exec.Cmd, sig syscall.Signal) {
	if cmd.Process != nil {
		// A negative pid addresses the process group.
		_ = syscall.Kill(-cmd.Process.Pid, sig)
	}
}
