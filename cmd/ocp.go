package cmd

import (
	"fmt"
	"github.com/francescobianco/opencola/llmq"
	"os"

	"github.com/francescobianco/opencola/agent"
	"github.com/francescobianco/opencola/ocp"
	"github.com/francescobianco/opencola/provider"
	"github.com/francescobianco/opencola/transcript"
)

// runOCPMode serves the OpenCola Control Protocol on stdin/stdout, so that
// another program can drive OpenCola. Nothing else is written to stdout.
func runOCPMode(detect, resume bool) error {
	setup := resolveEndpoint(detect)
	ag := agent.New(nil, defaultTools())
	ag.SetSystemPrompt(systemPrompt())
	persist := newPersister()

	cfg := ocp.Config{
		Version:      version,
		Agent:        ag,
		SystemPrompt: systemPrompt(),
		NewProvider:  ocp.NewLocalProvider,
	}
	if setup.active != nil {
		var main provider.Provider
		main, local, ctxSize := openProvider(setup.active)
		baseURL := normalizeProviderBaseURL(setup.active.Provider, setup.active.BaseURL)
		main, gate := joinQueue(main, baseURL, local, "ocp", "")
		ag.SetProvider(main)
		if local {
			persist.prepare(main, baseURL)
		}
		cfg.Main = main
		if cwd, err := os.Getwd(); err == nil {
			if w, err := transcript.Open(cwd, "ocp", "", map[string]any{"version": version, "provider": main.Name(), "model": main.ModelName(), "base_url": baseURL, "ctx": ctxSize}); err == nil {
				cfg.Transcript = w
				defer w.Close(nil)
				if gate != nil {
					gate.OnDone = func(tk llmq.Ticket, err error) { w.Event("engine_call", engineCallFields(tk, err)) }
				}
			}
		}
		cfg.Engine = ocp.Engine{
			Provider: main.Name(),
			Model:    main.ModelName(),
			BaseURL:  baseURL,
			Ctx:      ctxSize,
			Local:    local,
		}
		if resume {
			if snap, warm, err := persist.resume(ag, main); err == nil {
				cfg.Resumed = &ocp.Resumed{Messages: len(snap.Messages), CacheWarm: warm}
			}
		}
		cfg.AfterTask = func() {
			if err := persist.save(ag, main, baseURL, false); err != nil {
				fmt.Fprintln(os.Stderr, "opencola: could not save the session:", err)
			}
		}
		cfg.BeforeExit = func() {
			if !local || len(ag.Messages()) == 0 {
				return
			}
			if saved, err := persist.saveSlot(main); err == nil && saved {
				_ = persist.save(ag, main, baseURL, true)
			}
		}
	}
	return ocp.New(cfg).Serve(os.Stdin, os.Stdout)
}
