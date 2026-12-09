//go:build !windows

package tools

// shellArgs is how a command line runs.
func shellArgs(command string) (string, []string) {
	return "sh", []string{"-c", command}
}
