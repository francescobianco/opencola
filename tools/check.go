package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// A small local model rarely notices a syntax error by itself: it runs the
// program, reads a confusing failure, and guesses. So OpenCola checks every
// file it writes or edits with the language's own parser and puts the
// verdict next to the write, where the model cannot miss it.

// checkTimeout bounds one syntax check.
const checkTimeout = 10 * time.Second

// prologCheck reads every clause of a file without running anything,
// reports syntax errors (and stops with status 1) and singleton variables.
// Operator declarations are applied so that later clauses parse.
const prologCheck = `open(F, read, S), catch((repeat, read_term(S, T, [singletons(warning)]), (T == end_of_file -> true ; (T = (:- op(P, Ty, N)) -> op(P, Ty, N) ; true), fail)), E, (print_message(error, E), halt(1))), halt`

var lookups sync.Map // command name -> bool

func have(name string) bool {
	if v, ok := lookups.Load(name); ok {
		return v.(bool)
	}
	_, err := exec.LookPath(name)
	lookups.Store(name, err == nil)
	return err == nil
}

// CheckSyntax parses path with the checker of its language. It returns ""
// when the file parses, when there is no checker for it, or when the
// checker is not installed; otherwise a note for the model.
func CheckSyntax(ctx context.Context, path string) string {
	// The checker runs in the file's directory (for includes relative to
	// it), so the path must not be relative to ours: "src/lm.pl" checked
	// from src/ would be src/src/lm.pl, and every check a false alarm.
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	ext := strings.ToLower(filepath.Ext(path))
	var name string
	var args []string
	switch ext {
	case ".json":
		data, err := os.ReadFile(path)
		if err != nil || json.Valid(data) {
			return ""
		}
		var v any
		err = json.Unmarshal(data, &v)
		if se, ok := err.(*json.SyntaxError); ok {
			line := bytes.Count(data[:min(int(se.Offset), len(data))], []byte("\n")) + 1
			return checkNote(path, fmt.Sprintf("line %d: %v", line, se))
		}
		return checkNote(path, err.Error())
	case ".go":
		name, args = "gofmt", []string{"-e", "-l", path}
	case ".py":
		name, args = "python3", []string{"-c", "import ast,sys; ast.parse(open(sys.argv[1]).read(), sys.argv[1])", path}
	case ".sh", ".bash":
		name, args = "bash", []string{"-n", path}
	case ".js", ".mjs", ".cjs":
		name, args = "node", []string{"--check", path}
	case ".pl", ".pro", ".prolog":
		if isPerl(path) {
			name, args = "perl", []string{"-c", path}
			break
		}
		quoted := "'" + strings.ReplaceAll(strings.ReplaceAll(path, `\`, `\\`), "'", `\'`) + "'"
		name, args = "swipl", []string{"-q", "-g", "F = " + quoted + ", " + prologCheck, "-t", "halt(1)"}
	default:
		return ""
	}
	if !have(name) {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = filepath.Dir(path)
	out, err := cmd.CombinedOutput()
	text := strings.TrimSpace(string(out))
	switch {
	case ctx.Err() != nil:
		return ""
	case err != nil:
		if text == "" {
			text = err.Error()
		}
		return checkNote(path, clipLines(text, 12))
	case name == "gofmt" && text != "" && !strings.HasSuffix(text, filepath.Base(path)):
		return checkNote(path, clipLines(text, 12))
	case name == "swipl" && strings.Contains(text, "Singleton"):
		return fmt.Sprintf("[OpenCola check: %s parses, but %s has singleton variables (used only once): each is usually a typo or a missing link between goals; name it _X if it is meant.]\n%s",
			filepath.Base(path), filepath.Base(path), clipLines(text, 12))
	}
	return ""
}

func checkNote(path, detail string) string {
	return fmt.Sprintf("[OpenCola check: %s has a syntax error. Fix it before running anything that loads this file.]\n%s", filepath.Base(path), detail)
}

func isPerl(path string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	head := string(data[:min(len(data), 400)])
	return strings.Contains(head, "perl") || strings.Contains(head, "use strict")
}

func clipLines(s string, n int) string {
	lines := strings.Split(s, "\n")
	if len(lines) <= n {
		return s
	}
	return strings.Join(lines[:n], "\n") + fmt.Sprintf("\n[… %d more lines]", len(lines)-n)
}
