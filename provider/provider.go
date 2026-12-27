package provider

import "context"

// ToolCall is a function call requested by the model.
type ToolCall struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// Message is one entry of the conversation, in OpenAI chat format.
type Message struct {
	Role       string     `json:"role"` // system, user, assistant, tool
	Content    string     `json:"content,omitempty"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`   // assistant messages that request tools
	ToolCallID string     `json:"tool_call_id,omitempty"` // tool messages: the call they answer
}

type ToolDefinition struct {
	Name        string
	Description string
	Parameters  map[string]any
}

// Usage reports what a request cost. Token counts come from the engine's own
// tokenizer; the per-second rates and cache figures are filled in when the
// engine reports them (llama.cpp does).
type Usage struct {
	PromptTokens       int     `json:"prompt_tokens"`
	CompletionTokens   int     `json:"completion_tokens"`
	CachedTokens       int     `json:"cached_tokens"`    // prompt tokens reused from the KV cache
	PromptPerSecond    float64 `json:"prefill_tok_s"`    // prefill speed
	PredictedPerSecond float64 `json:"decode_tok_s"`     // decode speed
	FirstToken         float64 `json:"ttft_s,omitempty"` // seconds to the first streamed token
}

type Response struct {
	Content      string
	Reasoning    string
	ToolCalls    []ToolCall
	FinishReason string
	Usage        Usage
}

// StreamHandler receives text as the model generates it. Both callbacks are
// optional.
type StreamHandler struct {
	OnContent   func(delta string)
	OnReasoning func(delta string)
	// OnProgress reports prompt processing (prefill) progress, when the
	// engine streams it (llama.cpp with return_progress).
	OnProgress func(p PromptProgress)
}

// PromptProgress is the engine's prefill progress for one request.
type PromptProgress struct {
	Total     int `json:"total"`
	Cached    int `json:"cache"`
	Processed int `json:"processed"`
}

type laneKey struct{}

type noThinkingKey struct{}

// WithoutThinking asks for a call with the model's thinking turned off (for
// engines whose chat template knows enable_thinking).
func WithoutThinking(ctx context.Context) context.Context {
	return context.WithValue(ctx, noThinkingKey{}, true)
}

// NoThinking tells whether a call was asked without thinking.
func NoThinking(ctx context.Context) bool {
	v, _ := ctx.Value(noThinkingKey{}).(bool)
	return v
}

// WithLane tags a context with the lane a model call belongs to (task,
// infer, oracle, decide, predict, chat), for queueing and monitoring.
func WithLane(ctx context.Context, lane string) context.Context {
	return context.WithValue(ctx, laneKey{}, lane)
}

// LaneFrom returns the lane a context was tagged with, or "".
func LaneFrom(ctx context.Context) string {
	lane, _ := ctx.Value(laneKey{}).(string)
	return lane
}

type ModelInfo struct {
	ID   string
	Name string
}

type Provider interface {
	Name() string
	ModelName() string
	SetModel(model string)
	// Chat streams one completion, calling h as text arrives, and returns the
	// assembled response once the model is done.
	Chat(ctx context.Context, messages []Message, tools []ToolDefinition, h StreamHandler) (Response, error)
	ListModels(ctx context.Context) ([]ModelInfo, error)
}

// Engine is implemented by providers that can describe the inference engine
// behind them. It is only meaningful for engines on this machine, such as
// llama.cpp; methods return an error when the engine does not support them.
type Engine interface {
	// ContextSize returns the context window the engine was started with.
	ContextSize(ctx context.Context) (int, error)
	// Tokenize counts tokens with the engine's own tokenizer.
	Tokenize(ctx context.Context, text string) (int, error)
}

// CompletionRequest is a single, non-streaming request used by the short
// lanes (oracle, decision, prediction, classic inference). Fields other than
// Messages are optional; engine-specific ones are ignored by engines that do
// not support them.
type CompletionRequest struct {
	Messages        []Message
	MaxTokens       int
	Temperature     *float64
	Stop            []string
	Grammar         string // GBNF grammar constraining the output (llama.cpp)
	TopLogprobs     int    // alternatives to report for each generated token
	DisableThinking bool   // ask reasoning models to answer directly
	NoCache         bool   // process the whole prompt anew (llama.cpp cache_prompt=false), for measurements
}

// TokenLogprob is one generated token, with its log probability and the most
// likely alternatives the engine considered for that position.
type TokenLogprob struct {
	Token        string
	Logprob      float64
	Alternatives map[string]float64 // token -> logprob
}

type CompletionResult struct {
	Text     string
	Tokens   []TokenLogprob // empty when the engine does not report logprobs
	Usage    Usage
	Duration float64 // seconds, wall clock
}

// Completer is implemented by providers that support single completions with
// the options above.
type Completer interface {
	Complete(ctx context.Context, req CompletionRequest) (CompletionResult, error)
}

// RawRequest continues a text exactly as given, without a chat template.
type RawRequest struct {
	Prompt      string
	MaxTokens   int
	Grammar     string
	TopLogprobs int
	NoCache     bool
}

// RawCompleter is implemented by providers that give access to the text the
// model really sees (llama.cpp): experiments use it to put words in the
// model's mouth and read what it would say next.
type RawCompleter interface {
	// ApplyTemplate renders a conversation up to the start of the reply.
	ApplyTemplate(ctx context.Context, messages []Message, disableThinking bool) (string, error)
	// CompleteRaw continues a text at temperature 0.
	CompleteRaw(ctx context.Context, req RawRequest) (CompletionResult, error)
}

// Tunable is implemented by providers whose sampling for streamed chats can
// be adjusted at run time.
type Tunable interface {
	// SetSampling sets the temperature (nil: engine default) and whether
	// reasoning models may think before answering.
	SetSampling(temperature *float64, thinking bool)
}

// SlotStore is implemented by providers whose engine can save a slot's KV
// cache to disk and load it back (llama.cpp started with --slot-save-path).
// Filenames are plain names inside the engine's slot directory.
type SlotStore interface {
	SlotSave(ctx context.Context, slot int, filename string) error
	SlotRestore(ctx context.Context, slot int, filename string) error
	// PinSlot sends every chat request to the given slot; -1 lets the engine
	// choose. A restored cache is only useful if the next request lands on
	// the slot it was restored into.
	PinSlot(slot int)
}
