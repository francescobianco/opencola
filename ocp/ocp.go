// Package ocp implements the OpenCola Control Protocol: a line-based protocol
// over stdin/stdout, in the spirit of UCI for chess engines, that lets another
// program (typically a more capable coding agent) drive OpenCola, watch it
// work and tune it. The specification is docs/OCP.md.
package ocp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/francescobianco/opencola/agent"
	"github.com/francescobianco/opencola/lanes"
	"github.com/francescobianco/opencola/provider"
	"github.com/francescobianco/opencola/transcript"
)

// ProtocolVersion is bumped on incompatible changes.
const ProtocolVersion = 1

// Engine describes the main model endpoint, for readyok.
type Engine struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	BaseURL  string `json:"base_url,omitempty"`
	Ctx      int    `json:"ctx,omitempty"`
	Local    bool   `json:"local"`
}

// Config wires a server to the rest of OpenCola.
type Config struct {
	Version string
	Engine  Engine
	Main    provider.Provider // may be nil when no endpoint was found
	Agent   *agent.Agent      // task lane; its provider must be Main
	// SystemPrompt is the agent's default system prompt.
	SystemPrompt string
	// NewProvider builds a provider for an endpoint URL (decision model).
	NewProvider func(baseURL, model string) (provider.Provider, error)
	// AfterTask runs after every successful task (saving the session).
	AfterTask func()
	// BeforeExit runs once before "bye" (saving the engine cache).
	BeforeExit func()
	// Resumed describes a conversation restored at startup, for readyok.
	Resumed *Resumed
	// Transcript records the session (nil: none).
	Transcript *transcript.Writer
}

// Resumed reports a conversation restored with --continue.
type Resumed struct {
	Messages  int  `json:"messages"`
	CacheWarm bool `json:"cache_warm"`
}

type Server struct {
	cfg    Config
	router *lanes.Router

	out   *bufio.Writer
	outMu sync.Mutex
	// emit, when set, receives every outgoing message instead of out (the
	// hub, which numbers and broadcasts them).
	emit func(keyword string, payload any)
	// handleMu serializes commands when several clients are attached.
	handleMu sync.Mutex
	// OnHubStatus, when set, receives the state of a hub session when it
	// changes, at most about once a second (for the panel).
	OnHubStatus func(HubStatus)

	jobsMu   sync.Mutex
	jobs     map[string]context.CancelFunc
	wg       sync.WaitGroup
	nextID   int
	taskBusy bool

	optMu   sync.Mutex
	options []*option
}

func New(cfg Config) *Server {
	s := &Server{
		cfg:    cfg,
		router: lanes.NewRouter(cfg.Main),
		jobs:   map[string]context.CancelFunc{},
	}
	s.options = s.defineOptions()
	return s
}

// Router exposes the lanes, for tests.
func (s *Server) Router() *lanes.Router { return s.router }

// Serve reads commands from in and writes messages to out until quit or the
// end of input. At end of input it waits for running jobs; quit cancels them.
func (s *Server) Serve(in io.Reader, out io.Writer) error {
	s.out = bufio.NewWriter(out)
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if quit := s.handle(line); quit {
			s.cancelAll()
			s.finish()
			return nil
		}
	}
	s.finish()
	return scanner.Err()
}

func (s *Server) finish() {
	s.wg.Wait()
	if s.cfg.BeforeExit != nil {
		s.cfg.BeforeExit()
	}
	s.send("bye", nil)
}

// send writes one message: a keyword, optionally followed by a JSON payload.
func (s *Server) send(keyword string, payload any) {
	if s.emit != nil {
		s.emit(keyword, payload)
		return
	}
	s.outMu.Lock()
	defer s.outMu.Unlock()
	s.out.WriteString(keyword)
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			data, _ = json.Marshal(map[string]string{"message": err.Error()})
		}
		s.out.WriteByte(' ')
		s.out.Write(data)
	}
	s.out.WriteByte('\n')
	s.out.Flush()
}

