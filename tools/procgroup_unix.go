//go:build unix

package tools

import (
	"os/exec"
	"syscall"
)

// ownProcessGroup runs cmd in a new process group and makes cancelling it
// kill the whole group.
func ownProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
