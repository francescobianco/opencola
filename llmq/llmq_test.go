package llmq

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/francescobianco/opencola/provider"
)

type slowModel struct {
	running, peak atomic.Int32
	mu            sync.Mutex
	order         []string
	delay         time.Duration
}

func (m *slowModel) Name() string      { return "llama.cpp" }
func (m *slowModel) ModelName() string { return "slow" }
func (m *slowModel) SetModel(string)   {}
func (m *slowModel) ListModels(context.Context) ([]provider.ModelInfo, error) {
	return nil, nil
}
func (m *slowModel) Chat(ctx context.Context, msgs []provider.Message, _ []provider.ToolDefinition, h provider.StreamHandler) (provider.Response, error) {
	n := m.running.Add(1)
	defer m.running.Add(-1)
	for {
		p := m.peak.Load()
		if n <= p || m.peak.CompareAndSwap(p, n) {
			break
		}
	}
	m.mu.Lock()
	m.order = append(m.order, msgs[0].Content)
	m.mu.Unlock()
	if h.OnProgress != nil {
		h.OnProgress(provider.PromptProgress{Total: 100, Processed: 100})
	}
	time.Sleep(m.delay)
	for i := 0; i < 3; i++ {
		h.OnContent("x")
	}
	return provider.Response{Content: "ok", Usage: provider.Usage{PromptTokens: 100, CompletionTokens: 3}}, nil
}

func TestQueueSerializesAndPrioritizes(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	m := &slowModel{delay: 400 * time.Millisecond}
	a, _ := New(m, "http://127.0.0.1:8080/v1", 1, "quest-a", "/a")
	b, _ := New(m, "http://127.0.0.1:8080/v1", 1, "quest-b", "/b")
	ask := func(g *Gate, lane, text string) {
		ctx := provider.WithLane(context.Background(), lane)
		g.Chat(ctx, []provider.Message{{Role: "user", Content: text}}, nil, provider.StreamHandler{})
	}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); ask(a, "task", "first") }() // holds the slot
	time.Sleep(50 * time.Millisecond)
	wg.Add(2)
	go func() { defer wg.Done(); ask(b, "task", "task-b") }()
	time.Sleep(30 * time.Millisecond)
	go func() { defer wg.Done(); ask(a, "chat", "chat-a") }() // arrives later, goes first

	// While waiting, the panel sees one running call and two queued.
	time.Sleep(60 * time.Millisecond)
	qs := Snapshot()
	if len(qs) != 1 || len(qs[0].Running) != 1 || len(qs[0].Waiting) != 2 || qs[0].Waiting[0].Lane != "chat" {
		t.Fatalf("snapshot %+v", qs)
	}
	if qs[0].Running[0].Owner != "quest-a" || qs[0].Running[0].Phase != "prefill" {
		t.Fatalf("running %+v", qs[0].Running[0])
	}
	wg.Wait()

	if m.peak.Load() != 1 {
		t.Fatalf("%d calls ran at once on a single slot", m.peak.Load())
	}
	if got := m.order; len(got) != 3 || got[1] != "chat-a" || got[2] != "task-b" {
		t.Fatalf("order %v", got)
	}
	if qs := Snapshot(); len(qs[0].Running)+len(qs[0].Waiting) != 0 {
		t.Fatalf("tickets left: %+v", qs)
	}
}

func TestTwoSlotsRunTogether(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	m := &slowModel{delay: 100 * time.Millisecond}
	g, _ := New(m, "http://e/v1", 2, "q", "/q")
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			g.Chat(context.Background(), []provider.Message{{Role: "user", Content: "x"}}, nil, provider.StreamHandler{})
		}()
	}
	wg.Wait()
	if m.peak.Load() != 2 {
		t.Fatalf("peak %d, want 2", m.peak.Load())
	}
}

func TestCancelWhileQueued(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	m := &slowModel{delay: 200 * time.Millisecond}
	g, _ := New(m, "http://e/v1", 1, "q", "/q")
	go g.Chat(context.Background(), []provider.Message{{Role: "user", Content: "x"}}, nil, provider.StreamHandler{})
	time.Sleep(30 * time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := g.Chat(ctx, []provider.Message{{Role: "user", Content: "y"}}, nil, provider.StreamHandler{}); err == nil {
		t.Fatal("queued call not cancelled")
	}
}
