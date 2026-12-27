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
	"os/exec"
	"runtime"
	"slices"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/francescobianco/opencola/autoprompt"
	"github.com/francescobianco/opencola/provider"
)

// AutoPrompt compares the AutoPrompt loop with the same loop without its
// strategies, and with writing the program again.
type AutoPrompt struct {
	perLevel, level, turns int
	arms, only             string
	seed                   int64
}

func (*AutoPrompt) Name() string { return "autoprompt" }

func (*AutoPrompt) Summary() string {
	return "do a few tokens of self-chosen strategy help a loop of tiny actions repair a program?"
}

func (*AutoPrompt) About() string {
	return `autoprompt: self-chosen strategies in a loop of micro-inferences

Question    Does it help a model to name, before each small action, how to
            look at the problem and how to write the solution?

Method      The programs of the one-token experiment, with no edits proposed:
            the model must find the defect and write the repair. The tests run
            after every action; a failed edit is undone and its failure shown.
            Up to --turns actions per problem, in four arms:

            auto     the model names a strategy and a form of edit, the harness
                     expands them, the model writes the edit
            random   the strategy is drawn at random: does the choice matter?
            direct   the same compact edits, no strategy: does naming one help?
            rewrite  the whole corrected program at every turn: the usual way

            and, when asked for with --arms:
            adaptive   direct first; a strategy only after a failure
            engine     adaptive, and some names run an analysis: race shows a
                       schedule that breaks the program; boundary, invariant
                       and verify show a counterexample with its values
            informed   direct, with the output of those analyses from the start
            enumerate  no model: one-character mutations in random order until
                       the tests pass

Reading it  auto against direct is the value of AutoPrompt; auto against random
            the value of choosing; direct against rewrite the value of compact
            actions alone; informed against direct the value of the analyses. Arms are compared problem by problem.

Limits      One run per problem at temperature 0; small programs with a single
            defect, which favour compact edits. In auto and random the strategies
            are only words in the context. enumerate knows that the defect is
            one character; the model is only told that it is small.

Needs       python3, and an engine with grammars (llama.cpp).`
}

func (a *AutoPrompt) Flags(fs *flag.FlagSet) {
	fs.IntVar(&a.perLevel, "problems", 0, "problems per level (0: all)")
	fs.IntVar(&a.level, "level", 0, "only this level (0: all)")
	fs.IntVar(&a.turns, "turns", 4, "actions allowed per problem")
	fs.StringVar(&a.arms, "arms", "auto,random,direct,rewrite", "arms to run")
	fs.StringVar(&a.only, "only", "", "only problems whose name contains this")
	fs.Int64Var(&a.seed, "seed", 1, "order of trials and random strategies")
}

type autoTrial struct {
	Arm     string `json:"arm"`
	Problem string `json:"problem"`
	Level   int    `json:"level"`
	autoprompt.Result
}

var autoArms = []string{"auto", "random", "direct", "rewrite", "adaptive", "engine", "informed", "enumerate"}

func (a *AutoPrompt) Run(ctx context.Context, env *Env) error {
	comp, ok := env.Provider.(provider.Completer)
	if !ok {
		return errors.New("this provider does not support single completions")
	}
	python, err := exec.LookPath("python3")
	if err != nil {
		return errors.New("python3 is needed to run the unit tests")
	}
	type job struct {
		arm string
		p   Problem
	}
	var jobs []job
	for _, arm := range strings.Split(a.arms, ",") {
		if arm = strings.TrimSpace(arm); !slices.Contains(autoArms, arm) {
			return fmt.Errorf("unknown arm %q (%s)", arm, strings.Join(autoArms, ", "))
		}
		for _, p := range (&OneToken{perLevel: a.perLevel}).selected() {
			if (a.level == 0 || p.Level == a.level) && strings.Contains(p.ID, a.only) {
				jobs = append(jobs, job{arm, p})
			}
		}
	}
	rng := rand.New(rand.NewSource(a.seed))
	rng.Shuffle(len(jobs), func(i, j int) { jobs[i], jobs[j] = jobs[j], jobs[i] })
	for i, j := range jobs {
		loop := &autoprompt.Loop{Model: comp, Mode: autoprompt.Mode(j.arm), MaxTurns: a.turns, Rand: rng}
		p := autoprompt.Problem{Purpose: j.p.Task, Code: j.p.Code,
			Check: func(ctx context.Context, code string) (bool, string, error) { return j.p.check(ctx, python, code) }}
		if j.arm == "engine" || j.arm == "informed" {
			p.Analyses = j.p.analyses(python)
		}
		if j.arm == "engine" {
			loop.Mode = autoprompt.Adaptive
		}
		var res autoprompt.Result
		var err error
		if j.arm == "enumerate" {
			res, err = enumerate(ctx, charMutations(j.p.Code), a.seed, max(1, runtime.NumCPU()/3), func(ctx context.Context, code string) (bool, error) { return j.p.passes(ctx, python, code) })
		} else {
			res, err = loop.Run(ctx, p)
		}
		if err != nil {
			return fmt.Errorf("%s, %s: %w", j.arm, j.p.ID, err)
		}
		if err := env.Record(autoTrial{Arm: j.arm, Problem: j.p.ID, Level: j.p.Level, Result: res}); err != nil {
			return err
		}
		mark := "not solved"
		if res.Solved {
			mark = "solved"
		}
		fmt.Fprintf(env.Log, "%3d/%d  %-7s  %-18s  %-10s  %d turns  %4d tokens  %.1fs\n", i+1, len(jobs), j.arm, j.p.ID, mark, len(res.Turns), res.Cost.Generated, res.Cost.ModelS)
	}
	return nil
}

