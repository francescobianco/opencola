package autoprompt

import (
	"context"
	"math/rand"
	"strings"
	"testing"

	"github.com/francescobianco/opencola/provider"
)

func TestApply(t *testing.T) {
	code := "def f(n):\n    s = n - 1\n    return s"
	for _, c := range []struct{ form, action, want, err string }{
		{"char", "2|n - 1|n + 1", "s = n + 1", ""},
		{"char", "2|n - 1|n + 10", "", "exactly one"},
		{"span", "2|n - 1|len(n)", "s = len(n)", ""},
		{"span", "1|n - 1|n + 1", "s = n + 1", ""}, // wrong line, unique text
		{"char", "2|`n - 1`|`n + 1`", "s = n + 1", ""},
		{"span", "2|n - 1|n + 1|</think>Because", "s = n + 1", ""},
		{"span", "2|n - 1|n + 1|`  `  `", "s = n + 1", ""},
		{"span", "2|n - 1|n || 1|`", "s = n || 1", ""},
		{"span", "2|n - 1|n + 1||", "s = n + 1", ""},
		{"span", "2|n - 1", "", "write LINE"},
		{"span", "2|n - 1 => n + 1", "s = n + 1", ""}, // the old notation
		{"span", "2|zz|n", "", "does not contain"},
		{"span", "2|n - 1|n - 1", "", "changes nothing"},
		{"span", "3|r|x", "", "more than once"},
		{"line", "2|s = 7", "    s = 7\n", ""},
		{"prune", "2", "def f(n):\n    return s", ""},
		{"prune", "9", "", "not a line number"},
	} {
		f, _ := findForm(c.form)
		got, err := Apply(code, f, c.action)
		if c.err != "" {
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("%s %q: error %v, want %q", c.form, c.action, err, c.err)
			}
		} else if err != nil || !strings.Contains(got, c.want) {
			t.Errorf("%s %q: %q, %v", c.form, c.action, got, err)
		}
	}
	if !strings.Contains(code, "n - 1") {
		t.Error("Apply changed its input")
	}
}

// script replies in order and checks that the conversation only grows.
type script struct {
	t       *testing.T
	replies []string
	last    []provider.Message
	calls   []provider.CompletionRequest
}

func (s *script) Complete(_ context.Context, r provider.CompletionRequest) (provider.CompletionResult, error) {
	for i, m := range s.last {
		if r.Messages[i].Content != m.Content {
			s.t.Errorf("message %d was rewritten: the cache is lost", i)
		}
	}
	s.last = append([]provider.Message(nil), r.Messages...)
	s.calls = append(s.calls, r)
	reply := s.replies[len(s.calls)-1]
	return provider.CompletionResult{Text: reply, Usage: provider.Usage{CompletionTokens: 2}}, nil
}

func problem() Problem {
	return Problem{Purpose: "adds one", Code: "x = 1\ny = x - 1\n", Check: func(_ context.Context, code string) (bool, string, error) {
		return code == "x = 1\ny = x + 1\n", "AssertionError", nil
	}}
}

func TestAutoLoop(t *testing.T) {
	m := &script{t: t, replies: []string{
		"invariant char", "2|x - 1|x * 1", // fails
		"boundary char", "2|x - 1|x * 1", // repeated
		"backtrack span", "1|zz|2", // rejected
		"verify line", "2|y = x + 1",
	}}
	r, err := (&Loop{Model: m, Mode: Auto, MaxTurns: 5}).Run(context.Background(), problem())
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, x := range r.Turns {
		got = append(got, x.Strategy+" "+x.Form+" "+x.Outcome)
	}
	want := "invariant char failed, boundary char repeated, backtrack span rejected, verify line solved"
	if strings.Join(got, ", ") != want || !r.Solved || r.Code != "x = 1\ny = x + 1\n" {
		t.Errorf("turns: %v, solved %v, code %q", got, r.Solved, r.Code)
	}
	if r.Cost.Calls != 8 || r.Cost.Generated != 16 {
		t.Errorf("cost: %+v", r.Cost)
	}
	if !strings.Contains(m.calls[1].Messages[3].Content, "Strategy invariant") {
		t.Errorf("the strategy is not in the prompt: %q", m.calls[1].Messages[3].Content)
	}
}

func TestAdaptiveChoosesOnlyAfterAFailure(t *testing.T) {
	m := &script{t: t, replies: []string{"2|x - 1|x * 1", "race span", "2|x - 1|x + 1"}}
	p := problem()
	runs := 0
	p.Analyses = map[string]Analysis{"race": func(context.Context, string) (string, error) { runs++; return "FINDING", nil }}
	r, err := (&Loop{Model: m, Mode: Adaptive, MaxTurns: 3}).Run(context.Background(), p)
	if err != nil || !r.Solved || len(r.Turns) != 2 || r.Turns[0].Strategy != "" || r.Turns[1].Strategy != "race" {
		t.Fatalf("%+v, %v", r, err)
	}
	if strings.Contains(m.calls[0].Messages[1].Content, "Ways to look") {
		t.Error("the menu is paid for before it is needed")
	}
	if last := m.calls[2].Messages[5].Content; runs != 1 || !strings.Contains(last, "FINDING") {
		t.Errorf("analysis ran %d times, prompt %q", runs, last)
	}
	if r.Cost.Tests != 3 {
		t.Errorf("%d tests", r.Cost.Tests)
	}
}

func TestInformedSeesTheFindings(t *testing.T) {
	m := &script{t: t, replies: []string{"2|x - 1|x + 1"}}
	p := problem()
	p.Analyses = map[string]Analysis{"race": func(context.Context, string) (string, error) { return "FINDING", nil }}
	r, err := (&Loop{Model: m, Mode: Informed, MaxTurns: 1}).Run(context.Background(), p)
	if err != nil || !r.Solved || !strings.Contains(m.calls[0].Messages[1].Content, "FINDING") || strings.Contains(m.calls[0].Messages[1].Content, "Strategy ") {
		t.Errorf("%+v, %v", r, err)
	}
}

func TestOtherModes(t *testing.T) {
	for mode, reply := range map[Mode]string{
		Direct:  "2|x - 1|x + 1",
		Random:  "2|x - 1|x + 1",
		Rewrite: "```python\nx = 1\ny = x + 1\n```",
	} {
		m := &script{t: t, replies: []string{reply}}
		r, err := (&Loop{Model: m, Mode: mode, MaxTurns: 1, Rand: rand.New(rand.NewSource(1))}).Run(context.Background(), problem())
		if err != nil || !r.Solved {
			t.Errorf("%s: %+v, %v", mode, r, err)
		}
		if named := strings.Contains(m.calls[0].Messages[1].Content, "Strategy "); named != (mode == Random) {
			t.Errorf("%s: strategy in the prompt: %v", mode, named)
		}
	}
}
