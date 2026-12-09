//go:build unix

package cmd

import (
	"os"
	"os/signal"
	"syscall"
)

// notifyResize sends on ch each time the terminal changes size.
func notifyResize(ch chan<- os.Signal) {
	signal.Notify(ch, syscall.SIGWINCH)
}

func isResizeSignal(s os.Signal) bool { return s == syscall.SIGWINCH }
