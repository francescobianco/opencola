package cmd

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

// The environment card answers, once and without the model, the questions a
// coding agent otherwise spends model steps on: which interpreters and tools
// exist, in which version, and which do not. On a slow machine every
// `which swipl` costs a model step and its prefill; OpenCola checks it in
// milliseconds and freezes the answer in the system prompt, the cached prefix.

// envCandidates are the tools worth reporting, present or absent.
var envCandidates = []string{
	"python3", "pip3", "node", "npm", "go", "rustc", "cargo", "java", "ruby", "perl", "php",
	"swipl", "gprolog", "scryer-prolog", "gcc", "clang", "make", "cmake",
	"git", "curl", "wget", "rg", "jq", "sqlite3", "docker", "brew", "apt-get", "tmux",
}

// envExtraDirs are places where tools often live without being on PATH.
func envExtraDirs() []string {
	home, _ := os.UserHomeDir()
	return []string{"/usr/local/bin", "/opt/homebrew/bin", filepath.Join(home, "bin"), filepath.Join(home, ".local", "bin"),
		filepath.Join(home, "go", "bin"), filepath.Join(home, ".cargo", "bin")}
}

type envTool struct {
	Name, Path, Version string
	OffPath             bool // found outside PATH
}

type envCard struct {
	OS      string
	Shell   string
	CPUs    int
	Present []envTool
	Absent  []string
}

func probeEnvironment() envCard {
	card := envCard{OS: osDescription(), Shell: os.Getenv("SHELL"), CPUs: runtime.NumCPU()}
	tools := make([]envTool, len(envCandidates))
	var wg sync.WaitGroup
	for i, name := range envCandidates {
		wg.Add(1)
		go func(i int, name string) {
			defer wg.Done()
			t := envTool{Name: name}
			if p, err := exec.LookPath(name); err == nil {
				t.Path = p
			} else {
				for _, dir := range envExtraDirs() {
					p := filepath.Join(dir, name)
					if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
						t.Path, t.OffPath = p, true
						break
					}
				}
			}
			if t.Path != "" {
				t.Version = toolVersion(t.Path, name)
			}
			tools[i] = t
		}(i, name)
	}
	wg.Wait()
	for _, t := range tools {
		if t.Path == "" {
			card.Absent = append(card.Absent, t.Name)
		} else {
			card.Present = append(card.Present, t)
		}
	}
	return card
}

// toolVersion runs the tool's version flag briefly and keeps a version
// number from the first line.
func toolVersion(path, name string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	arg := "--version"
	switch name {
	case "go":
		arg = "version"
	case "java":
		arg = "-version"
	case "tmux":
		arg = "-V"
	}
	cmd := exec.CommandContext(ctx, path, arg)
	cmd.Stdin = nil
	cmd.WaitDelay = 500 * time.Millisecond // stubs that spawn helpers must not hang the card
	out, err := cmd.CombinedOutput()
	if err != nil && len(out) == 0 {
		return ""
	}
	for _, f := range strings.Fields(firstLineOf(string(out))) {
		f = strings.TrimPrefix(strings.Trim(f, "v,()\"'"), "go")
		if i := strings.IndexAny(f, "-~+"); i > 0 {
			f = f[:i]
		}
		if len(f) > 0 && f[0] >= '0' && f[0] <= '9' && strings.Contains(f, ".") {
			return f
		}
	}
	return ""
}

func firstLineOf(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return line
}

func osDescription() string {
	arch := runtime.GOOS + "/" + runtime.GOARCH
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	switch runtime.GOOS {
	case "darwin":
		if out, err := exec.CommandContext(ctx, "sw_vers", "-productVersion").Output(); err == nil {
			return "macOS " + strings.TrimSpace(string(out)) + " (" + arch + ")"
		}
	case "linux":
		if data, err := os.ReadFile("/etc/os-release"); err == nil {
			for _, line := range strings.Split(string(data), "\n") {
				if v, ok := strings.CutPrefix(line, "PRETTY_NAME="); ok {
					return strings.Trim(v, `"`) + " (" + arch + ")"
				}
			}
		}
	}
	return arch
}

// Text is the card as it appears in the system prompt. It is deterministic,
// so an unchanged machine keeps the prompt prefix byte-identical.
func (c envCard) Text() string {
	var b strings.Builder
	b.WriteString("Environment (checked by OpenCola when this session started; trust it: do not probe with which, command -v, type or --version):\n")
	fmt.Fprintf(&b, "OS: %s, %d CPUs", c.OS, c.CPUs)
	if c.Shell != "" {
		fmt.Fprintf(&b, ", shell %s", c.Shell)
	}
	b.WriteString("\n")
	var on, off []string
	for _, t := range c.Present {
		s := t.Name
		if t.Version != "" {
			s += " " + t.Version
		}
		if t.OffPath {
			off = append(off, s+" at "+t.Path)
		} else {
			on = append(on, s)
		}
	}
	sort.Strings(on)
	if len(on) > 0 {
		b.WriteString("Available: " + strings.Join(on, ", ") + "\n")
	}
	if len(off) > 0 {
		b.WriteString("Installed but not on PATH (call with the full path): " + strings.Join(off, ", ") + "\n")
	}
	if len(c.Absent) > 0 {
		b.WriteString("Not installed: " + strings.Join(c.Absent, ", ") + ". Do not try to install software unless the task asks for it.\n")
	}
	return strings.TrimRight(b.String(), "\n")
}
