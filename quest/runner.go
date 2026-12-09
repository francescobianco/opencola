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
	"sync"
	"time"

	"github.com/francescobianco/opencola/agent"
	"github.com/francescobianco/opencola/lanes"
	"github.com/francescobianco/opencola/provider"
	"github.com/francescobianco/opencola/transcript"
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
	NoPush     bool          // never push the mission branch
	PushEvery  int           // push every n cycles (default 1)
	NotesLimit int           // characters of notes kept between cycles
	History    int           // recent cycles shown in the brief
	NoControl  bool          // don't open the control socket
	// FileList, when set, returns the project's file list for the brief. It
	// is kept out of the system prompt because it changes every cycle.
	FileList func() string
	// Transcript records the run (nil: none). See package transcript.
	Transcript *transcript.Writer

	mu       sync.Mutex // state.json, guidance, chat, pause
	ctl      *control
	guidance []string // operator messages not yet seen by a cycle
	chat     []chatTurn
	paused   bool
	resume   chan struct{}
	cycleNow int
}

type chatTurn struct{ who, text string }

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
	if r.PushEvery <= 0 {
		r.PushEvery = 1
	}
	if r.Out == nil {
		r.Out = io.Discard
	}
	r.resume = make(chan struct{}, 1)
}

// logf prints a line and sends it to attached clients.
func (r *Runner) logf(format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	fmt.Fprintln(r.Out, line)
	r.ctl.broadcast(Event{"type": "log", "text": line})
}

// updateLive changes state.json under the runner's lock.
func (r *Runner) updateLive(change func(*State)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	st := r.Quest.State()
	change(&st)
	_ = r.Quest.saveState(st)
}

func (r *Runner) activity(text string) {
	r.updateLive(func(s *State) { s.Activity, s.ActivityAt = text, time.Now() })
	r.ctl.broadcast(Event{"type": "activity", "text": text})
}

// ---- operator input --------------------------------------------------------

func (r *Runner) addGuidance(from, text string) {
	r.mu.Lock()
	r.guidance = append(r.guidance, from+": "+text)
	r.chat = append(r.chat, chatTurn{from, text})
	r.mu.Unlock()
	r.Quest.appendChat(from, text)
}

func (r *Runner) takeGuidance() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	g := r.guidance
	r.guidance = nil
	return g
}

func (r *Runner) recordChat(who, text string) {
	r.mu.Lock()
	r.chat = append(r.chat, chatTurn{who, text})
	if len(r.chat) > 12 {
		r.chat = r.chat[len(r.chat)-12:]
	}
	r.mu.Unlock()
	r.Quest.appendChat(who, text)
}

func (r *Runner) setDirection(text string) {
	_ = r.Quest.saveDirection(text)
	r.logf("direction: %s", orDash(text))
}

func (r *Runner) setPaused(p bool) {
	r.mu.Lock()
	r.paused = p
	r.mu.Unlock()
	r.updateLive(func(s *State) { s.Paused = p })
	if !p {
		select {
		case r.resume <- struct{}{}:
		default:
		}
	}
}

func (r *Runner) isPaused() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.paused
}

func (r *Runner) chatPrompt(from, text string) string {
	q := r.Quest
	var b strings.Builder
	fmt.Fprintf(&b, "Quest: %s\n", compact(q.Mission(), 1500))
	if d := q.Direction(); d != "" {
		fmt.Fprintf(&b, "Standing direction from the operator: %s\n", d)
	}
	fmt.Fprintf(&b, "\nQuest notes:\n%s\n", orDash(q.Notes()))
	if recent := q.RecentCycles(1); len(recent) > 0 {
		fmt.Fprintf(&b, "\nLast cycle:\n%s\n", compact(recent[0], 600))
	}
	st := q.State()
	fmt.Fprintf(&b, "\nRight now: %s\n", orDash(st.Activity))
	r.mu.Lock()
	turns := append([]chatTurn(nil), r.chat...)
	r.mu.Unlock()
	if len(turns) > 1 {
		b.WriteString("\nConversation so far:\n")
		for _, t := range turns[:len(turns)-1] {
			fmt.Fprintf(&b, "%s: %s\n", t.who, compact(t.text, 300))
		}
	}
	fmt.Fprintf(&b, "\n%s says: %s", from, text)
	return b.String()
}

