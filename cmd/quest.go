package cmd

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/francescobianco/opencola/agent"
	"github.com/francescobianco/opencola/lanes"
	"github.com/francescobianco/opencola/llmq"
	"github.com/francescobianco/opencola/provider"
	"github.com/francescobianco/opencola/quest"
	"github.com/francescobianco/opencola/tools"
	"github.com/francescobianco/opencola/transcript"
)

const questUsage = `Usage:
  opencola quest <name> "<objective>"   start a new quest and run it (writes QUEST.md)
  opencola quest <name>                 resume a quest, or start it from the repository's QUEST.md
  opencola quest list                   list the quests of this directory
  opencola quest status <name>          show a quest's progress
  opencola quest stop <name>            stop a running quest after its current cycle
  opencola quest attach <name>          operator session: watch it live, talk to it, steer it
  opencola quest say <name> "<text>"    send one message and print the quest's reply
  opencola quest direct <name> "<text>" set the standing direction ("" clears it)
  opencola quest pause|resume <name>    pause after the current cycle, or resume
  opencola panel [--listen host:port]   web panel of the quests on this machine (port 9903)

A quest is open-ended work that is never finished, only pushed forward: each
cycle starts a fresh session, does one concrete increment, reports it, and
appends it to .opencola/quests/<name>/journal.md. Watch it with
  tail -f .opencola/quests/<name>/journal.md

Flags (attach, say): --as <name> (who you are, default $USER), --json (raw protocol),
  --timeout <dur> (say: how long to wait for the reply, default 30m)

Flags (running):
  --cwd <dir>       workspace (default: current directory)
  --steps <n>       model calls per cycle (default 25)
  --think <chars>   thinking allowed per model call; past it the call is asked
                    again without thinking (default 3000, 0: no limit)
  --pause <dur>     rest between cycles, e.g. 30s, 5m (default 0)
  --cycles <n>      stop after n cycles in this run (default: never)
  --no-push         commit after each cycle but never push
  --branch <name>   work on this branch instead of quest/<name>, e.g. main (remembered)
  --push-every <n>  push the mission branch every n cycles (default 1)
  --no-detect       don't look for a local engine

Ctrl-C pauses after the current cycle; press it again to stop at once.`

// defaultThinkBudget bounds a quest call's thinking, in characters. Most
// calls think under 2000; the rare one that goes to 5000-8000 costs minutes
// of decode on a small machine (docs/TUNING.md, cycles 7-8).
const defaultThinkBudget = 3000

type questOptions struct {
	name, objective string
	as              string
	asJSON          bool
	timeout         time.Duration
	steps, cycles   int
	think           int
	pause           time.Duration
	noPush          bool
	branch          string
	pushEvery       int
	detect          bool
}

