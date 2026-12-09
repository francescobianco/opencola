//go:build unix

package quest

import "syscall"

// processAlive reports whether a process with this pid exists (signal 0
// checks without delivering anything).
func processAlive(pid int) bool {
	return syscall.Kill(pid, 0) == nil
}
