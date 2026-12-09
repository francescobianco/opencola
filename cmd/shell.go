package cmd

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/francescobianco/opencola/tools"
)

// Shell commands typed in the TUI run at once, without the model: "ls" or
// "git status" needs no inference, and the engine's time goes to whoever
// needs it (a quest in the background). The model is told what the user
// saw, in a compact form made for each command, with the next message.
//
// A line runs as a command when it starts with "!" (any command), or when
// it is a read-only command whose arguments look like a command's: options,
// or paths that exist. "find the bug in main.go" stays a prompt.

// readCommands are run without asking; pattern is true for those whose
// first operand is a pattern rather than a path.
var readCommands = map[string]struct{ pattern bool }{
	"ls": {}, "ll": {}, "la": {}, "cat": {}, "head": {}, "tail": {}, "wc": {},
	"tree": {}, "pwd": {}, "du": {}, "df": {}, "file": {}, "stat": {},
	"find": {}, "which": {}, "less": {}, "more": {},
	"grep": {pattern: true}, "rg": {pattern: true}, "egrep": {pattern: true},
}

// readGitCommands are the git subcommands that only read.
var readGitCommands = map[string]bool{
	"status": true, "log": true, "diff": true, "show": true, "branch": true,
	"remote": true, "blame": true, "shortlog": true, "describe": true, "tag": true,
}

// shellCommand tells whether a line is a command to run directly, and
// returns it.
func shellCommand(line, dir string) (string, bool) {
	line = strings.TrimSpace(line)
	if strings.HasPrefix(line, "!") {
		cmd := strings.TrimSpace(line[1:])
		return cmd, cmd != ""
	}
	if line == "" || strings.ContainsAny(line, "\n;&<>`$(){}") {
		return "", false
	}
	// A pipe is fine between read commands: ls | wc -l, cat f | grep x.
	for i, part := range strings.Split(line, "|") {
		if !readOnlyCommand(strings.Fields(part), i > 0, dir) {
			return "", false
		}
	}
	return line, true
}

// readOnlyCommand: piped, it reads the previous command's output and may
// have no operand.
func readOnlyCommand(words []string, piped bool, dir string) bool {
	if len(words) == 0 {
		return false
	}
	name := words[0]
	if name == "git" {
		return len(words) >= 2 && readGitCommands[words[1]] && operandsLookLikePaths(words[2:], false, true, dir)
	}
	spec, ok := readCommands[name]
	if !ok {
		return false
	}
	args := words[1:]
	switch name {
	case "pwd", "df":
		return len(args) == 0 || strings.HasPrefix(args[0], "-")
	case "which":
		return len(args) == 1 // which go
	case "find":
		// Paths, then an expression; nothing that runs or deletes.
		for i, a := range args {
			if strings.HasPrefix(a, "-") {
				for _, b := range args[i:] {
					switch b {
					case "-exec", "-execdir", "-ok", "-okdir", "-delete", "-fprint", "-fprint0", "-fprintf", "-fls":
						return false
					}
				}
				return operandsLookLikePaths(args[:i], false, false, dir)
			}
		}
		return operandsLookLikePaths(args, false, false, dir)
	case "ls", "ll", "la", "tree", "du":
	default:
		// These read their operands; without any they would read the
		// keyboard, and alone the word is more likely prose.
		if !piped && !hasOperand(args) {
			return false
		}
	}
	return operandsLookLikePaths(args, spec.pattern, false, dir)
}

// operandsLookLikePaths: every operand that is not an option names a path
// that exists (or a glob that matches); with pattern, the first one may be
// anything (grep's pattern). loose accepts git's revisions (HEAD~1, main).
func operandsLookLikePaths(args []string, pattern, loose bool, dir string) bool {
	for _, a := range args {
		if strings.HasPrefix(a, "-") {
			continue
		}
		if pattern {
			pattern = false
			continue
		}
		if loose || pathExists(a, dir) || isNumber(a) { // head -n 20 f
			continue
		}
		return false
	}
	return true
}

