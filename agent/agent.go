package agent

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/francescobianco/opencola/provider"
	"github.com/francescobianco/opencola/session"
	"github.com/francescobianco/opencola/tools"
)

type Agent struct {
	provider     provider.Provider
	tools        map[string]tools.Tool
	order        []string
	session      *session.Session
	systemPrompt string
	maxSteps     int
	// reasoningBudget, in characters, cuts a call whose thinking runs
	// longer and asks again without thinking (0: no limit).
	reasoningBudget int
}

func New(p provider.Provider, toolList []tools.Tool) *Agent {
	toolMap := make(map[string]tools.Tool)
	order := make([]string, 0, len(toolList))
	for _, t := range toolList {
		toolMap[t.Name()] = t
		order = append(order, t.Name())
	}
	return &Agent{
		provider: p,
		tools:    toolMap,
		order:    order,
		session:  session.New(),
		maxSteps: DefaultMaxSteps,
	}
}

// SetMaxSteps bounds the model calls of one run.
func (a *Agent) SetMaxSteps(n int) {
	if n > 0 {
		a.maxSteps = n
	}
}

// SetReasoningBudget bounds the thinking of one model call, in characters:
// past it the call is stopped and asked again with thinking off. The prompt
// is the same, so the engine has it cached and the second call starts at
// once. 0 means no limit.
func (a *Agent) SetReasoningBudget(chars int) { a.reasoningBudget = max(chars, 0) }

// Restore replaces the conversation, for resuming a saved session. The
// messages are kept byte for byte, so a restored engine cache still matches.
func (a *Agent) Restore(messages []provider.Message) {
	a.session.Messages = append([]provider.Message(nil), messages...)
	a.forgetFiles()
}

// Messages returns a copy of the conversation so far.
func (a *Agent) Messages() []provider.Message {
	return append([]provider.Message(nil), a.session.Messages...)
}

// SetSystemPrompt sets the system message that opens every conversation. It
// should stay byte-identical for the whole session so the engine can reuse
// its KV cache.
func (a *Agent) SetSystemPrompt(prompt string) {
	a.systemPrompt = prompt
}

// Provider returns the active provider, or nil.
func (a *Agent) Provider() provider.Provider {
	return a.provider
}

func (a *Agent) SetProvider(p provider.Provider) {
	a.provider = p
	a.session.Clear()
}

func (a *Agent) IsConnected() bool {
	return a.provider != nil
}

func (a *Agent) ListModels(ctx context.Context) ([]provider.ModelInfo, error) {
	if a.provider == nil {
		return nil, fmt.Errorf("not connected to any provider")
	}
	return a.provider.ListModels(ctx)
}

func (a *Agent) ProviderName() string {
	if a.provider == nil {
		return "none"
	}
	return a.provider.Name()
}

func (a *Agent) ModelName() string {
	if a.provider == nil {
		return "none"
	}
	return a.provider.ModelName()
}

func (a *Agent) SetModel(model string) {
	if a.provider != nil {
		a.provider.SetModel(model)
	}
}

// RunHooks lets the caller follow a run as it happens. All fields are optional.
type RunHooks struct {
	OnLog       func(string)
	OnContent   func(delta string)
	OnReasoning func(delta string)
	OnUsage     func(provider.Usage)

	// Structured hooks, for controllers that observe a run (see docs/OCP.md).
	OnCallStart  func(step int, messages []provider.Message)
	OnCallEnd    func(step int, resp provider.Response, seconds float64)
	OnToolCall   func(step int, call provider.ToolCall)
	OnToolResult func(step int, call provider.ToolCall, output string, failed bool, seconds float64)
	// OnReasoningCut: a call thought past the budget and is asked again
	// without thinking.
	OnReasoningCut func(step int, chars int, seconds float64)
}

// LastStepNote is appended to the tool results before the last allowed model
// call.
const LastStepNote = "[OpenCola: you have one model call left. Do not call any tool: give your final answer now, including what remains to be done.]"

// DefaultMaxSteps bounds the number of model calls in one run, so a model
// stuck in a tool loop cannot run forever.
const DefaultMaxSteps = 50

func (a *Agent) Run(ctx context.Context, input string) (string, error) {
	return a.RunWithHooks(ctx, input, RunHooks{})
}

