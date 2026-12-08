package cmd

import (
	"os"
	"os/signal"
	"syscall"
)

// watchResize keeps the layout when the terminal changes size: the output
// region, the panel and the status bar are laid out again, and a streamed
// block goes on in the new width.
func (t *TUI) watchResize() {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGWINCH)
	for range ch {
		terminalMu.Lock()
		if t.flow != nil {
			t.flow.width = max(getTerminalWidth(), 10)
		}
		terminalMu.Unlock()
		t.relayout()
		t.renderStatusBar()
	}
}
