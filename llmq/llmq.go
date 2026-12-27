// Package llmq shares a local model between processes. Every model call of
// a quest (and of any other client that uses a Gate) takes a place in a
// machine-wide queue for its engine, with as many places running at once as
// the engine has slots. While a call runs, its live progress (prefill,
// tokens generated) is written next to its ticket, so a panel can show at
// every refresh what the model is doing and for whom.
//
// The queue lives in ~/.config/opencola/queue/<engine>/: one meta.json for
// the engine, one t-*.json ticket per waiting or running call, and one
// slot-N.lock per engine slot, held with flock by the running calls.
package llmq

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/francescobianco/opencola/provider"
)

// Lane priorities: higher runs first; equal priorities run in arrival
// order, so several quests take turns.
var ticketSeq atomic.Int64 // ticket names are unique per process

// "interactive" is a person waiting at a terminal (TUI sessions).
var priority = map[string]int{"interactive": 3, "chat": 3, "oracle": 2, "decide": 2, "predict": 2, "infer": 1, "task": 0}

// Ticket is one model call, waiting or running, with its live progress.
type Ticket struct {
	PID       int    `json:"pid"`
	Owner     string `json:"owner"`     // quest name, or the client
	Workspace string `json:"workspace"` // the quest's repository
	Lane      string `json:"lane"`
	Priority  int    `json:"priority"`

	Phase    string `json:"phase"` // queued, prefill, generating
	Position int    `json:"position,omitempty"`
	Slot     int    `json:"slot"`

	Queued     time.Time `json:"queued"`
	Started    time.Time `json:"started,omitempty"`
	FirstToken time.Time `json:"first_token,omitempty"`
	LastToken  time.Time `json:"last_token,omitempty"`
	Updated    time.Time `json:"updated"`

	PromptTotal  int `json:"prompt_total,omitempty"`
	PromptCached int `json:"prompt_cached,omitempty"`
	PromptDone   int `json:"prompt_done,omitempty"`
	Generated    int `json:"generated"` // streamed chunks, about one token each
}

// Meta describes the engine a queue belongs to.
type Meta struct {
	BaseURL string `json:"base_url"`
	Model   string `json:"model"`
	Slots   int    `json:"slots"`
}

// Root is the directory holding all engine queues.
func Root() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(os.TempDir(), "opencola-queue")
	}
	return filepath.Join(home, ".config", "opencola", "queue")
}

// Dir is the queue directory of an engine.
func Dir(baseURL string) string {
	sum := sha256.Sum256([]byte(strings.TrimRight(baseURL, "/")))
	return filepath.Join(Root(), hex.EncodeToString(sum[:6]))
}

// Gate wraps a provider: every call waits for its turn in the engine's queue
// and reports its progress while it runs.
type Gate struct {
	inner     provider.Provider
	dir       string
	slots     int
	owner     string
	workspace string

	mu   sync.Mutex
	last *Ticket // the most recent finished call

	// OnDone, when set, receives every finished call (for transcripts).
	OnDone func(t Ticket, err error)
	// OnWait, when set, is told when a call has to wait: its position among
	// the waiting calls and the owners of the calls running now.
	OnWait func(position int, running []string)
	// DefaultLane is the lane of calls whose context has none ("task" when
	// empty).
	DefaultLane string
}

// New returns a gate over p for the engine at baseURL with the given number
// of slots. owner and workspace identify the client in the queue.
func New(p provider.Provider, baseURL string, slots int, owner, workspace string) (*Gate, error) {
	if slots < 1 {
		slots = 1
	}
	g := &Gate{inner: p, dir: Dir(baseURL), slots: slots, owner: owner, workspace: workspace}
	if err := os.MkdirAll(g.dir, 0o755); err != nil {
		return nil, err
	}
	meta, _ := json.MarshalIndent(Meta{BaseURL: baseURL, Model: p.ModelName(), Slots: slots}, "", "  ")
	_ = writeAtomic(filepath.Join(g.dir, "meta.json"), meta)
	return g, nil
}

