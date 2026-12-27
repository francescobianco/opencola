package cmd

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/francescobianco/opencola/config"
	"github.com/francescobianco/opencola/lab"
	"github.com/francescobianco/opencola/provider"
)

const labUsage = `Usage: opencola lab <command>

Experiments on the model that runs on this machine (docs/LAB.md).

  list                          the experiments
  show <experiment>             hypothesis, method and limits
  run <experiment> [flags]      run it, record every trial, print the report
  report <experiment|file>      print the report of the last run, or of a file

Flags of run (each experiment adds its own: opencola lab run <experiment> -h):
  --url <base url>    endpoint to measure, instead of the configured one
  --model <name>      model to ask for
  --remote            allow a remote endpoint (it may cost money, and its
                      timings include the network and other people's load)`

func runLab(args []string) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		fmt.Println(labUsage)
		return nil
	}
	if args[0] == "list" {
		var rows [][2]string
		for _, e := range lab.All() {
			rows = append(rows, [2]string{e.Name(), e.Summary()})
		}
		printTable(os.Stdout, rows)
		return nil
	}
	if len(args) < 2 {
		return fmt.Errorf("lab %s: which experiment? (opencola lab list)", args[0])
	}
	exp := lab.Find(args[1])
	if exp == nil && args[0] != "report" {
		return fmt.Errorf("no experiment %q (opencola lab list)", args[1])
	}
	switch args[0] {
	case "show":
		fmt.Println(exp.About())
		return nil
	case "run":
		return labRun(exp, args[2:])
	case "report":
		return labReport(exp, args[1])
	}
	return fmt.Errorf("unknown lab command %q\n\n%s", args[0], labUsage)
}

func labReport(exp lab.Experiment, path string) error {
	if exp != nil {
		cwd, err := os.Getwd()
		if err != nil {
			return err
		}
		files, _ := filepath.Glob(filepath.Join(lab.Dir(cwd, exp.Name()), "*.jsonl"))
		if len(files) == 0 {
			return fmt.Errorf("no runs of %s in this project", exp.Name())
		}
		sort.Strings(files)
		path = files[len(files)-1]
	}
	run, err := lab.Load(path)
	if err != nil {
		return err
	}
	if exp = lab.Find(run.Header.Experiment); exp == nil {
		return fmt.Errorf("%s: unknown experiment %q", path, run.Header.Experiment)
	}
	return exp.Report(os.Stdout, run)
}

// onThisNetwork tells whether an endpoint is on this machine or a private
// address: any other custom URL is remote, whatever the provider is called.
func onThisNetwork(baseURL string) bool {
	if baseURL == "" || strings.HasPrefix(baseURL, "unix://") {
		return true // "" is the engine's default port on this machine
	}
	u, err := url.Parse(baseURL)
	if err != nil {
		return false
	}
	if u.Hostname() == "localhost" {
		return true
	}
	ip := net.ParseIP(u.Hostname())
	return ip != nil && (ip.IsLoopback() || ip.IsPrivate())
}

// useServedModel switches prov to the first model the engine serves when the
// configured one is not among them. A model asked for by name must be there.
func useServedModel(prov provider.Provider, asked string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	models, err := prov.ListModels(ctx)
	if err != nil {
		return fmt.Errorf("the local engine does not answer: %w", err)
	}
	if len(models) == 0 {
		return nil
	}
	for _, m := range models {
		if m.ID == prov.ModelName() {
			return nil
		}
	}
	if asked != "" {
		return fmt.Errorf("the engine does not serve %q; it serves %q", asked, models[0].ID)
	}
	prov.SetModel(models[0].ID)
	return nil
}

func labRun(exp lab.Experiment, args []string) error {
	fs := flag.NewFlagSet("opencola lab run "+exp.Name(), flag.ContinueOnError)
	endpoint := fs.String("url", "", "endpoint to measure, instead of the configured one")
	model := fs.String("model", "", "model to ask for")
	remote := fs.Bool("remote", false, "allow a remote endpoint")
	exp.Flags(fs)
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return nil
		}
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}

	var active *config.ProviderConfig
	if *endpoint != "" {
		active = localEndpointFromEnv(&config.EnvConfig{BaseURL: *endpoint, Model: *model})
		if active == nil {
			return fmt.Errorf("--url %s is a remote provider: configure it with /connect and use --remote", *endpoint)
		}
	} else if active = resolveEndpoint(true).active; active == nil {
		return fmt.Errorf("no model endpoint: start a local engine or use --url")
	}
	if !(isLocalProvider(active.Provider) && onThisNetwork(active.BaseURL)) && !*remote {
		return fmt.Errorf("no local engine is answering, and the configured endpoint (%s) is remote: start a local engine, or add --remote", active.Name)
	}
	if *model != "" {
		active.Model = *model
	}
	prov, local, _ := openProvider(active)
	local = local && onThisNetwork(active.BaseURL)
	if local {
		// Record the model that is really there: llama.cpp serves the one it
		// has loaded, whatever name it is asked for.
		if err := useServedModel(prov, *model); err != nil {
			return err
		}
	}
	// Wait for our turn: another call on the engine would spoil the timings.
	prov, _ = joinQueue(prov, normalizeProviderBaseURL(active.Provider, active.BaseURL), local, "lab", "lab")

	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	h := lab.Header{Experiment: exp.Name(), Started: time.Now(), Version: version,
		Provider: prov.Name(), Model: filepath.Base(prov.ModelName()), Local: local, Flags: map[string]string{}}
	fs.VisitAll(func(f *flag.Flag) {
		if f.Name != "url" {
			h.Flags[f.Name] = f.Value.String()
		}
	})
	out, err := lab.Create(cwd, h)
	if err != nil {
		return err
	}
	defer out.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	enc := json.NewEncoder(out)
	n := 0
	fmt.Fprintf(os.Stderr, "%s on %s (%s)\n", exp.Name(), h.Model, h.Provider)
	runErr := exp.Run(ctx, &lab.Env{Provider: prov, Dir: cwd, Log: os.Stderr, Record: func(trial any) error {
		n++
		return enc.Encode(trial)
	}})
	if n == 0 {
		os.Remove(out.Name())
		return runErr
	}
	// An interrupted run still has data worth reading.
	fmt.Fprintf(os.Stderr, "\n%d trials in %s\n\n", n, out.Name())
	if err := labReport(nil, out.Name()); err != nil && runErr == nil {
		return err
	}
	return runErr
}
