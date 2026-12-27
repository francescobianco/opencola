package provider

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"
)

// OpenAIProvider talks to any OpenAI-compatible chat completions endpoint. It
// is a small hand-written client rather than an SDK so that it can read the
// extra fields local engines report (reasoning_content, llama.cpp timings and
// cache figures) and reach engines listening on a unix socket.
type OpenAIProvider struct {
	http           *http.Client
	baseURL        string // e.g. http://127.0.0.1:8080/v1
	apiKey         string
	model          string
	name           string
	fallbackModels []ModelInfo
	allowedModels  map[string]struct{}
	temperature    *float64
	noThinking     bool
	slot           *int // pinned engine slot, nil for any
}

// NewOpenAI builds a provider. baseURL may be an http(s) URL or
// unix:///path/to/engine.sock, in which case requests go over that socket
// with the usual /v1 prefix.
func NewOpenAI(name, apiKey, model, baseURL string, fallbackModels ...[]ModelInfo) *OpenAIProvider {
	if apiKey == "" {
		apiKey = os.Getenv("OPENAI_API_KEY")
	}
	if model == "" {
		model = "gpt-4o"
	}
	if name == "" {
		name = "openai"
	}
	if baseURL == "" {
		baseURL = "https://api.openai.com/v1"
	}

	var models []ModelInfo
	if len(fallbackModels) > 0 {
		models = fallbackModels[0]
	}
	allowed := make(map[string]struct{}, len(models))
	for _, m := range models {
		allowed[m.ID] = struct{}{}
	}

	client, base := newHTTPClient(baseURL)
	return &OpenAIProvider{
		http:           client,
		baseURL:        base,
		apiKey:         apiKey,
		model:          model,
		name:           name,
		fallbackModels: models,
		allowedModels:  allowed,
	}
}

// newHTTPClient returns a client and the http base URL to use with it.
func newHTTPClient(baseURL string) (*http.Client, string) {
	baseURL = strings.TrimRight(baseURL, "/")
	if socket, ok := strings.CutPrefix(baseURL, "unix://"); ok {
		transport := &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "unix", socket)
			},
		}
		return &http.Client{Transport: transport}, "http://unix/v1"
	}
	return &http.Client{}, baseURL
}

// rootURL is the server root, where llama.cpp exposes /props and /tokenize.
func (p *OpenAIProvider) rootURL() string {
	return strings.TrimSuffix(p.baseURL, "/v1")
}

func (p *OpenAIProvider) Name() string          { return p.name }
func (p *OpenAIProvider) ModelName() string     { return p.model }
func (p *OpenAIProvider) SetModel(model string) { p.model = model }

func (p *OpenAIProvider) SetSampling(temperature *float64, thinking bool) {
	p.temperature = temperature
	p.noThinking = !thinking
}

// ---- wire format -----------------------------------------------------------

type wireFunction struct {
	Name      string `json:"name,omitempty"`
	Arguments string `json:"arguments"`
}

type wireToolCall struct {
	Index    *int         `json:"index,omitempty"`
	ID       string       `json:"id,omitempty"`
	Type     string       `json:"type,omitempty"`
	Function wireFunction `json:"function"`
}

type wireMessage struct {
	Role       string         `json:"role"`
	Content    string         `json:"content"`
	ToolCalls  []wireToolCall `json:"tool_calls,omitempty"`
	ToolCallID string         `json:"tool_call_id,omitempty"`
}

type wireTool struct {
	Type     string `json:"type"`
	Function struct {
		Name        string         `json:"name"`
		Description string         `json:"description"`
		Parameters  map[string]any `json:"parameters"`
	} `json:"function"`
}

type streamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

