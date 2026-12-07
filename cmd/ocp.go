package cmd

import (
	"os"

	"github.com/francescobianco/opencola/agent"
	"github.com/francescobianco/opencola/ocp"
	"github.com/francescobianco/opencola/provider"
)

// runOCPMode serves the OpenCola Control Protocol on stdin/stdout, so that
// another program can drive OpenCola. Nothing else is written to stdout.
func runOCPMode(detect bool) error {
	setup := resolveEndpoint(detect)
	ag := agent.New(nil, defaultTools())
	ag.SetSystemPrompt(systemPrompt())

	cfg := ocp.Config{
		Version:      version,
		Agent:        ag,
		SystemPrompt: systemPrompt(),
		NewProvider:  ocp.NewLocalProvider,
	}
	if setup.active != nil {
		var main provider.Provider
		main, local, ctxSize := openProvider(setup.active)
		ag.SetProvider(main)
		cfg.Main = main
		cfg.Engine = ocp.Engine{
			Provider: main.Name(),
			Model:    main.ModelName(),
			BaseURL:  normalizeProviderBaseURL(setup.active.Provider, setup.active.BaseURL),
			Ctx:      ctxSize,
			Local:    local,
		}
	}
	return ocp.New(cfg).Serve(os.Stdin, os.Stdout)
}
