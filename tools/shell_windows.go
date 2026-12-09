//go:build windows

package tools

import "os/exec"

// shellArgs is how a command line runs: with sh when one is on the PATH
// (Git for Windows, MSYS2), else with cmd.exe.
func shellArgs(command string) (string, []string) {
	if sh, err := exec.LookPath("sh"); err == nil {
		return sh, []string{"-c", command}
	}
	return "cmd", []string{"/C", command}
}
