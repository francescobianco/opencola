// Package lanes implements OpenCola's inference lanes: the ways the harness
// can put a model to work. Besides the agent's main task loop there are four
// short, single-call lanes:
//
//   - infer:   classic inference, one stateless completion
//   - oracle:  a question with a fixed set of answers; returns the answer and
//     a confidence read from the token probabilities
//   - decide:  pick one of several options for a situation; returns a ranking
//   - predict: a short free-form guess (a path, a command, a value) with a
//     confidence
//
// Oracle, decide and predict run on the decision model when one is configured
// and on the main model otherwise. See docs/ORACLE.md and docs/OCP.md.
package lanes

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"

	"github.com/francescobianco/opencola/provider"
)

// Lane names, as used in statistics and in the control protocol.
const (
	Task    = "task"
	Infer   = "infer"
	Oracle  = "oracle"
	Decide  = "decide"
	Predict = "predict"
)

// Default prompts. They are deliberately short: on a slow machine the prompt
// costs more than the answer.
const (
	DefaultChoiceSystem  = "You are an oracle inside a coding agent. Pick the single best option. Reply with its letter only."
	DefaultPredictSystem = "You are a predictor inside a coding agent. Reply with only the predicted text, nothing else."
)

// Target selects the model for a request: "" (lane default), "main" or
// "decision".
type Target string

// Router sends lane requests to the right model and keeps statistics.
type Router struct {
	mu       sync.RWMutex
	main     provider.Provider
	decision provider.Provider

	ChoiceSystem     string
	PredictSystem    string
	PredictMaxTokens int

	Stats *Stats
}

func NewRouter(main provider.Provider) *Router {
	return &Router{
		main:             main,
		ChoiceSystem:     DefaultChoiceSystem,
		PredictSystem:    DefaultPredictSystem,
		PredictMaxTokens: 16,
		Stats:            NewStats(),
	}
}

func (r *Router) SetMain(p provider.Provider) {
	r.mu.Lock()
	r.main = p
	r.mu.Unlock()
}

// SetDecision sets the decision model; nil falls back to the main model.
func (r *Router) SetDecision(p provider.Provider) {
	r.mu.Lock()
	r.decision = p
	r.mu.Unlock()
}

func (r *Router) Main() provider.Provider {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.main
}

func (r *Router) Decision() provider.Provider {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.decision
}

// pick returns the provider for a lane. Short lanes prefer the decision model.
func (r *Router) pick(lane string, target Target) (provider.Provider, provider.Completer, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	p := r.main
	switch target {
	case "main":
	case "decision":
		if r.decision == nil {
			return nil, nil, errors.New("no decision model configured (setoption name decision.url)")
		}
		p = r.decision
	case "":
		if lane != Infer && r.decision != nil {
			p = r.decision
		}
	default:
		return nil, nil, fmt.Errorf("unknown target %q (use main or decision)", target)
	}
	if p == nil {
		return nil, nil, errors.New("no model connected")
	}
	c, ok := p.(provider.Completer)
	if !ok {
		return nil, nil, fmt.Errorf("provider %s does not support single completions", p.Name())
	}
	return p, c, nil
}

// Meta describes the call that served a lane request.
type Meta struct {
	Model   string         `json:"model"`
	Usage   provider.Usage `json:"usage"`
	Seconds float64        `json:"seconds"`
}

func (r *Router) complete(ctx context.Context, lane string, target Target, req provider.CompletionRequest) (provider.CompletionResult, Meta, error) {
	p, c, err := r.pick(lane, target)
	if err != nil {
		return provider.CompletionResult{}, Meta{}, err
	}
	if provider.LaneFrom(ctx) == "" {
		ctx = provider.WithLane(ctx, lane)
	}
	res, err := c.Complete(ctx, req)
	r.Stats.Record(lane, res.Usage, res.Duration, err)
	u := res.Usage
	u.PromptPerSecond = round2(u.PromptPerSecond)
	u.PredictedPerSecond = round2(u.PredictedPerSecond)
	return res, Meta{Model: p.ModelName(), Usage: u, Seconds: round2(res.Duration)}, err
}

// ---- infer -----------------------------------------------------------------

type InferRequest struct {
	System      string   `json:"system"`
	Prompt      string   `json:"prompt"`
	MaxTokens   int      `json:"max_tokens"`
	Temperature *float64 `json:"temperature"`
	Thinking    *bool    `json:"thinking"`
	Target      Target   `json:"target"`
}

