package cmd

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestDetectLocalEnginePriority(t *testing.T) {
	serve := func(model string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v1/models" {
				http.NotFound(w, r)
				return
			}
			fmt.Fprintf(w, `{"data":[{"id":%q}]}`, model)
		}))
	}
	ollama := serve("qwen-ollama")
	defer ollama.Close()
	vllm := serve("qwen-vllm")
	defer vllm.Close()

	profiles := []providerProfile{
		{Slug: "llamacpp", BaseURL: "http://127.0.0.1:1/v1", Local: true}, // nothing listens on port 1
		{Slug: "ollama", BaseURL: ollama.URL + "/v1", Local: true},
		{Slug: "vllm", BaseURL: vllm.URL + "/v1", Local: true},
	}
	got := detectLocalEngine(context.Background(), profiles, time.Second)
	if got == nil || got.Profile.Slug != "ollama" || got.Model != "qwen-ollama" {
		t.Fatalf("got %+v, want ollama", got)
	}

	if got := detectLocalEngine(context.Background(), profiles[:1], 200*time.Millisecond); got != nil {
		t.Fatalf("no engine running: got %+v", got)
	}
}

func TestLocalEngineProfilesAreLocal(t *testing.T) {
	for _, slug := range []string{"llamacpp", "ollama", "lmstudio", "vllm", localProviderSlug} {
		if !isLocalProvider(slug) {
			t.Errorf("%s should be local", slug)
		}
	}
	if isLocalProvider("opencode") {
		t.Error("opencode should not be local")
	}
}

func TestFormatTokens(t *testing.T) {
	for n, want := range map[int]string{0: "0", 999: "999", 16500: "16.5k", 65536: "65.5k"} {
		if got := formatTokens(n); got != want {
			t.Errorf("formatTokens(%d) = %q, want %q", n, got, want)
		}
	}
}
