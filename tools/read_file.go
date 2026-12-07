package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// DefaultReadMaxBytes is the largest file read whole (about 1700 tokens).
// Larger files are answered with their outline: on a slow machine every
// token of a tool result is paid again as prefill.
const DefaultReadMaxBytes = 6000

// ReadFileTool reads a file whole, a line range, or one definition.
type ReadFileTool struct {
	State    *FileState // nil: no tracking
	MaxBytes int        // 0: DefaultReadMaxBytes
}

func (r ReadFileTool) Name() string { return "read_file" }

func (r ReadFileTool) Description() string {
	return "Read a file. Small files come whole. For large files you get an outline of their definitions with line numbers: then read only what you need with start_line/end_line or symbol (a function, type, class or Prolog predicate). Re-reading an unchanged file is not needed: it is already in your context."
}

func (r ReadFileTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"path":       map[string]any{"type": "string", "description": "Path to the file to read"},
			"start_line": map[string]any{"type": "integer", "description": "First line to read (1-based), optional"},
			"end_line":   map[string]any{"type": "integer", "description": "Last line to read, optional"},
			"symbol":     map[string]any{"type": "string", "description": "Read only this definition, e.g. parseArgs, Agent.Run, ngram/4; optional"},
		},
		"required": []string{"path"},
	}
}

type readFileArgs struct {
	Path      string `json:"path"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
	Symbol    string `json:"symbol"`
}

// Forget clears what the conversation is known to have seen.
func (r ReadFileTool) Forget() { r.State.Forget() }

func (r ReadFileTool) Execute(ctx context.Context, args string) (string, error) {
	var a readFileArgs
	if err := json.Unmarshal([]byte(args), &a); err != nil {
		return "", err
	}
	if a.Path == "" {
		return "", ErrInvalidArgs
	}
	content, err := readText(a.Path)
	if err != nil {
		return "", err
	}
	lines := strings.Split(content, "\n")
	if a.Symbol != "" {
		return r.readSymbol(a.Path, content, lines, a.Symbol), nil
	}
	if a.StartLine > 0 || a.EndLine > 0 {
		return r.readRange(a.Path, content, lines, a.StartLine, a.EndLine), nil
	}

	if note := r.State.check(a.Path, content, 0, 0); note != "" {
		return note, nil
	}
	max := r.MaxBytes
	if max <= 0 {
		max = DefaultReadMaxBytes
	}
	if len(content) <= max {
		r.State.markWhole(a.Path, content)
		return content, nil
	}
	header := fmt.Sprintf("%s: %d lines, about %d tokens: too large to read whole here (every token costs prefill on this machine).", a.Path, len(lines), estimateTokens(len(content)))
	if symbols := Outline(a.Path, content); len(symbols) > 0 {
		return header + " Its definitions:\n" + formatOutline(symbols, 120) +
			"\nRead what you need with start_line/end_line or symbol, or use search.", nil
	}
	head := min(60, len(lines))
	r.State.markRange(a.Path, content, 1, head)
	return header + fmt.Sprintf(" The first %d lines; read more with start_line/end_line, or use search:\n", head) + numbered(lines, 1, head), nil
}

func (r ReadFileTool) readRange(path, content string, lines []string, from, to int) string {
	if from < 1 {
		from = 1
	}
	if to < from || to > len(lines) {
		to = len(lines)
	}
	if from > len(lines) {
		return fmt.Sprintf("%s has only %d lines.", path, len(lines))
	}
	const maxRange = 400
	clipped := ""
	if to-from+1 > maxRange {
		to = from + maxRange - 1
		clipped = fmt.Sprintf(" (clipped to %d lines)", maxRange)
	}
	if note := r.State.check(path, content, from, to); note != "" {
		return note
	}
	r.State.markRange(path, content, from, to)
	return fmt.Sprintf("%s lines %d-%d of %d%s:\n", path, from, to, len(lines), clipped) + numbered(lines, from, to)
}

func (r ReadFileTool) readSymbol(path, content string, lines []string, name string) string {
	symbols := Outline(path, content)
	if symbols == nil {
		return fmt.Sprintf("Definitions are not recognized in %s. Use search to find %q, then read a line range.", path, name)
	}
	found := findSymbol(symbols, name)
	if len(found) == 0 {
		return fmt.Sprintf("No definition of %q in %s. Its definitions:\n%s", name, path, formatOutline(symbols, 80))
	}
	var b strings.Builder
	for i, s := range found {
		if i == 3 {
			fmt.Fprintf(&b, "… %d more definitions named %s\n", len(found)-3, name)
			break
		}
		end := min(s.End, s.Start+299)
		if note := r.State.check(path, content, s.Start, end); note != "" {
			b.WriteString(note + "\n")
			continue
		}
		r.State.markRange(path, content, s.Start, end)
		fmt.Fprintf(&b, "%s %s %s, lines %d-%d:\n%s\n", path, s.Kind, s.Name, s.Start, end, numbered(lines, s.Start, end))
	}
	return strings.TrimRight(b.String(), "\n")
}

func numbered(lines []string, from, to int) string {
	var b strings.Builder
	for i := from; i <= to && i <= len(lines); i++ {
		fmt.Fprintf(&b, "%5d  %s\n", i, lines[i-1])
	}
	return strings.TrimRight(b.String(), "\n")
}

func estimateTokens(bytes int) int { return (bytes*2 + 6) / 7 }
