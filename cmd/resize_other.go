//go:build !unix

package cmd

import (
	"os"
	"time"
)

// resizeSignal stands in for SIGWINCH where there is none.
type resizeSignal struct{}

func (resizeSignal) String() string { return "resize" }
func (resizeSignal) Signal()        {}

// notifyResize sends on ch each time the terminal changes size; without
// SIGWINCH it looks at the size four times a second.
func notifyResize(ch chan<- os.Signal) {
	go func() {
		cols, rows := terminalSize()
		for range time.Tick(250 * time.Millisecond) {
			c, r := terminalSize()
			if c != cols || r != rows {
				cols, rows = c, r
				select {
				case ch <- resizeSignal{}:
				default:
				}
			}
		}
	}()
}

func isResizeSignal(s os.Signal) bool { _, ok := s.(resizeSignal); return ok }
