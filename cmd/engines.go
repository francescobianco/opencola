package cmd

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/francescobianco/opencola/config"
)

// localEngineProfiles are the inference engines OpenCola knows how to find on
// this machine, in detection priority order. They need no API key.
var localEngineProfiles = []providerProfile{
	{Slug: "llamacpp", Label: "llama.cpp", BaseURL: "http://127.0.0.1:8080/v1", Local: true},
	{Slug: "ollama", Label: "Ollama", BaseURL: "http://127.0.0.1:11434/v1", Local: true},
	{Slug: "lmstudio", Label: "LM Studio", BaseURL: "http://127.0.0.1:1234/v1", Local: true},
	{Slug: "vllm", Label: "vLLM", BaseURL: "http://127.0.0.1:8000/v1", Local: true},
}

// detectedEngine is a local engine found answering on its default port.
type detectedEngine struct {
	Profile providerProfile
	Model   string // first model the engine serves
}

// detectLocalEngine probes the default ports of the known local engines in
// parallel and returns the highest-priority one that answers, or nil.
func detectLocalEngine(ctx context.Context, profiles []providerProfile, timeout time.Duration) *detectedEngine {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	found := make([]*detectedEngine, len(profiles))
	var wg sync.WaitGroup
	for i, profile := range profiles {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if model, ok := probeEngine(ctx, profile.BaseURL); ok {
				found[i] = &detectedEngine{Profile: profile, Model: model}
			}
		}()
	}
	wg.Wait()

	for _, engine := range found {
		if engine != nil {
			return engine
		}
	}
	return nil
}

// probeEngine checks that baseURL serves an OpenAI-compatible model list and
// returns the first model id.
func probeEngine(ctx context.Context, baseURL string) (string, bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(baseURL, "/")+"/models", nil)
	if err != nil {
		return "", false
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", false
	}
	var payload struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return "", false
	}
	model := ""
	if len(payload.Data) > 0 {
		model = payload.Data[0].ID
	}
	return model, true
}

func (e *detectedEngine) providerConfig() *config.ProviderConfig {
	return &config.ProviderConfig{
		Name:     e.Profile.Label,
		Provider: e.Profile.Slug,
		BaseURL:  e.Profile.BaseURL,
		Model:    e.Model,
	}
}

func isLocalProvider(slug string) bool {
	if slug == localProviderSlug {
		return true
	}
	profile, ok := findProviderProfile(slug)
	return ok && profile.Local
}
