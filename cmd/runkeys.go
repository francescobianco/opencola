package cmd

import (
	"os"
	"os/signal"
	"syscall"
)

// watchResize draws the screen again when the terminal changes size; a
// streamed block goes on in the new width.
func (t *TUI) watchResize() {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGWINCH)
	for range ch {
		t.input.mu.Lock()
		terminalMu.Lock()
		if t.flow != nil {
			t.flow.width = max(getTerminalWidth()-1, 10)
		}
		t.fullRepaintLocked()
		terminalMu.Unlock()
		t.input.mu.Unlock()
	}
}
