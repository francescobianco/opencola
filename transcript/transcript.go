// Package transcript records every OpenCola session (TUI, OCP, quest) as a
// JSON-lines file inside the project, in .opencola/transcripts/ (ignored by
// git). Every event carries a timestamp and the seconds since the session
// started, and the model and tool events carry the numbers that matter on a
// slow machine: new prompt tokens, prefill and decode seconds, queue wait,
// and how many tokens (and prefill seconds) each tool result cost the next
// model call. `opencola audit` reads them back.
package transcript

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/francescobianco/opencola/agent"
	"github.com/francescobianco/opencola/provider"
)

// Dir is where a workspace keeps its transcripts.
func Dir(workspace string) string { return filepath.Join(workspace, ".opencola", "transcripts") }

// MaxText bounds the text kept per field (tool outputs, answers); the full
// length is always recorded.
const MaxText = 6000

// Writer appends events to one transcript file. A nil *Writer is valid and
// records nothing.
type Writer struct {
	mu    sync.Mutex
	f     *os.File
	path  string
	start time.Time

	// tool results since the last model call, to attribute its prompt cost
	pending []pendingTool
	lastNew int
}

type pendingTool struct {
	step         int
	name, args   string
	chars, lines int
}

// Open starts a transcript for a session of the given kind (tui, ocp,
// quest) in workspace. name qualifies it (the quest's name).
func Open(workspace, kind, name string, info map[string]any) (*Writer, error) {
	dir := Dir(workspace)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	ensureIgnored(workspace)
	start := time.Now()
	file := start.Format("2006-01-02T15-04-05") + "-" + kind
	if name != "" {
		file += "-" + name
	}
	path := filepath.Join(dir, file+".jsonl")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, err
	}
	w := &Writer{f: f, path: path, start: start}
	fields := map[string]any{"kind": kind, "name": name, "cwd": workspace, "pid": os.Getpid()}
	for k, v := range info {
		fields[k] = v
	}
	w.Event("session_start", fields)
	return w, nil
}

// ensureIgnored keeps transcripts out of git: .opencola/.gitignore lists
// transcripts/ (quest journals under .opencola/quests stay versioned).
func ensureIgnored(workspace string) {
	path := filepath.Join(workspace, ".opencola", ".gitignore")
	data, _ := os.ReadFile(path)
	if strings.Contains(string(data), "transcripts/") {
		return
	}
	text := string(data)
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	_ = os.WriteFile(path, []byte(text+"transcripts/\n"), 0o644)
}

// Path is the transcript file.
func (w *Writer) Path() string {
	if w == nil {
		return ""
	}
	return w.path
}

// Event appends one event.
func (w *Writer) Event(kind string, fields map[string]any) {
	if w == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.write(kind, fields)
}

func (w *Writer) write(kind string, fields map[string]any) {
	now := time.Now()
	e := map[string]any{"t": now.Format(time.RFC3339Nano), "dt": round(now.Sub(w.start).Seconds(), 3), "ev": kind}
	for k, v := range fields {
		e[k] = v
	}
	data, err := json.Marshal(e)
	if err != nil {
		data, _ = json.Marshal(map[string]any{"t": e["t"], "ev": kind, "error": err.Error()})
	}
	_, _ = w.f.Write(append(data, '\n'))
}

// Close ends the transcript.
func (w *Writer) Close(fields map[string]any) {
	if w == nil {
		return
	}
	w.Event("session_end", fields)
	w.mu.Lock()
	w.f.Close()
	w.mu.Unlock()
}

// Clip shortens text for the transcript.
func Clip(s string) string {
	if len(s) <= MaxText {
		return s
	}
	return s[:MaxText] + fmt.Sprintf("… [%d more bytes]", len(s)-MaxText)
}

// EstimateTokens is a rough token count for text (about 3.5 bytes per token
// for code and English).
func EstimateTokens(chars int) int { return int(math.Ceil(float64(chars) / 3.5)) }

func round(f float64, digits int) float64 {
	p := math.Pow(10, float64(digits))
	return math.Round(f*p) / p
}

