package lab

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/francescobianco/opencola/autoprompt"
)

func TestMutants(t *testing.T) {
	src := "package p\n\n// a + b\nfunc f(a, b int) bool { return a+1 < b && a != 0 }\n"
	var got []string
	for _, m := range mutants([]byte(src)) {
		after := m.apply(src)
		if after == src || !strings.HasPrefix(after, "package p\n\n// a + b\n") {
			t.Errorf("bad mutant: %q", after)
		}
		got = append(got, m.old+">"+m.new)
	}
	if want := "+>- 1>2 <>> &&>|| !=>== 0>1"; strings.Join(got, " ") != want {
		t.Errorf("mutants %v, want %s", got, want)
	}
}

func TestFailureLines(t *testing.T) {
	out := "--- FAIL: TestX (0.00s)\n    x_test.go:9: got 1\nFAIL\nFAIL\tp\t0.1s\n"
	if got := failureLines(out); got != "--- FAIL: TestX (0.00s)\nx_test.go:9: got 1" {
		t.Errorf("%q", got)
	}
	if got := failureLines("./x.go:3:5: undefined: y\nFAIL p [build failed]\n"); !strings.Contains(got, "undefined: y") {
		t.Errorf("%q", got)
	}
}

func TestRealFilesReport(t *testing.T) {
	var run RunFile
	for i := range 4 {
		for arm, secs := range map[string]float64{"direct": 10, "rewrite": 40} {
			b, _ := json.Marshal(realTrial{Arm: arm, File: string(rune('a' + i)), Lines: 300, Result: autoprompt.Result{
				Solved: arm == "direct", Turns: make([]autoprompt.Turn, 1), Cost: autoprompt.Cost{ModelS: secs}}})
			run.Trials = append(run.Trials, b)
		}
	}
	var out bytes.Buffer
	if err := (&RealFiles{}).Report(&out, run); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"direct   4/4", "rewrite  0/4", "x4.0 the model time", "turn 1*"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("report lacks %q:\n%s", want, out.String())
		}
	}
}
