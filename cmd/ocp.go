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
// The session ends with its input: for a session that outlives its client,
// see opencola session.
func runOCPMode(detect, resume bool) error {
	cfg, closeTranscript := buildOCPConfig(detect, resume, "ocp", "")
	defer closeTranscript()
	return ocp.New(cfg).Serve(os.Stdin, os.Stdout)
}

// buildOCPConfig connects to the endpoint and prepares an OCP session: the
// agent, the shared queue, the transcript (kind and name) and persistence.
// The returned function closes the transcript.
func buildOCPConfig(detect, resume bool, kind, name string) (ocp.Config, func()) {
	closeTranscript := func() {}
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
		owner := "ocp"
		if name != "" {
			owner = name
		}
		main, gate := joinQueue(main, baseURL, local, owner, "")
		ag.SetProvider(main)
		if local {
			persist.prepare(main, baseURL)
		}
		cfg.Main = main
		if cwd, err := os.Getwd(); err == nil {
			if w, err := transcript.Open(cwd, kind, name, map[string]any{"version": version, "provider": main.Name(), "model": main.ModelName(), "base_url": baseURL, "ctx": ctxSize}); err == nil {
				cfg.Transcript = w
				closeTranscript = func() { w.Close(nil) }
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
	return cfg, closeTranscript
}