// Hooks wraps an agent run's hooks so that the run is recorded: the prompt,
// every model call with its timings, every tool call with its output, and
// the cost of each tool result in the next call's prefill.
func (w *Writer) Hooks(prompt string, h agent.RunHooks) agent.RunHooks {
	if w == nil {
		return h
	}
	w.Event("user", map[string]any{"chars": len(prompt), "est_tokens": EstimateTokens(len(prompt)), "text": Clip(prompt)})
	calls := map[int]time.Time{}
	var mu sync.Mutex
	out := h
	out.OnCallStart = func(step int, msgs []provider.Message) {
		mu.Lock()
		calls[step] = time.Now()
		mu.Unlock()
		chars := 0
		for _, m := range msgs {
			chars += len(m.Content)
			for _, tc := range m.ToolCalls {
				chars += len(tc.Arguments)
			}
		}
		w.Event("call_start", map[string]any{"step": step, "messages": len(msgs), "context_chars": chars, "est_context_tokens": EstimateTokens(chars)})
		if h.OnCallStart != nil {
			h.OnCallStart(step, msgs)
		}
	}
	out.OnCallEnd = func(step int, resp provider.Response, secs float64) {
		w.callEnd(step, resp, secs)
		if h.OnCallEnd != nil {
			h.OnCallEnd(step, resp, secs)
		}
	}
	out.OnToolResult = func(step int, call provider.ToolCall, output string, failed bool, secs float64) {
		w.mu.Lock()
		w.pending = append(w.pending, pendingTool{step: step, name: call.Name, args: call.Arguments, chars: len(output), lines: strings.Count(output, "\n") + 1})
		w.write("tool", map[string]any{
			"step": step, "tool": call.Name, "args": Clip(call.Arguments), "secs": round(secs, 3), "failed": failed,
			"output_chars": len(output), "output_lines": strings.Count(output, "\n") + 1,
			"est_tokens": EstimateTokens(len(output)), "output": Clip(output),
		})
		w.mu.Unlock()
		if h.OnToolResult != nil {
			h.OnToolResult(step, call, output, failed, secs)
		}
	}
	out.OnReasoningCut = func(step, chars int, secs float64) {
		w.Event("reasoning_cut", map[string]any{"step": step, "chars": chars, "secs": round(secs, 3)})
		if h.OnReasoningCut != nil {
			h.OnReasoningCut(step, chars, secs)
		}
	}
	return out
}

// callEnd records a model call and attributes its new prompt tokens to the
// tool results that came before it, in proportion to their size.
func (w *Writer) callEnd(step int, resp provider.Response, secs float64) {
	u := resp.Usage
	newTokens := u.PromptTokens - u.CachedTokens
	prefill := 0.0
	if u.PromptPerSecond > 0 {
		prefill = float64(newTokens) / u.PromptPerSecond
	}
	decode := 0.0
	if u.PredictedPerSecond > 0 {
		decode = float64(u.CompletionTokens) / u.PredictedPerSecond
	}
	var calls []map[string]string
	for _, tc := range resp.ToolCalls {
		calls = append(calls, map[string]string{"tool": tc.Name, "args": Clip(tc.Arguments)})
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.write("call_end", map[string]any{
		"step": step, "secs": round(secs, 3), "ttft_s": u.FirstToken,
		"prompt_tokens": u.PromptTokens, "cached_tokens": u.CachedTokens, "new_tokens": newTokens,
		"prefill_tok_s": round(u.PromptPerSecond, 2), "decode_tok_s": round(u.PredictedPerSecond, 2),
		"prefill_s": round(prefill, 2), "decode_s": round(decode, 2), "generated_tokens": u.CompletionTokens,
		"finish": resp.FinishReason, "content_chars": len(resp.Content), "reasoning_chars": len(resp.Reasoning),
		"content": Clip(resp.Content), "tool_calls": calls,
	})
	total := 0
	for _, p := range w.pending {
		total += p.chars
	}
	for _, p := range w.pending {
		share := 0.0
		if total > 0 {
			share = float64(p.chars) / float64(total)
		}
		w.write("tool_cost", map[string]any{
			"tool_step": p.step, "paid_at_step": step, "tool": p.name, "args": clipShort(p.args),
			"output_chars": p.chars, "output_lines": p.lines,
			"tokens": int(math.Round(share * float64(newTokens))), "prefill_s": round(share*prefill, 2),
		})
	}
	w.pending = nil
	w.lastNew = newTokens
}

func clipShort(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 200 {
		return s[:200] + "…"
	}
	return s
}
