package quest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/francescobianco/opencola/agent"
	"github.com/francescobianco/opencola/lanes"
	"github.com/francescobianco/opencola/provider"
)

// Runner drives a quest cycle after cycle.
type Runner struct {
	Quest *Quest
	// NewAgent returns a fresh agent for one cycle (tools, system prompt and
	// provider already set).
	NewAgent func() *agent.Agent
	Router   *lanes.Router
	Out      io.Writer

	MaxSteps   int           // model calls per cycle
	Pause      time.Duration // rest between cycles
	MaxCycles  int           // stop after this many cycles in this run; 0 = never
	Commit     bool          // commit the workspace after each cycle (git)
	NotesLimit int           // characters of notes kept between cycles
	History    int           // recent cycles shown in the brief
}

func (r *Runner) defaults() {
	if r.MaxSteps <= 0 {
		r.MaxSteps = 25
	}
	if r.NotesLimit <= 0 {
		r.NotesLimit = 1500
	}
	if r.History <= 0 {
		r.History = 3
	}
	if r.Out == nil {
		r.Out = io.Discard
	}
}

// Report is the model's end-of-cycle summary.
type Report struct {
	Done   string
	Result string
	Next   string
	Raw    string
}

// ParseReport reads the DONE / RESULT / NEXT lines of a cycle's answer. It
// is lenient: whatever is missing falls back to the raw text.
func ParseReport(text string) Report {
	rep := Report{Raw: strings.TrimSpace(text)}
	var cur *string
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(strings.TrimLeft(line, "*#- "))
		upper := strings.ToUpper(trimmed)
		switch {
		case strings.HasPrefix(upper, "DONE:"):
			cur = &rep.Done
			*cur = strings.TrimSpace(strings.TrimLeft(trimmed[5:], "* "))
		case strings.HasPrefix(upper, "RESULT:"):
			cur = &rep.Result
			*cur = strings.TrimSpace(strings.TrimLeft(trimmed[7:], "* "))
		case strings.HasPrefix(upper, "NEXT:"):
			cur = &rep.Next
			*cur = strings.TrimSpace(strings.TrimLeft(trimmed[5:], "* "))
		default:
			if cur != nil && trimmed != "" {
				*cur += " " + trimmed
			}
		}
	}
	if rep.Done == "" {
		rep.Done = firstLine(rep.Raw, 300)
	}
	return rep
}

// Brief is the user message that opens a cycle.
func (r *Runner) Brief(cycle int) string {
	q := r.Quest
	var b strings.Builder
	fmt.Fprintf(&b, "QUEST (open-ended, never finished): %s\n\n", q.Objective)
	fmt.Fprintf(&b, "This is cycle %d. There is no final state. Your job in this cycle is to push the quest forward by one concrete, meaningful increment: write or improve code, run it, test an idea, or record a finding in a file.\n\n", cycle)
	notes := q.Notes()
	if notes == "" {
		notes = "(none yet: this is the beginning. Start by laying out a plan and a first piece of work in files.)"
	}
	fmt.Fprintf(&b, "Quest notes, your memory from earlier cycles:\n%s\n\n", notes)
	if recent := q.RecentCycles(r.History); len(recent) > 0 {
		b.WriteString("Recent cycles:\n")
		for _, e := range recent {
			b.WriteString("- " + compact(e, 400) + "\n")
		}
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "Rules: work inside %s. Keep the increment small enough to finish in this cycle (at most %d tool steps). Leave things in a working state.\n", q.Workspace, r.MaxSteps-2)
	b.WriteString("End your final answer with exactly these three lines:\nDONE: <what you did>\nRESULT: <what you observed, the outcome>\nNEXT: <the most promising next step>")
	return b.String()
}

