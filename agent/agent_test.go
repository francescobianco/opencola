package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/francescobianco/opencola/provider"
	"github.com/francescobianco/opencola/tools"
)

type scriptedProvider struct {
	responses []provider.Response
	calls     [][]provider.Message
	toolNames [][]string
}

func (p *scriptedProvider) Name() string      { return "scripted" }
func (p *scriptedProvider) ModelName() string { return "m" }
func (p *scriptedProvider) SetModel(string)   {}
func (p *scriptedProvider) ListModels(context.Context) ([]provider.ModelInfo, error) {
	return nil, nil
}
func (p *scriptedProvider) Chat(_ context.Context, msgs []provider.Message, defs []provider.ToolDefinition, h provider.StreamHandler) (provider.Response, error) {
	p.calls = append(p.calls, append([]provider.Message(nil), msgs...))
	var names []string
	for _, d := range defs {
		names = append(names, d.Name)
	}
	p.toolNames = append(p.toolNames, names)
	r := p.responses[len(p.calls)-1]
	if h.OnContent != nil && r.Content != "" {
		h.OnContent(r.Content)
	}
	return r, nil
}

type echoTool struct{ name string }

func (e echoTool) Name() string               { return e.name }
func (e echoTool) Description() string        { return "echo" }
func (e echoTool) Parameters() map[string]any { return map[string]any{"type": "object"} }
func (e echoTool) Execute(_ context.Context, args string) (string, error) {
	return e.name + ":" + args, nil
}

func TestRunUsesToolProtocol(t *testing.T) {
	p := &scriptedProvider{responses: []provider.Response{
		{ToolCalls: []provider.ToolCall{{ID: "c1", Name: "b", Arguments: `{"x":1}`}}},
		{Content: "done", Usage: provider.Usage{CompletionTokens: 2}},
	}}
	ag := New(p, []tools.Tool{echoTool{"c"}, echoTool{"a"}, echoTool{"b"}})
	ag.SetSystemPrompt("sys")

	var streamed string
	var usages int
	out, err := ag.RunWithHooks(context.Background(), "go", RunHooks{
		OnContent: func(d string) { streamed += d },
		OnUsage:   func(provider.Usage) { usages++ },
	})
	if err != nil {
		t.Fatal(err)
	}
	if out != "done" || streamed != "done" || usages != 2 {
		t.Fatalf("out %q streamed %q usages %d", out, streamed, usages)
	}

	second := p.calls[1]
	roles := []string{"system", "user", "assistant", "tool"}
	if len(second) != len(roles) {
		t.Fatalf("messages: %+v", second)
	}
	for i, role := range roles {
		if second[i].Role != role {
			t.Fatalf("message %d role %q, want %q", i, second[i].Role, role)
		}
	}
	if len(second[2].ToolCalls) != 1 || second[2].ToolCalls[0].ID != "c1" {
		t.Errorf("assistant tool call not kept: %+v", second[2])
	}
	if second[3].ToolCallID != "c1" || second[3].Content != `b:{"x":1}` {
		t.Errorf("tool result: %+v", second[3])
	}

	// Tool order is registration order on every call (stable prompt prefix).
	for _, names := range p.toolNames {
		if len(names) != 3 || names[0] != "c" || names[1] != "a" || names[2] != "b" {
			t.Fatalf("tool order %v", names)
		}
	}
}