type InferResult struct {
	Text string `json:"text"`
	Meta
}

func (r *Router) Infer(ctx context.Context, req InferRequest) (InferResult, error) {
	if strings.TrimSpace(req.Prompt) == "" {
		return InferResult{}, errors.New("prompt is required")
	}
	var msgs []provider.Message
	if req.System != "" {
		msgs = append(msgs, provider.Message{Role: "system", Content: req.System})
	}
	msgs = append(msgs, provider.Message{Role: "user", Content: req.Prompt})
	res, meta, err := r.complete(ctx, Infer, req.Target, provider.CompletionRequest{
		Messages:        msgs,
		MaxTokens:       req.MaxTokens,
		Temperature:     req.Temperature,
		DisableThinking: req.Thinking != nil && !*req.Thinking,
	})
	return InferResult{Text: res.Text, Meta: meta}, err
}

// ---- oracle and decide -----------------------------------------------------

type OracleRequest struct {
	Question string   `json:"question"`
	Choices  []string `json:"choices"` // default: yes, no
	Context  string   `json:"context"`
	Target   Target   `json:"target"`
}

type Option struct {
	ID          string `json:"id"`
	Description string `json:"description"`
}

type DecisionRequest struct {
	Situation string   `json:"situation"`
	Options   []Option `json:"options"`
	Context   string   `json:"context"`
	Target    Target   `json:"target"`
}

// Scored is one option with its probability.
type Scored struct {
	Choice string  `json:"choice"`
	P      float64 `json:"p"`
}

// ChoiceResult answers an oracle or a decision.
type ChoiceResult struct {
	Answer string `json:"answer"`
	Index  int    `json:"index"`
	// Confidence is the probability of the answer among the valid options,
	// or nil when the engine does not report token probabilities.
	Confidence *float64 `json:"confidence"`
	Ranking    []Scored `json:"ranking,omitempty"`
	Meta
}

func (r *Router) Oracle(ctx context.Context, req OracleRequest) (ChoiceResult, error) {
	if strings.TrimSpace(req.Question) == "" {
		return ChoiceResult{}, errors.New("question is required")
	}
	choices := req.Choices
	if len(choices) == 0 {
		choices = []string{"yes", "no"}
	}
	return r.choose(ctx, Oracle, req.Target, req.Context, "Question: "+req.Question, choices, choices)
}

func (r *Router) Decide(ctx context.Context, req DecisionRequest) (ChoiceResult, error) {
	if len(req.Options) == 0 {
		return ChoiceResult{}, errors.New("options are required")
	}
	labels := make([]string, len(req.Options))
	ids := make([]string, len(req.Options))
	for i, o := range req.Options {
		ids[i] = o.ID
		labels[i] = o.ID
		if o.Description != "" {
			labels[i] = o.ID + ": " + o.Description
		}
	}
	question := "Situation: " + req.Situation + "\nWhich option should be taken?"
	return r.choose(ctx, Decide, req.Target, req.Context, question, labels, ids)
}

const letters = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"

// ChoicePrompt builds the user message for a lettered choice.
func ChoicePrompt(context, question string, labels []string) string {
	var b strings.Builder
	if context != "" {
		b.WriteString(context)
		b.WriteString("\n\n")
	}
	b.WriteString(question)
	b.WriteString("\nOptions:\n")
	for i, l := range labels {
		fmt.Fprintf(&b, "%c) %s\n", letters[i], l)
	}
	b.WriteString("Answer with one letter.")
	return b.String()
}

// ChoiceGrammar is a GBNF grammar accepting exactly one of the first n letters.
func ChoiceGrammar(n int) string {
	alts := make([]string, n)
	for i := range alts {
		alts[i] = fmt.Sprintf("%q", string(letters[i]))
	}
	return "root ::= " + strings.Join(alts, " | ")
}

