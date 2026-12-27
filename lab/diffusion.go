package lab

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/francescobianco/opencola/provider"
)

// Diffusion compares two ways to build a small application: writing it from
// the first line to the last, and starting from a rough version, made by an
// engine from a compact specification, that converges piece by piece.
type Diffusion struct {
	task, arms string
	turns      int
}

func (*Diffusion) Name() string { return "diffusion" }

func (*Diffusion) Summary() string {
	return "does an app converge sooner from a rough skeleton than when written in one go?"
}

func (*Diffusion) About() string {
	return `diffusion: progressive code diffusion, simulated by the harness

Question    Is it cheaper to write an application from start to end, or to
            materialize a rough version of all of it at once and correct it
            where it is wrong?

Method      Three small Python applications, each with requirements and 6
            acceptance tests. The error E is the share of tests that fail.

            diffusion  the model writes a specification of a few lines
                       (entities, fields, names of functions); an engine
                       turns it into a module that already stores and finds
                       data, with every other function still empty. Each
                       function is a node: the model writes them one at a
                       time, then rewrites those that failing tests point
                       at. A change that increases E is undone, any other is
                       kept, also when the application does not work yet.
            whole      the model writes the whole module, and writes it again
                       after a failure.

            Both see the same requirements and the same failing test.

Reading it  The curve of E against time and generated tokens.

Limits      The engine knows how to write exactly the storage these tasks
            ask for: the gain on it measures a template that fits, not one
            in general. Three tasks; one run each at temperature 0. The
            specification has no user interface, database or deploy.

Needs       python3, bwrap (the model's programs run in a sandbox), and an
            engine with grammars (llama.cpp).`
}

func (d *Diffusion) Flags(fs *flag.FlagSet) {
	fs.StringVar(&d.task, "task", "", "only this task (tournament, library, expenses)")
	fs.StringVar(&d.arms, "arms", "diffusion,whole", "arms to run")
	fs.IntVar(&d.turns, "turns", 4, "corrections allowed after the first version")
}

// diffPoint is the state of an application after a model call.
type diffPoint struct {
	Step      string  `json:"step"`
	E         float64 `json:"e"`
	Generated int     `json:"generated_tokens"` // so far
	ModelS    float64 `json:"model_s"`          // so far
	Kept      bool    `json:"kept"`
	Reply     string  `json:"reply"`
}

type diffTrial struct {
	Arm    string      `json:"arm"`
	Task   string      `json:"task"`
	Curve  []diffPoint `json:"curve"`
	E      float64     `json:"e"`
	Prompt int         `json:"prompt_tokens"`
	Cached int         `json:"cached_tokens"`
	Code   string      `json:"code"`
}

// ---- the engine: from a specification to a module ------------------------------

type appSpec struct {
	entities []appEntity
	logic    []appNode
}

type appEntity struct {
	name   string
	fields []string
}

// appNode is a function the model has to write.
type appNode struct{ name, args, body string }

// The last line lets the model say it is done: without it, it goes on
// inventing functions.
const specGrammar = `root ::= entity+ logic+ "end"
entity ::= "entity " name (" " name ":" type)+ "\n"
logic ::= "logic " name "(" (name (", " name)*)? ")\n"
name ::= [a-z] [a-z_]*
type ::= "int" | "text" | "real" | "bool"`

var (
	entityLine = regexp.MustCompile(`^entity ([a-z_]+)((?: [a-z_]+:[a-z]+)+)$`)
	logicLine  = regexp.MustCompile(`^logic ([a-z_]+)\(([a-z_, ]*)\)$`)
)

// parseSpec reads a specification. Functions the requirements do not name are
// left out: nobody asked for them, and each would cost a call.
func parseSpec(text, requirements string) appSpec {
	var s appSpec
	seen := map[string]bool{}
	for _, l := range strings.Split(text, "\n") {
		l = strings.TrimSpace(l)
		if m := entityLine.FindStringSubmatch(l); m != nil && !seen[m[1]] {
			seen[m[1]] = true
			e := appEntity{name: m[1]}
			for _, f := range strings.Fields(m[2]) {
				name, _, _ := strings.Cut(f, ":")
				if name != "id" && !slices.Contains(e.fields, name) { // every entity has an id already
					e.fields = append(e.fields, name)
				}
			}
			s.entities = append(s.entities, e)
		}
		if m := logicLine.FindStringSubmatch(l); m != nil && !seen[m[1]+"()"] && strings.Contains(requirements, m[1]+"(") {
			seen[m[1]+"()"] = true
			s.logic = append(s.logic, appNode{name: m[1], args: m[2]})
		}
	}
	return s
}

