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
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/francescobianco/opencola/lanes"
	"github.com/francescobianco/opencola/provider"
)

// OneToken asks whether cognitive difficulty costs compute: every problem is
// a program repaired by one character, chosen with one generated token from a
// prompt of the same length, while the reasoning needed grows.
type OneToken struct {
	perLevel, rotations, tokens, think int
	seed                               int64
}

func (*OneToken) Name() string { return "one-token" }

func (*OneToken) Summary() string {
	return "is a hard bug more expensive than a typo, when both are fixed by one token?"
}

func (*OneToken) About() string {
	return `one-token: cognitive difficulty against the cost of inference

Question    Can problems that need real reasoning be solved by a single
            decision of the model, at the cost of a trivial one?

Hypotheses  H1 (cost). With prompts of equal length and one generated token,
            time does not depend on difficulty. The architecture implies it;
            the run checks it, and checks the measurement.
            H2 (accuracy). Difficulty shows up as wrong answers instead.
            The open question is how fast accuracy falls.

Method      Python programs with one wrong character, in 4 levels: syntax,
            local logic, algorithm, concurrency. The model sees the program
            and 4 one-character edits, and answers with a letter: one token,
            forced by a grammar, thinking off. OpenCola applies the edit and
            the unit tests decide. Every problem has at least two edits on the
            line of the bug. The right letter rotates over A-D, prompts are
            padded to the same number of tokens, the engine's prompt cache is
            off, and the order of trials is random.

            --think N adds a second arm: the same problems with up to N
            tokens of written reasoning before the answer.

Reading it  Chance is 25%. The first token comes out of the prompt's own
            forward pass, so the cost of a one-token decision is prefill.

Limits      The model picks a repair, it does not find one unaided. Levels
            are graded by hand, and classic algorithms may be remembered
            rather than understood. Padding hides that hard problems are
            naturally longer. 6 problems per level give wide intervals.

Needs       python3 (it runs the tests), and an engine with a /tokenize
            endpoint and grammars (llama.cpp) for equal prompts.`
}

func (o *OneToken) Flags(fs *flag.FlagSet) {
	fs.IntVar(&o.perLevel, "problems", 0, "problems per level (0: all)")
	fs.IntVar(&o.rotations, "rotations", 4, "times each problem is asked, moving the right letter (4 cancels letter bias)")
	fs.IntVar(&o.tokens, "tokens", 0, "user prompt length in tokens (0: the longest problem)")
	fs.IntVar(&o.think, "think", 0, "also ask with up to this many tokens of written reasoning")
	fs.Int64Var(&o.seed, "seed", 1, "order of options and trials")
}

// oneTokenTrial is one recorded model call.
type oneTokenTrial struct {
	Arm          string  `json:"arm"` // one, think
	Problem      string  `json:"problem"`
	Level        int     `json:"level"`
	Rotation     int     `json:"rotation"`
	Right        string  `json:"right"`
	Answer       string  `json:"answer"` // "" when the reply had no valid letter
	OK           bool    `json:"ok"`
	PRight       float64 `json:"p_right,omitempty"` // probability given to the right letter
	PromptTokens int     `json:"prompt_tokens"`
	CachedTokens int     `json:"cached_tokens"`
	Generated    int     `json:"generated_tokens"`
	PrefillS     float64 `json:"prefill_s,omitempty"` // as reported by the engine
	WallS        float64 `json:"wall_s"`
	Text         string  `json:"text,omitempty"` // think arm: the reply
}

// cost is the time of the decision: the engine's own figure when there is one.
func (t oneTokenTrial) cost() float64 {
	if t.Arm == "one" && t.PrefillS > 0 {
		return t.PrefillS
	}
	return t.WallS
}

const (
	oneSystem   = "You repair Python programs. The program below has one wrong character. Exactly one of the proposed edits makes it correct. Reply with its letter only."
	thinkSystem = "You repair Python programs. The program below has one wrong character. Exactly one of the proposed edits makes it correct. Reason briefly, then end with a line of the form ANSWER: X, where X is the letter."
)

func (e Edit) apply(code string) string { return strings.Replace(code, e.Old, e.New, 1) }

// describe shows an edit as the line it changes, before and after.
func (e Edit) describe(code string) string {
	n := strings.Count(code[:strings.Index(code, e.Old)], "\n")
	before := strings.TrimSpace(strings.Split(code, "\n")[n])
	after := strings.TrimSpace(strings.Split(e.apply(code), "\n")[n])
	return fmt.Sprintf("line %d: `%s` becomes `%s`", n+1, before, after)
}

