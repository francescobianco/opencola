package autoprompt

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/francescobianco/opencola/provider"
)

// Mode says who chooses the strategies.
type Mode string

const (
	Auto   Mode = "auto"   // the model, at every turn
	Random Mode = "random" // chance: does the choice matter?
	Direct Mode = "direct" // nobody: compact actions, no strategy
	// Adaptive acts directly first, and has the model choose a strategy only
	// after a failure: a strategy costs a call, and most problems need none.
	Adaptive Mode = "adaptive"
	// Informed has no strategy either, but gets the output of every analysis
	// at the start: it tells the value of the information from that of the
	// choice.
	Informed Mode = "informed"
	Rewrite  Mode = "rewrite" // no strategy and no compact action: the whole program again
)

// Problem is a program to repair and the way to check a repair.
type Problem struct {
	Language string // default Python
	Purpose  string
	Code     string
	// Check runs the tests: ok, or a short account of the failure.
	Check func(ctx context.Context, code string) (ok bool, failure string, err error)
	// Analyses gives strategies an engine: when the model names one of these,
	// the analysis runs and its findings go in the context, not just a hint.
	// An empty finding means the analysis has nothing to say.
	Analyses map[string]Analysis
}

// Analysis examines a program that fails its tests.
type Analysis func(ctx context.Context, code string) (string, error)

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
	PrefillS  float64 `json:"prefill_s"` // as reported by the engine
	ModelS    float64 `json:"model_s"`
	Tests     int     `json:"tests"`   // times the tests ran
	CheckS    float64 `json:"check_s"` // tests and analyses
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
	// ColdStart makes the first call ignore the engine's cache, so that a
	// measurement does not profit from the one before it.
	ColdStart bool
	// RewriteTokens caps a whole program (default 700).
	RewriteTokens int
}

const system = "You repair %s programs. A program has a small defect. You work in short turns and never explain: reply only with what is asked."

const rewriteTokens = 700

type session struct {
	*Loop
	problem  Problem
	code     string
	turn     int
	menuSeen bool
	findings map[string]string // analyses already run
	messages []provider.Message
	res      Result
}

// Run repairs the program, or gives up after MaxTurns. Every turn starts from
// the original program: a failed edit is undone. The conversation only grows,
// so the engine reuses its cache and pays for the new lines alone.
func (l *Loop) Run(ctx context.Context, p Problem) (Result, error) {
	var s *session
	check := p.Check
	p.Check = func(ctx context.Context, code string) (bool, string, error) {
		start := time.Now()
		ok, failure, err := check(ctx, code)
		s.res.Cost.Tests++
		s.res.Cost.CheckS += time.Since(start).Seconds()
		return ok, failure, err
	}
	s = &session{Loop: l, findings: map[string]string{}}
	ok, failure, err := p.Check(ctx, p.Code)
	if err != nil {
		return Result{}, err
	}
	if ok {
		return Result{}, errors.New("the program already passes its tests")
	}
	if p.Language == "" {
		p.Language = "Python"
	}
	if l.RewriteTokens == 0 {
		l.RewriteTokens = rewriteTokens
	}
	s.messages = []provider.Message{{Role: "system", Content: fmt.Sprintf(system, p.Language)}}
	code := strings.TrimRight(p.Code, "\n")
	s.problem, s.code = p, code
	news := fmt.Sprintf("Purpose: %s\n\n%s\nThe tests fail: %s\n\n", p.Purpose, numbered(code), failure)
	if l.Mode == Informed {
		for _, x := range Strategies { // in a fixed order
			found, err := s.analyze(ctx, x.Name)
			if err != nil {
				return s.res, err
			}
			if found != "" && !strings.Contains(news, found) {
				news += found + "\n\n"
			}
		}
	}
	tried := map[string]bool{code: true}

	for s.turn = range l.MaxTurns {
		var t Turn
		var next string
		var reject error
		if l.Mode == Rewrite {
			reply, err := s.ask(ctx, news+"Write the whole corrected program, code only.", "", l.RewriteTokens)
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
			reply, err := s.ask(ctx, news+"Now "+form.Hint+".", form.actionGrammar(strings.Count(code, "\n")+1, p.Language == "Python"), 128)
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
	mode := s.Mode
	if mode == Adaptive {
		if mode = Auto; s.turn == 0 {
			mode = Direct
		}
	}
	switch mode {
	case Direct, Informed:
		t.Form = form.Name
		return form, nil
	case Random:
		look = Strategies[s.Rand.Intn(len(Strategies))]
	case Auto:
		if !s.menuSeen {
			*news += menu() + "\n"
			s.menuSeen = true
		}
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
	found, err := s.analyze(ctx, look.Name)
	if err != nil {
		return form, err
	}
	if found != "" {
		*news += found + "\n"
	}
	return form, nil
}

// analyze runs the analysis behind a strategy, once per problem: every turn
// starts from the same program, so the findings do not change.
func (s *session) analyze(ctx context.Context, name string) (string, error) {
	f := s.problem.Analyses[name]
	if f == nil {
		return "", nil
	}
	if found, ok := s.findings[name]; ok {
		return found, nil
	}
	start := time.Now()
	found, err := f(ctx, s.problem.Code)
	s.res.Cost.CheckS += time.Since(start).Seconds()
	s.findings[name] = found
	return found, err
}

// ask adds a user message, gets the reply and keeps both.
func (s *session) ask(ctx context.Context, text, grammar string, maxTokens int) (string, error) {
	s.messages = append(s.messages, provider.Message{Role: "user", Content: text})
	zero := 0.0
	r, err := s.Model.Complete(ctx, provider.CompletionRequest{
		Messages: s.messages, MaxTokens: maxTokens, Temperature: &zero, Grammar: grammar, DisableThinking: true,
		NoCache: s.ColdStart && s.res.Cost.Calls == 0,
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
	if r.Usage.PromptPerSecond > 0 {
		c.PrefillS += float64(r.Usage.PromptTokens-r.Usage.CachedTokens) / r.Usage.PromptPerSecond
	}
	return r.Text, nil
}

func numbered(code string) string {
	var b strings.Builder
	lines := strings.Split(code, "\n")
	width := max(2, len(strconv.Itoa(len(lines))))
	for i, l := range lines {
		fmt.Fprintf(&b, "%*d  %s\n", width, i+1, l)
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