type chatRequest struct {
	Model              string         `json:"model"`
	Messages           []wireMessage  `json:"messages"`
	Tools              []wireTool     `json:"tools,omitempty"`
	Stream             bool           `json:"stream"`
	StreamOptions      *streamOptions `json:"stream_options,omitempty"`
	MaxTokens          int            `json:"max_tokens,omitempty"`
	Temperature        *float64       `json:"temperature,omitempty"`
	Stop               []string       `json:"stop,omitempty"`
	Grammar            string         `json:"grammar,omitempty"`
	Logprobs           bool           `json:"logprobs,omitempty"`
	TopLogprobs        int            `json:"top_logprobs,omitempty"`
	ChatTemplateKwargs map[string]any `json:"chat_template_kwargs,omitempty"`
	IDSlot             *int           `json:"id_slot,omitempty"`         // llama.cpp
	CachePrompt        *bool          `json:"cache_prompt,omitempty"`    // llama.cpp
	ReturnProgress     bool           `json:"return_progress,omitempty"` // llama.cpp: stream prefill progress
}

type wireLogprob struct {
	Token   string  `json:"token"`
	Logprob float64 `json:"logprob"`
}

type wireTimings struct {
	CacheN             int     `json:"cache_n"`
	PromptN            int     `json:"prompt_n"`
	PromptPerSecond    float64 `json:"prompt_per_second"`
	PredictedN         int     `json:"predicted_n"`
	PredictedPerSecond float64 `json:"predicted_per_second"`
}