// Inner is the wrapped provider.
func (g *Gate) Inner() provider.Provider { return g.inner }

// call is one ticket being served.
type call struct {
	g    *Gate
	path string
	mu   sync.Mutex
	t    Ticket
	lock *os.File
	stop chan struct{}
	done chan struct{}
	err  error
}

func (c *call) update(change func(*Ticket)) {
	c.mu.Lock()
	change(&c.t)
	c.mu.Unlock()
}

func (c *call) write() {
	c.mu.Lock()
	c.t.Updated = time.Now()
	data, _ := json.Marshal(c.t)
	c.mu.Unlock()
	_ = writeAtomic(c.path, data)
}

// acquire waits for a slot. The returned call must be released.
func (g *Gate) acquire(ctx context.Context) (*call, error) {
	lane := provider.LaneFrom(ctx)
	if lane == "" {
		lane = g.DefaultLane
	}
	if lane == "" {
		lane = "task"
	}
	seq := ticketSeq.Add(1)
	now := time.Now()
	c := &call{
		g:    g,
		path: filepath.Join(g.dir, fmt.Sprintf("t-%d-%d.json", os.Getpid(), seq)),
		t: Ticket{PID: os.Getpid(), Owner: g.owner, Workspace: g.workspace, Lane: lane,
			Priority: priority[lane], Phase: "queued", Slot: -1, Queued: now},
		stop: make(chan struct{}),
		done: make(chan struct{}),
	}
	c.write()

	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	lastWrite := time.Now()
	for {
		pos, waiting := g.position(c)
		if pos < g.slots {
			for i := 0; i < g.slots; i++ {
				if f, ok := tryLock(filepath.Join(g.dir, fmt.Sprintf("slot-%d.lock", i))); ok {
					c.lock = f
					c.update(func(t *Ticket) { t.Phase, t.Slot, t.Position, t.Started = "prefill", i, 0, time.Now() })
					c.write()
					go c.heartbeat()
					return c, nil
				}
			}
		}
		if c.t.Position != waiting+1 && g.OnWait != nil {
			g.OnWait(waiting+1, g.runningOwners())
		}
		if c.t.Position != waiting+1 || time.Since(lastWrite) > time.Second {
			c.update(func(t *Ticket) { t.Position = waiting + 1 })
			c.write()
			lastWrite = time.Now()
		}
		select {
		case <-ctx.Done():
			_ = os.Remove(c.path)
			return nil, ctx.Err()
		case <-tick.C:
		}
	}
}

// position counts the live tickets that go before c: running ones and
// waiting ones with higher priority or the same priority and an earlier
// arrival. waiting counts only the latter.
func (g *Gate) position(c *call) (ahead, waiting int) {
	for _, t := range readTickets(g.dir, true) {
		if t.path == c.path {
			continue
		}
		if t.Phase != "queued" {
			ahead++
			continue
		}
		if t.Priority > c.t.Priority || (t.Priority == c.t.Priority && t.Queued.Before(c.t.Queued)) {
			ahead++
			waiting++
		}
	}
	return ahead, waiting
}

func (g *Gate) runningOwners() []string {
	var out []string
	for _, t := range readTickets(g.dir, false) {
		if t.Phase != "queued" {
			out = append(out, t.Owner+" ("+t.Lane+")")
		}
	}
	sort.Strings(out)
	return out
}

// heartbeat rewrites the ticket every second while the call runs.
func (c *call) heartbeat() {
	defer close(c.done)
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-c.stop:
			return
		case <-tick.C:
			c.write()
		}
	}
}

