package provider

import "context"

// ToolCall is a function call requested by the model.
type ToolCall struct {
	ID        string
	Name      string
	Arguments string
}

// Message is one entry of the conversation, in OpenAI chat format.
type Message struct {
	Role       string // system, user, assistant, tool
	Content    string
	ToolCalls  []ToolCall // assistant messages that request tools
	ToolCallID string     // tool messages: the call they answer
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
	PromptTokens       int
	CompletionTokens   int
	CachedTokens       int     // prompt tokens reused from the KV cache
	PromptPerSecond    float64 // prefill speed
	PredictedPerSecond float64 // decode speed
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
