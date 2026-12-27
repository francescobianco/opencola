package lab

import (
	"context"
	"os/exec"
	"strings"
	"testing"

	"github.com/francescobianco/opencola/provider"
)

func appTools(t *testing.T) string {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not installed")
	}
	if exec.Command("bwrap", "--ro-bind", "/", "/", "--unshare-all", "true").Run() != nil {
		t.Skip("bwrap not usable")
	}
	return python
}

func TestReferenceAppsPass(t *testing.T) {
	python := appTools(t)
	for _, task := range appTasks {
		spec := parseSpec(task.Spec+"logic median()\nend", task.Text)
		rough, err := checkApp(t.Context(), python, spec.module(), task.Tests)
		if err != nil || rough.E == 0 || rough.E == 1 {
			t.Errorf("%s: the skeleton should pass some tests: %+v, %v", task.ID, rough, err)
		}
		if len(spec.logic) != len(task.Logic) {
			t.Errorf("%s: functions %v", task.ID, spec.logic)
		}
		for i, n := range spec.logic {
			spec.logic[i].body = task.Logic[n.name]
		}
		c, err := checkApp(t.Context(), python, spec.module(), task.Tests)
		if err != nil || c.E != 0 {
			t.Errorf("%s: %+v, %v", task.ID, c, err)
		}
	}
}

func TestCheckAppSurvivesBadPrograms(t *testing.T) {
	python := appTools(t)
	for code, want := range map[string]string{
		"def f(:":                          "SyntaxError",
		"import sys\nsys.exit(0)":          "SystemExit",
		"def f():\n    return 1 / 0\n":     "ZeroDivisionError",
		"open('/tmp/../home/x', 'w')":      "FileNotFoundError",
		"def f():\n    while True: pass\n": "TimeoutError",
	} {
		c, err := checkApp(t.Context(), python, code, []string{"f()"})
		if err != nil || c.E != 1 || !strings.Contains(c.Reason, want) {
			t.Errorf("%q: %+v, %v", code, c, err)
		}
	}
}

type appScript struct {
	replies []string
	asked   []string
}

func (s *appScript) Complete(_ context.Context, r provider.CompletionRequest) (provider.CompletionResult, error) {
	s.asked = append(s.asked, r.Messages[len(r.Messages)-1].Content)
	return provider.CompletionResult{Text: s.replies[len(s.asked)-1], Usage: provider.Usage{CompletionTokens: 1}}, nil
}

func TestDiffusionKeepsProgressAndUndoesDamage(t *testing.T) {
	python := appTools(t)
	task := appTasks[0]
	m := &appScript{replies: []string{
		task.Spec,
		"```python\n" + task.Logic["points"] + "```",
		task.Logic["standings"],
		"def pairings():\n    return []\n", // runs, wrong: kept, no worse than a stub
		"def pairings(:\n",                 // breaks everything: undone
		task.Logic["pairings"],
	}}
	r := &diffRun{ctx: t.Context(), model: m, python: python, task: task, turns: 4}
	if err := r.diffusion(); err != nil {
		t.Fatal(err)
	}
	var kept []bool
	for _, p := range r.trial.Curve {
		kept = append(kept, p.Kept)
	}
	if len(kept) != 6 || kept[4] || !kept[3] || !kept[5] || r.trial.E != 0 {
		t.Errorf("curve %+v, E %v", r.trial.Curve, r.trial.E)
	}
	if !strings.Contains(m.asked[4], "pairings()] ==") {
		t.Errorf("the failing test is not shown: %q", m.asked[4])
	}
}