func (s *Server) sendError(id, message string) {
	payload := map[string]any{"message": message}
	if id != "" {
		payload["id"] = id
	}
	s.send("error", payload)
}

func (s *Server) handle(line string) bool {
	keyword, rest, _ := strings.Cut(line, " ")
	rest = strings.TrimSpace(rest)

	switch keyword {
	case "ocp":
		s.handshake()
	case "isready":
		s.send("readyok", s.readyInfo())
	case "setoption":
		s.setOption(rest)
	case "options":
		for _, o := range s.snapshotOptions() {
			s.send("option", o)
		}
		s.send("optionsok", nil)
	case "newsession":
		if s.cfg.Agent != nil {
			s.cfg.Agent.Reset()
		}
		s.send("ok", map[string]string{"cmd": "newsession"})
	case "session":
		s.sendSession()
	case "stats":
		s.send("stats", map[string]any{"lanes": s.router.Stats.Snapshot()})
	case "resetstats":
		s.router.Stats.Reset()
		s.send("ok", map[string]string{"cmd": "resetstats"})
	case "stop":
		s.stop(rest)
	case "task", "infer", "oracle", "decide", "predict":
		s.startJob(keyword, rest)
	case "quit":
		return true
	default:
		s.sendError("", fmt.Sprintf("unknown command %q", keyword))
	}
	return false
}

func (s *Server) handshake() {
	s.send("id", map[string]any{
		"name":     "OpenCola",
		"version":  s.cfg.Version,
		"protocol": ProtocolVersion,
		"lanes":    []string{lanes.Task, lanes.Infer, lanes.Oracle, lanes.Decide, lanes.Predict},
	})
	for _, o := range s.snapshotOptions() {
		s.send("option", o)
	}
	s.send("ocpok", nil)
}

func (s *Server) readyInfo() map[string]any {
	info := map[string]any{"connected": s.router.Main() != nil}
	if s.router.Main() != nil {
		e := s.cfg.Engine
		e.Model = s.router.Main().ModelName()
		info["main"] = e
	}
	if d := s.router.Decision(); d != nil {
		info["decision"] = map[string]string{"provider": d.Name(), "model": d.ModelName()}
	}
	if s.cfg.Resumed != nil {
		info["resumed"] = s.cfg.Resumed
	}
	return info
}

func (s *Server) sendSession() {
	type msg struct {
		Role       string              `json:"role"`
		Content    string              `json:"content,omitempty"`
		ToolCalls  []provider.ToolCall `json:"tool_calls,omitempty"`
		ToolCallID string              `json:"tool_call_id,omitempty"`
	}
	var msgs []msg
	if s.cfg.Agent != nil {
		for _, m := range s.cfg.Agent.Messages() {
			msgs = append(msgs, msg{m.Role, m.Content, m.ToolCalls, m.ToolCallID})
		}
	}
	s.send("session", map[string]any{"messages": msgs})
}

// ---- jobs ------------------------------------------------------------------

// jobHeader carries the fields common to every job request.
type jobHeader struct {
	ID string `json:"id"`
}

