package cmd

import (
	"strings"
	"testing"

	"github.com/francescobianco/opencola/agent"
	"github.com/francescobianco/opencola/provider"
	"github.com/francescobianco/opencola/transcript"
)

func TestAuditFindsCostlyListingAndRepeatedReads(t *testing.T) {
	dir := t.TempDir()
	w, _ := transcript.Open(dir, "quest", "q", nil)
	h := w.Hooks("brief", agent.RunHooks{})
	usage := func(prompt, cached int) provider.Response {
		return provider.Response{Usage: provider.Usage{PromptTokens: prompt, CachedTokens: cached, PromptPerSecond: 14, CompletionTokens: 30, PredictedPerSecond: 7}}
	}
	h.OnCallEnd(1, usage(1000, 0), 75)
	h.OnToolResult(1, provider.ToolCall{Name: "exec", Arguments: `{"command":"ls -R"}`}, strings.Repeat("file.go\n", 1200), false, 0.2)
	h.OnCallEnd(2, usage(3800, 1000), 210)
	h.OnToolResult(2, provider.ToolCall{Name: "exec", Arguments: `{"command":"which swipl gprolog brew"}`}, "brew not found", false, 0)
	h.OnToolResult(2, provider.ToolCall{Name: "read_file", Arguments: `{"path":"QUEST.md"}`}, "mission", false, 0)
	h.OnCallEnd(3, usage(3850, 3800), 9)
	h.OnToolResult(3, provider.ToolCall{Name: "read_file", Arguments: `{"path":"QUEST.md"}`}, "mission", false, 0)
	h.OnCallEnd(4, usage(3900, 3850), 9)
	w.Close(nil)

	a := newAudit()
	if err := a.read(w.Path()); err != nil {
		t.Fatal(err)
	}
	r := a.report(5)
	tools := r["tools"].([]*toolAgg)
	if tools[0].Tool != "exec" || tools[0].PaidSeconds < 190 {
		t.Fatalf("exec should be the costliest: %+v", tools[0])
	}
	all := strings.Join(r["suggestions"].([]string), "\n")
	for _, want := range []string{"Prefill is", "exec returns about", "Directory listings ran 1 times", "QUEST.md, 2 times", "probed the environment 1 times"} {
		if !strings.Contains(all, want) {
			t.Errorf("suggestions lack %q:\n%s", want, all)
		}
	}
}
