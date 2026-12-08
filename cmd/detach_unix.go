//go:build unix

package cmd

import (
	"os/exec"
	"syscall"
)

// detachProcess makes cmd the leader of a new session, with no controlling
// terminal: closing the terminal or ending the parent does not reach it.
func detachProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

func processAlive(pid int) bool {
	return pid > 0 && syscall.Kill(pid, 0) == nil
}