type wireUsage struct {
	PromptTokens        int `json:"prompt_tokens"`
	CompletionTokens    int `json:"completion_tokens"`
	PromptTokensDetails *struct {
		CachedTokens int `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
}

// applyUsage merges the usage and llama.cpp timings blocks into u.
func applyUsage(u *Usage, wu *wireUsage, t *wireTimings) {
	if wu != nil {
		u.PromptTokens = wu.PromptTokens
		u.CompletionTokens = wu.CompletionTokens
		if wu.PromptTokensDetails != nil {
			u.CachedTokens = wu.PromptTokensDetails.CachedTokens
		}
	}
	if t != nil {
		u.PromptPerSecond = t.PromptPerSecond
		u.PredictedPerSecond = t.PredictedPerSecond
		if t.CacheN > 0 {
			u.CachedTokens = t.CacheN
		}
		if u.PromptTokens == 0 {
			u.PromptTokens = t.CacheN + t.PromptN
		}
		if u.CompletionTokens == 0 {
			u.CompletionTokens = t.PredictedN
		}
	}
}

type streamChunk struct {
	Choices []struct {
		Delta struct {
			Content          string         `json:"content"`
			ReasoningContent string         `json:"reasoning_content"`
			Reasoning        string         `json:"reasoning"`
			ToolCalls        []wireToolCall `json:"tool_calls"`
		} `json:"delta"`
		FinishReason *string `json:"finish_reason"`
	} `json:"choices"`
	Usage          *wireUsage      `json:"usage"`
	Timings        *wireTimings    `json:"timings"`
	PromptProgress *PromptProgress `json:"prompt_progress"`
	Error          *struct {
		Message string `json:"message"`
	} `json:"error"`
}

func toWireMessages(messages []Message) []wireMessage {
	out := make([]wireMessage, 0, len(messages))
	for _, m := range messages {
		wm := wireMessage{Role: m.Role, Content: m.Content, ToolCallID: m.ToolCallID}
		for _, tc := range m.ToolCalls {
			wm.ToolCalls = append(wm.ToolCalls, wireToolCall{
				ID:       tc.ID,
				Type:     "function",
				Function: wireFunction{Name: tc.Name, Arguments: tc.Arguments},
			})
		}
		out = append(out, wm)
	}
	return out
}

// ---- chat ------------------------------------------------------------------

func (p *OpenAIProvider) Chat(ctx context.Context, messages []Message, tools []ToolDefinition, h StreamHandler) (Response, error) {
	req := chatRequest{
		Model:         p.model,
		Messages:      toWireMessages(messages),
		Stream:        true,
		StreamOptions: &streamOptions{IncludeUsage: true},
		Temperature:   p.temperature,
		IDSlot:        p.slot,
	}
	if (p.name == "llama.cpp" || p.name == "local") && h.OnProgress != nil {
		req.ReturnProgress = true
	}
	if p.noThinking || NoThinking(ctx) {
		req.ChatTemplateKwargs = map[string]any{"enable_thinking": false}
	}
	for _, t := range tools {
		var wt wireTool
		wt.Type = "function"
		wt.Function.Name = t.Name
		wt.Function.Description = t.Description
		wt.Function.Parameters = t.Parameters
		req.Tools = append(req.Tools, wt)
	}

	start := time.Now()
	resp, err := p.postChat(ctx, req)
	if err != nil {
		return Response{}, err
	}
	defer resp.Body.Close()

	// Note the arrival of the first token, for the time-to-first-token metric.
	var firstToken time.Duration
	mark := func() {
		if firstToken == 0 {
			firstToken = time.Since(start)
		}
	}
	timed := StreamHandler{
		OnContent: func(d string) {
			mark()
			if h.OnContent != nil {
				h.OnContent(d)
			}
		},
		OnReasoning: func(d string) {
			mark()
			if h.OnReasoning != nil {
				h.OnReasoning(d)
			}
		},
		OnProgress: h.OnProgress,
	}
	out, err := readStream(resp.Body, timed)
	if firstToken == 0 {
		firstToken = time.Since(start) // tool calls only: the answer as a whole
	}
	out.Usage.FirstToken = math.Round(firstToken.Seconds()*100) / 100
	if err != nil {
		return out, err
	}
	if out.Usage.PredictedPerSecond == 0 && out.Usage.CompletionTokens > 0 {
		if secs := time.Since(start).Seconds(); secs > 0 {
			out.Usage.PredictedPerSecond = float64(out.Usage.CompletionTokens) / secs
		}
	}
	return out, nil
}

func (p *OpenAIProvider) postChat(ctx context.Context, req chatRequest) (*http.Response, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if req.Stream {
		httpReq.Header.Set("Accept", "text/event-stream")
	}
	if p.apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+p.apiKey)
	}
	resp, err := p.http.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("chat completion: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		return nil, httpError("chat completion", resp)
	}
	return resp, nil
}

// Complete runs one non-streaming chat completion with the short-lane
// options: grammar, logprobs, token cap and thinking control.
func (p *OpenAIProvider) Complete(ctx context.Context, cr CompletionRequest) (CompletionResult, error) {
	req := chatRequest{
		Model:       p.model,
		Messages:    toWireMessages(cr.Messages),
		MaxTokens:   cr.MaxTokens,
		Temperature: cr.Temperature,
		Stop:        cr.Stop,
		Grammar:     cr.Grammar,
	}
	if cr.TopLogprobs > 0 {
		req.Logprobs = true
		req.TopLogprobs = cr.TopLogprobs
	}
	if cr.NoCache {
		off := false
		req.CachePrompt = &off
	}
	if cr.DisableThinking {
		req.ChatTemplateKwargs = map[string]any{"enable_thinking": false}
	}

	start := time.Now()
	resp, err := p.postChat(ctx, req)
	if err != nil {
		return CompletionResult{}, err
	}
	defer resp.Body.Close()

	var payload struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
			Logprobs *struct {
				Content []struct {
					wireLogprob
					TopLogprobs []wireLogprob `json:"top_logprobs"`
				} `json:"content"`
			} `json:"logprobs"`
		} `json:"choices"`
		Usage   *wireUsage   `json:"usage"`
		Timings *wireTimings `json:"timings"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return CompletionResult{}, fmt.Errorf("decode completion: %w", err)
	}
	if len(payload.Choices) == 0 {
		return CompletionResult{}, fmt.Errorf("no choices in response")
	}

	choice := payload.Choices[0]
	out := CompletionResult{Text: choice.Message.Content, Duration: time.Since(start).Seconds()}
	applyUsage(&out.Usage, payload.Usage, payload.Timings)
	if choice.Logprobs != nil {
		for _, t := range choice.Logprobs.Content {
			tl := TokenLogprob{Token: t.Token, Logprob: t.Logprob, Alternatives: map[string]float64{}}
			for _, alt := range t.TopLogprobs {
				if cur, ok := tl.Alternatives[alt.Token]; !ok || alt.Logprob > cur {
					tl.Alternatives[alt.Token] = alt.Logprob
				}
			}
			out.Tokens = append(out.Tokens, tl)
		}
	}
	return out, nil
}

