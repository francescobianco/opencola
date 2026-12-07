package lanes

import (
	"context"
	"math"
	"strings"
	"testing"

	"github.com/francescobianco/opencola/provider"
)

// fakeModel is a provider whose completions are scripted.
type fakeModel struct {
	result provider.CompletionResult
	last   provider.CompletionRequest
}

func (f *fakeModel) Name() string      { return "fake" }
func (f *fakeModel) ModelName() string { return "fake-model" }
func (f *fakeModel) SetModel(string)   {}
func (f *fakeModel) ListModels(context.Context) ([]provider.ModelInfo, error) {
	return nil, nil
}
func (f *fakeModel) Chat(context.Context, []provider.Message, []provider.ToolDefinition, provider.StreamHandler) (provider.Response, error) {
	return provider.Response{}, nil
}
func (f *fakeModel) Complete(_ context.Context, req provider.CompletionRequest) (provider.CompletionResult, error) {
	f.last = req
	return f.result, nil
}

func letterResult(text string, alts map[string]float64) provider.CompletionResult {
	return provider.CompletionResult{
		Text:   text,
		Tokens: []provider.TokenLogprob{{Token: text, Logprob: alts[text], Alternatives: alts}},
		Usage:  provider.Usage{PromptTokens: 70, CompletionTokens: 1},
	}
}

func TestOracleRenormalizesOverValidLetters(t *testing.T) {
	// Probabilities as llama.cpp reports them: before the grammar, so tokens
	// outside the valid choices (C, "**") show up too.
	m := &fakeModel{result: letterResult("A", map[string]float64{
		"A": math.Log(0.6), "B": math.Log(0.2), "C": math.Log(0.1), "**": math.Log(0.1),
	})}
	r := NewRouter(m)
	res, err := r.Oracle(context.Background(), OracleRequest{Question: "Is it?"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Answer != "yes" || res.Index != 0 || res.Confidence == nil || math.Abs(*res.Confidence-0.75) > 1e-3 {
		t.Fatalf("got %+v (confidence %v)", res, res.Confidence)
	}
	if len(res.Ranking) != 2 || res.Ranking[1].Choice != "no" || math.Abs(res.Ranking[1].P-0.25) > 1e-3 {
		t.Fatalf("ranking %+v", res.Ranking)
	}

	req := m.last
	if req.MaxTokens != 1 || req.Grammar != `root ::= "A" | "B"` || !req.DisableThinking || req.TopLogprobs == 0 {
		t.Fatalf("request %+v", req)
	}
	if !strings.Contains(req.Messages[1].Content, "A) yes\nB) no") {
		t.Fatalf("prompt %q", req.Messages[1].Content)
	}
}

func TestDecideRanksOptions(t *testing.T) {
	m := &fakeModel{result: letterResult("B", map[string]float64{
		"B": math.Log(0.7), " C": math.Log(0.2), "A": math.Log(0.1),
	})}
	r := NewRouter(m)
	res, err := r.Decide(context.Background(), DecisionRequest{
		Situation: "tests fail",
		Options:   []Option{{ID: "revert"}, {ID: "read_output", Description: "read the failure"}, {ID: "ask"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Answer != "read_output" || res.Ranking[0].Choice != "read_output" || res.Ranking[1].Choice != "ask" {
		t.Fatalf("got %+v", res)
	}
	if !strings.Contains(m.last.Messages[1].Content, "B) read_output: read the failure") {
		t.Fatalf("prompt %q", m.last.Messages[1].Content)
	}
}

func TestChoiceWithoutLogprobs(t *testing.T) {
	m := &fakeModel{result: provider.CompletionResult{Text: "B"}}
	res, err := NewRouter(m).Oracle(context.Background(), OracleRequest{Question: "q", Choices: []string{"x", "y", "z"}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Answer != "y" || res.Confidence != nil || len(res.Ranking) != 0 {
		t.Fatalf("got %+v", res)
	}
}

func TestChoiceRejectsInvalidAnswer(t *testing.T) {
	m := &fakeModel{result: provider.CompletionResult{Text: "Maybe"}}
	if _, err := NewRouter(m).Oracle(context.Background(), OracleRequest{Question: "q"}); err == nil {
		t.Fatal("expected an error for an answer outside the options")
	}
}

func TestLetterIndex(t *testing.T) {
	cases := map[string]int{"A": 0, " b": 1, "C)": 2, "D": -1, "Apple": -1, "": -1}
	for tok, want := range cases {
		if got := letterIndex(tok, 3); got != want {
			t.Errorf("letterIndex(%q) = %d, want %d", tok, got, want)
		}
	}
}

func TestPredictConfidenceIsGeometricMean(t *testing.T) {
	m := &fakeModel{result: provider.CompletionResult{
		Text:   " provider/openai.go\n",
		Tokens: []provider.TokenLogprob{{Logprob: math.Log(0.9)}, {Logprob: math.Log(0.4)}},
	}}
	res, err := NewRouter(m).Predict(context.Background(), PredictRequest{Prompt: "which file?"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "provider/openai.go" || res.Confidence == nil || math.Abs(*res.Confidence-0.6) > 1e-3 {
		t.Fatalf("got %+v", res)
	}
	if m.last.MaxTokens != 16 {
		t.Fatalf("default max tokens: %d", m.last.MaxTokens)
	}
}

func TestDecisionModelServesShortLanes(t *testing.T) {
	main := &fakeModel{result: provider.CompletionResult{Text: "A"}}
	decision := &fakeModel{result: provider.CompletionResult{Text: "B"}}
	r := NewRouter(main)
	r.SetDecision(decision)

	if res, _ := r.Oracle(context.Background(), OracleRequest{Question: "q"}); res.Answer != "no" {
		t.Fatalf("oracle should use the decision model, got %+v", res)
	}
	if res, _ := r.Oracle(context.Background(), OracleRequest{Question: "q", Target: "main"}); res.Answer != "yes" {
		t.Fatalf("target main should use the main model, got %+v", res)
	}
	main.result.Text = "hello"
	if res, _ := r.Infer(context.Background(), InferRequest{Prompt: "p"}); res.Text != "hello" {
		t.Fatalf("infer should use the main model, got %+v", res)
	}
	stats := r.Stats.Snapshot()
	if stats[Oracle].Calls != 2 || stats[Infer].Calls != 1 {
		t.Fatalf("stats %+v", stats)
	}
}
