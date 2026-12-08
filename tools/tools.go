package tools

import "context"

type Tool interface {
	Name() string
	Description() string
	Parameters() map[string]any
	Execute(ctx context.Context, args string) (string, error)
}

// Forgetter is a tool that tracks what the conversation has seen and must
// be told when the conversation loses it.
type Forgetter interface {
	Forget()
}

// Default is OpenCola's tool set, sharing one file-state tracker. Call it
// once per conversation.
func Default() []Tool { return DefaultIn("") }

// DefaultIn is Default with shell commands run in dir ("" for the current
// directory).
func DefaultIn(dir string) []Tool {
	state := NewFileState()
	return []Tool{
		ReadFileTool{State: state},
		EditFileTool{State: state},
		WriteFileTool{State: state},
		SearchTool{},
		ExecTool{Dir: dir},
	}
}
