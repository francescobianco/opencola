package lab

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"math/rand"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/francescobianco/opencola/provider"
)

// Priming asks whether a few words put at the start of the model's reply, with
// no reasoning in them, change the decision that comes right after.
type Priming struct {
	perLevel, level, rotations int
	seed                       int64
}

func (*Priming) Name() string { return "priming" }

func (*Priming) Summary() string {
	return "do a few forced words before the answer make a one-token decision better?"
}

func (*Priming) About() string {
	return `priming: preparatory tokens before a one-token decision

Question    In the one-token experiment some problems were wrong when the reply
            was a bare letter, and right when it was "ANSWER: D", with no
            reasoning in between. Is there a prefix that makes the next token
            a better decision?

Method      The problems of one-token, 4 rotations of the right letter. The
            harness writes the start of the model's reply (the prefix) and
            reads the probabilities of the next token. Four explanations of
            the first observation are kept apart:

            prefix    nine prefixes: none, four with a meaning, and controls
                      made of random words and of meaningless symbols
            prompt    the same prefixes "" and "ANSWER:" after the wording of
                      the reasoning arm ("Reason briefly, then...")
            grammar   three readings of the same distribution: "bare", the
                      best of A B C D, what a grammar of bare letters allows;
                      "spaced", the best of the letters with or without a
                      leading space; "free", the best of all tokens
            position  every problem is asked with the answer at A, B, C, D

Reading it  Compare every condition with "no prefix", problem by problem. With
            this many conditions some will look good by chance: the p values
            are corrected (Holm). A good prefix must be confirmed on new
            problems before it is believed.

Limits      Prefixes differ by a few tokens in length; the random and symbol
            controls say whether length alone matters. The prompt is read from
            the engine's cache, so this run says nothing about cost.

Needs       python3, and llama.cpp (/apply-template and /completion).`
}

func (p *Priming) Flags(fs *flag.FlagSet) {
	fs.IntVar(&p.perLevel, "problems", 0, "problems per level (0: all)")
	fs.IntVar(&p.level, "level", 0, "only this level (0: all)")
	fs.IntVar(&p.rotations, "rotations", 4, "positions of the right letter")
	fs.Int64Var(&p.seed, "seed", 1, "order of options and trials")
}

type primeCondition struct{ name, prompt, prefix string }

const noPrefix = "no prefix"

// primeConditions: the first is the reference.
var primeConditions = []primeCondition{
	{noPrefix, "letter", ""},
	{"ANSWER:", "letter", "ANSWER:"},
	{"Invariant:", "letter", "Invariant:"},
	{"Therefore:", "letter", "Therefore:"},
	{"Result:", "letter", "Result:"},
	{"random: window seven", "letter", "window seven:"},
	{"random: Paper river", "letter", "Paper river:"},
	{"symbols: ~~ ##", "letter", "~~ ##"},
	{"symbols: ;; ^", "letter", ";; ^"},
	{"reason prompt", "reason", ""},
	{"reason prompt, ANSWER:", "reason", "ANSWER:"},
}

type primeTrial struct {
	Condition string `json:"condition"`
	Problem   string `json:"problem"`
	Level     int    `json:"level"`
	Rotation  int    `json:"rotation"`
	Right     string `json:"right"`
	Bare      string `json:"bare"`   // best of "A".."D"
	Spaced    string `json:"spaced"` // best of "A".."D" and " A".." D"
	Free      string `json:"free"`   // most likely token of all
	// PLetters is the probability of all the letters together: how much the
	// model wanted to answer with a letter at all.
	PLetters float64 `json:"p_letters"`
	PRight   float64 `json:"p_right"` // share of the right letter among them
	Prompt   int     `json:"prompt_tokens"`
	Cached   int     `json:"cached_tokens"`
}

