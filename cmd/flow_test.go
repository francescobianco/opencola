package cmd

import (
	"strings"
	"testing"
)

// screenOf renders flow output as lines (\r\n separated) for assertions.
func screenOf(out string) []string { return strings.Split(out, "\r\n") }

func TestFlowBreaksBetweenWords(t *testing.T) {
	f := newFlow(20, 0)
	var out string
	// Tokens split words in the middle, as models do.
	for _, d := range []string{"This answer arr", "ives slowly, one wo", "rd at a time, so", " the screen can be watched mid-stream."} {
		out += f.Write(d)
	}
	out += f.Flush()
	lines := screenOf(out)
	for _, l := range lines {
		if len([]rune(l)) > 20 {
			t.Fatalf("line wider than 20: %q", l)
		}
	}
	if strings.Join(lines, " ") != "This answer arrives slowly, one word at a time, so the screen can be watched mid-stream." {
		t.Fatalf("words changed: %q", lines)
	}
	for _, l := range lines {
		if strings.HasPrefix(l, " ") || strings.HasSuffix(l, " ") {
			t.Fatalf("stray space at a break: %q", lines)
		}
	}
}

func TestFlowKeepsIndentationAndLongWords(t *testing.T) {
	f := newFlow(20, 0)
	out := f.Write("func main() {\n\tfmt.Println(1)\n}\n") + f.Flush()
	if got := screenOf(out); got[1] != "    fmt.Println(1)" {
		t.Fatalf("indentation lost: %q", got)
	}
	f = newFlow(10, 0)
	out = f.Write("a abcdefghijklmnopqrstuvwxyz b") + f.Flush()
	for _, l := range screenOf(out) {
		if len(l) > 10 {
			t.Fatalf("long word not broken: %q", screenOf(out))
		}
	}
}

func TestFlowIndentsContinuationLines(t *testing.T) {
	f := newFlow(30, 11)
	out := f.Write("[00:10:11] done in 0.2s · 1 model call · 10 tokens generated · last prompt 200") + f.Flush()
	lines := screenOf(out)
	if len(lines) < 2 || !strings.HasPrefix(lines[1], strings.Repeat(" ", 11)) || strings.HasPrefix(lines[1], strings.Repeat(" ", 12)) {
		t.Fatalf("continuation not indented by 11: %q", lines)
	}
}
