//go:build !unix

package cmd

import (
	"os"
	"os/exec"
)

func detachProcess(cmd *exec.Cmd) {}

func processAlive(pid int) bool {
	p, err := os.FindProcess(pid)
	return err == nil && p != nil
}
