package lab

import (
	"bytes"
	"encoding/json"
	"math"
	"strings"
	"testing"

	"github.com/francescobianco/opencola/provider"
)

func TestReadPrime(t *testing.T) {
	// The bare letter and the letter after a space can disagree: that is what
	// a grammar of bare letters would hide.
	x := primeTrial{Right: "D"}
	readPrime(&x, provider.TokenLogprob{Alternatives: map[string]float64{
		"The": math.Log(0.4), " D": math.Log(0.3), "A": math.Log(0.1), "D": math.Log(0.05), "And": math.Log(0.02), " E": math.Log(0.01)}})
	if x.Free != "The" || x.Bare != "A" || x.Spaced != "D" || math.Abs(x.PLetters-0.45) > 1e-9 || math.Abs(x.PRight-0.35/0.45) > 1e-9 {
		t.Errorf("%+v", x)
	}
}

func TestHolm(t *testing.T) {
	got := holm([]float64{0.04, 0.01, 0.5})
	for i, want := range []float64{0.08, 0.03, 0.5} {
		if math.Abs(got[i]-want) > 1e-9 {
			t.Errorf("holm: %v", got)
		}
	}
}

func TestPrimingReport(t *testing.T) {
	var run RunFile
	for _, c := range []struct{ cond, answer string }{{noPrefix, "A"}, {"ANSWER:", "D"}} {
		for _, id := range []string{"x", "y"} {
			b, _ := json.Marshal(primeTrial{Condition: c.cond, Problem: id, Level: 1, Right: "D", Spaced: c.answer, Bare: c.answer, Free: " " + c.answer})
			run.Trials = append(run.Trials, b)
		}
	}
	var out bytes.Buffer
	if err := (&Priming{}).Report(&out, run); err != nil {
		t.Fatal(err)
	}
	if s := out.String(); !strings.Contains(s, "2/0") || !strings.Contains(s, "ANSWER:    100%") {
		t.Errorf("report:\n%s", s)
	}
}