func (c *call) release() {
	close(c.stop)
	<-c.done
	c.mu.Lock()
	t := c.t
	c.mu.Unlock()
	c.g.mu.Lock()
	c.g.last = &t
	onDone := c.g.OnDone
	c.g.mu.Unlock()
	if onDone != nil {
		onDone(t, c.err)
	}
	_ = os.Remove(c.path)
	if c.lock != nil {
		unlock(c.lock)
	}
}

// handler wraps h to record progress on the ticket.
func (c *call) handler(h provider.StreamHandler) provider.StreamHandler {
	token := func() {
		c.update(func(t *Ticket) {
			now := time.Now()
			if t.FirstToken.IsZero() {
				t.FirstToken = now
			}
			t.Phase, t.LastToken = "generating", now
			t.Generated++
		})
	}
	return provider.StreamHandler{
		OnContent: func(d string) {
			token()
			if h.OnContent != nil {
				h.OnContent(d)
			}
		},
		OnReasoning: func(d string) {
			token()
			if h.OnReasoning != nil {
				h.OnReasoning(d)
			}
		},
		OnProgress: func(p provider.PromptProgress) {
			c.update(func(t *Ticket) { t.PromptTotal, t.PromptCached, t.PromptDone = p.Total, p.Cached, p.Processed })
			if h.OnProgress != nil {
				h.OnProgress(p)
			}
		},
	}
}

// ---- provider.Provider and the optional interfaces ------------------------

func (g *Gate) Name() string      { return g.inner.Name() }
func (g *Gate) ModelName() string { return g.inner.ModelName() }
func (g *Gate) SetModel(m string) { g.inner.SetModel(m) }
func (g *Gate) ListModels(ctx context.Context) ([]provider.ModelInfo, error) {
	return g.inner.ListModels(ctx)
}

func (g *Gate) Chat(ctx context.Context, msgs []provider.Message, tools []provider.ToolDefinition, h provider.StreamHandler) (provider.Response, error) {
	c, err := g.acquire(ctx)
	if err != nil {
		return provider.Response{}, err
	}
	defer c.release()
	resp, err := g.inner.Chat(ctx, msgs, tools, c.handler(h))
	c.err = err
	c.update(func(t *Ticket) {
		if resp.Usage.CompletionTokens > 0 {
			t.Generated = resp.Usage.CompletionTokens
		}
		if resp.Usage.PromptTokens > 0 {
			t.PromptTotal, t.PromptCached, t.PromptDone = resp.Usage.PromptTokens, resp.Usage.CachedTokens, resp.Usage.PromptTokens
		}
	})
	return resp, err
}

func (g *Gate) Complete(ctx context.Context, req provider.CompletionRequest) (provider.CompletionResult, error) {
	cp, ok := g.inner.(provider.Completer)
	if !ok {
		return provider.CompletionResult{}, errors.New("provider does not support single completions")
	}
	c, err := g.acquire(ctx)
	if err != nil {
		return provider.CompletionResult{}, err
	}
	defer c.release()
	res, err := cp.Complete(ctx, req)
	c.err = err
	c.update(func(t *Ticket) {
		t.Generated = res.Usage.CompletionTokens
		t.PromptTotal, t.PromptCached, t.PromptDone = res.Usage.PromptTokens, res.Usage.CachedTokens, res.Usage.PromptTokens
	})
	return res, err
}

func (g *Gate) ApplyTemplate(ctx context.Context, msgs []provider.Message, disableThinking bool) (string, error) {
	if r, ok := g.inner.(provider.RawCompleter); ok {
		return r.ApplyTemplate(ctx, msgs, disableThinking)
	}
	return "", errors.New("raw completions not supported")
}

func (g *Gate) CompleteRaw(ctx context.Context, req provider.RawRequest) (provider.CompletionResult, error) {
	r, ok := g.inner.(provider.RawCompleter)
	if !ok {
		return provider.CompletionResult{}, errors.New("raw completions not supported")
	}
	c, err := g.acquire(ctx)
	if err != nil {
		return provider.CompletionResult{}, err
	}
	defer c.release()
	res, err := r.CompleteRaw(ctx, req)
	c.err = err
	c.update(func(t *Ticket) {
		t.Generated = res.Usage.CompletionTokens
		t.PromptTotal, t.PromptCached, t.PromptDone = res.Usage.PromptTokens, res.Usage.CachedTokens, res.Usage.PromptTokens
	})
	return res, err
}

