package lab

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"io"
	"os/exec"
	"strings"
	"testing"

	"github.com/francescobianco/opencola/provider"
)

func TestProblemsAreOneCharacterEdits(t *testing.T) {
	ids := map[string]bool{}
	perLevel := map[int]int{}
	for _, p := range oneTokenProblems {
		if ids[p.ID] {
			t.Errorf("%s: duplicate id", p.ID)
		}
		ids[p.ID] = true
		perLevel[p.Level]++
		sites := map[int]int{}
		seen := map[string]bool{}
		for _, e := range p.Edits {
			if strings.Count(p.Code, e.Old) != 1 {
				t.Errorf("%s: %q occurs %d times", p.ID, e.Old, strings.Count(p.Code, e.Old))
				continue
			}
			after := e.apply(p.Code)
			if seen[after] {
				t.Errorf("%s: %q repeats another edit", p.ID, e.New)
			}
			seen[after] = true
			if len(after) != len(p.Code) {
				t.Errorf("%s: %q -> %q changes the length", p.ID, e.Old, e.New)
				continue
			}
			var diff []int
			for i := range after {
				if after[i] != p.Code[i] {
					diff = append(diff, i)
				}
			}
			if len(diff) != 1 {
				t.Errorf("%s: %q -> %q changes %d characters", p.ID, e.Old, e.New, len(diff))
				continue
			}
			sites[diff[0]]++
		}
	}
	for l := range levelNames {
		if perLevel[l] != 6 {
			t.Errorf("level %d has %d problems", l, perLevel[l])
		}
	}
}

func TestExactlyOneEditPasses(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not installed")
	}
	right, err := truthTable(context.Background(), oneTokenProblems)
	if err != nil {
		t.Fatal(err)
	}
	// At least two edits must touch the line of the bug, or the line alone
	// would give the answer away.
	for i, p := range oneTokenProblems {
		site := func(e Edit) int {
			after := e.apply(p.Code)
			for k := range after {
				if after[k] != p.Code[k] {
					return strings.Count(p.Code[:k], "\n")
				}
			}
			return -1
		}
		n := 0
		for _, e := range p.Edits {
			if site(e) == site(p.Edits[right[i]]) {
				n++
			}
		}
		if n < 2 {
			t.Errorf("%s: only the right edit touches the line of the bug", p.ID)
		}
	}
}

// fakeEngine answers "A" always: right once every four rotations.
type fakeEngine struct {
	provider.Provider
	lengths map[int]bool
}

func (f *fakeEngine) ContextSize(context.Context) (int, error) { return 4096, nil }
func (f *fakeEngine) Tokenize(_ context.Context, s string) (int, error) {
	return len(strings.Fields(s)), nil
}
func (f *fakeEngine) Complete(_ context.Context, r provider.CompletionRequest) (provider.CompletionResult, error) {
	n := len(strings.Fields(r.Messages[1].Content))
	res := provider.CompletionResult{Text: "A", Duration: 1, Usage: provider.Usage{PromptTokens: n, CompletionTokens: 1, PromptPerSecond: 100}}
	if r.MaxTokens == 1 {
		f.lengths[n] = true
	} else {
		res.Text = "It could be ANSWER: B, but no.\n**ANSWER: A**"
	}
	return res, nil
}

func TestOneTokenRunAndReport(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not installed")
	}
	o := &OneToken{}
	fs := flag.NewFlagSet("", flag.ContinueOnError)
	o.Flags(fs)
	if err := fs.Parse([]string{"--problems", "4", "--think", "50"}); err != nil {
		t.Fatal(err)
	}
	eng := &fakeEngine{lengths: map[int]bool{}}
	var run RunFile
	err := o.Run(context.Background(), &Env{Provider: eng, Log: io.Discard, Record: func(v any) error {
		b, err := json.Marshal(v)
		run.Trials = append(run.Trials, b)
		return err
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(run.Trials) != 4*4*4*2 {
		t.Errorf("%d trials", len(run.Trials))
	}
	if len(eng.lengths) != 1 {
		t.Errorf("prompt lengths differ: %v", eng.lengths)
	}
	var out bytes.Buffer
	if err := o.Report(&out, run); err != nil {
		t.Fatal(err)
	}
	// A constant answer is at chance, whatever the letter.
	for _, want := range []string{"4 concurrency  25%", "same cost, within ±5%", "0 of 16", "not distinguishable from chance"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("report lacks %q:\n%s", want, out.String())
		}
	}
}