// Run executes cycles until ctx is cancelled, a stop is requested, or
// MaxCycles is reached. stopAfterCycle, when closed, ends the run after the
// cycle in progress.
func (r *Runner) Run(ctx context.Context, stopAfterCycle <-chan struct{}) error {
	r.defaults()
	q := r.Quest
	q.clearStop()

	st := q.State()
	st.PID = os.Getpid()
	_ = q.saveState(st)
	defer func() {
		s := q.State()
		s.PID = 0
		_ = q.saveState(s)
	}()

	fmt.Fprintf(r.Out, "quest %s: %s\n", q.Name, q.Objective)
	fmt.Fprintf(r.Out, "journal: %s\n", q.JournalPath())

	for run := 1; ; run++ {
		if err := ctx.Err(); err != nil {
			return nil
		}
		st = q.State()
		cycle := st.Cycles + 1
		if err := r.cycle(ctx, cycle); err != nil {
			if ctx.Err() != nil {
				fmt.Fprintf(r.Out, "cycle %d interrupted\n", cycle)
				return nil
			}
			fmt.Fprintf(r.Out, "cycle %d failed: %v\n", cycle, err)
		}

		if r.MaxCycles > 0 && run >= r.MaxCycles {
			return nil
		}
		if q.stopRequested() {
			q.clearStop()
			fmt.Fprintln(r.Out, "stop requested: quest paused")
			return nil
		}
		select {
		case <-stopAfterCycle:
			fmt.Fprintln(r.Out, "quest paused")
			return nil
		case <-ctx.Done():
			return nil
		case <-time.After(r.Pause):
		}
	}
}

type cycleStats struct {
	calls, prompt, cached, generated int
	tools                            []string
}

func (r *Runner) cycle(ctx context.Context, n int) error {
	q := r.Quest
	start := time.Now()
	fmt.Fprintf(r.Out, "\n── cycle %d · %s ──\n", n, start.Format("15:04:05"))

	before := gitStatus(q.Workspace)
	ag := r.NewAgent()
	ag.SetMaxSteps(r.MaxSteps)

	var cs cycleStats
	text, runErr := ag.RunWithHooks(ctx, r.Brief(n), agent.RunHooks{
		OnCallEnd: func(step int, resp provider.Response, secs float64) {
			cs.calls++
			cs.prompt += resp.Usage.PromptTokens
			cs.cached += resp.Usage.CachedTokens
			cs.generated += resp.Usage.CompletionTokens
			r.Router.Stats.Record(lanes.Task, resp.Usage, secs, nil)
		},
		OnToolCall: func(step int, call provider.ToolCall) {
			cs.tools = append(cs.tools, call.Name)
			fmt.Fprintf(r.Out, "  ⚒ %s %s\n", call.Name, compact(call.Arguments, 100))
		},
	})
	elapsed := time.Since(start)
	changed := changedFiles(before, gitStatus(q.Workspace))

	st := q.State()
	st.Cycles = n
	st.LastCycle = time.Now()
	st.Seconds += elapsed.Seconds()
	st.ModelCalls += cs.calls
	st.PromptTokens += cs.prompt
	st.CachedTokens += cs.cached
	st.GeneratedTokens += cs.generated

	if runErr != nil {
		st.Failures++
		_ = q.saveState(st)
		_ = q.appendJournal(fmt.Sprintf("\n## Cycle %d · %s (%s)\n\n**Failed:** %s\n", n, start.Format("2006-01-02 15:04"), elapsed.Round(time.Second), runErr))
		return runErr
	}

	rep := ParseReport(text)
	st.LastDone = rep.Done

	// One-token oracle: was this real progress?
	progress := "unknown"
	if res, err := r.Router.Oracle(ctx, lanes.OracleRequest{
		Question: "Did this cycle produce concrete progress on the quest (new or improved working code, a measured result, or a real finding), rather than only planning or failing?",
		Context:  fmt.Sprintf("Quest: %s\n\nCycle report:\nDONE: %s\nRESULT: %s\nFiles changed: %s", q.Objective, rep.Done, rep.Result, listOrNone(changed)),
	}); err == nil {
		progress = res.Answer
		if res.Confidence != nil {
			progress += fmt.Sprintf(" (%.2f)", *res.Confidence)
		}
		if res.Answer == "yes" {
			st.Progress++
		}
	}

	// The model rewrites the quest's memory.
	if notes, err := r.Router.Infer(ctx, lanes.InferRequest{
		System:    "You maintain the memory of an endless software project. Be dense and factual.",
		Prompt:    r.notesPrompt(rep, changed),
		MaxTokens: r.NotesLimit / 3,
		Thinking:  boolPtr(false),
	}); err == nil && strings.TrimSpace(notes.Text) != "" {
		_ = q.saveNotes(truncate(notes.Text, r.NotesLimit))
	}

	entry := fmt.Sprintf("\n## Cycle %d · %s (%s)\n\n**Done:** %s\n\n**Result:** %s\n\n**Next:** %s\n\nProgress: %s · files: %s · %d model calls · %d prompt tokens (%d cached) · %d generated\n",
		n, start.Format("2006-01-02 15:04"), elapsed.Round(time.Second),
		orDash(rep.Done), orDash(rep.Result), orDash(rep.Next),
		progress, listOrNone(changed), cs.calls, cs.prompt, cs.cached, cs.generated)
	if err := q.appendJournal(entry); err != nil {
		return err
	}
	if err := q.saveState(st); err != nil {
		return err
	}

	if r.Commit && len(changed) > 0 {
		if err := gitCommit(q.Workspace, fmt.Sprintf("quest(%s): cycle %d: %s", q.Name, n, firstLine(rep.Done, 60))); err != nil {
			fmt.Fprintf(r.Out, "  commit failed: %v\n", err)
		}
	}

	fmt.Fprintf(r.Out, "  done:     %s\n  result:   %s\n  next:     %s\n  progress: %s · %d files changed · %s\n",
		compact(rep.Done, 200), compact(rep.Result, 200), compact(rep.Next, 200), progress, len(changed), elapsed.Round(time.Second))
	return nil
}

