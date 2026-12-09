package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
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

// leadingCd matches a command that starts by changing to a directory.
var leadingCd = regexp.MustCompile(`^\s*cd\s+("([^"]+)"|'([^']+)'|([^\s;&|]+))\s*(&&|;)\s*`)

// NormalizeArgs drops a leading `cd <working directory> &&`: the command
// already runs there. A small model that writes it once copies it into
// every later call of the run, paying its tokens each time; without it in
// the conversation, there is nothing to copy.
func (e ExecTool) NormalizeArgs(args string) (string, string) {
	var m map[string]any
	if json.Unmarshal([]byte(args), &m) != nil {
		return args, ""
	}
	command, _ := m["command"].(string)
	match := leadingCd.FindStringSubmatch(command)
	if match == nil {
		return args, ""
	}
	dir := e.Dir
	if dir == "" {
		dir, _ = os.Getwd()
	}
	target := match[2] + match[3] + match[4]
	if !samePath(target, dir) {
		return args, ""
	}
	rest := command[len(match[0]):]
	if strings.TrimSpace(rest) == "" {
		return args, ""
	}
	m["command"] = rest
	out, err := json.Marshal(m)
	if err != nil {
		return args, ""
	}
	return string(out), fmt.Sprintf("[OpenCola: commands already run in %s, so the leading `cd %s &&` was removed from your call; leave it out.]", dir, target)
}

// samePath tells whether target (absolute, or "." ) names dir.
func samePath(target, dir string) bool {
	if target == "." || target == "./" {
		return true
	}
	if !filepath.IsAbs(target) || dir == "" {
		return false
	}
	a, b := filepath.Clean(target), filepath.Clean(dir)
	if a == b {
		return true
	}
	ra, err1 := filepath.EvalSymlinks(a)
	rb, err2 := filepath.EvalSymlinks(b)
	return err1 == nil && err2 == nil && ra == rb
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

	shell, shellArgv := shellArgs(parsed.Command)
	cmd := exec.CommandContext(runCtx, shell, shellArgv...)
	cmd.Dir = e.Dir
	// Stdin stays nil: the null device, so nothing waits for input. The
	// command runs in its own process group, and the whole group is killed
	// at the deadline: killing sh alone would leave its children running and
	// holding the output open.
	var procs []procSample
	var killedAt time.Time
	ownProcessGroup(cmd, func(pgid int) { procs, killedAt = sampleGroup(pgid), time.Now() })
	cmd.WaitDelay = 2 * time.Second
	var buf watchedBuffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	started := time.Now()
	err := cmd.Run()
	out := clipOutput(buf.String(), e.MaxBytes)
	if runCtx.Err() == context.DeadlineExceeded && ctx.Err() == nil {
		if killedAt.IsZero() {
			killedAt = time.Now()
		}
		silent := killedAt.Sub(started)
		if last := buf.lastWrite(); !last.IsZero() {
			silent = killedAt.Sub(last)
		}
		out += "\n" + timeoutDiagnosis(timeout, silent, procs)
		return out, fmt.Errorf("timed out after %s", timeout)
	}
	return out, err
}

// watchedBuffer collects output and remembers when it last grew.
type watchedBuffer struct {
	mu   sync.Mutex
	b    strings.Builder
	last time.Time
}

func (w *watchedBuffer) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.last = time.Now()
	return w.b.Write(p)
}

func (w *watchedBuffer) lastWrite() time.Time {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.last
}

func (w *watchedBuffer) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.String()
}

// timeoutDiagnosis tells the model what a command that did not finish was
// doing, so that it does not have to guess: a process burning a core with no
// output is almost always an infinite loop; a quiet group is waiting.
func timeoutDiagnosis(timeout, silent time.Duration, procs []procSample) string {
	silentS := silent.Round(time.Second)
	var busy *procSample
	for i := range procs {
		if procs[i].Comm == "sh" || procs[i].Comm == "ps" {
			continue
		}
		if busy == nil || procs[i].CPU > busy.CPU {
			busy = &procs[i]
		}
	}
	head := fmt.Sprintf("[OpenCola: the command was stopped after %s without finishing; no output for the last %s.", timeout, silentS)
	switch {
	case busy != nil && busy.CPU >= 50:
		return head + fmt.Sprintf(" %s was using %.0f%% of a CPU: it is almost certainly an infinite loop, not a slow computation. Do not run it again as it is: find the loop first.%s]", busy.Comm, busy.CPU, loopHint(busy.Comm))
	case busy != nil:
		return head + fmt.Sprintf(" %s was idle (%.0f%% CPU): it was waiting for something, such as input (there is none: stdin is empty), the network or a lock. Make the command non-interactive.]", busy.Comm, busy.CPU)
	}
	return head + fmt.Sprintf(" If it should be quick, it probably loops or waits: fix that rather than retrying. For a slow command, pass a larger timeout_s (at most %d).]", int(MaxExecTimeout.Seconds()))
}

func loopHint(comm string) string {
	comm = strings.ToLower(comm)
	switch {
	case strings.HasPrefix(comm, "swipl"), strings.HasPrefix(comm, "gprolog"), strings.HasPrefix(comm, "prolog"):
		return " In Prolog look for: a recursive predicate whose base case never matches (a counter that skips it, a missing cut), left recursion, repeat or between/3 followed by a goal that keeps failing, or a generator with infinitely many answers before a test. Try the goal on the smallest input, or bound it with call_with_depth_limit/3 or call_with_time_limit/2."
	case strings.HasPrefix(comm, "python"):
		return " In Python look for a while loop whose condition never changes, or recursion without a base case; try the smallest input."
	case strings.HasPrefix(comm, "node"):
		return " In JavaScript look for a loop whose condition never changes, or a recursion without a base case; try the smallest input."
	}
	return " Look for a loop whose exit condition is never reached; try the smallest input."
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