func isNumber(a string) bool {
	if a == "" {
		return false
	}
	for _, c := range a {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

func hasOperand(args []string) bool {
	for _, a := range args {
		if !strings.HasPrefix(a, "-") {
			return true
		}
	}
	return false
}

// pathExists: a, relative to dir, names a path that exists.
func pathExists(a, dir string) bool {
	a = strings.Trim(a, `"'`)
	if strings.HasPrefix(a, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			a = filepath.Join(home, a[2:])
		}
	} else if !filepath.IsAbs(a) && dir != "" {
		a = filepath.Join(dir, a)
	}
	if strings.ContainsAny(a, "*?[") {
		m, _ := filepath.Glob(a)
		return len(m) > 0
	}
	_, err := os.Stat(a)
	return err == nil
}

// shellDisplayLines bounds what the flow shows of one command.
const shellDisplayLines = 200

// runShell runs a command for the user and keeps a compact record of it for
// the model.
func (t *TUI) runShell(command, dir string) {
	t.setPhase("running " + strings.Fields(command)[0])
	t.enableSpinner()
	started := time.Now()
	ctx, cancel := context.WithCancel(t.ctx)
	t.queueMu.Lock()
	t.runCancel = cancel
	t.queueMu.Unlock()
	args := fmt.Sprintf(`{"command":%q}`, command)
	out, err := tools.ExecTool{MaxBytes: 256 * 1024, Dir: dir}.Execute(ctx, args)
	cancel()
	t.queueMu.Lock()
	t.runCancel = nil
	t.queueMu.Unlock()
	t.disableSpinner()
	t.setPhase("")

	out = strings.TrimRight(out, "\n")
	lines := strings.Split(out, "\n")
	if out == "" {
		lines = nil
	}
	shown := lines
	if len(shown) > shellDisplayLines {
		shown = shown[:shellDisplayLines]
	}
	var b strings.Builder
	for _, l := range shown {
		b.WriteString(truncateWidth(strings.ReplaceAll(l, "\t", "    "), getTerminalWidth()-1) + "\n")
	}
	if more := len(lines) - len(shown); more > 0 {
		fmt.Fprintf(&b, "\033[2m… %d more lines\033[0m\n", more)
	}
	if b.Len() > 0 {
		t.print(b.String())
	}
	status := fmt.Sprintf("%s · %.1fs · no model call", plural(len(lines), "line"), time.Since(started).Seconds())
	if err != nil {
		t.event("fail", err.Error()+" · "+status)
	} else {
		t.event("done", status)
	}
	t.shellNotes = append(t.shellNotes, shellNote{dir: dir, text: shellContext(command, out, err)})
}

// shellContext is what the model is told of a command the user ran: a
// compact form chosen per command, so that "ls" costs a line, not a page.
func shellContext(command, out string, err error) string {
	words := strings.Fields(command)
	name := words[0]
	if name == "git" && len(words) > 1 {
		name += " " + words[1]
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	var body string
	switch name {
	case "ls", "ll", "la":
		// Names on one line.
		var names []string
		for _, l := range lines {
			if f := strings.Fields(l); len(f) > 0 && !strings.HasPrefix(l, "total ") {
				names = append(names, f[len(f)-1])
			}
		}
		body = clipList(names, 120)
	case "pwd", "which", "wc", "df", "du", "file", "stat", "git status", "git branch", "git remote", "git describe":
		body = clipText(out, 1200)
	case "cat", "head", "tail", "less", "more", "git diff", "git show", "git blame":
		body = clipText(out, 4000)
	default: // find, tree, grep, git log, a "!" command
		body = clipText(out, 2000)
	}
	header := fmt.Sprintf("$ %s  (%s", command, plural(len(lines), "line"))
	if err != nil {
		header += ", " + err.Error()
	}
	return header + ")\n" + body
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}

func clipList(items []string, max int) string {
	if len(items) <= max {
		return strings.Join(items, "  ")
	}
	return strings.Join(items[:max], "  ") + fmt.Sprintf("  … and %d more", len(items)-max)
}

// clipText keeps the start and the end of a long text.
func clipText(s string, max int) string {
	if len(s) <= max {
		return s
	}
	head := max * 2 / 3
	tail := max - head
	return s[:head] + fmt.Sprintf("\n… %d characters left out …\n", len(s)-max) + s[len(s)-tail:]
}

// shellNote is a command the user ran, as told to the model, and where.
type shellNote struct{ dir, text string }

// withShellContext puts the commands the user ran since the last message in
// front of the prompt, so the model knows what the user has seen.
func (t *TUI) withShellContext(prompt string) string {
	if len(t.shellNotes) == 0 {
		return prompt
	}
	var texts []string
	for _, n := range t.shellNotes {
		texts = append(texts, n.text)
	}
	notes := strings.Join(texts, "\n\n")
	t.shellNotes = nil
	return "[The user ran these commands in the shell; this is what they saw:]\n" + notes + "\n\n" + prompt
}