// readStream assembles a streamed chat completion from server-sent events.
func readStream(r io.Reader, h StreamHandler) (Response, error) {
	var out Response
	var content, reasoning strings.Builder
	calls := map[int]*ToolCall{}

	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		data, ok := strings.CutPrefix(line, "data:")
		if !ok {
			continue
		}
		data = strings.TrimSpace(data)
		if data == "[DONE]" {
			break
		}

		var chunk streamChunk
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			return out, fmt.Errorf("decode stream chunk: %w", err)
		}
		if chunk.Error != nil {
			return out, fmt.Errorf("engine error: %s", chunk.Error.Message)
		}
		if chunk.PromptProgress != nil && h.OnProgress != nil {
			h.OnProgress(*chunk.PromptProgress)
		}

		for _, choice := range chunk.Choices {
			d := choice.Delta
			if r := d.ReasoningContent + d.Reasoning; r != "" {
				reasoning.WriteString(r)
				if h.OnReasoning != nil {
					h.OnReasoning(r)
				}
			}
			if d.Content != "" {
				content.WriteString(d.Content)
				if h.OnContent != nil {
					h.OnContent(d.Content)
				}
			}
			for i, tc := range d.ToolCalls {
				idx := i
				if tc.Index != nil {
					idx = *tc.Index
				}
				call, ok := calls[idx]
				if !ok {
					call = &ToolCall{}
					calls[idx] = call
				}
				if tc.ID != "" {
					call.ID = tc.ID
				}
				call.Name += tc.Function.Name
				call.Arguments += tc.Function.Arguments
			}
			if choice.FinishReason != nil {
				out.FinishReason = *choice.FinishReason
			}
		}

		applyUsage(&out.Usage, chunk.Usage, chunk.Timings)
	}
	if err := scanner.Err(); err != nil {
		return out, fmt.Errorf("read stream: %w", err)
	}

	out.Content = content.String()
	out.Reasoning = reasoning.String()

	indexes := make([]int, 0, len(calls))
	for idx := range calls {
		indexes = append(indexes, idx)
	}
	sort.Ints(indexes)
	for n, idx := range indexes {
		call := *calls[idx]
		if call.ID == "" {
			call.ID = fmt.Sprintf("call_%d", n)
		}
		out.ToolCalls = append(out.ToolCalls, call)
	}
	return out, nil
}

// ---- models and engine info ------------------------------------------------

func (p *OpenAIProvider) ListModels(ctx context.Context) ([]ModelInfo, error) {
	var payload struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := p.getJSON(ctx, p.baseURL+"/models", &payload); err != nil {
		if len(p.fallbackModels) > 0 {
			return p.fallbackModels, nil
		}
		return nil, fmt.Errorf("list models: %w", err)
	}

	var result []ModelInfo
	for _, m := range payload.Data {
		if len(p.allowedModels) > 0 {
			if _, ok := p.allowedModels[m.ID]; !ok {
				continue
			}
		}
		result = append(result, ModelInfo{ID: m.ID, Name: m.ID})
	}
	if len(result) == 0 && len(p.fallbackModels) > 0 {
		return p.fallbackModels, nil
	}
	return result, nil
}

// ContextSize asks a llama.cpp server for its context window.
func (p *OpenAIProvider) ContextSize(ctx context.Context) (int, error) {
	var props struct {
		DefaultGenerationSettings struct {
			NCtx int `json:"n_ctx"`
		} `json:"default_generation_settings"`
	}
	if err := p.getJSON(ctx, p.rootURL()+"/props", &props); err != nil {
		return 0, err
	}
	if props.DefaultGenerationSettings.NCtx <= 0 {
		return 0, fmt.Errorf("engine did not report a context size")
	}
	return props.DefaultGenerationSettings.NCtx, nil
}