// module materializes the application, complete or not.
func (s appSpec) module() string {
	var b strings.Builder
	for _, e := range s.entities {
		args := strings.Join(e.fields, ", ")
		row := `"id": n`
		for _, f := range e.fields {
			row += fmt.Sprintf(", %q: %s", f, f)
		}
		b.WriteString(strings.NewReplacer("$x", e.name, "$args", args, "$row", row).Replace(`_$x = {}
_$x_ids = [0]

def add_$x($args):
    _$x_ids[0] += 1
    n = _$x_ids[0]
    _$x[n] = {$row}
    return n

def get_$x(id):
    return _$x.get(id)

def list_$x():
    return list(_$x.values())

def update_$x(id, **fields):
    _$x[id].update(fields)

def delete_$x(id):
    _$x.pop(id, None)

`))
	}
	for _, n := range s.logic {
		if n.body != "" {
			b.WriteString(strings.TrimRight(n.body, "\n") + "\n\n")
		} else {
			fmt.Fprintf(&b, "def %s(%s):\n    raise NotImplementedError(%q)\n\n", n.name, n.args, n.name)
		}
	}
	return b.String()
}

// ---- the error function --------------------------------------------------------

type appCheck struct {
	E      float64
	Test   string // the first test that fails
	Reason string
	Frame  string // the innermost function of the module in its traceback
}

const appRunner = `
import json, signal, sys, traceback
def late(*a):
    raise TimeoutError("takes too long")
signal.signal(signal.SIGALRM, late)
out = []
for t in TESTS:
    g = {"__name__": "app"}
    r = {"ok": False, "reason": "", "frame": ""}
    try:
        signal.alarm(3)
        exec(compile(CODE, "app", "exec"), g)
        exec(compile(t, "test", "exec"), g)
        r["ok"] = True
    except BaseException as e:
        frames = traceback.extract_tb(e.__traceback__)
        r["reason"] = (type(e).__name__ + ": " + str(e))[:200].strip(": ")
        for f in frames:
            if f.filename == "app" and f.name != "<module>":
                r["frame"] = f.name
            if f.filename == "test" and isinstance(e, AssertionError):
                r["reason"] = "AssertionError at: " + t.split("\n")[f.lineno - 1]
    finally:
        signal.alarm(0)
    out.append(r)
sys.__stdout__.write("\n@@" + json.dumps(out) + "\n")
`

