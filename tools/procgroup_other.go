//go:build !unix

package tools

import "os/exec"

func ownProcessGroup(cmd *exec.Cmd) {}
