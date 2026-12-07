package transcript

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/francescobianco/opencola/agent"
	"github.com/francescobianco/opencola/provider"
)

func events(t *testing.T, path string) []map[string]any {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []map[string]any
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var e map[string]any
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			t.Fatal(err)
		}
		out = append(out, e)
	}
	return out
}

// Simulate: step 1 asks for ls and read_file; step 2 pays 1000 new tokens
// at 50 tok/s for them; the bigger output takes the bigger share.
func TestToolCostAttribution(t *testing.T) {
	dir := t.TempDir()
	w, err := Open(dir, "test", "x", map[string]any{"model": "m"})
	if err != nil {
		t.Fatal(err)
	}
	h := w.Hooks("do it", agent.RunHooks{})
	h.OnCallStart(1, []provider.Message{{Role: "user", Content: "do it"}})
	h.OnCallEnd(1, provider.Response{ToolCalls: []provider.ToolCall{{Name: "exec"}}, Usage: provider.Usage{PromptTokens: 900, CachedTokens: 0, PromptPerSecond: 100, CompletionTokens: 20, PredictedPerSecond: 10}}, 11)
	h.OnToolResult(1, provider.ToolCall{Name: "exec", Arguments: `{"command":"ls -la"}`}, strings.Repeat("x", 300), false, 0.1)
	h.OnToolResult(1, provider.ToolCall{Name: "read_file", Arguments: `{"path":"a.go"}`}, strings.Repeat("y", 2700), false, 0.01)
	h.OnCallEnd(2, provider.Response{Content: "done", Usage: provider.Usage{PromptTokens: 1920, CachedTokens: 920, PromptPerSecond: 50}}, 21)
	w.Close(nil)

	evs := events(t, w.Path())
	if evs[0]["ev"] != "session_start" || evs[0]["model"] != "m" || evs[len(evs)-1]["ev"] != "session_end" {
		t.Fatalf("framing: %v ... %v", evs[0], evs[len(evs)-1])
	}
	costs := map[string]map[string]any{}
	for _, e := range evs {
		if e["dt"] == nil || e["t"] == nil {
			t.Fatalf("event without timestamps: %v", e)
		}
		if e["ev"] == "tool_cost" {
			costs[e["tool"].(string)] = e
		}
		if e["ev"] == "call_end" && e["step"] == float64(2) && (e["new_tokens"] != float64(1000) || e["prefill_s"] != float64(20)) {
			t.Fatalf("call_end %v", e)
		}
	}
	if costs["exec"]["tokens"] != float64(100) || costs["read_file"]["tokens"] != float64(900) || costs["read_file"]["prefill_s"] != float64(18) {
		t.Fatalf("costs %v", costs)
	}
	ignore, _ := os.ReadFile(filepath.Join(dir, ".opencola", ".gitignore"))
	if !strings.Contains(string(ignore), "transcripts/") {
		t.Fatal("transcripts not ignored")
	}
}

func TestNilWriterIsSafe(t *testing.T) {
	var w *Writer
	h := w.Hooks("x", agent.RunHooks{})
	if h.OnCallEnd != nil {
		t.Fatal("nil writer should not wrap hooks")
	}
	w.Event("x", nil)
	w.Close(nil)
}