// prompt asks the problem with its edits in the given order.
func (p Problem) prompt(order []int) string {
	var code strings.Builder
	for i, l := range strings.Split(strings.TrimRight(p.Code, "\n"), "\n") {
		fmt.Fprintf(&code, "%2d  %s\n", i+1, l)
	}
	labels := make([]string, len(order))
	for i, k := range order {
		labels[i] = p.Edits[k].describe(p.Code)
	}
	return lanes.ChoicePrompt("Purpose: "+p.Task+"\n\n"+code.String(), "Which edit repairs the program?", labels)
}

// passes tells whether the program passes its tests.
func (p Problem) passes(ctx context.Context, python, code string) (bool, error) {
	ok, _, err := p.check(ctx, python, code)
	return ok, err
}

var testFrame = regexp.MustCompile(`File "<stdin>", line (\d+)`)

// check runs the program and its tests in Python. When they fail it returns
// the error, with the line of the tests that raised it.
func (p Problem) check(ctx context.Context, python, code string) (bool, string, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	// A wrong edit may loop forever, even inside one step: a CPU limit is the
	// answer "no", not an error.
	script := "import resource\nresource.setrlimit(resource.RLIMIT_CPU, (4, 4))\n"
	if runtime.GOOS == "windows" {
		script = "import threading, os\n_t = threading.Timer(4, lambda: os._exit(1))\n_t.daemon = True\n_t.start()\n"
	}
	// The program is compiled on its own, so that a syntax error is its own.
	script += fmt.Sprintf("exec(compile(%s, 'program', 'exec'))\n%s\nprint('PASS')\n", pyString(code), p.Test)
	cmd := exec.CommandContext(ctx, python, "-I", "-W", "ignore", "-")
	cmd.Stdin = strings.NewReader(script)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		return false, "", err
	}
	if err == nil && strings.HasSuffix(strings.TrimSpace(string(out)), "PASS") {
		return true, "", nil
	}
	trace := strings.TrimSpace(stderr.String())
	if trace == "" {
		return false, "the program does not finish", nil
	}
	failure := trace[strings.LastIndex(trace, "\n")+1:]
	if m := testFrame.FindAllStringSubmatch(trace, -1); m != nil && !strings.Contains(failure, "SyntaxError") {
		n, _ := strconv.Atoi(m[len(m)-1][1])
		if lines := strings.Split(script, "\n"); n > 0 && n <= len(lines) {
			failure += " at: " + strings.TrimSpace(lines[n-1])
		}
	}
	return false, failure, nil
}

// pyString is s as a Python literal (JSON strings are valid Python).
func pyString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// rightEdit runs every candidate and returns the only one that passes.
func (p Problem) rightEdit(ctx context.Context, python string) (int, error) {
	if ok, err := p.passes(ctx, python, p.Code); err != nil {
		return -1, err
	} else if ok {
		return -1, fmt.Errorf("%s: the unrepaired program passes its tests", p.ID)
	}
	right := -1
	for i, e := range p.Edits {
		ok, err := p.passes(ctx, python, e.apply(p.Code))
		if err != nil {
			return -1, err
		}
		if ok && right >= 0 {
			return -1, fmt.Errorf("%s: edits %d and %d both pass", p.ID, right, i)
		}
		if ok {
			right = i
		}
	}
	if right < 0 {
		return -1, fmt.Errorf("%s: no edit passes", p.ID)
	}
	return right, nil
}

// truthTable finds the right edit of every problem by running the tests.
func truthTable(ctx context.Context, problems []Problem) ([]int, error) {
	python, err := exec.LookPath("python3")
	if err != nil {
		return nil, errors.New("python3 is needed to run the unit tests")
	}
	right := make([]int, len(problems))
	errs := make([]error, len(problems))
	sem := make(chan struct{}, max(1, runtime.NumCPU()/2))
	var wg sync.WaitGroup
	for i, p := range problems {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			right[i], errs[i] = p.rightEdit(ctx, python)
		}()
	}
	wg.Wait()
	return right, errors.Join(errs...)
}

const padHead = "Ignore this line of filler:"

var padWords = strings.Fields("one two three four five six seven eight nine ten")

