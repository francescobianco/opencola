package ocp

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/francescobianco/opencola/agent"
	"github.com/francescobianco/opencola/provider"
)

type fakeModel struct{}

func (fakeModel) Name() string      { return "fake" }
func (fakeModel) ModelName() string { return "fake-model" }
func (fakeModel) SetModel(string)   {}
func (fakeModel) ListModels(context.Context) ([]provider.ModelInfo, error) {
	return nil, nil
}
func (fakeModel) Chat(_ context.Context, msgs []provider.Message, _ []provider.ToolDefinition, _ provider.StreamHandler) (provider.Response, error) {
	return provider.Response{Content: "answer to " + msgs[len(msgs)-1].Content, Usage: provider.Usage{PromptTokens: 10, CompletionTokens: 3}}, nil
}
func (fakeModel) Complete(_ context.Context, req provider.CompletionRequest) (provider.CompletionResult, error) {
	if req.Grammar != "" {
		return provider.CompletionResult{Text: "A"}, nil
	}
	return provider.CompletionResult{Text: "predicted"}, nil
}

func run(t *testing.T, input string) []string {
	t.Helper()
	ag := agent.New(fakeModel{}, nil)
	srv := New(Config{Version: "test", Main: fakeModel{}, Agent: ag, Engine: Engine{Provider: "fake"}})
	var out bytes.Buffer
	if err := srv.Serve(strings.NewReader(input), &out); err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(out.String()), "\n")
}

func find(lines []string, keyword string, match func(map[string]any) bool) map[string]any {
	for _, l := range lines {
		k, rest, _ := strings.Cut(l, " ")
		if k != keyword {
			continue
		}
		var m map[string]any
		_ = json.Unmarshal([]byte(rest), &m)
		if match == nil || match(m) {
			return m
		}
	}
	return nil
}

func byID(id string) func(map[string]any) bool {
	return func(m map[string]any) bool { return m["id"] == id }
}

func TestHandshake(t *testing.T) {
	lines := run(t, "ocp\nisready\nquit\n")
	if !strings.HasPrefix(lines[0], "id ") {
		t.Fatalf("first line %q", lines[0])
	}
	if find(lines, "ocpok", nil) == nil && !contains(lines, "ocpok") {
		t.Fatal("missing ocpok")
	}
	if r := find(lines, "readyok", nil); r == nil || r["connected"] != true {
		t.Fatalf("readyok %v", r)
	}
	if lines[len(lines)-1] != "bye" {
		t.Fatalf("last line %q", lines[len(lines)-1])
	}
}

func contains(lines []string, s string) bool {
	for _, l := range lines {
		if l == s {
			return true
		}
	}
	return false
}

func TestLanesAndPlainText(t *testing.T) {
	lines := run(t, strings.Join([]string{
		`oracle {"id":"o","question":"ok?"}`,
		`predict {"id":"p","prompt":"next?"}`,
		`infer {"id":"i","prompt":"hi"}`,
		`oracle is this plain text?`,
		`decide {"id":"d","situation":"s","options":[{"id":"x"},{"id":"y"}]}`,
	}, "\n")+"\n")

	if r := find(lines, "result", byID("o")); r == nil || r["answer"] != "yes" || r["ok"] != true {
		t.Fatalf("oracle %v", r)
	}
	if r := find(lines, "result", byID("p")); r == nil || r["text"] != "predicted" {
		t.Fatalf("predict %v", r)
	}
	if r := find(lines, "result", byID("i")); r == nil || r["text"] != "predicted" {
		t.Fatalf("infer %v", r)
	}
	if r := find(lines, "result", byID("d")); r == nil || r["answer"] != "x" {
		t.Fatalf("decide %v", r)
	}
	if r := find(lines, "result", func(m map[string]any) bool { return strings.HasPrefix(m["id"].(string), "oracle-") }); r == nil || r["answer"] != "yes" {
		t.Fatalf("plain-text oracle %v", r)
	}
}

func TestTaskEventsSessionAndStats(t *testing.T) {
	lines := run(t, "task {\"id\":\"t\",\"prompt\":\"hello\"}\n")
	if find(lines, "event", func(m map[string]any) bool { return m["type"] == "call_start" }) == nil {
		t.Fatal("missing call_start event")
	}
	end := find(lines, "event", func(m map[string]any) bool { return m["type"] == "call_end" })
	if end == nil || end["text"] != "answer to hello" {
		t.Fatalf("call_end %v", end)
	}
	if r := find(lines, "result", byID("t")); r == nil || r["text"] != "answer to hello" || r["steps"] != float64(1) {
		t.Fatalf("result %v", r)
	}
}

func TestSetOptionAndErrors(t *testing.T) {
	lines := run(t, strings.Join([]string{
		"setoption name main.max_steps value 3",
		"setoption name main.max_steps value -1",
		"setoption name nope value 1",
		"setoption name oracle.system value Line one\\nline two",
		"bogus",
		"decide plain text is not enough",
		"stop missing",
	}, "\n")+"\n")

	if find(lines, "ok", func(m map[string]any) bool { return m["name"] == "main.max_steps" && m["value"] == "3" }) == nil {
		t.Fatal("max_steps not set")
	}
	if find(lines, "ok", func(m map[string]any) bool { return m["value"] == "Line one\nline two" }) == nil {
		t.Fatal("escaped newline not decoded")
	}
	errors := 0
	for _, l := range lines {
		if strings.HasPrefix(l, "error ") {
			errors++
		}
	}
	if errors != 5 {
		t.Fatalf("expected 5 errors, got %d:\n%s", errors, strings.Join(lines, "\n"))
	}
}
