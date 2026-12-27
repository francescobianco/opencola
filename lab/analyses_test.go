package lab

import (
	"context"
	"os/exec"
	"strings"
	"testing"
)

func problemByID(t *testing.T, id string) Problem {
	for _, p := range oneTokenProblems {
		if p.ID == id {
			return p
		}
	}
	t.Fatalf("no problem %s", id)
	return Problem{}
}

func TestAnalysesFindSomething(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not installed")
	}
	for _, p := range oneTokenProblems {
		t.Run(p.ID, func(t *testing.T) {
			t.Parallel()
			a := p.analyses(python)
			got, err := a["race"](context.Background(), p.Code)
			if err != nil || (got != "") != (p.Level == 4) {
				t.Errorf("race: %q, %v", got, err)
			}
			t.Log(got)
			if p.Level == 2 || p.Level == 3 {
				got, err := a["boundary"](context.Background(), p.Code)
				if err != nil || got == "" && p.ID != "algo-knapsack" {
					t.Errorf("boundary: %q, %v", got, err)
				}
				t.Log(got)
			}
		})
	}
}

func TestBlindSearch(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not installed")
	}
	p := problemByID(t, "local-convert")
	r, err := enumerate(context.Background(), charMutations(p.Code), 1, 4, func(ctx context.Context, code string) (bool, error) {
		return p.passes(ctx, python, code)
	})
	if err != nil || !r.Solved || !strings.Contains(r.Code, "scaled + 32") || r.Cost.Tests == 0 {
		t.Errorf("%+v, %q, %v", r.Cost, r.Code, err)
	}
}

func TestRepairsUndoMutants(t *testing.T) {
	src := "package p\n\nfunc f(a, b int) bool { return a+1 <= b && a != 3 || b >= 0 }\n"
	for _, m := range mutants([]byte(src)) {
		found := false
		for _, r := range repairs(m.apply(src)) {
			found = found || r == src
		}
		if !found {
			t.Errorf("no repair for %s", m.describe(src))
		}
	}
}