// checkApp runs every acceptance test on a fresh module, in a sandbox.
func checkApp(ctx context.Context, python, code string, tests []string) (appCheck, error) {
	list, err := json.Marshal(tests)
	if err != nil {
		return appCheck{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "bwrap", "--ro-bind", "/usr", "/usr", "--ro-bind-try", "/lib", "/lib", "--ro-bind-try", "/lib64", "/lib64",
		"--ro-bind-try", "/bin", "/bin", "--dev", "/dev", "--proc", "/proc", "--tmpfs", "/tmp", "--unshare-all", "--die-with-parent", "--new-session", "--clearenv",
		python, "-I", "-W", "ignore", "-")
	cmd.Stdin = strings.NewReader("CODE = " + pyString(code) + "\nTESTS = " + string(list) + "\n" + appRunner)
	out, err := cmd.CombinedOutput()
	_, last, ok := strings.Cut(string(out), "\n@@")
	if !ok {
		return appCheck{}, fmt.Errorf("the test runner failed: %v: %.300s", err, out)
	}
	var rs []struct {
		OK            bool
		Reason, Frame string
	}
	if err := json.Unmarshal([]byte(last), &rs); err != nil {
		return appCheck{}, err
	}
	var c appCheck
	for i, r := range rs {
		if r.OK {
			continue
		}
		if c.Test == "" {
			c.Test, c.Reason, c.Frame = tests[i], r.Reason, r.Frame
		}
		c.E += 1 / float64(len(rs))
	}
	return c, nil
}

// ---- the two arms ----------------------------------------------------------------

type diffRun struct {
	ctx      context.Context
	model    provider.Completer
	python   string
	task     appTask
	turns    int
	messages []provider.Message
	trial    diffTrial
	tokens   int
	secs     float64
}

func (r *diffRun) ask(text, grammar string, maxTokens int) (string, error) {
	r.messages = append(r.messages, provider.Message{Role: "user", Content: text})
	zero := 0.0
	// The arms share the beginning of their prompts: no help from the cache on
	// the first call.
	res, err := r.model.Complete(r.ctx, provider.CompletionRequest{Messages: r.messages, MaxTokens: maxTokens, Temperature: &zero,
		Grammar: grammar, DisableThinking: true, NoCache: len(r.messages) == 2})
	if err != nil {
		return "", err
	}
	r.messages = append(r.messages, provider.Message{Role: "assistant", Content: res.Text})
	r.tokens += res.Usage.CompletionTokens
	r.secs += res.Duration
	r.trial.Prompt += res.Usage.PromptTokens
	r.trial.Cached += res.Usage.CachedTokens
	return res.Text, nil
}

func (r *diffRun) point(step, reply string, c appCheck, kept bool) {
	r.trial.Curve = append(r.trial.Curve, diffPoint{Step: step, E: c.E, Generated: r.tokens, ModelS: r.secs, Kept: kept, Reply: reply})
}

func (r *diffRun) requirements() string {
	return "Requirements of a Python module.\n\n" + r.task.Text + "\n\n" + appContract + "\n\n"
}

const appSystem = "You build small Python applications. You never explain: reply only with what is asked."

func (c appCheck) report() string {
	return "This test fails:\n" + c.Test + "\n" + c.Reason + "\n"
}

var pyFence = regexp.MustCompile("(?s)```[a-zA-Z]*\n(.*?)(?:```|$)")

func unfence(s string) string {
	if m := pyFence.FindStringSubmatch(s); m != nil {
		return m[1]
	}
	return s
}

func (r *diffRun) whole() error {
	r.messages = []provider.Message{{Role: "system", Content: appSystem}}
	text := r.requirements() + "Write the whole module, code only."
	best := 2.0
	for i := range r.turns + 1 {
		reply, err := r.ask(text, "", 2000)
		if err != nil {
			return err
		}
		code := unfence(reply)
		c, err := checkApp(r.ctx, r.python, code, r.task.Tests)
		if err != nil {
			return err
		}
		r.point(fmt.Sprintf("version %d", i+1), reply, c, c.E < best)
		if c.E < best {
			best, r.trial.E, r.trial.Code = c.E, c.E, code
		}
		if c.E == 0 {
			return nil
		}
		text = c.report() + "\nWrite the whole corrected module, code only."
	}
	return nil
}

func (r *diffRun) diffusion() error {
	r.messages = []provider.Message{{Role: "system", Content: appSystem}}
	reply, err := r.ask(r.requirements()+`Do not write code yet. Write the specification: one line for each entity with its fields, then one line for each function of the requirements and no other, then end. An engine builds the functions of the entities by itself. The form is:
entity thing name:text size:int
logic biggest(limit)
end
Types are int, text, real, bool.`, specGrammar, 300)
	if err != nil {
		return err
	}
	spec := parseSpec(reply, r.task.Text)
	now, err := checkApp(r.ctx, r.python, spec.module(), r.task.Tests)
	if err != nil {
		return err
	}
	r.point("specification", reply, now, true)

	// try puts a new version of the application to the test, and keeps it
	// unless it is worse.
	try := func(step, reply string, next appSpec) (string, error) {
		c, err := checkApp(r.ctx, r.python, next.module(), r.task.Tests)
		if err != nil {
			return "", err
		}
		kept := c.E <= now.E+1e-9
		r.point(step, reply, c, kept)
		if !kept {
			return "Undone, more tests fail with it: " + c.Reason + "\n", nil
		}
		spec, now = next, c
		return "", nil
	}
	write := func(i int, why string) (string, error) {
		n := spec.logic[i]
		reply, err := r.ask(fmt.Sprintf("%sWrite the function %s(%s), only that, code only. It can call the other functions.", why, n.name, n.args), "", 500)
		if err != nil {
			return "", err
		}
		body := unfence(reply)
		at := strings.Index(body, "def "+n.name+"(")
		if at < 0 {
			r.point(n.name, reply, now, false)
			return "That is not the function " + n.name + ".\n", nil
		}
		next := spec
		next.logic = slices.Clone(spec.logic)
		next.logic[i].body = body[at:]
		return try(n.name, reply, next)
	}

	why := "The engine has built the functions of the entities.\n"
	for i := range spec.logic {
		if now.E == 0 {
			break
		}
		if why, err = write(i, why); err != nil {
			return err
		}
	}
	for range r.turns {
		if now.E < 1e-9 {
			break
		}
		if i := spec.suspect(now); i >= 0 {
			if why, err = write(i, why+now.report()); err != nil {
				return err
			}
			continue
		}
		// No function of the model's is involved: the specification is wrong.
		reply, err := r.ask(why+now.report()+"The specification is wrong or incomplete. Write all of it again.", specGrammar, 300)
		if err != nil {
			return err
		}
		next := parseSpec(reply, r.task.Text)
		for i := range next.logic {
			for _, old := range spec.logic {
				if old.name == next.logic[i].name {
					next.logic[i].body = old.body
				}
			}
		}
		if why, err = try("specification", reply, next); err != nil {
			return err
		}
	}
	r.trial.E, r.trial.Code = now.E, spec.module()
	return nil
}

// suspect is the function to rewrite for a failure: the one that raised, or
// the last one the test names. -1 when none of the model's is involved.
func (s appSpec) suspect(c appCheck) int {
	found, at := -1, -1
	for i, n := range s.logic {
		if n.name == c.Frame {
			return i
		}
		where := c.Test
		if _, line, ok := strings.Cut(c.Reason, " at: "); ok {
			where = line
		}
		if p := strings.LastIndex(where, n.name+"("); p > at {
			found, at = i, p
		}
	}
	return found
}

func (d *Diffusion) Run(ctx context.Context, env *Env) error {
	comp, ok := env.Provider.(provider.Completer)
	if !ok {
		return errors.New("this provider does not support single completions")
	}
	python, err := exec.LookPath("python3")
	if err != nil {
		return errors.New("python3 is needed to run the tests")
	}
	if _, err := exec.LookPath("bwrap"); err != nil {
		return errors.New("bwrap (bubblewrap) is needed: the model's programs must not run on the open machine")
	}
	arms := strings.Split(d.arms, ",")
	n := 0
	for i, t := range appTasks {
		if d.task != "" && t.ID != d.task {
			continue
		}
		n++
		order := slices.Clone(arms)
		if i%2 == 1 {
			slices.Reverse(order)
		}
		for _, arm := range order {
			r := &diffRun{ctx: ctx, model: comp, python: python, task: t, turns: d.turns, trial: diffTrial{Arm: arm, Task: t.ID, E: 1}}
			switch arm {
			case "diffusion":
				err = r.diffusion()
			case "whole":
				err = r.whole()
			default:
				err = fmt.Errorf("unknown arm %q", arm)
			}
			if err != nil {
				return fmt.Errorf("%s, %s: %w", arm, t.ID, err)
			}
			if err := env.Record(r.trial); err != nil {
				return err
			}
			fmt.Fprintf(env.Log, "%-9s  %-10s  E %.2f  %d calls  %4d tokens  %.0fs\n", arm, t.ID, r.trial.E, len(r.trial.Curve), r.tokens, r.secs)
		}
	}
	if n == 0 {
		return fmt.Errorf("no task %q", d.task)
	}
	return nil
}

func (d *Diffusion) Report(w io.Writer, run RunFile) error {
	type sum struct {
		n, done, tokens int
		secs            float64
	}
	sums := map[string]*sum{}
	h := run.Header
	fmt.Fprintf(w, "diffusion · %s (%s) · %s\n\n", h.Model, h.Provider, h.Started.Format("2006-01-02 15:04"))
	fmt.Fprintln(w, "  E is the share of acceptance tests that fail; tokens and seconds are cumulative")
	for _, raw := range run.Trials {
		var t diffTrial
		if err := json.Unmarshal(raw, &t); err != nil {
			return err
		}
		if len(t.Curve) == 0 {
			continue
		}
		fmt.Fprintf(w, "\n%s, %s\n", t.Task, t.Arm)
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		for _, p := range t.Curve {
			note := ""
			if !p.Kept {
				note = "undone"
			}
			fmt.Fprintf(tw, "  %s\tE %.2f\t%s\t%d tokens\t%.0fs\t%s\n", p.Step, p.E, strings.Repeat("#", int(p.E*12+0.5)), p.Generated, p.ModelS, note)
		}
		tw.Flush()
		if sums[t.Arm] == nil {
			sums[t.Arm] = &sum{}
		}
		s, last := sums[t.Arm], t.Curve[len(t.Curve)-1]
		s.n++
		if t.E < 1e-9 {
			s.done++
		}
		s.tokens += last.Generated
		s.secs += last.ModelS
	}
	fmt.Fprintln(w)
	for _, arm := range []string{"diffusion", "whole"} {
		if s := sums[arm]; s != nil {
			fmt.Fprintf(w, "  %-9s  %d/%d complete  %d tokens  %.0fs of model time\n", arm, s.done, s.n, s.tokens, s.secs)
		}
	}
	return nil
}
