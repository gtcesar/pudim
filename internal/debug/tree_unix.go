//go:build unix

package debug

import (
	"os/exec"
	"syscall"
)

// ownGroup puts dlv in its own process group, so killing the group also
// reaches the program being debugged if dlv did not end it.
func ownGroup(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }

func killGroup(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
