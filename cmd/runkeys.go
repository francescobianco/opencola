package cmd

import (
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"golang.org/x/term"
)

// watchKeys runs while the model answers. The terminal is put in raw mode,
// so keys are not echoed into the output; Ctrl-C or Esc interrupt the run
// (cancel), and anything else typed is kept for the next prompt. Enter
// queues what was typed: it is sent as soon as the run ends. The returned
// function stops watching, restores the terminal and returns what was typed
// and whether it was queued.
func (t *TUI) watchKeys(cancel func()) func() (string, bool) {
	fd := int(os.Stdin.Fd())
	var state *term.State
	if term.IsTerminal(fd) {
		state, _ = term.MakeRaw(fd)
	}
	k := keys()
	t.spinnerMu.Lock()
	t.stoppable = true
	t.spinnerMu.Unlock()
	done := make(chan struct{})
	finished := make(chan struct{})
	var typed []rune
	queued := false
	go func() {
		defer close(finished)
		for {
			var c rune
			var ok bool
			select {
			case <-done:
				return
			case c, ok = <-k.ch:
				if !ok {
					return
				}
			}
			switch c {
			case 3: // Ctrl-C
				cancel()
			case 27:
				next, more, _ := k.ReadRuneTimeout(escapeWait)
				if !more {
					cancel() // a lone Esc
					continue
				}
				// An escape sequence (arrows, function keys): skip it.
				if next == '[' || next == 'O' {
					for {
						b, got, _ := k.ReadRuneTimeout(escapeWait)
						if !got || (b >= '@' && b <= '~') {
							break
						}
					}
				}
			case 127, '\b':
				if len(typed) > 0 {
					typed = typed[:len(typed)-1]
				}
			case '\r', '\n':
				if len(typed) > 0 {
					queued = true
					t.setQueued(string(typed))
				}
			default:
				if c >= 32 {
					typed = append(typed, c)
				}
			}
		}
	}()
	return func() (string, bool) {
		close(done)
		<-finished
		if state != nil {
			_ = term.Restore(fd, state)
		}
		t.spinnerMu.Lock()
		t.stoppable = false
		t.spinnerMu.Unlock()
		t.setQueued("")
		return string(typed), queued
	}
}

// watchResize keeps the layout when the terminal changes size: the scroll
// region, the status bar on the last row, the prompt on the row above.
func (t *TUI) watchResize() {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGWINCH)
	for range ch {
		row := t.contentBottomRow()
		t.input.SetPromptRow(row)
		terminalMu.Lock()
		// The terminal may have moved the cursor past the new bottom, onto
		// the status bar row: put a streamed block back on the content's
		// last row, and lay the rest out in the new width.
		t.reserveStatusLine()
		if t.flow != nil {
			width := getTerminalWidth()
			t.flow.width = max(width, 10)
			fmt.Printf("\033[%d;%dH", row, min(t.flow.col, width-1)+1)
		}
		terminalMu.Unlock()
		t.renderStatusBar()
		if t.reading.Load() {
			t.input.renderLine()
		}
	}
}

// setQueued shows in the status bar a message waiting for the run to end.
func (t *TUI) setQueued(text string) {
	t.spinnerMu.Lock()
	t.queued = text
	t.spinnerMu.Unlock()
	t.renderStatusBar()
}