func (a *Agent) RunWithHooks(ctx context.Context, input string, hooks RunHooks) (string, error) {
	if a.provider == nil {
		return "", fmt.Errorf("not connected to any provider. Use /connect to connect first")
	}
	log := func(format string, args ...any) {
		if hooks.OnLog != nil {
			hooks.OnLog(fmt.Sprintf(format, args...))
		}
	}

	if len(a.session.Messages) == 0 && a.systemPrompt != "" {
		a.session.Add(provider.Message{Role: "system", Content: a.systemPrompt})
	}
	// A failed or cancelled run is rolled back, so the conversation never
	// keeps a question without an answer.
	before := len(a.session.Messages)
	a.session.Add(provider.Message{Role: "user", Content: input})

	var result strings.Builder
	defs := a.getToolDefinitions()
	repeats := newRepeatWatch()
	noted := map[string]bool{}

	for step := 1; step <= a.maxSteps; step++ {
		log("querying model %s", a.provider.ModelName())
		if hooks.OnCallStart != nil {
			hooks.OnCallStart(step, a.Messages())
		}

		started := time.Now()
		resp, err := a.chat(ctx, step, defs, hooks)
		if err != nil {
			a.session.Messages = a.session.Messages[:before]
			a.forgetFiles()
			return result.String(), fmt.Errorf("chat: %w", err)
		}
		if hooks.OnUsage != nil {
			hooks.OnUsage(resp.Usage)
		}
		if hooks.OnCallEnd != nil {
			hooks.OnCallEnd(step, resp, time.Since(started).Seconds())
		}

		// Calls are kept as normalized by their tools (see tools.ArgsNormalizer).
		var notes map[int]string
		for i, tc := range resp.ToolCalls {
			n, ok := a.tools[tc.Name].(tools.ArgsNormalizer)
			if !ok {
				continue
			}
			args, note := n.NormalizeArgs(tc.Arguments)
			if args == tc.Arguments {
				continue
			}
			resp.ToolCalls[i].Arguments = args
			if note != "" && !noted[note] {
				noted[note] = true
				if notes == nil {
					notes = map[int]string{}
				}
				notes[i] = note
			}
		}

		// Reasoning is shown live but not kept: it would only fill the context.
		a.session.Add(provider.Message{
			Role:      "assistant",
			Content:   resp.Content,
			ToolCalls: resp.ToolCalls,
		})
		result.WriteString(resp.Content)

		if len(resp.ToolCalls) == 0 {
			return result.String(), nil
		}

		for i, tc := range resp.ToolCalls {
			if hooks.OnToolCall != nil {
				hooks.OnToolCall(step, tc)
			}
			toolStart := time.Now()
			output, failed := a.runTool(ctx, tc, log)
			if note := repeats.check(step, tc, output, failed); note != "" {
				output += "\n\n" + note
			}
			if note := notes[i]; note != "" {
				output += "\n\n" + note
			}
			if hooks.OnToolResult != nil {
				hooks.OnToolResult(step, tc, output, failed, time.Since(toolStart).Seconds())
			}
			a.session.Add(provider.Message{
				Role:       "tool",
				ToolCallID: tc.ID,
				Content:    output,
			})
		}
		// Warn before the last call, so the run ends with an answer instead
		// of being lost at the step limit. The note is appended to the last
		// tool result: the tool list stays identical and the prompt prefix
		// stays cached.
		if step == a.maxSteps-1 {
			last := &a.session.Messages[len(a.session.Messages)-1]
			last.Content += "\n\n" + LastStepNote
		}
	}

	a.session.Messages = a.session.Messages[:before]
	a.forgetFiles()
	return result.String(), fmt.Errorf("stopped after %d model calls without a final answer", a.maxSteps)
}

// chat makes one model call. With a reasoning budget, a call that thinks
// past it is stopped and made again with thinking off.
func (a *Agent) chat(ctx context.Context, step int, defs []provider.ToolDefinition, hooks RunHooks) (provider.Response, error) {
	handler := provider.StreamHandler{OnContent: hooks.OnContent, OnReasoning: hooks.OnReasoning}
	if a.reasoningBudget <= 0 {
		return a.provider.Chat(ctx, a.session.Messages, defs, handler)
	}
	callCtx, cancel := context.WithCancel(ctx)
	chars, cut := 0, false
	started := time.Now()
	handler.OnReasoning = func(d string) {
		if hooks.OnReasoning != nil {
			hooks.OnReasoning(d)
		}
		chars += utf8.RuneCountInString(d)
		if chars > a.reasoningBudget && !cut {
			cut = true
			cancel()
		}
	}
	resp, err := a.provider.Chat(callCtx, a.session.Messages, defs, handler)
	cancel()
	if !cut || ctx.Err() != nil {
		return resp, err
	}
	if hooks.OnReasoningCut != nil {
		hooks.OnReasoningCut(step, chars, time.Since(started).Seconds())
	}
	handler.OnReasoning = hooks.OnReasoning
	return a.provider.Chat(provider.WithoutThinking(ctx), a.session.Messages, defs, handler)
}

