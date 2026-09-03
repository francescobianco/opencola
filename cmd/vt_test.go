package cmd

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

const sessionCapture = "../tests/captures/freebuff-session-200x100.raw"

// replayCapture feeds a recorded pty stream through the emulator in small
// chunks, so escape sequences and UTF-8 runes are split across writes the way
// they are when reading from a live pty.
func replayCapture(t *testing.T, path string, rows, cols int) (*vtScreen, int) {
	t.Helper()

	data, err := os.ReadFile(path)
	if err != nil {
		t.Skipf("capture not available: %v", err)
	}

	screen := newVTScreen(rows, cols)
	frames := 0
	screen.onFrame = func() { frames++ }

	const chunk = 511 // deliberately not aligned to anything
	for i := 0; i < len(data); i += chunk {
		end := i + chunk
		if end > len(data) {
			end = len(data)
		}
		screen.Write(data[i:end])
	}
	return screen, frames
}

func TestVTReconstructsFreebuffScreen(t *testing.T) {
	screen, frames := replayCapture(t, sessionCapture, 200, 100)
	if frames < 100 {
		t.Fatalf("expected the capture to contain many synchronized frames, got %d", frames)
	}

	text := strings.Join(screen.Lines(), "\n")

	// The pieces opencola has to find on the reconstructed screen.
	for _, want := range []string{
		"leggi main.go e dimmi in una riga cosa fa",  // the injected prompt, echoed
		"• Read main.go",                             // a tool block
		"• Thinking",                                 // a reasoning block
		"contiene solo una funzione",                 // the assistant answer
		"Enter a coding task or / for commands",      // the input box, i.e. idle again
		"DeepSeek V4 Flash",                          // the model status line
	} {
		if !strings.Contains(text, want) {
			t.Errorf("reconstructed screen is missing %q", want)
		}
	}

	// Ads are on freebuff's screen; opencola must be able to spot them to drop
	// them. Both the inline one and the one pinned above the input box.
	if got := strings.Count(text, " Ad "); got < 2 {
		t.Errorf("expected both ad boxes on screen, found %d ad markers", got)
	}
}

func TestVTBoxDrawingStaysAligned(t *testing.T) {
	screen, _ := replayCapture(t, sessionCapture, 200, 100)

	// Box borders must line up: a mis-counted rune width would ragged them.
	var borders []string
	for _, line := range screen.Lines() {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "╭") || strings.HasPrefix(trimmed, "╰") {
			borders = append(borders, trimmed)
		}
	}
	if len(borders) < 4 {
		t.Fatalf("expected the ad and input boxes, got %d borders", len(borders))
	}
	for _, border := range borders {
		body := strings.Trim(border, "╭╮╰╯")
		if strings.Trim(body, "─") != "" {
			t.Errorf("border line is not a clean rule: %q", border)
		}
	}
}

func TestVTAnswersCursorPositionReport(t *testing.T) {
	screen := newVTScreen(24, 80)
	var replies []string
	screen.reply = func(b []byte) { replies = append(replies, string(b)) }

	screen.Write([]byte("\x1b[5;9H\x1b[6n"))

	if len(replies) != 1 || replies[0] != "\x1b[5;9R" {
		t.Fatalf("got %q, want one cursor report at row 5 col 9", replies)
	}
}

func TestVTTextSizingOSCDrawsItsPayload(t *testing.T) {
	screen := newVTScreen(4, 20)
	screen.Write([]byte("\x1b[1;1H\x1b]66;w=1;X\x1b\\Y"))

	if got := screen.Lines()[0]; got != "XY" {
		t.Fatalf("got %q, want %q", got, "XY")
	}
}

func TestVTScrollsWhenContentOverflows(t *testing.T) {
	screen := newVTScreen(3, 10)
	for i := 1; i <= 5; i++ {
		screen.Write([]byte(fmt.Sprintf("line%d\r\n", i)))
	}

	lines := screen.Lines()
	if lines[0] != "line4" || lines[1] != "line5" {
		t.Fatalf("got %q, want the tail of the stream", lines)
	}
}