// readPrime takes the three readings of one next-token distribution.
func readPrime(t *primeTrial, tok provider.TokenLogprob) {
	bare, spaced := math.Inf(-1), math.Inf(-1)
	best := math.Inf(-1)
	var right float64
	for text, lp := range tok.Alternatives {
		if lp > best || lp == best && text < t.Free {
			best, t.Free = lp, text
		}
		l := strings.TrimPrefix(text, " ")
		if len(l) != 1 || l[0] < 'A' || l[0] > 'D' {
			continue
		}
		t.PLetters += math.Exp(lp)
		if l == t.Right {
			right += math.Exp(lp)
		}
		if lp > spaced {
			spaced, t.Spaced = lp, l
		}
		if l == text && lp > bare {
			bare, t.Bare = lp, l
		}
	}
	if t.PLetters > 0 {
		t.PRight = right / t.PLetters
	}
}

func (p *Priming) Run(ctx context.Context, env *Env) error {
	if p.rotations < 1 {
		return errors.New("--rotations must be at least 1")
	}
	raw, ok := env.Provider.(provider.RawCompleter)
	if !ok {
		return errors.New("this provider does not support raw completions")
	}
	var problems []Problem
	for _, x := range (&OneToken{perLevel: p.perLevel}).selected() {
		if p.level == 0 || x.Level == p.level {
			problems = append(problems, x)
		}
	}
	fmt.Fprintf(env.Log, "running the unit tests on every edit of %d problems\n", len(problems))
	right, err := truthTable(ctx, problems)
	if err != nil {
		return err
	}
	cases := (&OneToken{rotations: p.rotations, seed: p.seed}).cases(problems, right)
	rng := rand.New(rand.NewSource(p.seed + 1))
	rng.Shuffle(len(cases), func(a, b int) { cases[a], cases[b] = cases[b], cases[a] })
	for i, c := range cases {
		line := ""
		for _, prompt := range []string{"letter", "reason"} {
			system, user := oneSystem, c.prompt
			if prompt == "reason" {
				system, user = thinkSystem, reasonPrompt(c.prompt)
			}
			text, err := raw.ApplyTemplate(ctx, []provider.Message{{Role: "system", Content: system}, {Role: "user", Content: user}}, true)
			if err != nil {
				return err
			}
			// Conditions with the same prompt run together, to read it once.
			for _, cond := range primeConditions {
				if cond.prompt != prompt {
					continue
				}
				res, err := raw.CompleteRaw(ctx, provider.RawRequest{Prompt: text + cond.prefix, MaxTokens: 1, TopLogprobs: 200})
				if err != nil {
					return fmt.Errorf("%s: %w", c.problem.ID, err)
				}
				if len(res.Tokens) == 0 {
					return errors.New("the engine reports no token probabilities")
				}
				t := primeTrial{Condition: cond.name, Problem: c.problem.ID, Level: c.problem.Level, Rotation: c.rotation,
					Right: letter(c.right), Prompt: res.Usage.PromptTokens, Cached: res.Usage.CachedTokens}
				readPrime(&t, res.Tokens[0])
				if err := env.Record(t); err != nil {
					return err
				}
				if t.Spaced == t.Right {
					line += "+"
				} else {
					line += "-"
				}
			}
		}
		fmt.Fprintf(env.Log, "%3d/%d  %-18s %s\n", i+1, len(cases), c.problem.ID, line)
	}
	return nil
}

