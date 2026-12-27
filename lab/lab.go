// Package lab is OpenCola's laboratory: repeatable experiments on the model
// behind the harness. An experiment asks a question about inference, runs
// trials against the engine, and records every trial as one JSON line, so a
// report can be computed again later, or by someone else, from the raw data.
//
// To add an experiment, implement Experiment and list it in All.
// See docs/LAB.md.
package lab

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/francescobianco/opencola/provider"
)

// Experiment is one question put to a model.
type Experiment interface {
	Name() string
	Summary() string // one line, for the list
	About() string   // hypothesis, method and limits
	Flags(fs *flag.FlagSet)
	// Run executes the trials, passing each one to env.Record.
	Run(ctx context.Context, env *Env) error
	// Report reads the recorded trials and writes the findings.
	Report(w io.Writer, run RunFile) error
}

// All lists the experiments, oldest first.
func All() []Experiment {
	return []Experiment{&OneToken{}, &AutoPrompt{}, &RealFiles{}, &Priming{}, &Diffusion{}}
}

// Find returns the experiment called name, or nil.
func Find(name string) Experiment {
	for _, e := range All() {
		if e.Name() == name {
			return e
		}
	}
	return nil
}

// Env is what an experiment runs with.
type Env struct {
	Provider provider.Provider
	Dir      string    // the project
	Log      io.Writer // progress, for a person watching
	Record   func(trial any) error
}

// Header is the first line of a run file.
type Header struct {
	Experiment string            `json:"experiment"`
	Started    time.Time         `json:"started"`
	Version    string            `json:"version"`
	Provider   string            `json:"provider"`
	Model      string            `json:"model"`
	Local      bool              `json:"local"`
	Flags      map[string]string `json:"flags"`
}

// RunFile is a recorded run: its header and its trials, still encoded.
type RunFile struct {
	Header Header
	Trials []json.RawMessage
}

// Dir is where the runs of an experiment are kept in a project.
func Dir(workspace, experiment string) string {
	return filepath.Join(workspace, ".opencola", "lab", experiment)
}

// Create opens a new run file and writes its header.
func Create(workspace string, h Header) (*os.File, error) {
	dir := Dir(workspace, h.Experiment)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, h.Started.Format("2006-01-02T15-04-05")+".jsonl")
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return nil, err
	}
	if err := json.NewEncoder(f).Encode(h); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// Load reads a run file.
func Load(path string) (RunFile, error) {
	var run RunFile
	f, err := os.Open(path)
	if err != nil {
		return run, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for first := true; sc.Scan(); first = false {
		if first {
			if err := json.Unmarshal(sc.Bytes(), &run.Header); err != nil {
				return run, fmt.Errorf("%s: header: %w", path, err)
			}
			continue
		}
		run.Trials = append(run.Trials, append(json.RawMessage(nil), sc.Bytes()...))
	}
	if run.Header.Experiment == "" && sc.Err() == nil {
		return run, fmt.Errorf("%s: not a lab run", path)
	}
	return run, sc.Err()
}
