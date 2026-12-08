package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

type ExecTool struct {
	MaxBytes int           // 0: DefaultExecMaxBytes
	Dir      string        // working directory; "" for the current one
	Timeout  time.Duration // 0: DefaultExecTimeout
}

// DefaultExecTimeout bounds a command. Without a bound a command that loops
// (a buggy program under test, an interactive prompt) stops the agent for
// good: a quest once waited 23 hours on one.
const DefaultExecTimeout = 2 * time.Minute

// MaxExecTimeout is the most the model may ask for with timeout_s.
const MaxExecTimeout = 10 * time.Minute

func (e ExecTool) Name() string {
	return "exec"
}

func (e ExecTool) Description() string {
	return "Run a shell command (no input; stopped after 120 s unless timeout_s says otherwise). Long output is clipped to its start and end, so prefer focused commands (grep, head, wc) to dumping large output."
}

func (e ExecTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"command": map[string]any{
				"type":        "string",
				"description": "Shell command to execute",
			},
			"timeout_s": map[string]any{
				"type":        "integer",
				"description": "Seconds before the command is stopped (default 120, at most 600)",
			},
		},
		"required": []string{"command"},
	}
}

type execArgs struct {
	Command  string `json:"command"`
	TimeoutS int    `json:"timeout_s"`
}

func (e ExecTool) Execute(ctx context.Context, args string) (string, error) {
	var parsed execArgs
	if err := json.Unmarshal([]byte(args), &parsed); err != nil {
		return "", err
	}

	timeout := e.Timeout
	if timeout <= 0 {
		timeout = DefaultExecTimeout
	}
	if parsed.TimeoutS > 0 {
		timeout = min(time.Duration(parsed.TimeoutS)*time.Second, MaxExecTimeout)
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(runCtx, "sh", "-c", parsed.Command)
	cmd.Dir = e.Dir
	// Stdin stays nil: the null device, so nothing waits for input. The
	// command runs in its own process group, and the whole group is killed
	// at the deadline: killing sh alone would leave its children running and
	// holding the output open.
	ownProcessGroup(cmd)
	cmd.WaitDelay = 2 * time.Second
	output, err := cmd.CombinedOutput()
	out := clipOutput(string(output), e.MaxBytes)
	if runCtx.Err() == context.DeadlineExceeded && ctx.Err() == nil {
		out += fmt.Sprintf("\n[OpenCola: the command was stopped after %s without finishing. If it should be quick, it probably loops or waits for input: fix that rather than retrying. For a slow command, pass a larger timeout_s (at most %d).]", timeout, int(MaxExecTimeout.Seconds()))
		return out, fmt.Errorf("timed out after %s", timeout)
	}
	return out, err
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