func (a *AutoPrompt) Report(w io.Writer, run RunFile) error {
	by := map[string]map[string]autoTrial{} // arm, problem
	levels := map[int]bool{}
	for _, raw := range run.Trials {
		var t autoTrial
		if err := json.Unmarshal(raw, &t); err != nil {
			return err
		}
		if by[t.Arm] == nil {
			by[t.Arm] = map[string]autoTrial{}
		}
		by[t.Arm][t.Problem] = t
		levels[t.Level] = true
	}
	if len(by) == 0 {
		return errors.New("no trials in this run")
	}
	h := run.Header
	fmt.Fprintf(w, "autoprompt · %s (%s) · %s · %d trials\n\n", h.Model, h.Provider, h.Started.Format("2006-01-02 15:04"), len(run.Trials))

	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprint(tw, "  arm\tsolved")
	for l := 1; l <= len(levelNames); l++ {
		if levels[l] {
			fmt.Fprintf(tw, "\t%s", levelNames[l])
		}
	}
	fmt.Fprintln(tw, "\t1st turn\ttokens/solved\tmodel s/solved\ttests/solved\tcached")
	for _, arm := range autoArms {
		ts := by[arm]
		if len(ts) == 0 {
			continue
		}
		var c autoprompt.Cost
		solved, first := 0, 0
		perLevel := map[int][2]int{}
		for _, t := range ts {
			c.Prompt += t.Cost.Prompt
			c.Cached += t.Cost.Cached
			c.Generated += t.Cost.Generated
			c.ModelS += t.Cost.ModelS
			c.Tests += t.Cost.Tests
			n := perLevel[t.Level]
			n[1]++
			if t.Solved {
				solved++
				n[0]++
				if len(t.Turns) == 1 {
					first++
				}
			}
			perLevel[t.Level] = n
		}
		fmt.Fprintf(tw, "  %s\t%d/%d", arm, solved, len(ts))
		for l := 1; l <= len(levelNames); l++ {
			if levels[l] {
				fmt.Fprintf(tw, "\t%d/%d", perLevel[l][0], perLevel[l][1])
			}
		}
		per := func(x float64, format string) string {
			if solved == 0 {
				return "-"
			}
			return fmt.Sprintf(format, x/float64(solved))
		}
		fmt.Fprintf(tw, "\t%d\t%s\t%s\t%s\t%.0f%%\n", first, per(float64(c.Generated), "%.0f"), per(c.ModelS, "%.1f"), per(float64(c.Tests), "%.1f"), 100*float64(c.Cached)/float64(max(1, c.Prompt)))
	}
	tw.Flush()
	fmt.Fprintln(w, "\n  tokens and seconds count the failures too: the whole cost, divided by the problems solved")

	fmt.Fprintln(w, "\nProblem by problem")
	for _, pair := range [][3]string{
		{"auto", "direct", "naming a strategy"},
		{"auto", "random", "choosing it"},
		{"direct", "rewrite", "compact actions"},
		{"auto", "rewrite", "AutoPrompt against the usual way"},
		{"adaptive", "direct", "a strategy after a failure"},
		{"engine", "adaptive", "strategies that run an analysis"},
		{"engine", "direct", "both"},
		{"informed", "direct", "the analyses, without choosing"},
		{"direct", "enumerate", "the model against blind search"},
	} {
		var wins, losses, both int
		for id, x := range by[pair[0]] {
			y, ok := by[pair[1]][id]
			if !ok {
				continue
			}
			both++
			if x.Solved && !y.Solved {
				wins++
			}
			if y.Solved && !x.Solved {
				losses++
			}
		}
		if both > 0 {
			fmt.Fprintf(w, "  %s vs %s (%s): solves %d the other does not, misses %d it does; sign test p = %.2f\n", pair[0], pair[1], pair[2], wins, losses, signTest(wins, losses))
		}
	}

	for _, arm := range []string{"auto", "adaptive", "engine"} {
		ts := by[arm]
		if len(ts) == 0 {
			continue
		}
		used, won := map[string]int{}, map[string]int{}
		for _, t := range ts {
			for _, turn := range t.Turns {
				if turn.Strategy == "" {
					continue
				}
				for _, k := range []string{turn.Strategy, "form " + turn.Form} {
					used[k]++
					if turn.Outcome == "solved" {
						won[k]++
					}
				}
			}
		}
		var names []string
		for k := range used {
			names = append(names, k)
		}
		sort.Slice(names, func(i, j int) bool {
			if used[names[i]] != used[names[j]] {
				return used[names[i]] > used[names[j]]
			}
			return names[i] < names[j]
		})
		fmt.Fprintf(w, "\nWhat the model chose in %s (turns that solved / turns)\n", arm)
		for _, k := range names {
			fmt.Fprintf(w, "  %-16s %d/%d\n", k, won[k], used[k])
		}
	}
	return nil
}

// signTest is the two-sided probability of a split at least this uneven when
// the two arms are equally good.
func signTest(a, b int) float64 {
	n, k := a+b, min(a, b)
	p, c := 0.0, 1.0
	for i := 0; i <= k; i++ {
		p += c
		c = c * float64(n-i) / float64(i+1)
	}
	return min(1, 2*p/math.Pow(2, float64(n)))
}
