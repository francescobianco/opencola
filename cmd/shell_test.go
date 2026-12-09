package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestShellCommandDetection(t *testing.T) {
	dir := t.TempDir()
	old, _ := os.Getwd()
	defer os.Chdir(old)
	os.Chdir(dir)
	os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0o644)
	os.Mkdir(filepath.Join(dir, "src"), 0o755)

	commands := []string{
		"ls", "ls -la", "ls src", "cat main.go", "head -20 main.go", "wc -l *.go",
		"grep -n func main.go", "grep -rn TODO src", "git status", "git log --oneline -5",
		"git diff HEAD~1", "pwd", "tree src", "find src -name x", "ls | wc -l",
		"which go", "head -n 20 main.go", "find . -name '*.go' -type f", "!make test", "! echo hi",
	}
	for _, c := range commands {
		if _, ok := shellCommand(c, dir); !ok {
			t.Errorf("%q should run as a command", c)
		}
	}
	prompts := []string{
		"find the bug in main.go", "cat is an animal", "ls what is here?",
		"head of the project", "grep for the word foo in the code base please",
		"git push", "git commit -m x", "rm -rf src", "ls > out.txt", "cat main.go; rm main.go",
		"which file is the entry point", "tail", "explain main.go", "!",
		"cat $(echo main.go)", "pwd please", "find . -delete", "find src -exec rm {} +", "head -n",
	}
	for _, p := range prompts {
		if _, ok := shellCommand(p, dir); ok {
			t.Errorf("%q should stay a prompt", p)
		}
	}
	if c, _ := shellCommand("!  make test ", dir); c != "make test" {
		t.Errorf("bang command %q", c)
	}
}

func TestShellContextIsCompact(t *testing.T) {
	var ls []string
	for i := 0; i < 300; i++ {
		ls = append(ls, "-rw-r--r-- 1 u g 10 Dec  9 00:00 file"+strings.Repeat("x", i%5)+".go")
	}
	ctx := shellContext("ls -l", "total 12\n"+strings.Join(ls, "\n"), nil)
	if strings.Contains(ctx, "-rw-r--r--") || !strings.Contains(ctx, "… and 180 more") {
		t.Fatalf("ls context not compact:\n%.300s", ctx)
	}
	if !strings.HasPrefix(ctx, "$ ls -l  (301 lines)") {
		t.Fatalf("header: %.60s", ctx)
	}
	big := strings.Repeat("line of a long file\n", 2000)
	if c := shellContext("cat big.txt", big, nil); len(c) > 4200 || !strings.Contains(c, "characters left out") {
		t.Fatalf("cat context %d chars", len(c))
	}
}
