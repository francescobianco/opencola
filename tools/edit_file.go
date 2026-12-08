package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// EditFileTool replaces one exact piece of text in a file. On a slow model,
// rewriting a whole file to change three lines costs minutes of generation.
type EditFileTool struct {
	State *FileState
}

func (e EditFileTool) Name() string { return "edit_file" }

func (e EditFileTool) Description() string {
	return "Change a file by replacing one exact piece of text with another. old_text must appear exactly once: include enough surrounding lines to make it unique. Prefer this to write_file for changes to existing files."
}

func (e EditFileTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"path":     map[string]any{"type": "string", "description": "File to change"},
			"old_text": map[string]any{"type": "string", "description": "Exact text to replace, unique in the file"},
			"new_text": map[string]any{"type": "string", "description": "Replacement text (empty deletes old_text)"},
		},
		"required": []string{"path", "old_text", "new_text"},
	}
}

type editFileArgs struct {
	Path    string `json:"path"`
	OldText string `json:"old_text"`
	NewText string `json:"new_text"`
}

func (e EditFileTool) Execute(ctx context.Context, args string) (string, error) {
	var a editFileArgs
	if err := json.Unmarshal([]byte(args), &a); err != nil {
		return "", err
	}
	if a.Path == "" || a.OldText == "" {
		return "", ErrInvalidArgs
	}
	content, err := readText(a.Path)
	if err != nil {
		return "", err
	}
	n := strings.Count(content, a.OldText)
	if n == 0 {
		// Models often get indentation or trailing spaces wrong.
		if trimmed := strings.TrimSpace(a.OldText); trimmed != "" && strings.Count(content, trimmed) == 1 {
			a.OldText = trimmed
			a.NewText = strings.TrimSpace(a.NewText)
			n = 1
		} else {
			return "", fmt.Errorf("old_text not found in %s: read the exact lines again (start_line/end_line) and copy them", a.Path)
		}
	}
	if n > 1 {
		return "", fmt.Errorf("old_text appears %d times in %s: include more surrounding lines to make it unique", n, a.Path)
	}
	at := strings.Index(content, a.OldText)
	line := strings.Count(content[:at], "\n") + 1
	updated := content[:at] + a.NewText + content[at+len(a.OldText):]
	info, _ := os.Stat(a.Path)
	mode := os.FileMode(0o644)
	if info != nil {
		mode = info.Mode()
	}
	if err := os.WriteFile(filepath.Clean(a.Path), []byte(updated), mode); err != nil {
		return "", err
	}
	// The model knows the edit: keep tracking in step, so a re-read is
	// answered "unchanged" or with the diff of later changes only.
	e.State.updateIfWhole(a.Path, updated)
	oldLines, newLines := strings.Count(a.OldText, "\n")+1, strings.Count(a.NewText, "\n")+1
	if a.NewText == "" {
		newLines = 0
	}
	msg := fmt.Sprintf("Edited %s at line %d: %d lines replaced by %d.", a.Path, line, oldLines, newLines)
	if note := CheckSyntax(ctx, a.Path); note != "" {
		msg += "\n" + note
	}
	return msg, nil
}
