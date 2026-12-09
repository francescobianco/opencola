package cmd

import (
	"strings"
	"testing"
)

func TestMarkdownBoldStreamed(t *testing.T) {
	text := "This is **very important**, `a**b` stays, and 2 * 3 too.\n```\nx = y ** 2\n```\nThen **bold again**."
	want := markdownText(text)
	// The same text cut in every possible place gives the same result.
	for cut := 0; cut <= len(text); cut++ {
		var m mdBold
		got := m.Write(text[:cut]) + m.Write(text[cut:]) + m.Flush()
		if got != want {
			t.Fatalf("cut at %d: %q != %q", cut, got, want)
		}
	}
	open := false
	var lines []string
	for _, l := range strings.Split(want, "\n") {
		lines = append(lines, renderBold(l, &open, 2))
	}
	out := strings.Join(lines, "\n")
	for _, s := range []string{"\033[1mvery important\033[22m", "`a**b`", "2 * 3", "y ** 2", "\033[1mbold again\033[22m"} {
		if !strings.Contains(out, s) {
			t.Errorf("missing %q in %q", s, out)
		}
	}
	if strings.Contains(out, "**very") || strings.Contains(out, "again**") {
		t.Errorf("markers left: %q", out)
	}
	if displayWidth(want) != displayWidth(strings.NewReplacer("**very important**", "very important", "**bold again**", "bold again").Replace(text)) {
		t.Errorf("the marks must take no column")
	}
}

func TestBoldAcrossLinesAndInReasoning(t *testing.T) {
	open := false
	a := renderBold("start "+string(boldOn)+"bold", &open, 2)
	b := renderBold("still bold"+string(boldOff)+" plain", &open, 2)
	if !open && !strings.HasPrefix(b, "\033[1m") {
		t.Fatalf("bold must carry to the next line: %q %q", a, b)
	}
	if open {
		t.Fatalf("bold should be closed")
	}
	open = false
	r := renderBold(string(boldOn)+"x"+string(boldOff)+" y", &open, 1)
	if !strings.Contains(r, "\033[22;2m") {
		t.Fatalf("reasoning must stay dim after bold: %q", r)
	}
	var m mdBold
	if got := m.Write("a *") + m.Flush(); got != "a *" {
		t.Fatalf("a lone * at the end: %q", got)
	}
}
