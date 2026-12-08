package cmd

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Limits of the project summary in the system prompt: enough to orient the
// model, small enough for an 8K context.
const (
	summaryMaxFiles = 150
	summaryMaxBytes = 4000
)

var (
	systemPromptOnce sync.Once
	systemPromptText string
)

// systemPrompt opens every conversation. It is computed once per process and
// must stay byte-identical for the whole session: it is the start of the
// prompt prefix the engine caches.
func systemPrompt() string {
	systemPromptOnce.Do(func() {
		cwd, err := os.Getwd()
		if err != nil {
			cwd = "."
		}
		systemPromptText = systemPromptFor(cwd, probeEnvironment())
	})
	return systemPromptText
}

// systemPromptFor builds the system prompt for a workspace. The parts that
// change least come first (identity, environment), the project files last,
// so that a new file only breaks the cache at the end of the prefix. Quests
// rebuild it every cycle.
func systemPromptFor(cwd string, env envCard) string {
	text := systemPromptBase(cwd, env)
	if summary := projectSummary(cwd, summaryMaxFiles, summaryMaxBytes); summary != "" {
		text += "\n\n" + summary
	}
	return text
}

// systemPromptBase is the identity, the working rules and the environment
// card: the stable start of every system prompt.
func systemPromptBase(cwd string, env envCard) string {
	return "You are OpenCola, a coding agent running on the user's own machine, next to the model that powers you.\n" +
		"Working directory: " + cwd + "\n" +
		"Use the tools to inspect and change files and to run shell commands. " +
		"Read only what you need, prefer small targeted changes, and keep answers short and concrete. " +
		// H12: every generated token is slow on a local model.
		"Shell commands already run in the working directory: never start them with cd to it. " +
		"Keep tests in files (for example under tests/) and run them, instead of retyping test programs inside commands. " +
		"Change existing files with edit_file rather than rewriting them." +
		"\n\n" + env.Text()
}

// questSystemPrompt is a quest's system prompt: the stable base and the
// quest's stable context, without the file list (it goes into each cycle's
// brief), so the whole prefix can stay cached from cycle to cycle (H10).
func questSystemPrompt(workspace string, env envCard, questContext string) string {
	return systemPromptBase(workspace, env) + "\n\n" + questContext
}

// projectSummary lists the project's files: tracked files in a git
// repository, otherwise a shallow walk that skips hidden and vendored
// directories. The list is sorted so the text is deterministic.
func projectSummary(dir string, maxFiles, maxBytes int) string {
	files := gitFiles(dir)
	if files == nil {
		files = walkFiles(dir, 3)
	}
	if len(files) == 0 {
		return ""
	}
	sort.Strings(files)

	var b strings.Builder
	shown := 0
	for _, f := range files {
		if shown >= maxFiles || b.Len()+len(f)+1 > maxBytes {
			break
		}
		b.WriteString(f)
		b.WriteByte('\n')
		shown++
	}
	header := fmt.Sprintf("Project files (%d", len(files))
	if shown < len(files) {
		header += fmt.Sprintf(", first %d shown", shown)
	}
	return header + "):\n" + strings.TrimRight(b.String(), "\n")
}

func gitFiles(dir string) []string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "ls-files")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	var files []string
	for _, line := range strings.Split(string(out), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			files = append(files, line)
		}
	}
	return files
}

var skippedDirs = map[string]bool{"node_modules": true, "vendor": true, "dist": true, "build": true, "target": true, "__pycache__": true}

func walkFiles(dir string, maxDepth int) []string {
	var files []string
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(dir, path)
		if rel == "." {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if strings.HasPrefix(name, ".") || skippedDirs[name] || strings.Count(rel, string(filepath.Separator)) >= maxDepth {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasPrefix(name, ".") {
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	return files
}