func (g *Gate) ContextSize(ctx context.Context) (int, error) {
	if e, ok := g.inner.(provider.Engine); ok {
		return e.ContextSize(ctx)
	}
	return 0, errors.New("context size unknown")
}

func (g *Gate) Tokenize(ctx context.Context, text string) (int, error) {
	if e, ok := g.inner.(provider.Engine); ok {
		return e.Tokenize(ctx, text)
	}
	return 0, errors.New("tokenizer unavailable")
}

func (g *Gate) SetSampling(temp *float64, thinking bool) {
	if t, ok := g.inner.(provider.Tunable); ok {
		t.SetSampling(temp, thinking)
	}
}

// Slot persistence (llama.cpp) passes through: these are not model calls.

func (g *Gate) SlotSave(ctx context.Context, slot int, filename string) error {
	if s, ok := g.inner.(provider.SlotStore); ok {
		return s.SlotSave(ctx, slot, filename)
	}
	return errors.New("slot save not supported")
}

func (g *Gate) SlotRestore(ctx context.Context, slot int, filename string) error {
	if s, ok := g.inner.(provider.SlotStore); ok {
		return s.SlotRestore(ctx, slot, filename)
	}
	return errors.New("slot restore not supported")
}

func (g *Gate) PinSlot(slot int) {
	if s, ok := g.inner.(provider.SlotStore); ok {
		s.PinSlot(slot)
	}
}

// ---- reading queues (for panels) ------------------------------------------

type ticketFile struct {
	Ticket
	path string
}

// Queue is the state of one engine's queue.
type Queue struct {
	Meta    Meta     `json:"meta"`
	Running []Ticket `json:"running"`
	Waiting []Ticket `json:"waiting"`
}

// Snapshot reads every engine queue on the machine, dropping tickets of
// processes that are gone.
func Snapshot() []Queue {
	var out []Queue
	dirs, _ := os.ReadDir(Root())
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		dir := filepath.Join(Root(), d.Name())
		var q Queue
		data, err := os.ReadFile(filepath.Join(dir, "meta.json"))
		if err != nil || json.Unmarshal(data, &q.Meta) != nil {
			continue
		}
		q.Running, q.Waiting = []Ticket{}, []Ticket{}
		for _, t := range readTickets(dir, true) {
			if t.Phase == "queued" {
				q.Waiting = append(q.Waiting, t.Ticket)
			} else {
				q.Running = append(q.Running, t.Ticket)
			}
		}
		sort.Slice(q.Waiting, func(i, j int) bool {
			a, b := q.Waiting[i], q.Waiting[j]
			return a.Priority > b.Priority || (a.Priority == b.Priority && a.Queued.Before(b.Queued))
		})
		out = append(out, q)
	}
	return out
}

// readTickets lists the tickets of a queue; with clean, tickets of dead
// processes are removed.
func readTickets(dir string, clean bool) []ticketFile {
	entries, _ := os.ReadDir(dir)
	var out []ticketFile
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, "t-") || !strings.HasSuffix(name, ".json") {
			continue
		}
		path := filepath.Join(dir, name)
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var t ticketFile
		if json.Unmarshal(data, &t.Ticket) != nil {
			continue
		}
		t.path = path
		if !alive(t.PID) {
			if clean {
				_ = os.Remove(path)
			}
			continue
		}
		out = append(out, t)
	}
	return out
}

func alive(pid int) bool {
	if pid <= 0 {
		return false
	}
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	return p.Signal(syscall.Signal(0)) == nil
}

func writeAtomic(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
