package autoprompt

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"regexp"
	"strings"

	"github.com/francescobianco/opencola/provider"
)

// Mode says who chooses the strategies.
type Mode string

const (
	Auto    Mode = "auto"    // the model, at every turn
	Random  Mode = "random"  // chance: does the choice matter?
	Direct  Mode = "direct"  // nobody: compact actions, no strategy
	Rewrite Mode = "rewrite" // no strategy and no compact action: the whole program again
)

// Problem is a program to repair and the way to check a repair.
type Problem struct {
	Purpose string
	Code    string
	// Check runs the tests: ok, or a short account of the failure.
	Check func(ctx context.Context, code string) (ok bool, failure string, err error)
}

// Turn is one iteration of the loop.
type Turn struct {
	Strategy string `json:"strategy,omitempty"`
	Form     string `json:"form,omitempty"`
	Action   string `json:"action"`
	Outcome  string `json:"outcome"` // solved, failed, rejected, repeated
	Feedback string `json:"feedback,omitempty"`
}

// Cost adds up the model calls of a run.
type Cost struct {
	Calls     int     `json:"calls"`
	Prompt    int     `json:"prompt_tokens"`
	Cached    int     `json:"cached_tokens"`
	Generated int     `json:"generated_tokens"`
	ModelS    float64 `json:"model_s"`
}

// Result is the outcome of a run.
type Result struct {
	Solved bool   `json:"solved"`
	Code   string `json:"-"`
	Turns  []Turn `json:"turns"`
	Cost   Cost   `json:"cost"`
}

// Loop runs the technique on a model.
type Loop struct {
	Model    provider.Completer
	Mode     Mode
	MaxTurns int
	Rand     *rand.Rand // for Random
}

const system = "You repair Python programs. A program has a small defect. You work in short turns and never explain: reply only with what is asked."

const rewriteTokens = 700

type session struct {
	*Loop
	messages []provider.Message
	res      Result
}

// Run repairs the program, or gives up after MaxTurns. Every turn starts from
// the original program: a failed edit is undone. The conversation only grows,
// so the engine reuses its cache and pays for the new lines alone.
func (l *Loop) Run(ctx context.Context, p Problem) (Result, error) {
	ok, failure, err := p.Check(ctx, p.Code)
	if err != nil {
		return Result{}, err
	}
	if ok {
		return Result{}, errors.New("the program already passes its tests")
	}
	s := &session{Loop: l, messages: []provider.Message{{Role: "system", Content: system}}}
	code := strings.TrimRight(p.Code, "\n")
	news := fmt.Sprintf("Purpose: %s\n\n%s\nThe tests fail: %s\n\n", p.Purpose, numbered(code), failure)
	if l.Mode == Auto {
		news += menu() + "\n"
	}
	tried := map[string]bool{}

	for range l.MaxTurns {
		var t Turn
		var next string
		var reject error
		if l.Mode == Rewrite {
			reply, err := s.ask(ctx, news+"Write the whole corrected program, code only.", "", rewriteTokens)
			if err != nil {
				return s.res, err
			}
			next = strings.TrimRight(stripFence(reply), "\n")
			t.Action = next
		} else {
			form, err := s.strategy(ctx, &t, &news)
			if err != nil {
				return s.res, err
			}
			reply, err := s.ask(ctx, news+"Now "+form.Hint+".", form.actionGrammar(strings.Count(code, "\n")+1), 64)
			if err != nil {
				return s.res, err
			}
			t.Action = strings.TrimSpace(reply)
			next, reject = Apply(code, form, t.Action)
		}

		switch {
		case reject != nil:
			t.Outcome, t.Feedback = "rejected", reject.Error()
			news = "Not applied: " + t.Feedback + ".\n"
		case tried[next]:
			t.Outcome = "repeated"
			news = "Already tried, and it fails. Try something else.\n"
		default:
			tried[next] = true
			ok, failure, err := p.Check(ctx, next+"\n")
			if err != nil {
				return s.res, err
			}
			if ok {
				t.Outcome = "solved"
				s.res.Turns = append(s.res.Turns, t)
				s.res.Solved, s.res.Code = true, next+"\n"
				return s.res, nil
			}
			t.Outcome, t.Feedback = "failed", failure
			news = "With that edit the tests fail: " + failure + "\nThe edit is undone: the program is the original again.\n"
		}
		s.res.Turns = append(s.res.Turns, t)
	}
	return s.res, nil
}

// strategy settles how this turn looks at the problem and writes its edit,
// and leaves in news what the model must be told before it acts.
func (s *session) strategy(ctx context.Context, t *Turn, news *string) (Form, error) {
	look, form := Strategy{}, Forms[1] // span: any small edit can be written with it
	switch s.Mode {
	case Direct:
		t.Form = form.Name
		return form, nil
	case Random:
		look = Strategies[s.Rand.Intn(len(Strategies))]
	case Auto:
		reply, err := s.ask(ctx, *news+"Choose one way to look and one form of edit, for example: "+Strategies[0].Name+" "+Forms[1].Name, choiceGrammar(), 12)
		if err != nil {
			return form, err
		}
		*news = ""
		a, b, _ := strings.Cut(strings.TrimSpace(reply), " ")
		var ok1, ok2 bool
		look, ok1 = findStrategy(a)
		if f, ok := findForm(b); ok {
			form, ok2 = f, true
		}
		if !ok1 || !ok2 {
			return form, fmt.Errorf("the model chose %q: does the engine support grammars?", reply)
		}
	default:
		return form, fmt.Errorf("unknown mode %q", s.Mode)
	}
	t.Strategy, t.Form = look.Name, form.Name
	*news += "Strategy " + look.Name + ": " + look.Hint + ".\n"
	return form, nil
}

// ask adds a user message, gets the reply and keeps both.
func (s *session) ask(ctx context.Context, text, grammar string, maxTokens int) (string, error) {
	s.messages = append(s.messages, provider.Message{Role: "user", Content: text})
	zero := 0.0
	r, err := s.Model.Complete(ctx, provider.CompletionRequest{
		Messages: s.messages, MaxTokens: maxTokens, Temperature: &zero, Grammar: grammar, DisableThinking: true,
	})
	if err != nil {
		return "", err
	}
	s.messages = append(s.messages, provider.Message{Role: "assistant", Content: r.Text})
	c := &s.res.Cost
	c.Calls++
	c.Prompt += r.Usage.PromptTokens
	c.Cached += r.Usage.CachedTokens
	c.Generated += r.Usage.CompletionTokens
	c.ModelS += r.Duration
	return r.Text, nil
}

func numbered(code string) string {
	var b strings.Builder
	for i, l := range strings.Split(code, "\n") {
		fmt.Fprintf(&b, "%2d  %s\n", i+1, l)
	}
	return b.String()
}

var fence = regexp.MustCompile("(?s)```[a-zA-Z]*\n(.*?)(?:```|$)")

// stripFence takes the program out of a Markdown code block, if it is in one.
func stripFence(s string) string {
	if m := fence.FindStringSubmatch(s); m != nil {
		return m[1]
	}
	return s
}
