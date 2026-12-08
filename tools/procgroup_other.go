//go:build !unix

package tools

import "os/exec"

type procSample struct {
	Comm string
	CPU  float64
}

func ownProcessGroup(cmd *exec.Cmd, beforeKill func(pgid int)) {}

func sampleGroup(pgid int) []procSample { return nil }