// pad brings a prompt to exactly target tokens with a line of filler in front.
func pad(ctx context.Context, eng provider.Engine, prompt string, target int) (string, error) {
	build := func(n int) string {
		var b strings.Builder
		b.WriteString(padHead)
		for i := range n {
			b.WriteString(" " + padWords[i%len(padWords)])
		}
		return b.String() + "\n\n" + prompt
	}
	n := 0
	for range 12 {
		text := build(n)
		got, err := eng.Tokenize(ctx, text)
		if err != nil {
			return "", err
		}
		if got == target {
			return text, nil
		}
		if n += target - got; n < 0 {
			return "", fmt.Errorf("a problem is longer than %d tokens: raise --tokens", target)
		}
	}
	return "", fmt.Errorf("could not pad a prompt to exactly %d tokens", target)
}

type oneTokenCase struct {
	problem  Problem
	rotation int
	right    int // position of the right edit among the options
	prompt   string
	arm      string
}

// cases lays out the trials. The right edit moves by one letter at every
// rotation; the wrong ones are shuffled.
func (o *OneToken) cases(problems []Problem, right []int) []oneTokenCase {
	rng := rand.New(rand.NewSource(o.seed))
	var out []oneTokenCase
	for i, p := range problems {
		for r := range o.rotations {
			var order []int
			for k := range p.Edits {
				if k != right[i] {
					order = append(order, k)
				}
			}
			rng.Shuffle(len(order), func(a, b int) { order[a], order[b] = order[b], order[a] })
			at := (i + r) % len(p.Edits)
			order = append(order[:at], append([]int{right[i]}, order[at:]...)...)
			out = append(out, oneTokenCase{problem: p, rotation: r, right: at, prompt: p.prompt(order), arm: "one"})
		}
	}
	return out
}

func (o *OneToken) selected() []Problem {
	var out []Problem
	n := map[int]int{}
	for _, p := range oneTokenProblems {
		if n[p.Level]++; o.perLevel <= 0 || n[p.Level] <= o.perLevel {
			out = append(out, p)
		}
	}
	return out
}

func (o *OneToken) Run(ctx context.Context, env *Env) error {
	if o.rotations < 1 {
		return errors.New("--rotations must be at least 1")
	}
	comp, ok := env.Provider.(provider.Completer)
	if !ok {
		return errors.New("this provider does not support single completions")
	}
	problems := o.selected()
	fmt.Fprintf(env.Log, "running the unit tests on every edit of %d problems\n", len(problems))
	right, err := truthTable(ctx, problems)
	if err != nil {
		return err
	}
	cases := o.cases(problems, right)
	if err := o.equalize(ctx, env, cases); err != nil {
		return err
	}
	if o.think > 0 {
		for _, c := range cases[:len(cases):len(cases)] {
			c.arm = "think"
			cases = append(cases, c)
		}
	}
	// Random order: a machine that slows down must not slow one level.
	rand.New(rand.NewSource(o.seed+1)).Shuffle(len(cases), func(a, b int) { cases[a], cases[b] = cases[b], cases[a] })

	// The first call pays for loading; it is not recorded.
	if _, err := o.ask(ctx, comp, cases[0]); err != nil {
		return err
	}
	for i, c := range cases {
		t, err := o.ask(ctx, comp, c)
		if err != nil {
			return fmt.Errorf("%s: %w", c.problem.ID, err)
		}
		if err := env.Record(t); err != nil {
			return err
		}
		mark := "wrong"
		if t.OK {
			mark = "right"
		}
		fmt.Fprintf(env.Log, "%3d/%d  %-5s  %-18s  %s  %.2fs\n", i+1, len(cases), c.arm, c.problem.ID, mark, t.cost())
	}
	return nil
}

// equalize pads all prompts to the same number of tokens.
func (o *OneToken) equalize(ctx context.Context, env *Env, cases []oneTokenCase) error {
	eng, ok := env.Provider.(provider.Engine)
	if ok {
		_, err := eng.Tokenize(ctx, "x")
		ok = err == nil
	}
	if !ok {
		fmt.Fprintln(env.Log, "warning: no tokenizer on this engine, prompts keep their own lengths: read accuracy, not cost")
		return nil
	}
	target := o.tokens
	if target <= 0 {
		for _, c := range cases {
			n, err := eng.Tokenize(ctx, padHead+"\n\n"+c.prompt)
			if err != nil {
				return err
			}
			target = max(target, n)
		}
		target += 8 // room for tokens that merge at the end of the filler
	}
	for i := range cases {
		text, err := pad(ctx, eng, cases[i].prompt, target)
		if err != nil {
			return err
		}
		cases[i].prompt = text
	}
	fmt.Fprintf(env.Log, "every prompt padded to %d tokens\n", target)
	return nil
}

var answerLine = regexp.MustCompile(`(?i)ANSWER\W*([A-D])\b`)