func runQuestCommand(args []string) error {
	opts := questOptions{detect: true, as: defaultOperator(), timeout: 30 * time.Minute, think: defaultThinkBudget}
	var positional []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		next := func() (string, error) {
			if i+1 >= len(args) {
				return "", fmt.Errorf("%s requires a value", a)
			}
			i++
			return args[i], nil
		}
		switch a {
		case "-h", "--help":
			fmt.Println(questUsage)
			return nil
		case "--cwd":
			v, err := next()
			if err != nil {
				return err
			}
			if err := os.Chdir(v); err != nil {
				return fmt.Errorf("--cwd: %w", err)
			}
		case "--steps", "--cycles":
			v, err := next()
			if err != nil {
				return err
			}
			n, err := strconv.Atoi(v)
			if err != nil || n <= 0 {
				return fmt.Errorf("%s expects a positive number", a)
			}
			if a == "--steps" {
				opts.steps = n
			} else {
				opts.cycles = n
			}
		case "--think":
			v, err := next()
			if err != nil {
				return err
			}
			n, err := strconv.Atoi(v)
			if err != nil || n < 0 {
				return fmt.Errorf("--think expects a number of characters (0: no limit)")
			}
			opts.think = n
		case "--pause":
			v, err := next()
			if err != nil {
				return err
			}
			d, err := time.ParseDuration(v)
			if err != nil {
				return fmt.Errorf("--pause: %w", err)
			}
			opts.pause = d
		case "--commit":
			// always on now; accepted for old scripts
		case "--no-push":
			opts.noPush = true
		case "--branch":
			v, err := next()
			if err != nil {
				return err
			}
			opts.branch = v
		case "--push-every":
			v, err := next()
			if err != nil {
				return err
			}
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 {
				return fmt.Errorf("--push-every needs a positive number")
			}
			opts.pushEvery = n
		case "--json":
			opts.asJSON = true
		case "--as":
			v, err := next()
			if err != nil {
				return err
			}
			opts.as = v
		case "--timeout":
			v, err := next()
			if err != nil {
				return err
			}
			d, err := time.ParseDuration(v)
			if err != nil {
				return fmt.Errorf("--timeout: %w", err)
			}
			opts.timeout = d
		case "--no-detect":
			opts.detect = false
		default:
			if strings.HasPrefix(a, "-") {
				return fmt.Errorf("unknown flag: %s", a)
			}
			positional = append(positional, a)
		}
	}

	workspace, err := os.Getwd()
	if err != nil {
		return err
	}
	if len(positional) == 0 {
		fmt.Println(questUsage)
		return nil
	}
	needName := func() (string, error) {
		if len(positional) < 2 {
			return "", fmt.Errorf("quest %s needs a quest name", positional[0])
		}
		return positional[1], nil
	}
	text := func() string { return strings.Join(positional[min(2, len(positional)):], " ") }
	switch positional[0] {
	case "list":
		return questList(workspace)
	case "attach":
		name, err := needName()
		if err != nil {
			return err
		}
		return questAttach(workspace, name, opts.as, opts.asJSON)
	case "say", "direct":
		name, err := needName()
		if err != nil {
			return err
		}
		if positional[0] == "say" && text() == "" {
			return fmt.Errorf("quest say needs a message")
		}
		return questOneShot(workspace, name, map[string]string{"type": positional[0], "text": text(), "from": opts.as}, opts.timeout)
	case "pause", "resume":
		name, err := needName()
		if err != nil {
			return err
		}
		return questOneShot(workspace, name, map[string]string{"type": positional[0], "from": opts.as}, time.Minute)
	case "status", "stop":
		if len(positional) < 2 {
			return fmt.Errorf("quest %s needs a quest name", positional[0])
		}
		q, err := quest.Load(workspace, positional[1])
		if err != nil {
			return err
		}
		if positional[0] == "stop" {
			if !q.State().Running() {
				fmt.Printf("quest %s is not running\n", q.Name)
				return nil
			}
			if err := q.RequestStop(); err != nil {
				return err
			}
			fmt.Printf("quest %s will pause after its current cycle\n", q.Name)
			return nil
		}
		printQuestStatus(q)
		return nil
	}

	opts.name = positional[0]
	if len(positional) > 1 {
		opts.objective = strings.Join(positional[1:], " ")
	}
	root, err := quest.RepoRoot(workspace)
	if err != nil {
		return err
	}
	return runQuest(root, opts)
}