func (r *Runner) hello() Event {
	q := r.Quest
	st := q.State()
	return Event{
		"type": "hello", "name": q.Name, "objective": q.Mission(), "branch": q.Branch(),
		"direction": q.Direction(), "paused": st.Paused, "cycles": st.Cycles,
		"progress": st.Progress, "activity": st.Activity, "notes": q.Notes(),
		"recent": q.RecentCycles(r.History),
	}
}

func (r *Runner) statusEvent() Event {
	st := r.Quest.State()
	return Event{
		"type": "status", "cycles": st.Cycles, "progress": st.Progress, "failures": st.Failures,
		"paused": st.Paused, "clients": st.Clients, "activity": st.Activity,
		"direction": r.Quest.Direction(), "prompt_tokens": st.PromptTokens,
		"cached_tokens": st.CachedTokens, "generated_tokens": st.GeneratedTokens,
		"model_seconds": int(st.Seconds),
	}
}

// ---- reports and briefs ----------------------------------------------------

// Report is the model's end-of-cycle summary.
type Report struct {
	Done   string
	Result string
	Next   string
	Notes  string // the rewritten quest notes, when the model gave them (H11)
	Raw    string
}

// ParseReport reads the DONE / RESULT / NEXT lines of a cycle's answer. It
// is lenient: whatever is missing falls back to the raw text.
func ParseReport(text string) Report {
	rep := Report{Raw: strings.TrimSpace(text)}
	// NOTES runs to the end of the answer and keeps its lines.
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		trimmed := strings.TrimSpace(strings.TrimLeft(line, "*#- "))
		if strings.HasPrefix(strings.ToUpper(trimmed), "NOTES:") {
			first := strings.TrimSpace(strings.TrimLeft(trimmed[6:], "* "))
			rep.Notes = strings.TrimSpace(first + "\n" + strings.Join(lines[i+1:], "\n"))
			lines = lines[:i]
			break
		}
	}
	var cur *string
	for _, line := range lines {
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

// SystemContext is the part of a quest's prompt that stays the same from one
// cycle to the next: the mission, how cycles work, the repository and the
// rules. It belongs in the system prompt, so that the engine can keep it in
// its prompt cache across cycles (H10). It changes only when QUEST.md does.
func (r *Runner) SystemContext() string {
	q := r.Quest
	var b strings.Builder
	fmt.Fprintf(&b, "QUEST (open-ended, never finished):\n%s\n\n", compact(q.Mission(), 3000))
	b.WriteString("You work on this quest in cycles. Each cycle is a fresh session that starts from the quest notes (your memory) and the recent cycles. There is no final state: in each cycle push the quest forward by one concrete, meaningful increment: write or improve code, run it, test an idea, or record a finding in a file.\n\n")
	remote := "it is not pushed anywhere (no origin)"
	if !r.NoPush && q.Remote() != "" {
		remote = "OpenCola pushes the branch to origin so the operators can follow it"
	}
	fmt.Fprintf(&b, "Repository: %s is a git repository on the branch %s. After each cycle OpenCola commits all your changes and the journal, and %s. Do not switch branches or rewrite history. The mission is defined in %s, which the operator may edit.\n\n", q.Workspace, q.Branch(), remote, MissionFile)
	fmt.Fprintf(&b, "Rules: work inside %s. Keep the increment small enough to finish in one cycle (at most %d tool steps). Leave things in a working state.\n\n", q.Workspace, max(r.MaxSteps-2, 1))
	// The final answer is decoded token by token on a small machine: every
	// line of it costs seconds, so it is kept to the report and the notes.
	fmt.Fprintf(&b, "Your final answer is only these lines, with nothing before them:\nDONE: <one line: what you did>\nRESULT: <one line: the outcome>\nNEXT: <one line: the most promising next step>\nNOTES:\n<the quest notes for the next cycle, at most %d characters: state of the work, key decisions, what works and what does not, open threads, operator wishes. Plain text, dense; no code, no commands.>", r.NotesLimit)
	return b.String()
}

// Brief is the user message that opens a cycle: only what changes from one
// cycle to the next.
func (r *Runner) Brief(cycle int, guidance []string) string {
	q := r.Quest
	var b strings.Builder
	fmt.Fprintf(&b, "This is cycle %d of the quest.\n\n", cycle)
	if d := q.Direction(); d != "" {
		fmt.Fprintf(&b, "Standing direction from the operator (follow it): %s\n\n", d)
	}
	if len(guidance) > 0 {
		b.WriteString("Messages from the operator since the last cycle (take them into account now):\n")
		for _, g := range guidance {
			b.WriteString("- " + compact(g, 500) + "\n")
		}
		b.WriteString("\n")
	}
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
	if r.FileList != nil {
		if files := r.FileList(); files != "" {
			b.WriteString(files + "\n\n")
		}
	}
	b.WriteString("Do this cycle's increment now, and end with DONE, RESULT, NEXT and NOTES.")
	return b.String()
}

// ---- the loop --------------------------------------------------------------

// Run executes cycles until ctx is cancelled, a stop is requested, or
// MaxCycles is reached. stopAfterCycle, when closed, ends the run after the
// cycle in progress. Operators can attach through the control socket.
func (r *Runner) Run(ctx context.Context, stopAfterCycle <-chan struct{}) error {
	r.defaults()
	q := r.Quest
	q.clearStop()
	Register(q.Workspace)
	if err := q.prepareRepo(); err != nil {
		return err
	}
	q.ignoreLiveFiles()
	remote := q.Remote()
	if r.NoPush {
		remote = ""
	}
	r.updateLive(func(s *State) { s.Branch, s.Remote = q.Branch(), remote })

	ctlCtx, stopCtl := context.WithCancel(ctx)
	defer stopCtl()
	socket := ""
	if !r.NoControl {
		if err := r.startControl(ctlCtx); err != nil {
			fmt.Fprintf(r.Out, "control socket unavailable: %v\n", err)
		} else {
			socket = SocketPath(q)
			defer r.ctl.close()
		}
	}
	r.updateLive(func(s *State) {
		s.PID, s.Paused, s.Clients, s.Activity, s.Control = os.Getpid(), false, 0, "starting", socket
	})
	defer r.updateLive(func(s *State) {
		s.PID, s.Paused, s.Clients, s.Activity, s.Control = 0, false, 0, "", ""
	})

	r.logf("quest %s: %s", q.Name, q.Objective)
	r.logf("journal: %s", q.JournalPath())
	r.logf("branch:  %s%s", q.Branch(), map[bool]string{true: " → " + remote, false: " (local only)"}[remote != ""])
	if socket != "" {
		r.logf("attach:  opencola quest attach %s", q.Name)
	}

	for run := 1; ; run++ {
		if ctx.Err() != nil {
			return nil
		}
		cycle := q.State().Cycles + 1
		if err := r.cycle(ctx, cycle); err != nil {
			if ctx.Err() != nil {
				r.logf("cycle %d interrupted", cycle)
				return nil
			}
			r.logf("cycle %d failed: %v", cycle, err)
		}

		if r.MaxCycles > 0 && run >= r.MaxCycles {
			return nil
		}
		if q.stopRequested() {
			q.clearStop()
			r.logf("stop requested: quest paused")
			return nil
		}
		if r.isPaused() {
			r.activity("paused: waiting for resume")
			r.logf("paused; send resume to continue")
			select {
			case <-r.resume:
				r.logf("resumed")
			case <-stopAfterCycle:
				return nil
			case <-ctx.Done():
				return nil
			}
			continue
		}
		select { // a pending stop wins over a zero pause
		case <-stopAfterCycle:
			r.logf("quest paused")
			return nil
		default:
		}
		if r.Pause > 0 {
			r.activity(fmt.Sprintf("resting %s before cycle %d", r.Pause, cycle+1))
		}
		select {
		case <-stopAfterCycle:
			r.logf("quest paused")
			return nil
		case <-ctx.Done():
			return nil
		case <-r.resume: // a resume while resting skips the rest
		case <-time.After(r.Pause):
		}
	}
}

type cycleStats struct {
	calls, prompt, cached, generated int
}

func (r *Runner) cycle(ctx context.Context, n int) error {
	q := r.Quest
	start := time.Now()
	r.mu.Lock()
	r.cycleNow = n
	r.mu.Unlock()
	r.updateLive(func(s *State) { s.CycleStarted = start })
	r.ctl.broadcast(Event{"type": "cycle_start", "cycle": n})
	r.logf("\n── cycle %d · %s ──", n, start.Format("15:04:05"))
	r.activity(fmt.Sprintf("cycle %d: thinking", n))

	guidance := r.takeGuidance()
	before := gitStatus(q.Workspace)
	ag := r.NewAgent()
	ag.SetMaxSteps(r.MaxSteps)

	var cs cycleStats
	brief := r.Brief(n, guidance)
	r.Transcript.Event("cycle_start", map[string]any{"cycle": n, "guidance": guidance, "brief_chars": len(brief)})
	text, runErr := ag.RunWithHooks(ctx, brief, r.Transcript.Hooks(brief, agent.RunHooks{
		OnCallEnd: func(step int, resp provider.Response, secs float64) {
			cs.calls++
			cs.prompt += resp.Usage.PromptTokens
			cs.cached += resp.Usage.CachedTokens
			cs.generated += resp.Usage.CompletionTokens
			r.Router.Stats.Record(lanes.Task, resp.Usage, secs, nil)
			r.updateLive(func(s *State) { // running totals, visible before the cycle ends
				s.ModelCalls++
				s.PromptTokens += resp.Usage.PromptTokens
				s.CachedTokens += resp.Usage.CachedTokens
				s.GeneratedTokens += resp.Usage.CompletionTokens
				s.Seconds += secs
			})
			r.activity(fmt.Sprintf("cycle %d: step %d done (%.0fs)", n, step, secs))
		},
		OnReasoningCut: func(step, chars int, secs float64) {
			r.logf("  ✂ step %d thought %d characters in %.0fs: asked again without thinking", step, chars, secs)
		},
		OnToolCall: func(step int, call provider.ToolCall) {
			r.logf("  ⚒ %s %s", call.Name, compact(call.Arguments, 100))
			r.activity(fmt.Sprintf("cycle %d: %s %s", n, call.Name, compact(call.Arguments, 60)))
		},
	}))
	elapsed := time.Since(start)
	changed := changedFiles(before, gitStatus(q.Workspace))

	addCycle := func(s *State) {
		s.Cycles = n
		s.LastCycle = time.Now()
	}
	if runErr != nil && ctx.Err() != nil {
		// Interrupted (the quest was stopped): the cycle is not counted and
		// will run again; its files stay and go into the next commit.
		_ = q.appendJournal(fmt.Sprintf("\n_Cycle %d interrupted after %s; it will run again._\n", n, elapsed.Round(time.Second)))
		return runErr
	}
	if runErr != nil {
		r.updateLive(func(s *State) { addCycle(s); s.Failures++ })
		_ = q.appendJournal(fmt.Sprintf("\n## Cycle %d · %s (%s)\n\n**Failed:** %s\n", n, start.Format("2006-01-02 15:04"), elapsed.Round(time.Second), runErr))
		if ctx.Err() == nil {
			r.checkpoint(n, "failed: "+firstLine(runErr.Error(), 50))
		}
		return runErr
	}
	rep := ParseReport(text)
	r.Transcript.Event("report", map[string]any{"cycle": n, "done": rep.Done, "result": rep.Result, "next": rep.Next, "files": changed, "secs": elapsed.Seconds(), "calls": cs.calls})

	r.activity(fmt.Sprintf("cycle %d: judging progress", n))
	progress, madeProgress := "unknown", false
	if res, err := r.Router.Oracle(ctx, lanes.OracleRequest{
		Question: "Did this cycle produce concrete progress on the quest (new or improved working code, a measured result, or a real finding), rather than only planning or failing?",
		Context:  fmt.Sprintf("Quest: %s\n\nCycle report:\nDONE: %s\nRESULT: %s\nFiles changed: %s", compact(q.Mission(), 1000), rep.Done, rep.Result, listOrNone(changed)),
	}); err == nil {
		progress = res.Answer
		if res.Confidence != nil {
			progress += fmt.Sprintf(" (%.2f)", *res.Confidence)
		}
		madeProgress = res.Answer == "yes"
		r.Transcript.Event("oracle", map[string]any{"cycle": n, "question": "progress", "answer": res.Answer, "confidence": res.Confidence})
	}

	if rep.Notes != "" {
		// The model rewrote its memory in its final answer (H11): no extra
		// call that would read the whole context again.
		_ = q.saveNotes(truncate(rep.Notes, r.NotesLimit))
		r.Transcript.Event("notes", map[string]any{"cycle": n, "chars": len(rep.Notes), "source": "final answer", "text": rep.Notes})
	} else {
		r.updateNotes(ctx, n, rep, changed, guidance)
	}

	operator := ""
	if len(guidance) > 0 {
		operator = "**Operator:** " + strings.Join(guidance, " · ") + "\n\n"
	}
	entry := fmt.Sprintf("\n## Cycle %d · %s (%s)\n\n%s**Done:** %s\n\n**Result:** %s\n\n**Next:** %s\n\nProgress: %s · files: %s · %d model calls · %d prompt tokens (%d cached) · %d generated\n",
		n, start.Format("2006-01-02 15:04"), elapsed.Round(time.Second), operator,
		orDash(rep.Done), orDash(rep.Result), orDash(rep.Next),
		progress, listOrNone(changed), cs.calls, cs.prompt, cs.cached, cs.generated)
	if err := q.appendJournal(entry); err != nil {
		return err
	}
	r.updateLive(func(s *State) {
		addCycle(s)
		s.LastDone = rep.Done
		if madeProgress {
			s.Progress++
		}
	})

	r.checkpoint(n, firstLine(rep.Done, 60))

	r.ctl.broadcast(Event{"type": "report", "cycle": n, "done": rep.Done, "result": rep.Result, "next": rep.Next,
		"progress": progress, "files": changed, "seconds": int(elapsed.Seconds())})
	r.logf("  done:     %s\n  result:   %s\n  next:     %s\n  progress: %s · %d files changed · %s",
		compact(rep.Done, 200), compact(rep.Result, 200), compact(rep.Next, 200), progress, len(changed), elapsed.Round(time.Second))
	r.activity(fmt.Sprintf("cycle %d finished", n))
	r.Transcript.Event("cycle_end", map[string]any{"cycle": n, "secs": time.Since(start).Seconds(), "progress": progress})
	return nil
}

// updateNotes asks the model for new notes in a separate call, when the
// final answer did not carry them.
func (r *Runner) updateNotes(ctx context.Context, n int, rep Report, changed, guidance []string) {
	q := r.Quest
	r.activity(fmt.Sprintf("cycle %d: updating notes", n))
	if notes, err := r.Router.Infer(ctx, lanes.InferRequest{
		System:    "You maintain the memory of an endless software project. Be dense and factual.",
		Prompt:    r.notesPrompt(rep, changed, guidance),
		MaxTokens: r.NotesLimit / 3,
		Thinking:  boolPtr(false),
	}); err == nil && strings.TrimSpace(notes.Text) != "" {
		_ = q.saveNotes(truncate(notes.Text, r.NotesLimit))
		r.Transcript.Event("notes", map[string]any{"cycle": n, "chars": len(notes.Text), "text": notes.Text})
	}
}

func (r *Runner) notesPrompt(rep Report, changed, guidance []string) string {
	op := ""
	if d := r.Quest.Direction(); d != "" {
		op += "Standing direction from the operator: " + d + "\n"
	}
	if len(guidance) > 0 {
		op += "Operator messages this cycle: " + strings.Join(guidance, " · ") + "\n"
	}
	return fmt.Sprintf("Quest: %s\n%s\nCurrent notes:\n%s\n\nLatest cycle:\nDONE: %s\nRESULT: %s\nNEXT: %s\nFiles changed: %s\n\n"+
		"Rewrite the notes in at most %d characters. Keep: current state of the work, key decisions, what works and what does not, open threads, the next ideas, and any operator wishes. Plain text, no preamble.",
		compact(r.Quest.Mission(), 1500), op, orDash(r.Quest.Notes()), rep.Done, rep.Result, rep.Next, listOrNone(changed), r.NotesLimit)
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

// checkpoint commits the cycle's work and journal, and pushes the mission
// branch every PushEvery cycles. Failures are logged, never fatal.
func (r *Runner) checkpoint(n int, summary string) {
	q := r.Quest
	r.activity(fmt.Sprintf("cycle %d: committing", n))
	committed, err := q.commitAll(fmt.Sprintf("quest(%s): cycle %d: %s", q.Name, n, summary))
	r.Transcript.Event("commit", map[string]any{"cycle": n, "committed": committed, "error": errString(err)})
	if err != nil {
		r.logf("  commit failed: %v", err)
		return
	}
	if committed {
		r.updateLive(func(s *State) { s.Commits++ })
	}
	if r.NoPush || q.Remote() == "" || n%r.PushEvery != 0 {
		return
	}
	r.activity(fmt.Sprintf("cycle %d: pushing %s", n, q.Branch()))
	pushStart := time.Now()
	err = q.push()
	r.Transcript.Event("push", map[string]any{"cycle": n, "secs": time.Since(pushStart).Seconds(), "error": errString(err)})
	if err != nil {
		r.logf("  push failed: %v", err)
		r.updateLive(func(s *State) { s.PushErr = err.Error() })
		return
	}
	r.updateLive(func(s *State) { s.LastPush, s.PushErr = time.Now(), "" })
	r.logf("  pushed %s", q.Branch())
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

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