func (o *OneToken) ask(ctx context.Context, comp provider.Completer, c oneTokenCase) (oneTokenTrial, error) {
	n := len(c.problem.Edits)
	zero := 0.0
	req := provider.CompletionRequest{
		Messages:        []provider.Message{{Role: "system", Content: oneSystem}, {Role: "user", Content: c.prompt}},
		MaxTokens:       1,
		Temperature:     &zero,
		Grammar:         lanes.ChoiceGrammar(n),
		TopLogprobs:     20,
		DisableThinking: true,
		NoCache:         true,
	}
	if c.arm == "think" {
		req.Messages[0].Content = thinkSystem
		// The choice prompt ends by asking for the letter alone.
		req.Messages[1].Content = reasonPrompt(c.prompt)
		req.MaxTokens, req.Grammar, req.TopLogprobs = o.think, "", 0
	}
	res, err := comp.Complete(ctx, req)
	if err != nil {
		return oneTokenTrial{}, err
	}
	u := res.Usage
	t := oneTokenTrial{Arm: c.arm, Problem: c.problem.ID, Level: c.problem.Level, Rotation: c.rotation,
		Right: letter(c.right), PromptTokens: u.PromptTokens, CachedTokens: u.CachedTokens,
		Generated: u.CompletionTokens, WallS: res.Duration}
	if u.PromptPerSecond > 0 {
		t.PrefillS = float64(u.PromptTokens-u.CachedTokens) / u.PromptPerSecond
	}
	idx := -1
	if c.arm == "one" {
		var probs []float64
		idx, probs = lanes.ReadChoice(res, n)
		if probs != nil {
			t.PRight = probs[c.right]
		}
	} else {
		t.Text = res.Text
		if m := answerLine.FindAllStringSubmatch(res.Text, -1); m != nil {
			idx = int(strings.ToUpper(m[len(m)-1][1])[0] - 'A')
		}
	}
	if idx >= 0 {
		t.Answer = letter(idx)
	}
	t.OK = idx == c.right
	return t, nil
}

// reasonPrompt replaces the end of a choice prompt, which asks for the letter
// alone.
func reasonPrompt(prompt string) string {
	return strings.TrimSuffix(prompt, "Answer with one letter.") + "Reason briefly, then write ANSWER: and the letter."
}

func letter(i int) string { return string(rune('A' + i)) }

// ---- report ----------------------------------------------------------------

// equivalence is the margin within which two costs are called the same.
const equivalence = 0.05

// minProblems is how many problems a level needs before costs are compared:
// with fewer the bootstrap interval is far too narrow.
const minProblems = 4

// levelStats sums up one arm of one level; slices have one value per problem.
type levelStats struct {
	acc, cost, pRight []float64
	solved            int // right at every rotation
	trials            int
	noAnswer          int
	generated         float64
}

func summarize(trials []oneTokenTrial, arm string, level int) levelStats {
	by := map[string][]oneTokenTrial{}
	var ids []string
	for _, t := range trials {
		if t.Arm == arm && t.Level == level {
			if by[t.Problem] == nil {
				ids = append(ids, t.Problem)
			}
			by[t.Problem] = append(by[t.Problem], t)
		}
	}
	sort.Strings(ids)
	var s levelStats
	var gen []float64
	for _, id := range ids {
		var ok, p float64
		var cost []float64
		for _, t := range by[id] {
			s.trials++
			if t.OK {
				ok++
			}
			if t.Answer == "" {
				s.noAnswer++
			}
			p += t.PRight
			cost = append(cost, t.cost())
			gen = append(gen, float64(t.Generated))
		}
		n := float64(len(by[id]))
		if ok == n {
			s.solved++
		}
		s.acc = append(s.acc, ok/n)
		s.pRight = append(s.pRight, p/n)
		s.cost = append(s.cost, median(cost))
	}
	s.generated = mean(gen)
	return s
}