func TestRunUnknownToolIsReportedToModel(t *testing.T) {
	p := &scriptedProvider{responses: []provider.Response{
		{ToolCalls: []provider.ToolCall{{ID: "c1", Name: "nope"}}},
		{Content: "ok"},
	}}
	ag := New(p, nil)
	if _, err := ag.Run(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	last := p.calls[1][len(p.calls[1])-1]
	if last.Role != "tool" || last.Content != `error: unknown tool "nope"` {
		t.Fatalf("got %+v", last)
	}
}

type failingProvider struct{ scriptedProvider }

func (p *failingProvider) Chat(context.Context, []provider.Message, []provider.ToolDefinition, provider.StreamHandler) (provider.Response, error) {
	return provider.Response{}, context.Canceled
}

func TestFailedRunIsRolledBack(t *testing.T) {
	ag := New(&failingProvider{}, nil)
	ag.SetSystemPrompt("sys")
	if _, err := ag.Run(context.Background(), "go"); err == nil {
		t.Fatal("expected an error")
	}
	msgs := ag.Messages()
	if len(msgs) != 1 || msgs[0].Role != "system" {
		t.Fatalf("session after failed run: %+v", msgs)
	}
}

// The conversation only grows: every model call's messages start with the
// previous call's messages, byte for byte. This is what lets the engine
// reuse its KV cache across turns.
func TestConversationIsAppendOnly(t *testing.T) {
	p := &scriptedProvider{responses: []provider.Response{
		{ToolCalls: []provider.ToolCall{{ID: "c1", Name: "a", Arguments: "{}"}}},
		{Content: "first"},
		{Content: "second"},
	}}
	ag := New(p, []tools.Tool{echoTool{"a"}})
	ag.SetSystemPrompt("sys")
	ag.Run(context.Background(), "one")
	ag.Run(context.Background(), "two")

	for i := 1; i < len(p.calls); i++ {
		prev, cur := p.calls[i-1], p.calls[i]
		if len(cur) <= len(prev) {
			t.Fatalf("call %d did not grow", i)
		}
		for j := range prev {
			a, b := prev[j], cur[j]
			if a.Role != b.Role || a.Content != b.Content || a.ToolCallID != b.ToolCallID || len(a.ToolCalls) != len(b.ToolCalls) {
				t.Fatalf("call %d rewrote message %d: %+v -> %+v", i, j, a, b)
			}
		}
	}
}

func TestLastStepIsAnnounced(t *testing.T) {
	call := provider.Response{ToolCalls: []provider.ToolCall{{ID: "1", Name: "echo", Arguments: "{}"}}}
	p := &scriptedProvider{responses: []provider.Response{call, call, {Content: "DONE: x"}}}
	a := New(p, []tools.Tool{echoTool{name: "echo"}})
	a.SetMaxSteps(3)
	out, err := a.Run(context.Background(), "go")
	if err != nil || out != "DONE: x" {
		t.Fatalf("out %q err %v", out, err)
	}
	last := p.calls[2][len(p.calls[2])-1]
	if !strings.Contains(last.Content, LastStepNote) || strings.Contains(p.calls[1][len(p.calls[1])-1].Content, LastStepNote) {
		t.Fatalf("note placement: %q", last.Content)
	}
	if len(p.toolNames[2]) != 1 {
		t.Fatal("tool list must stay identical on the last step")
	}
}

func TestRepeatWatch(t *testing.T) {
	w := newRepeatWatch()
	tc := provider.ToolCall{Name: "exec", Arguments: `{"command":"swipl -g t"}`}
	if n := w.check(1, tc, "ERROR: foo", true); n != "" {
		t.Fatalf("first call flagged: %s", n)
	}
	if n := w.check(2, tc, "ERROR: foo", true); !strings.Contains(n, "step 1") {
		t.Fatalf("repeat not flagged: %q", n)
	}
	// Different commands, same error: the third time it is pointed out.
	other := provider.ToolCall{Name: "exec", Arguments: `{"command":"swipl -g t2"}`}
	if n := w.check(3, other, "loading\nERROR: foo", true); !strings.Contains(n, "third") {
		t.Fatalf("same failure not flagged: %q", n)
	}
	// Same command, new output (the code changed): fine.
	if n := w.check(4, tc, "ok", false); n != "" {
		t.Fatalf("changed output flagged: %q", n)
	}
}

// thinkingProvider thinks without end unless asked without thinking.
type thinkingProvider struct {
	scriptedProvider
	noThinking []bool
}

func (p *thinkingProvider) Chat(ctx context.Context, msgs []provider.Message, defs []provider.ToolDefinition, h provider.StreamHandler) (provider.Response, error) {
	p.noThinking = append(p.noThinking, provider.NoThinking(ctx))
	if !provider.NoThinking(ctx) {
		for i := 0; i < 1000; i++ {
			if ctx.Err() != nil {
				return provider.Response{}, ctx.Err()
			}
			h.OnReasoning("hmm, let me think again. ")
		}
	}
	return provider.Response{Content: "answer"}, nil
}

func TestReasoningBudgetAsksAgainWithoutThinking(t *testing.T) {
	p := &thinkingProvider{}
	a := New(p, nil)
	a.SetReasoningBudget(100)
	var cut int
	out, err := a.RunWithHooks(context.Background(), "q", RunHooks{
		OnReasoningCut: func(step, chars int, secs float64) { cut = chars },
	})
	if err != nil || out != "answer" {
		t.Fatalf("out %q err %v", out, err)
	}
	if len(p.noThinking) != 2 || p.noThinking[0] || !p.noThinking[1] {
		t.Fatalf("calls: %v", p.noThinking)
	}
	if cut <= 100 || cut > 200 {
		t.Fatalf("cut after %d characters", cut)
	}
}

type cdTool struct{ echoTool }

func (cdTool) NormalizeArgs(args string) (string, string) {
	if strings.HasPrefix(args, "cd /ws && ") {
		return strings.TrimPrefix(args, "cd /ws && "), "[no cd]"
	}
	return args, ""
}

func TestNormalizedCallsAreKeptAndNotedOnce(t *testing.T) {
	p := &scriptedProvider{responses: []provider.Response{
		{ToolCalls: []provider.ToolCall{{ID: "1", Name: "exec", Arguments: "cd /ws && ls"}}},
		{ToolCalls: []provider.ToolCall{{ID: "2", Name: "exec", Arguments: "cd /ws && pwd"}}},
		{Content: "done"},
	}}
	a := New(p, []tools.Tool{cdTool{echoTool{"exec"}}})
	if _, err := a.Run(context.Background(), "q"); err != nil {
		t.Fatal(err)
	}
	var calls, notes int
	for _, m := range a.Messages() {
		for _, tc := range m.ToolCalls {
			calls++
			if strings.Contains(tc.Arguments, "cd ") {
				t.Fatalf("kept with cd: %s", tc.Arguments)
			}
		}
		if m.Role == "tool" && strings.Contains(m.Content, "[no cd]") {
			notes++
		}
	}
	if calls != 2 || notes != 1 {
		t.Fatalf("calls %d notes %d", calls, notes)
	}
}
