package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// SearchTool finds lines matching a regular expression across the project,
// with a bounded output. It needs no external program.
type SearchTool struct{}

func (SearchTool) Name() string { return "search" }

func (SearchTool) Description() string {
	return "Search files for a regular expression (RE2 syntax) and get matching lines as path:line: text. Use it to find where something is defined or used, then read only those lines. Skips .git, node_modules, vendor, hidden directories and binary files."
}

func (SearchTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"pattern":     map[string]any{"type": "string", "description": "Regular expression"},
			"path":        map[string]any{"type": "string", "description": "Directory or file to search (default: current directory)"},
			"glob":        map[string]any{"type": "string", "description": "Only files whose name matches, e.g. *.go or *.pl"},
			"ignore_case": map[string]any{"type": "boolean"},
			"max_results": map[string]any{"type": "integer", "description": "Default 40"},
		},
		"required": []string{"pattern"},
	}
}

type searchArgs struct {
	Pattern    string `json:"pattern"`
	Path       string `json:"path"`
	Glob       string `json:"glob"`
	IgnoreCase bool   `json:"ignore_case"`
	MaxResults int    `json:"max_results"`
}

func (SearchTool) Execute(ctx context.Context, args string) (string, error) {
	var a searchArgs
	if err := json.Unmarshal([]byte(args), &a); err != nil {
		return "", err
	}
	if a.Pattern == "" {
		return "", ErrInvalidArgs
	}
	expr := a.Pattern
	if a.IgnoreCase {
		expr = "(?i)" + expr
	}
	re, err := regexp.Compile(expr)
	if err != nil {
		return "", fmt.Errorf("invalid pattern: %w", err)
	}
	root := a.Path
	if root == "" {
		root = "."
	}
	max := a.MaxResults
	if max <= 0 || max > 200 {
		max = 40
	}
	var out []string
	total, files := 0, 0
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		name := d.Name()
		if d.IsDir() {
			if path != root && (strings.HasPrefix(name, ".") || name == "node_modules" || name == "vendor" || name == "__pycache__" || name == "target" || name == "dist") {
				return filepath.SkipDir
			}
			return nil
		}
		if a.Glob != "" {
			if ok, _ := filepath.Match(a.Glob, name); !ok {
				return nil
			}
		}
		info, err := d.Info()
		if err != nil || info.Size() > 2<<20 {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil || bytes.IndexByte(data[:min(len(data), 8000)], 0) >= 0 {
			return nil
		}
		files++
		for i, line := range strings.Split(string(data), "\n") {
			if !re.MatchString(line) {
				continue
			}
			total++
			if len(out) < max {
				line = strings.TrimSpace(line)
				if len(line) > 160 {
					line = line[:160] + "…"
				}
				out = append(out, fmt.Sprintf("%s:%d: %s", filepath.ToSlash(path), i+1, line))
			}
		}
		return nil
	})
	if err != nil && ctx.Err() != nil {
		return "", err
	}
	if total == 0 {
		return fmt.Sprintf("No matches for %q in %d files.", a.Pattern, files), nil
	}
	res := strings.Join(out, "\n")
	if total > len(out) {
		res += fmt.Sprintf("\n… %d more matches not shown: narrow the pattern, path or glob.", total-len(out))
	}
	return res, nil
}