func (o *OneToken) Report(w io.Writer, run RunFile) error {
	var trials []oneTokenTrial
	arms := map[string]bool{}
	minTok, maxTok, cached := math.MaxInt, 0, 0
	engineTimes := true
	for _, raw := range run.Trials {
		var t oneTokenTrial
		if err := json.Unmarshal(raw, &t); err != nil {
			return err
		}
		trials = append(trials, t)
		arms[t.Arm] = true
		if t.Arm == "one" {
			minTok, maxTok = min(minTok, t.PromptTokens), max(maxTok, t.PromptTokens)
			cached += t.CachedTokens
			engineTimes = engineTimes && t.PrefillS > 0
		}
	}
	if !arms["one"] {
		return errors.New("no one-token trials in this run")
	}
	h := run.Header
	fmt.Fprintf(w, "one-token · %s (%s) · %s · %d trials\n", h.Model, h.Provider, h.Started.Format("2006-01-02 15:04"), len(trials))
	equal := minTok == maxTok
	if equal {
		fmt.Fprintf(w, "prompts: %d tokens each", minTok)
	} else {
		fmt.Fprintf(w, "prompts: %d to %d tokens, NOT equal", minTok, maxTok)
	}
	if cached > 0 {
		fmt.Fprintf(w, "; %d tokens came from the cache", cached)
	}
	fmt.Fprintln(w)

	stats := map[string]map[int]levelStats{}
	for arm := range arms {
		stats[arm] = map[int]levelStats{}
		for l := range levelNames {
			if s := summarize(trials, arm, l); s.trials > 0 {
				stats[arm][l] = s
			}
		}
	}
	var levels []int
	for l := range stats["one"] {
		levels = append(levels, l)
	}
	sort.Ints(levels)

	for _, arm := range []string{"one", "think"} {
		if !arms[arm] {
			continue
		}
		title := "One token"
		if arm == "think" {
			title = "With written reasoning"
		}
		fmt.Fprintf(w, "\n%s\n", title)
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		last := "p(right)"
		if arm == "think" {
			last = "no answer"
		}
		fmt.Fprintf(tw, "  level\taccuracy\t95%% interval\tsolved\ttokens\ttime\t%s\n", last)
		for _, l := range levels {
			s, ok := stats[arm][l]
			if !ok {
				continue
			}
			n := float64(len(s.acc))
			lo, hi := wilson(mean(s.acc)*n, n)
			extra := fmt.Sprintf("%.2f", mean(s.pRight))
			if arm == "think" {
				extra = fmt.Sprintf("%d of %d", s.noAnswer, s.trials)
			}
			fmt.Fprintf(tw, "  %d %s\t%.0f%%\t%.0f-%.0f%%\t%d/%d\t%.0f\t%.2fs\t%s\n", l, levelNames[l], 100*mean(s.acc), 100*lo, 100*hi, s.solved, len(s.acc), s.generated, mean(s.cost), extra)
		}
		tw.Flush()
	}
	fmt.Fprintln(w, "\n  chance is 25%; solved: right at every position of the answer; intervals count problems, not trials")

	if len(levels) > 1 {
		what := "engine prefill time"
		if !engineTimes {
			what = "wall-clock time"
		}
		fmt.Fprintf(w, "\nH1, cost: one-token %s against level %d\n", what, levels[0])
		for _, l := range levels[1:] {
			r, lo, hi := ratioCI(stats["one"][levels[0]].cost, stats["one"][l].cost, 1)
			verdict := "not settled: the interval is wider than the ±5% margin"
			switch {
			case !equal:
				verdict = "not comparable: prompts differ in length"
			case min(len(stats["one"][levels[0]].cost), len(stats["one"][l].cost)) < minProblems:
				verdict = fmt.Sprintf("not settled: fewer than %d problems per level", minProblems)
			case lo > 1-equivalence && hi < 1+equivalence:
				verdict = "same cost, within ±5%"
			case lo > 1+equivalence || hi < 1-equivalence:
				verdict = "different cost"
			}
			fmt.Fprintf(w, "  level %d: x%.3f (%.3f-%.3f)  %s\n", l, r, lo, hi, verdict)
		}
	}

	fmt.Fprintln(w, "\nH2, accuracy")
	for _, l := range levels {
		s := stats["one"][l]
		n := float64(len(s.acc))
		lo, _ := wilson(mean(s.acc)*n, n)
		verdict := "not distinguishable from chance with this many problems"
		if lo > 0.25 {
			verdict = "above chance: one token carries a real decision"
		}
		if t, ok := stats["think"][l]; ok {
			verdict += fmt.Sprintf("; reasoning changes accuracy by %+.0f points for x%.1f the time", 100*(mean(t.acc)-mean(s.acc)), mean(t.cost)/meanWall(trials, l))
		}
		fmt.Fprintf(w, "  level %d: %s\n", l, verdict)
	}
	return nil
}

// meanWall is the wall-clock time of a level's one-token trials, to compare
// with the wall-clock time of the reasoning arm.
func meanWall(trials []oneTokenTrial, level int) float64 {
	var xs []float64
	for _, t := range trials {
		if t.Arm == "one" && t.Level == level {
			xs = append(xs, t.WallS)
		}
	}
	return mean(xs)
}