// choose asks the model to pick a letter. The answer is constrained by a
// grammar to one token, so it costs a single decode step; the probabilities of
// the letters, renormalized over the valid ones, give the ranking.
func (r *Router) choose(ctx context.Context, lane string, target Target, context, question string, labels, answers []string) (ChoiceResult, error) {
	n := len(labels)
	if n < 2 {
		return ChoiceResult{}, errors.New("at least two choices are required")
	}
	if n > len(letters) {
		return ChoiceResult{}, fmt.Errorf("at most %d choices are supported", len(letters))
	}
	zero := 0.0
	res, meta, err := r.complete(ctx, lane, target, provider.CompletionRequest{
		Messages: []provider.Message{
			{Role: "system", Content: r.ChoiceSystem},
			{Role: "user", Content: ChoicePrompt(context, question, labels)},
		},
		MaxTokens:       1,
		Temperature:     &zero,
		Grammar:         ChoiceGrammar(n),
		TopLogprobs:     min(20, n+5),
		DisableThinking: true,
	})
	out := ChoiceResult{Index: -1, Meta: meta}
	if err != nil {
		return out, err
	}

	if ranking := rankLetters(res.Tokens, n); ranking != nil {
		for _, s := range ranking {
			out.Ranking = append(out.Ranking, Scored{Choice: answers[s.idx], P: s.p})
		}
	}
	idx := letterIndex(res.Text, n)
	if idx < 0 && len(out.Ranking) > 0 {
		idx = indexOf(answers, out.Ranking[0].Choice)
	}
	if idx < 0 {
		return out, fmt.Errorf("model answered %q, not one of the %d options", res.Text, n)
	}
	out.Index = idx
	out.Answer = answers[idx]
	for _, s := range out.Ranking {
		if s.Choice == out.Answer {
			p := s.P
			out.Confidence = &p
		}
	}
	return out, nil
}

// ReadChoice reads a lettered answer over n options: the chosen index (-1 when
// the text is not a valid letter) and the probability of each option,
// renormalized over the valid ones (nil without logprobs).
func ReadChoice(res provider.CompletionResult, n int) (int, []float64) {
	var probs []float64
	if ranking := rankLetters(res.Tokens, n); ranking != nil {
		probs = make([]float64, n)
		for _, s := range ranking {
			probs[s.idx] = s.p
		}
	}
	return letterIndex(res.Text, n), probs
}

type letterScore struct {
	idx int
	p   float64
}

// rankLetters turns the first token's alternatives into probabilities over
// the valid letters, most likely first. It returns nil without logprobs.
func rankLetters(tokens []provider.TokenLogprob, n int) []letterScore {
	if len(tokens) == 0 {
		return nil
	}
	alts := tokens[0].Alternatives
	if len(alts) == 0 {
		alts = map[string]float64{tokens[0].Token: tokens[0].Logprob}
	}
	best := make([]float64, n)
	for i := range best {
		best[i] = math.Inf(-1)
	}
	for tok, lp := range alts {
		if i := letterIndex(tok, n); i >= 0 && lp > best[i] {
			best[i] = lp
		}
	}
	var total float64
	scores := make([]letterScore, 0, n)
	for i, lp := range best {
		p := math.Exp(lp) // exp(-Inf) == 0
		total += p
		scores = append(scores, letterScore{i, p})
	}
	if total == 0 {
		return nil
	}
	for i := range scores {
		scores[i].p = math.Round(scores[i].p/total*10000) / 10000
	}
	sort.SliceStable(scores, func(a, b int) bool { return scores[a].p > scores[b].p })
	return scores
}

// letterIndex maps a token such as "B", " B" or "B)" to its option index.
func letterIndex(tok string, n int) int {
	tok = strings.TrimSpace(tok)
	if tok == "" {
		return -1
	}
	c := tok[0]
	if c >= 'a' && c <= 'z' {
		c -= 'a' - 'A'
	}
	i := strings.IndexByte(letters, c)
	if i < 0 || i >= n {
		return -1
	}
	if len(tok) > 1 && (tok[1] >= 'A' && tok[1] <= 'Z' || tok[1] >= 'a' && tok[1] <= 'z') {
		return -1 // a word, not a letter
	}
	return i
}

func round2(x float64) float64 { return math.Round(x*100) / 100 }

func indexOf(xs []string, x string) int {
	for i, v := range xs {
		if v == x {
			return i
		}
	}
	return -1
}

// ---- predict ---------------------------------------------------------------

type PredictRequest struct {
	Prompt    string   `json:"prompt"`
	Context   string   `json:"context"`
	MaxTokens int      `json:"max_tokens"`
	Stop      []string `json:"stop"`
	Target    Target   `json:"target"`
}

