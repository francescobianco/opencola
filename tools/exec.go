package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
)

type ExecTool struct {
	MaxBytes int    // 0: DefaultExecMaxBytes
	Dir      string // working directory; "" for the current one
}

func (e ExecTool) Name() string {
	return "exec"
}

func (e ExecTool) Description() string {
	return "Run a shell command. Long output is clipped to its start and end, so prefer focused commands (grep, head, wc) to dumping large output."
}

func (e ExecTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"command": map[string]any{
				"type":        "string",
				"description": "Shell command to execute",
			},
		},
		"required": []string{"command"},
	}
}

type execArgs struct {
	Command string `json:"command"`
}

func (e ExecTool) Execute(ctx context.Context, args string) (string, error) {
	var parsed execArgs
	if err := json.Unmarshal([]byte(args), &parsed); err != nil {
		return "", err
	}

	cmd := exec.CommandContext(ctx, "sh", "-c", parsed.Command)
	cmd.Dir = e.Dir
	output, err := cmd.CombinedOutput()
	return clipOutput(string(output), e.MaxBytes), err
}

// DefaultExecMaxBytes bounds a command's output in the context (about 1700
// tokens): the start and the end are kept, the middle is dropped.
const DefaultExecMaxBytes = 6000

func clipOutput(out string, max int) string {
	if max <= 0 {
		max = DefaultExecMaxBytes
	}
	if len(out) <= max {
		return out
	}
	head, tail := out[:max*2/3], out[len(out)-max/3:]
	if i := strings.LastIndexByte(head, '\n'); i > 0 {
		head = head[:i+1]
	}
	if i := strings.IndexByte(tail, '\n'); i >= 0 && i < len(tail)-1 {
		tail = tail[i+1:]
	}
	omitted := out[len(head) : len(out)-len(tail)]
	return fmt.Sprintf("%s[… %d lines (%d bytes) omitted: narrow the command, e.g. with head, grep or a smaller directory …]\n%s",
		head, strings.Count(omitted, "\n"), len(omitted), tail)
}