func (s *Server) startJob(lane, rest string) {
	payload, err := normalizePayload(lane, rest)
	if err != nil {
		s.sendError("", err.Error())
		return
	}
	var hdr jobHeader
	_ = json.Unmarshal(payload, &hdr)

	s.jobsMu.Lock()
	if hdr.ID == "" {
		s.nextID++
		hdr.ID = fmt.Sprintf("%s-%d", lane, s.nextID)
	}
	if _, dup := s.jobs[hdr.ID]; dup {
		s.jobsMu.Unlock()
		s.sendError(hdr.ID, "a job with this id is already running")
		return
	}
	if lane == lanes.Task {
		if s.taskBusy {
			s.jobsMu.Unlock()
			s.sendError(hdr.ID, "a task is already running: the task lane has one session")
			return
		}
		s.taskBusy = true
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.jobs[hdr.ID] = cancel
	s.wg.Add(1)
	s.jobsMu.Unlock()

	started := map[string]string{"id": hdr.ID, "lane": lane}
	var text struct {
		Prompt   string `json:"prompt"`
		Question string `json:"question"`
	}
	_ = json.Unmarshal(payload, &text)
	if p := text.Prompt + text.Question; p != "" {
		started["preview"] = preview(p, 160)
	}
	s.send("started", started)

	go func() {
		defer s.wg.Done()
		started := time.Now()
		result, err := s.runJob(ctx, lane, hdr.ID, payload)

		s.jobsMu.Lock()
		delete(s.jobs, hdr.ID)
		if lane == lanes.Task {
			s.taskBusy = false
		}
		s.jobsMu.Unlock()
		cancel()

		out := map[string]any{"id": hdr.ID, "lane": lane, "ok": err == nil, "wall_seconds": round2(time.Since(started).Seconds())}
		defer func() {
			s.cfg.Transcript.Event("ocp_job", map[string]any{"request": json.RawMessage(payload), "result": out})
		}()
		if err != nil {
			if ctx.Err() != nil {
				out["error"] = "cancelled"
			} else {
				out["error"] = err.Error()
			}
		}
		// Merge the lane result fields into the message.
		if result != nil {
			data, _ := json.Marshal(result)
			var fields map[string]any
			if json.Unmarshal(data, &fields) == nil {
				for k, v := range fields {
					if _, taken := out[k]; !taken {
						out[k] = v
					}
				}
			}
		}
		s.send("result", out)
	}()
}

// normalizePayload accepts either a JSON object or plain text, which becomes
// the lane's main field.
func normalizePayload(lane, rest string) (json.RawMessage, error) {
	if strings.HasPrefix(rest, "{") {
		if !json.Valid([]byte(rest)) {
			return nil, fmt.Errorf("%s: invalid JSON payload", lane)
		}
		return json.RawMessage(rest), nil
	}
	if rest == "" {
		return nil, fmt.Errorf("%s: missing payload", lane)
	}
	field := map[string]string{
		lanes.Task:    "prompt",
		lanes.Infer:   "prompt",
		lanes.Predict: "prompt",
		lanes.Oracle:  "question",
		lanes.Decide:  "situation",
	}[lane]
	if lane == lanes.Decide {
		return nil, fmt.Errorf("decide needs a JSON payload with options")
	}
	data, _ := json.Marshal(map[string]string{field: rest})
	return data, nil
}

func (s *Server) runJob(ctx context.Context, lane, id string, payload json.RawMessage) (any, error) {
	decode := func(v any) error {
		if err := json.Unmarshal(payload, v); err != nil {
			return fmt.Errorf("%s: %w", lane, err)
		}
		return nil
	}
	switch lane {
	case lanes.Infer:
		var req lanes.InferRequest
		if err := decode(&req); err != nil {
			return nil, err
		}
		res, err := s.router.Infer(ctx, req)
		return res, err
	case lanes.Oracle:
		var req lanes.OracleRequest
		if err := decode(&req); err != nil {
			return nil, err
		}
		res, err := s.router.Oracle(ctx, req)
		return res, err
	case lanes.Decide:
		var req lanes.DecisionRequest
		if err := decode(&req); err != nil {
			return nil, err
		}
		res, err := s.router.Decide(ctx, req)
		return res, err
	case lanes.Predict:
		var req lanes.PredictRequest
		if err := decode(&req); err != nil {
			return nil, err
		}
		res, err := s.router.Predict(ctx, req)
		return res, err
	case lanes.Task:
		var req struct {
			Prompt string `json:"prompt"`
		}
		if err := decode(&req); err != nil {
			return nil, err
		}
		return s.runTask(ctx, id, req.Prompt)
	}
	return nil, fmt.Errorf("unknown lane %q", lane)
}

type taskResult struct {
	Text  string `json:"text"`
	Steps int    `json:"steps"`
}

// runTask runs the agent loop and reports every model call and tool run as an
// event, so the controller can see exactly how OpenCola works.
func (s *Server) runTask(ctx context.Context, id, prompt string) (any, error) {
	if s.cfg.Agent == nil || s.router.Main() == nil {
		return nil, fmt.Errorf("no model connected")
	}
	if strings.TrimSpace(prompt) == "" {
		return nil, fmt.Errorf("prompt is required")
	}
	tokens := s.boolOption("events.tokens")
	trace := s.boolOption("trace")
	event := func(fields map[string]any) {
		fields["id"] = id
		s.send("event", fields)
	}
	steps := 0
	hooks := agent.RunHooks{
		OnCallStart: func(step int, msgs []provider.Message) {
			steps = step
			e := map[string]any{"type": "call_start", "step": step, "messages": len(msgs)}
			if trace {
				e["request"] = msgs
			}
			event(e)
		},
		OnCallEnd: func(step int, resp provider.Response, seconds float64) {
			s.router.Stats.Record(lanes.Task, resp.Usage, seconds, nil)
			e := map[string]any{
				"type": "call_end", "step": step, "seconds": round2(seconds),
				"usage": roundUsage(resp.Usage), "finish": resp.FinishReason, "tool_calls": len(resp.ToolCalls),
			}
			if !tokens {
				if resp.Reasoning != "" {
					e["reasoning"] = resp.Reasoning
				}
				if resp.Content != "" {
					e["text"] = resp.Content
				}
			}
			event(e)
		},
		OnToolCall: func(step int, call provider.ToolCall) {
			event(map[string]any{"type": "tool_call", "step": step, "call_id": call.ID, "name": call.Name, "args": call.Arguments})
		},
		OnToolResult: func(step int, call provider.ToolCall, output string, failed bool, seconds float64) {
			e := map[string]any{
				"type": "tool_result", "step": step, "call_id": call.ID, "name": call.Name,
				"failed": failed, "seconds": round2(seconds), "bytes": len(output), "preview": preview(output, 300),
			}
			if trace {
				e["output"] = output
			}
			event(e)
		},
	}
	if tokens {
		hooks.OnContent = func(d string) { event(map[string]any{"type": "token", "text": d}) }
		hooks.OnReasoning = func(d string) { event(map[string]any{"type": "reasoning_token", "text": d}) }
	}
	text, err := s.cfg.Agent.RunWithHooks(ctx, prompt, s.cfg.Transcript.Hooks(prompt, hooks))
	if err == nil && s.cfg.AfterTask != nil {
		s.cfg.AfterTask()
	}
	return taskResult{Text: text, Steps: steps}, err
}

func (s *Server) stop(rest string) {
	id := strings.TrimSpace(rest)
	if strings.HasPrefix(id, "{") {
		var hdr jobHeader
		_ = json.Unmarshal([]byte(id), &hdr)
		id = hdr.ID
	}
	if id == "" {
		n := s.cancelAll()
		s.send("ok", map[string]any{"cmd": "stop", "cancelled": n})
		return
	}
	s.jobsMu.Lock()
	cancel, ok := s.jobs[id]
	s.jobsMu.Unlock()
	if !ok {
		s.sendError(id, "no running job with this id")
		return
	}
	cancel()
	s.send("ok", map[string]any{"cmd": "stop", "id": id})
}

func (s *Server) cancelAll() int {
	s.jobsMu.Lock()
	defer s.jobsMu.Unlock()
	for _, cancel := range s.jobs {
		cancel()
	}
	return len(s.jobs)
}

func roundUsage(u provider.Usage) provider.Usage {
	u.PromptPerSecond = round2(u.PromptPerSecond)
	u.PredictedPerSecond = round2(u.PredictedPerSecond)
	return u
}

func preview(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func round2(x float64) float64 {
	v, _ := strconv.ParseFloat(strconv.FormatFloat(x, 'f', 2, 64), 64)
	return v
}