type PredictResult struct {
	Text string `json:"text"`
	// Confidence is the geometric mean of the token probabilities, or nil
	// when the engine does not report them.
	Confidence *float64 `json:"confidence"`
	Meta
}

func (r *Router) Predict(ctx context.Context, req PredictRequest) (PredictResult, error) {
	if strings.TrimSpace(req.Prompt) == "" {
		return PredictResult{}, errors.New("prompt is required")
	}
	maxTokens := req.MaxTokens
	if maxTokens <= 0 {
		maxTokens = r.PredictMaxTokens
	}
	user := req.Prompt
	if req.Context != "" {
		user = req.Context + "\n\n" + req.Prompt
	}
	zero := 0.0
	res, meta, err := r.complete(ctx, Predict, req.Target, provider.CompletionRequest{
		Messages: []provider.Message{
			{Role: "system", Content: r.PredictSystem},
			{Role: "user", Content: user},
		},
		MaxTokens:       maxTokens,
		Temperature:     &zero,
		Stop:            req.Stop,
		TopLogprobs:     1,
		DisableThinking: true,
	})
	out := PredictResult{Text: strings.TrimSpace(res.Text), Meta: meta}
	if err != nil {
		return out, err
	}
	if len(res.Tokens) > 0 {
		var sum float64
		for _, t := range res.Tokens {
			sum += t.Logprob
		}
		c := math.Round(math.Exp(sum/float64(len(res.Tokens)))*10000) / 10000
		out.Confidence = &c
	}
	return out, nil
}

// ---- statistics ------------------------------------------------------------

// LaneStats aggregates the model calls of one lane.
type LaneStats struct {
	Calls           int     `json:"calls"`
	Errors          int     `json:"errors"`
	PromptTokens    int     `json:"prompt_tokens"`
	CachedTokens    int     `json:"cached_tokens"`
	GeneratedTokens int     `json:"generated_tokens"`
	Seconds         float64 `json:"seconds"`
	// Derived when reported.
	CacheHitRate float64 `json:"cache_hit_rate"`
	AvgSeconds   float64 `json:"avg_seconds"`
	AvgPrefill   float64 `json:"avg_prefill_tok_s"`
	AvgDecode    float64 `json:"avg_decode_tok_s"`

	prefillSum, decodeSum float64
	prefillN, decodeN     int
}

type Stats struct {
	mu    sync.Mutex
	lanes map[string]*LaneStats
}

func NewStats() *Stats { return &Stats{lanes: map[string]*LaneStats{}} }

func (s *Stats) Record(lane string, u provider.Usage, seconds float64, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ls, ok := s.lanes[lane]
	if !ok {
		ls = &LaneStats{}
		s.lanes[lane] = ls
	}
	ls.Calls++
	if err != nil {
		ls.Errors++
		return
	}
	ls.PromptTokens += u.PromptTokens
	ls.CachedTokens += u.CachedTokens
	ls.GeneratedTokens += u.CompletionTokens
	ls.Seconds += seconds
	if u.PromptPerSecond > 0 {
		ls.prefillSum += u.PromptPerSecond
		ls.prefillN++
	}
	if u.PredictedPerSecond > 0 {
		ls.decodeSum += u.PredictedPerSecond
		ls.decodeN++
	}
}

// Snapshot returns the statistics per lane with derived figures filled in.
func (s *Stats) Snapshot() map[string]LaneStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]LaneStats, len(s.lanes))
	round := func(x float64) float64 { return math.Round(x*100) / 100 }
	for name, ls := range s.lanes {
		c := *ls
		if ok := c.Calls - c.Errors; ok > 0 {
			c.AvgSeconds = round(c.Seconds / float64(ok))
		}
		if c.PromptTokens > 0 {
			c.CacheHitRate = round(float64(c.CachedTokens) / float64(c.PromptTokens))
		}
		if c.prefillN > 0 {
			c.AvgPrefill = round(c.prefillSum / float64(c.prefillN))
		}
		if c.decodeN > 0 {
			c.AvgDecode = round(c.decodeSum / float64(c.decodeN))
		}
		c.Seconds = round(c.Seconds)
		out[name] = c
	}
	return out
}

func (s *Stats) Reset() {
	s.mu.Lock()
	s.lanes = map[string]*LaneStats{}
	s.mu.Unlock()
}
