package cmd

import (
	"strings"
	"testing"
)

func TestEnvironmentCard(t *testing.T) {
	card := probeEnvironment()
	text := card.Text()
	t.Log("\n" + text)
	if !strings.Contains(text, "do not probe") || !strings.Contains(text, "OS: ") {
		t.Fatalf("card:\n%s", text)
	}
	// git runs the tests' own repository, so it must be found with a version.
	found := false
	for _, tool := range card.Present {
		if tool.Name == "git" && tool.Version != "" {
			found = true
		}
	}
	if !found {
		t.Fatalf("git not detected: %+v", card.Present)
	}
	if card.Text() != text {
		t.Fatal("card text is not deterministic")
	}
	card.Present = append(card.Present, envTool{Name: "brew", Path: "/usr/local/bin/brew", OffPath: true})
	if !strings.Contains(card.Text(), "not on PATH (call with the full path): brew at /usr/local/bin/brew") {
		t.Fatalf("off-PATH tool missing:\n%s", card.Text())
	}
}
