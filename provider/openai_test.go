package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

// llamaStream mimics llama.cpp: reasoning, content, a tool call split across
// chunks, then usage and timings in the final chunk.
const llamaStream = `data: {"choices":[{"delta":{"reasoning_content":"Let me "}}]}

data: {"choices":[{"delta":{"reasoning_content":"think."}}]}

data: {"choices":[{"delta":{"content":"Reading "}}]}

data: {"choices":[{"delta":{"content":"go.mod."}}]}

data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"abc","type":"function","function":{"name":"read_file","arguments":"{\"pa"}}]}}]}

data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"th\":\"go.mod\"}"}}]}}]}

data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":1200,"completion_tokens":30},"timings":{"cache_n":1100,"prompt_n":100,"prompt_per_second":97.4,"predicted_n":30,"predicted_per_second":16.9}}

data: [DONE]

`

func TestReadStream(t *testing.T) {
	var gotContent, gotReasoning strings.Builder
	resp, err := readStream(strings.NewReader(llamaStream), StreamHandler{
		OnContent:   func(d string) { gotContent.WriteString(d) },
		OnReasoning: func(d string) { gotReasoning.WriteString(d) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Content != "Reading go.mod." || gotContent.String() != resp.Content {
		t.Errorf("content: %q (streamed %q)", resp.Content, gotContent.String())
	}
	if resp.Reasoning != "Let me think." || gotReasoning.String() != resp.Reasoning {
		t.Errorf("reasoning: %q (streamed %q)", resp.Reasoning, gotReasoning.String())
	}
	if len(resp.ToolCalls) != 1 {
		t.Fatalf("tool calls: %+v", resp.ToolCalls)
	}
	tc := resp.ToolCalls[0]
	if tc.ID != "abc" || tc.Name != "read_file" || tc.Arguments != `{"path":"go.mod"}` {
		t.Errorf("tool call: %+v", tc)
	}
	want := Usage{PromptTokens: 1200, CompletionTokens: 30, CachedTokens: 1100, PromptPerSecond: 97.4, PredictedPerSecond: 16.9}
	if resp.Usage != want || resp.FinishReason != "tool_calls" {
		t.Errorf("usage: %+v finish %q", resp.Usage, resp.FinishReason)
	}
}

func TestReadStreamGeneratesMissingToolCallIDs(t *testing.T) {
	stream := `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"name":"exec","arguments":"{}"}},{"index":1,"function":{"name":"read_file","arguments":"{}"}}]}}]}` + "\n\ndata: [DONE]\n"
	resp, err := readStream(strings.NewReader(stream), StreamHandler{})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.ToolCalls) != 2 || resp.ToolCalls[0].ID != "call_0" || resp.ToolCalls[1].Name != "read_file" {
		t.Fatalf("tool calls: %+v", resp.ToolCalls)
	}
}

func TestReadStreamEngineError(t *testing.T) {
	_, err := readStream(strings.NewReader(`data: {"error":{"message":"context full"}}`+"\n"), StreamHandler{})
	if err == nil || !strings.Contains(err.Error(), "context full") {
		t.Fatalf("got %v", err)
	}
}

// fakeEngine serves the subset of the llama.cpp API the provider uses, and
// records the last chat request.
func fakeEngine(t *testing.T, lastRequest *chatRequest) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"data":[{"id":"local-coder"}]}`)
	})
	mux.HandleFunc("/props", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"default_generation_settings":{"n_ctx":65536}}`)
	})
	mux.HandleFunc("/tokenize", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Content string }
		json.NewDecoder(r.Body).Decode(&body)
		tokens := make([]int, len(strings.Fields(body.Content)))
		json.NewEncoder(w).Encode(map[string]any{"tokens": tokens})
	})
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(data, lastRequest); err != nil {
			t.Errorf("bad request: %v", err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, llamaStream)
	})
	return mux
}

func checkEngine(t *testing.T, p *OpenAIProvider, last *chatRequest) {
	t.Helper()
	ctx := context.Background()

	models, err := p.ListModels(ctx)
	if err != nil || len(models) != 1 || models[0].ID != "local-coder" {
		t.Fatalf("models: %+v %v", models, err)
	}
	if n, err := p.ContextSize(ctx); err != nil || n != 65536 {
		t.Fatalf("context size: %d %v", n, err)
	}
	if n, err := p.Tokenize(ctx, "one two three"); err != nil || n != 3 {
		t.Fatalf("tokenize: %d %v", n, err)
	}

	messages := []Message{
		{Role: "system", Content: "sys"},
		{Role: "user", Content: "hi"},
		{Role: "assistant", ToolCalls: []ToolCall{{ID: "c1", Name: "exec", Arguments: "{}"}}},
		{Role: "tool", ToolCallID: "c1", Content: "ok"},
	}
	resp, err := p.Chat(ctx, messages, []ToolDefinition{{Name: "exec", Parameters: map[string]any{"type": "object"}}}, StreamHandler{})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Content != "Reading go.mod." {
		t.Errorf("content: %q", resp.Content)
	}
	if !last.Stream || !last.StreamOptions.IncludeUsage || last.Model != "local-coder" {
		t.Errorf("request: %+v", last)
	}
	if got := last.Messages[2].ToolCalls; len(got) != 1 || got[0].ID != "c1" || got[0].Type != "function" {
		t.Errorf("assistant tool calls not sent: %+v", got)
	}
	if last.Messages[3].Role != "tool" || last.Messages[3].ToolCallID != "c1" {
		t.Errorf("tool message: %+v", last.Messages[3])
	}
	if len(last.Tools) != 1 || last.Tools[0].Function.Name != "exec" {
		t.Errorf("tools: %+v", last.Tools)
	}
}

func TestProviderOverHTTP(t *testing.T) {
	var last chatRequest
	srv := httptest.NewServer(fakeEngine(t, &last))
	defer srv.Close()
	checkEngine(t, NewOpenAI("llama.cpp", "", "local-coder", srv.URL+"/v1"), &last)
}

func TestProviderOverUnixSocket(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "engine.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Skipf("unix sockets unavailable: %v", err)
	}
	var last chatRequest
	srv := &http.Server{Handler: fakeEngine(t, &last)}
	go srv.Serve(ln)
	defer srv.Close()
	checkEngine(t, NewOpenAI("llama.cpp", "", "local-coder", "unix://"+socket), &last)
}

func TestChatHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":"model not loaded"}`, http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	_, err := NewOpenAI("x", "", "m", srv.URL+"/v1").Chat(context.Background(), nil, nil, StreamHandler{})
	if err == nil || !strings.Contains(err.Error(), "503") || !strings.Contains(err.Error(), "model not loaded") {
		t.Fatalf("got %v", err)
	}
}
