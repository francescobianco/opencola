package lab

import (
	"bytes"
	"encoding/json"
	"math"
	"os/exec"
	"strings"
	"testing"

	"github.com/francescobianco/opencola/autoprompt"
)

func TestSignTest(t *testing.T) {
	for _, c := range []struct {
		a, b int
		want float64
	}{{0, 0, 1}, {5, 0, 0.0625}, {0, 6, 0.03125}, {3, 3, 1}} {
		if got := signTest(c.a, c.b); math.Abs(got-c.want) > 1e-9 {
			t.Errorf("signTest(%d, %d) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

func TestCheckTellsTheFailure(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not installed")
	}
	p := Problem{Test: "assert f(1) == 2"}
	for code, want := range map[string]string{
		"def f(x):\n    return x + 1\n": "",
		"def f(x):\n    return x\n":     "AssertionError at: assert f(1) == 2",
		"def f(x);\n    return x\n":     "SyntaxError",
		"def f(x):\n    return y\n":     "NameError: name 'y' is not defined",
	} {
		ok, failure, err := p.check(t.Context(), python, code)
		if err != nil || ok != (want == "") || !strings.Contains(failure, want) {
			t.Errorf("%q: %v, %q, %v; want %q", code, ok, failure, err, want)
		}
	}
}

func TestAutoPromptReport(t *testing.T) {
	var run RunFile
	add := func(arm, problem string, solved bool) {
		out := "failed"
		if solved {
			out = "solved"
		}
		b, _ := json.Marshal(autoTrial{Arm: arm, Problem: problem, Level: 1, Result: autoprompt.Result{Solved: solved,
			Turns: []autoprompt.Turn{{Strategy: "types", Form: "char", Outcome: out}}, Cost: autoprompt.Cost{Generated: 10}}})
		run.Trials = append(run.Trials, b)
	}
	add("auto", "a", true)
	add("auto", "b", true)
	add("direct", "a", true)
	add("direct", "b", false)
	var out bytes.Buffer
	if err := (&AutoPrompt{}).Report(&out, run); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"auto    2/2", "direct  1/2", "solves 1 the other does not, misses 0", "types            2/2"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("report lacks %q:\n%s", want, out.String())
		}
	}
}