func (p *Priming) Report(w io.Writer, run RunFile) error {
	type score struct{ bare, spaced, free, pRight, n float64 }
	total := map[string]*score{}
	byProblem := map[string]map[string]*score{} // condition, problem
	levels := map[string]int{}
	var pLetters = map[string]float64{}
	for _, r := range run.Trials {
		var t primeTrial
		if err := json.Unmarshal(r, &t); err != nil {
			return err
		}
		if total[t.Condition] == nil {
			total[t.Condition], byProblem[t.Condition] = &score{}, map[string]*score{}
		}
		if byProblem[t.Condition][t.Problem] == nil {
			byProblem[t.Condition][t.Problem] = &score{}
		}
		levels[t.Problem] = t.Level
		pLetters[t.Condition] += t.PLetters
		for _, s := range []*score{total[t.Condition], byProblem[t.Condition][t.Problem]} {
			s.n++
			s.pRight += t.PRight
			if t.Bare == t.Right {
				s.bare++
			}
			if t.Spaced == t.Right {
				s.spaced++
			}
			if strings.TrimSpace(t.Free) == t.Right {
				s.free++
			}
		}
	}
	base := byProblem[noPrefix]
	if base == nil {
		return errors.New("no trials without a prefix in this run")
	}
	h := run.Header
	fmt.Fprintf(w, "priming · %s (%s) · %s · %d trials\n\n", h.Model, h.Provider, h.Started.Format("2006-01-02 15:04"), len(run.Trials))

	// Problem by problem against the reference, on the reading that does not
	// depend on how the letter is written.
	type row struct {
		name         string
		better, less int
		p            float64
	}
	var rows []row
	for _, c := range primeConditions[1:] {
		if byProblem[c.name] == nil {
			continue
		}
		x := row{name: c.name}
		for id, s := range byProblem[c.name] {
			if b := base[id]; b != nil {
				switch d := s.spaced/s.n - b.spaced/b.n; {
				case d > 0:
					x.better++
				case d < 0:
					x.less++
				}
			}
		}
		x.p = signTest(x.better, x.less)
		rows = append(rows, x)
	}
	adjusted := map[string]row{}
	ps := make([]float64, len(rows))
	for i, r := range rows {
		ps[i] = r.p
	}
	for i, q := range holm(ps) {
		rows[i].p = q
		adjusted[rows[i].name] = rows[i]
	}

	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "  condition\tbare\tspaced\tfree\tp(right)\tp(a letter)\tproblems better/worse\tp (Holm)")
	for _, c := range primeConditions {
		s := total[c.name]
		if s == nil {
			continue
		}
		versus := "\t"
		if r, ok := adjusted[c.name]; ok {
			versus = fmt.Sprintf("%d/%d\t%.2f", r.better, r.less, r.p)
		}
		fmt.Fprintf(tw, "  %s\t%.0f%%\t%.0f%%\t%.0f%%\t%.2f\t%.2f\t%s\n", c.name, 100*s.bare/s.n, 100*s.spaced/s.n, 100*s.free/s.n, s.pRight/s.n, pLetters[c.name]/s.n, versus)
	}
	tw.Flush()
	fmt.Fprintln(w, "\n  bare: best of A-D; spaced: also with a leading space; free: best of all tokens. Chance is 25%.")
	fmt.Fprintln(w, "  better/worse: problems, on the spaced reading, against no prefix")

	var hard []string
	for id, s := range base {
		if s.spaced < s.n {
			hard = append(hard, id)
		}
	}
	if len(hard) == 0 {
		return nil
	}
	sort.Slice(hard, func(i, j int) bool {
		if levels[hard[i]] != levels[hard[j]] {
			return levels[hard[i]] < levels[hard[j]]
		}
		return hard[i] < hard[j]
	})
	fmt.Fprintln(w, "\nProblems not always right without a prefix (right answers, spaced reading)")
	tw = tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprint(tw, "  condition")
	for _, id := range hard {
		fmt.Fprintf(tw, "\t%s", id)
	}
	fmt.Fprintln(tw)
	for _, c := range primeConditions {
		if byProblem[c.name] == nil {
			continue
		}
		fmt.Fprintf(tw, "  %s", c.name)
		for _, id := range hard {
			if s := byProblem[c.name][id]; s != nil {
				fmt.Fprintf(tw, "\t%.0f/%.0f", s.spaced, s.n)
			} else {
				fmt.Fprint(tw, "\t")
			}
		}
		fmt.Fprintln(tw)
	}
	return tw.Flush()
}

// holm corrects p values for being many, keeping their order.
func holm(ps []float64) []float64 {
	idx := make([]int, len(ps))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool { return ps[idx[a]] < ps[idx[b]] })
	out := make([]float64, len(ps))
	running := 0.0
	for rank, i := range idx {
		running = max(running, min(1, ps[i]*float64(len(ps)-rank)))
		out[i] = running
	}
	return out
}