func (p *OpenAIProvider) PinSlot(slot int) {
	if slot < 0 {
		p.slot = nil
		return
	}
	p.slot = &slot
}

// SlotSave writes a slot's KV cache to a file in the engine's slot directory.
func (p *OpenAIProvider) SlotSave(ctx context.Context, slot int, filename string) error {
	return p.slotAction(ctx, slot, "save", filename)
}

// SlotRestore loads a slot's KV cache from a file saved with SlotSave.
func (p *OpenAIProvider) SlotRestore(ctx context.Context, slot int, filename string) error {
	return p.slotAction(ctx, slot, "restore", filename)
}

func (p *OpenAIProvider) slotAction(ctx context.Context, slot int, action, filename string) error {
	body, _ := json.Marshal(map[string]string{"filename": filename})
	url := fmt.Sprintf("%s/slots/%d?action=%s", p.rootURL(), slot, action)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := p.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return httpError("slot "+action, resp)
	}
	return nil
}

// ApplyTemplate renders messages with the chat template of a llama.cpp server.
func (p *OpenAIProvider) ApplyTemplate(ctx context.Context, messages []Message, disableThinking bool) (string, error) {
	req := map[string]any{"messages": toWireMessages(messages)}
	if disableThinking {
		req["chat_template_kwargs"] = map[string]any{"enable_thinking": false}
	}
	var out struct {
		Prompt string `json:"prompt"`
	}
	if err := p.postRoot(ctx, "/apply-template", req, &out); err != nil {
		return "", err
	}
	return out.Prompt, nil
}

// CompleteRaw continues a text with a llama.cpp server's /completion.
func (p *OpenAIProvider) CompleteRaw(ctx context.Context, r RawRequest) (CompletionResult, error) {
	req := map[string]any{"prompt": r.Prompt, "n_predict": r.MaxTokens, "temperature": 0, "cache_prompt": !r.NoCache}
	if r.Grammar != "" {
		req["grammar"] = r.Grammar
	}
	if r.TopLogprobs > 0 {
		req["n_probs"] = r.TopLogprobs
	}
	var out struct {
		Content string `json:"content"`
		Probs   []struct {
			wireLogprob
			TopLogprobs []wireLogprob `json:"top_logprobs"`
		} `json:"completion_probabilities"`
		Timings *wireTimings `json:"timings"`
	}
	start := time.Now()
	if err := p.postRoot(ctx, "/completion", req, &out); err != nil {
		return CompletionResult{}, err
	}
	res := CompletionResult{Text: out.Content, Duration: time.Since(start).Seconds()}
	applyUsage(&res.Usage, nil, out.Timings)
	for _, t := range out.Probs {
		tl := TokenLogprob{Token: t.Token, Logprob: t.Logprob, Alternatives: map[string]float64{}}
		for _, alt := range t.TopLogprobs {
			tl.Alternatives[alt.Token] = alt.Logprob
		}
		res.Tokens = append(res.Tokens, tl)
	}
	return res, nil
}

// postRoot posts JSON to an endpoint of the engine outside /v1.
func (p *OpenAIProvider) postRoot(ctx context.Context, path string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.rootURL()+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := p.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return httpError(path, resp)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// Tokenize counts tokens with a llama.cpp server's own tokenizer.
func (p *OpenAIProvider) Tokenize(ctx context.Context, text string) (int, error) {
	body, _ := json.Marshal(map[string]string{"content": text})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.rootURL()+"/tokenize", bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := p.http.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, httpError("tokenize", resp)
	}
	var out struct {
		Tokens []json.RawMessage `json:"tokens"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return 0, err
	}
	return len(out.Tokens), nil
}

func (p *OpenAIProvider) getJSON(ctx context.Context, url string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	if p.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+p.apiKey)
	}
	resp, err := p.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return httpError("GET "+url, resp)
	}
	return json.NewDecoder(resp.Body).Decode(v)
}

func httpError(what string, resp *http.Response) error {
	snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	return fmt.Errorf("%s: HTTP %d: %s", what, resp.StatusCode, strings.TrimSpace(string(snippet)))
}