func (a *Agent) runTool(ctx context.Context, tc provider.ToolCall, log func(string, ...any)) (string, bool) {
	tool, ok := a.tools[tc.Name]
	if !ok {
		log("unknown tool: %s", tc.Name)
		return fmt.Sprintf("error: unknown tool %q", tc.Name), true
	}
	log("running tool: %s %s", tc.Name, summarizeArgs(tc.Arguments))
	output, err := tool.Execute(ctx, tc.Arguments)
	if err != nil {
		output = strings.TrimSpace(output + "\nerror: " + err.Error())
	}
	log("tool completed: %s", tc.Name)
	return output, err != nil
}

func summarizeArgs(args string) string {
	args = strings.Join(strings.Fields(args), " ")
	if len(args) > 80 {
		args = args[:77] + "..."
	}
	return args
}

// getToolDefinitions returns the tools in registration order. The order must
// be stable: tool schemas are part of the prompt prefix, and any change in it
// throws away the engine's KV cache.
func (a *Agent) getToolDefinitions() []provider.ToolDefinition {
	defs := make([]provider.ToolDefinition, 0, len(a.order))
	for _, name := range a.order {
		t := a.tools[name]
		defs = append(defs, provider.ToolDefinition{
			Name:        t.Name(),
			Description: t.Description(),
			Parameters:  t.Parameters(),
		})
	}
	return defs
}

func (a *Agent) Reset() {
	a.session.Clear()
	a.forgetFiles()
}

// forgetFiles tells the tools that track what the conversation has seen
// that it lost messages: a rolled-back read is no longer in the context.
func (a *Agent) forgetFiles() {
	for _, t := range a.tools {
		if f, ok := t.(tools.Forgetter); ok {
			f.Forget()
		}
	}
}

// repeatWatch notices a run going in circles, which a small model does not
// see by itself: the same call giving the same result again, or the same
// failure over and over.
type repeatWatch struct {
	calls    map[string]repeatSeen // tool + arguments -> first time seen
	failures map[string]int        // failure output -> times seen
}

type repeatSeen struct {
	step   int
	output string
}

func newRepeatWatch() *repeatWatch {
	return &repeatWatch{calls: map[string]repeatSeen{}, failures: map[string]int{}}
}

func (w *repeatWatch) check(step int, tc provider.ToolCall, output string, failed bool) string {
	sameFailures := 0
	if failed {
		sig := failureSignature(output)
		w.failures[sig]++
		sameFailures = w.failures[sig]
	}
	key := tc.Name + "\x00" + strings.Join(strings.Fields(tc.Arguments), " ")
	prev, seen := w.calls[key]
	if !seen {
		w.calls[key] = repeatSeen{step, output}
	}
	switch {
	case seen && prev.output == output && tc.Name != "write_file" && tc.Name != "edit_file":
		return fmt.Sprintf("[OpenCola: you already made this exact call at step %d and got the same result. Running it again will not change anything: change the code or the command first, or explain what you expected.]", prev.step)
	case sameFailures >= 3:
		return fmt.Sprintf("[OpenCola: this is the same failure for the %s time. What you are trying does not address its cause: stop and read the error message, or look at the code it points to, before trying again.]", ordinal(sameFailures))
	}
	return ""
}

// failureSignature keeps the lines that say what went wrong, so that the
// same error from slightly different commands counts as the same failure.
func failureSignature(output string) string {
	var keep []string
	for _, line := range strings.Split(output, "\n") {
		l := strings.ToLower(line)
		if strings.Contains(l, "error") || strings.Contains(l, "exception") || strings.Contains(l, "warning") || strings.Contains(l, "fail") {
			keep = append(keep, strings.TrimSpace(line))
		}
	}
	if len(keep) == 0 {
		return strings.TrimSpace(output)
	}
	return strings.Join(keep, "\n")
}

func ordinal(n int) string {
	switch n {
	case 3:
		return "third"
	case 4:
		return "fourth"
	case 5:
		return "fifth"
	}
	return fmt.Sprintf("%dth", n)
}
