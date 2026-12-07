package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProjectSummaryWalk(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"main.go", "cmd/cli.go", ".hidden/x", "node_modules/y.js", "a/b/c/d/deep.go", ".env"} {
		path := filepath.Join(dir, f)
		os.MkdirAll(filepath.Dir(path), 0o755)
		os.WriteFile(path, []byte("x"), 0o644)
	}
	got := projectSummary(dir, 10, 1000)
	want := "Project files (2):\ncmd/cli.go\nmain.go"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestProjectSummaryLimits(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"a.go", "b.go", "c.go"} {
		os.WriteFile(filepath.Join(dir, f), []byte("x"), 0o644)
	}
	got := projectSummary(dir, 2, 1000)
	if !strings.HasPrefix(got, "Project files (3, first 2 shown):\na.go\nb.go") || strings.Contains(got, "c.go") {
		t.Fatalf("got %q", got)
	}
	if projectSummary(t.TempDir(), 10, 1000) != "" {
		t.Fatal("empty directory should give no summary")
	}
}

func TestSystemPromptIsStable(t *testing.T) {
	if systemPrompt() != systemPrompt() {
		t.Fatal("system prompt changed between calls")
	}
}
