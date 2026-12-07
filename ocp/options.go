package ocp

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/francescobianco/opencola/agent"
	"github.com/francescobianco/opencola/lanes"
	"github.com/francescobianco/opencola/provider"
)

// option is a tunable setting, announced in the handshake and changed with
// setoption, like UCI options.
type option struct {
	Name        string `json:"name"`
	Type        string `json:"type"` // string, int, float, bool
	Default     string `json:"default"`
	Value       string `json:"value"`
	Description string `json:"description"`
	apply       func(value string) error
}

func (s *Server) defineOptions() []*option {
	tunable := func() (provider.Tunable, bool) {
		t, ok := s.router.Main().(provider.Tunable)
		return t, ok
	}
	var temperature *float64
	thinking := true
	applySampling := func() error {
		if t, ok := tunable(); ok {
			t.SetSampling(temperature, thinking)
			return nil
		}
		return fmt.Errorf("the main provider does not support sampling options")
	}

	var decisionURL, decisionModel string
	applyDecision := func() error {
		if decisionURL == "" {
			s.router.SetDecision(nil)
			return nil
		}
		if s.cfg.NewProvider == nil {
			return fmt.Errorf("decision models are not supported here")
		}
		p, err := s.cfg.NewProvider(decisionURL, decisionModel)
		if err != nil {
			return err
		}
		s.router.SetDecision(p)
		return nil
	}

	return []*option{
		{Name: "main.temperature", Type: "float", Description: "sampling temperature of the task lane; empty for the engine default",
			apply: func(v string) error {
				if v == "" {
					temperature = nil
				} else {
					f, err := strconv.ParseFloat(v, 64)
					if err != nil {
						return err
					}
					temperature = &f
				}
				return applySampling()
			}},
		{Name: "main.thinking", Type: "bool", Default: "true", Description: "let reasoning models think before answering in the task lane",
			apply: func(v string) error {
				b, err := strconv.ParseBool(v)
				if err != nil {
					return err
				}
				thinking = b
				return applySampling()
			}},
		{Name: "main.max_steps", Type: "int", Default: strconv.Itoa(agent.DefaultMaxSteps), Description: "maximum model calls in one task",
			apply: func(v string) error {
				n, err := strconv.Atoi(v)
				if err != nil || n <= 0 {
					return fmt.Errorf("expected a positive integer")
				}
				if s.cfg.Agent != nil {
					s.cfg.Agent.SetMaxSteps(n)
				}
				return nil
			}},
		{Name: "main.system_prompt", Type: "string", Default: s.cfg.SystemPrompt, Description: "system prompt of the task lane; applies from the next newsession",
			apply: func(v string) error {
				if s.cfg.Agent != nil {
					s.cfg.Agent.SetSystemPrompt(v)
				}
				return nil
			}},
		{Name: "decision.url", Type: "string", Description: "endpoint of a separate decision model (oracle, decide, predict); empty to use the main model",
			apply: func(v string) error { decisionURL = v; return applyDecision() }},
		{Name: "decision.model", Type: "string", Description: "model name at decision.url; empty for the first one served",
			apply: func(v string) error { decisionModel = v; return applyDecision() }},
		{Name: "oracle.system", Type: "string", Default: lanes.DefaultChoiceSystem, Description: "system prompt of the oracle and decide lanes",
			apply: func(v string) error { s.router.ChoiceSystem = v; return nil }},
		{Name: "predict.system", Type: "string", Default: lanes.DefaultPredictSystem, Description: "system prompt of the predict lane",
			apply: func(v string) error { s.router.PredictSystem = v; return nil }},
		{Name: "predict.max_tokens", Type: "int", Default: "16", Description: "default token cap of the predict lane",
			apply: func(v string) error {
				n, err := strconv.Atoi(v)
				if err != nil || n <= 0 {
					return fmt.Errorf("expected a positive integer")
				}
				s.router.PredictMaxTokens = n
				return nil
			}},
		{Name: "events.tokens", Type: "bool", Default: "false", Description: "stream task output token by token as events",
			apply: boolValidator},
		{Name: "trace", Type: "bool", Default: "false", Description: "include full requests and tool outputs in task events",
			apply: boolValidator},
	}
}

func boolValidator(v string) error {
	_, err := strconv.ParseBool(v)
	return err
}

func (s *Server) findOption(name string) *option {
	for _, o := range s.options {
		if o.Name == name {
			return o
		}
	}
	return nil
}

func (s *Server) snapshotOptions() []option {
	s.optMu.Lock()
	defer s.optMu.Unlock()
	out := make([]option, 0, len(s.options))
	for _, o := range s.options {
		c := *o
		if c.Value == "" {
			c.Value = c.Default
		}
		out = append(out, c)
	}
	return out
}

func (s *Server) boolOption(name string) bool {
	s.optMu.Lock()
	defer s.optMu.Unlock()
	o := s.findOption(name)
	v := o.Value
	if v == "" {
		v = o.Default
	}
	b, _ := strconv.ParseBool(v)
	return b
}

// setOption parses "name <name> value <value>"; the value is the rest of the
// line and may contain spaces. "\n" in the value stands for a newline.
func (s *Server) setOption(rest string) {
	after, ok := strings.CutPrefix(rest, "name ")
	if !ok {
		s.sendError("", "usage: setoption name <name> value <value>")
		return
	}
	name, value, _ := strings.Cut(after, " value")
	name = strings.TrimSpace(name)
	value = strings.ReplaceAll(strings.TrimPrefix(value, " "), `\n`, "\n")

	s.optMu.Lock()
	defer s.optMu.Unlock()
	o := s.findOption(name)
	if o == nil {
		s.sendError("", fmt.Sprintf("unknown option %q", name))
		return
	}
	if err := o.apply(value); err != nil {
		s.sendError("", fmt.Sprintf("option %s: %v", name, err))
		return
	}
	o.Value = value
	s.send("ok", map[string]string{"cmd": "setoption", "name": name, "value": value})
}

// NewLocalProvider builds a provider for a decision model endpoint, picking
// the first served model when none is given.
func NewLocalProvider(baseURL, model string) (provider.Provider, error) {
	p := provider.NewOpenAI("decision", "", model, baseURL)
	if model == "" {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		models, err := p.ListModels(ctx)
		if err != nil {
			return nil, fmt.Errorf("cannot reach %s: %w", baseURL, err)
		}
		if len(models) > 0 {
			p.SetModel(models[0].ID)
		}
	}
	return p, nil
}