func runQuest(workspace string, opts questOptions) error {
	q, err := quest.Load(workspace, opts.name)
	switch {
	case err != nil:
		if q, err = quest.Create(workspace, opts.name, opts.objective); err != nil {
			return err
		}
	case opts.objective != "" && opts.objective != q.Objective:
		return fmt.Errorf("quest %q already exists with another objective; resume it with: opencola quest %s", q.Name, q.Name)
	}
	if q.State().Running() {
		return fmt.Errorf("quest %s is already running (pid %d)", q.Name, q.State().PID)
	}
	if opts.branch != "" && opts.branch != q.Branch() {
		if err := q.SetBranch(opts.branch); err != nil {
			return err
		}
		fmt.Printf("quest %s now works on branch %s\n", q.Name, q.Branch())
	}

	setup := resolveEndpoint(opts.detect)
	if setup.active == nil {
		return fmt.Errorf("no model endpoint: start a local engine or set OPENAI_BASE_URL in ~/.opencolarc")
	}
	engine, _, _ := openProvider(setup.active)
	fmt.Printf("model: %s · %s\n", engine.Name(), engine.ModelName())
	// Every model call takes its turn in the machine-wide queue of this
	// engine, shared with the other quests, and reports its progress there.
	var main provider.Provider = engine
	baseURL := normalizeProviderBaseURL(setup.active.Provider, setup.active.BaseURL)
	slots := max(engineSlots(baseURL), 1)
	rec, err := transcript.Open(workspace, "quest", q.Name, map[string]any{
		"version": version, "provider": engine.Name(), "model": engine.ModelName(), "base_url": baseURL,
		"slots": slots, "mission": q.Mission(), "branch": q.Branch(), "max_steps": opts.steps,
	})
	if err != nil {
		fmt.Printf("transcript unavailable: %v\n", err)
	} else {
		fmt.Printf("transcript: %s\n", rec.Path())
		defer rec.Close(map[string]any{"cycles": q.State().Cycles})
	}
	if gate, err := llmq.New(engine, baseURL, slots, q.Name, workspace); err != nil {
		fmt.Printf("shared queue unavailable: %v\n", err)
	} else {
		gate.OnDone = func(t llmq.Ticket, err error) { rec.Event("engine_call", engineCallFields(t, err)) }
		main = gate
		fmt.Printf("queue: %d slot(s), shared with the other quests on this engine\n", slots)
	}

	// Each cycle re-checks the machine (installed tools, project files)
	// without the model; the card is logged whenever it changes.
	lastEnv := ""
	var runner *quest.Runner
	runner = &quest.Runner{
		Quest: q,
		FileList: func() string {
			return projectSummary(workspace, summaryMaxFiles, summaryMaxBytes)
		},
		NewAgent: func() *agent.Agent {
			card := probeEnvironment()
			env := card.Text()
			if env != lastEnv {
				rec.Event("environment", map[string]any{"text": env})
				lastEnv = env
			}
			ag := agent.New(main, tools.DefaultIn(workspace))
			ag.SetSystemPrompt(questSystemPrompt(workspace, card, runner.SystemContext()))
			ag.SetReasoningBudget(opts.think)
			return ag
		},
		Router:     lanes.NewRouter(main),
		Out:        os.Stdout,
		MaxSteps:   opts.steps,
		Pause:      opts.pause,
		MaxCycles:  opts.cycles,
		NoPush:     opts.noPush,
		Transcript: rec,
		PushEvery:  opts.pushEvery,
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stopAfterCycle := make(chan struct{})
	signals := make(chan os.Signal, 2)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(signals)
	go func() {
		<-signals
		fmt.Println("\nfinishing the current cycle; Ctrl-C again to stop at once")
		close(stopAfterCycle)
		<-signals
		cancel()
	}()

	err = runner.Run(ctx, stopAfterCycle)
	printQuestStatus(q)
	return err
}

func questList(workspace string) error { return questListTo(os.Stdout, workspace) }

func questListTo(w io.Writer, workspace string) error {
	quests := quest.List(workspace)
	if len(quests) == 0 {
		fmt.Fprintln(w, "no quests in this directory. Start one with: opencola quest <name> \"<objective>\"")
		return nil
	}
	for _, q := range quests {
		st := q.State()
		state := "paused"
		if st.Running() {
			state = "running"
		}
		fmt.Fprintf(w, "%-24s %-8s %4d cycles  %s\n", q.Name, state, st.Cycles, compactText(q.Objective, 60))
	}
	return nil
}

func printQuestStatus(q *quest.Quest) {
	st := q.State()
	state := "paused"
	if st.Running() {
		state = fmt.Sprintf("running (pid %d)", st.PID)
	}
	fmt.Printf("\nquest:     %s · %s\n", q.Name, state)
	fmt.Printf("objective: %s\n", q.Objective)
	if st.Cycles == 0 {
		fmt.Printf("no cycles yet\njournal:   %s\n", q.JournalPath())
		return
	}
	rate := 100 * st.Progress / st.Cycles
	fmt.Printf("cycles:    %d (%d judged as progress, %d%%; %d failed)\n", st.Cycles, st.Progress, rate, st.Failures)
	fmt.Printf("work:      %s of model time · %d calls · %s prompt tokens (%s cached) · %s generated\n",
		(time.Duration(st.Seconds) * time.Second).String(), st.ModelCalls,
		formatTokens(st.PromptTokens), formatTokens(st.CachedTokens), formatTokens(st.GeneratedTokens))
	if !st.LastCycle.IsZero() {
		fmt.Printf("last:      %s ago · %s\n", time.Since(st.LastCycle).Round(time.Second), compactText(st.LastDone, 120))
	}
	if notes := q.Notes(); notes != "" {
		fmt.Printf("notes:\n  %s\n", strings.ReplaceAll(compactLines(notes, 12), "\n", "\n  "))
	}
	fmt.Printf("journal:   %s\n", q.JournalPath())
}

func compactText(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > n {
		return s[:n-1] + "…"
	}
	return s
}

func compactLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = append(lines[:n], "…")
	}
	return strings.Join(lines, "\n")
}

func secondsBetween(a, b time.Time) float64 {
	if a.IsZero() || b.IsZero() || b.Before(a) {
		return 0
	}
	return float64(b.Sub(a).Milliseconds()) / 1000
}

// engineCallFields describes a finished call of the shared queue for a
// transcript.
func engineCallFields(t llmq.Ticket, err error) map[string]any {
	fields := map[string]any{
		"lane": t.Lane, "owner": t.Owner, "queued_s": secondsBetween(t.Queued, t.Started), "run_s": secondsBetween(t.Started, time.Now()),
		"ttft_s": secondsBetween(t.Started, t.FirstToken), "prompt_tokens": t.PromptTotal, "cached_tokens": t.PromptCached,
		"generated": t.Generated, "slot": t.Slot,
	}
	if err != nil {
		fields["error"] = err.Error()
	}
	return fields
}