func (r *Runner) notesPrompt(rep Report, changed []string) string {
	return fmt.Sprintf("Quest: %s\n\nCurrent notes:\n%s\n\nLatest cycle:\nDONE: %s\nRESULT: %s\nNEXT: %s\nFiles changed: %s\n\n"+
		"Rewrite the notes in at most %d characters. Keep: current state of the work, key decisions, what works and what does not, open threads, the next ideas. Plain text, no preamble.",
		r.Quest.Objective, orDash(r.Quest.Notes()), rep.Done, rep.Result, rep.Next, listOrNone(changed), r.NotesLimit)
}

// ---- workspace helpers -----------------------------------------------------

// gitStatus maps each path git reports as changed or untracked to a hash of
// its content ("" when deleted), or returns nil outside a git repository.
func gitStatus(dir string) map[string]string {
	out, err := exec.Command("git", "-C", dir, "status", "--porcelain", "--untracked-files=all").Output()
	if err != nil {
		return nil
	}
	m := map[string]string{}
	for _, line := range strings.Split(string(out), "\n") {
		if len(line) <= 3 {
			continue
		}
		path := strings.TrimSpace(line[3:])
		if _, after, ok := strings.Cut(path, " -> "); ok {
			path = after // renames
		}
		m[path] = fileHash(filepath.Join(dir, path))
	}
	return m
}

func fileHash(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:8])
}

// changedFiles lists paths whose content changed during the cycle, leaving
// out the quest's own data directory.
func changedFiles(before, after map[string]string) []string {
	var out []string
	for path, h := range after {
		if strings.HasPrefix(path, ".opencola/") {
			continue
		}
		if prev, ok := before[path]; !ok || prev != h {
			out = append(out, path)
		}
	}
	for path := range before {
		if _, ok := after[path]; !ok && !strings.HasPrefix(path, ".opencola/") {
			out = append(out, path) // committed or reverted during the cycle
		}
	}
	sort.Strings(out)
	return out
}

func gitCommit(dir, message string) error {
	if out, err := exec.Command("git", "-C", dir, "add", "-A").CombinedOutput(); err != nil {
		return fmt.Errorf("git add: %s", strings.TrimSpace(string(out)))
	}
	if out, err := exec.Command("git", "-C", dir, "commit", "-q", "-m", message).CombinedOutput(); err != nil {
		return fmt.Errorf("git commit: %s", strings.TrimSpace(string(out)))
	}
	return nil
}

// ---- text helpers ----------------------------------------------------------

func compact(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > n {
		return s[:n-1] + "…"
	}
	return s
}

func firstLine(s string, n int) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return compact(line, n)
}

func truncate(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		return s[:n]
	}
	return s
}

func orDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "—"
	}
	return s
}

func listOrNone(xs []string) string {
	if len(xs) == 0 {
		return "none"
	}
	if len(xs) > 8 {
		return strings.Join(xs[:8], ", ") + fmt.Sprintf(" (+%d)", len(xs)-8)
	}
	return strings.Join(xs, ", ")
}

func boolPtr(b bool) *bool { return &b }
