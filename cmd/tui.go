package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/francescobianco/opencola/agent"
	"github.com/francescobianco/opencola/config"
	"github.com/francescobianco/opencola/llmq"
	"github.com/francescobianco/opencola/provider"
	"github.com/francescobianco/opencola/transcript"
	"golang.org/x/term"
)

// The TUI is continuous: the input line is always there and always takes
// keys, also while the model answers. What is sent while a run is in
// progress waits in a queue, shown above the input, and runs in order.
//
// Screen layout, bottom up:
//
//	status bar          the last row
//	input line(s)       with the model menu when open
//	queued messages     dimmed, one row each
//	output              everything above: a scroll region; its last row is
//	                    the line being written
//
// Three actors share the terminal under terminalMu: the editor (keys), the
// runner (one queued message at a time) and the spinner. Lock order:
// input.mu, then terminalMu, then queueMu or spinnerMu.

// Lane colours in the flow.
var laneStyle = map[string]string{
	"task":   "\033[38;5;75m",  // blue
	"tool":   "\033[38;5;80m",  // cyan
	"queue":  "\033[38;5;178m", // amber
	"oracle": "\033[38;5;141m", // violet
	"decide": "\033[38;5;141m",
	"infer":  "\033[38;5;141m",
	"error":  "\033[38;5;203m", // red
	"done":   "\033[38;5;71m",  // green
	"you":    "\033[1;97m",
	"info":   "\033[2m",
}

func runAgentMode(initialPrompt string, detect, resume bool) error {
	setup := resolveEndpoint(detect)
	ag := agent.New(nil, defaultTools())
	// The system prompt (environment card, project files) is computed in the
	// background and set at the first prompt: startup stays instant.
	go systemPrompt()

	t := &TUI{
		ag:          ag,
		cfg:         setup.cfg,
		cfgPath:     setup.cfgPath,
		envCfg:      setup.envCfg,
		envPath:     setup.envPath,
		ctx:         context.Background(),
		input:       NewInputReader(),
		spinnerDone: make(chan struct{}),
		wake:        make(chan struct{}, 1),
		quit:        make(chan struct{}),
	}
	t.persist = newPersister()
	if setup.active != nil {
		t.connect(setup.active)
	}
	t.input.LoadHistory(config.DefaultHistoryPath())
	defer t.input.SaveHistory(config.DefaultHistoryPath())

	// Raw mode for the whole session: no echo, keys one by one, Ctrl-C as a
	// key. Every write ends lines with \r\n.
	fd := int(os.Stdin.Fd())
	if term.IsTerminal(fd) {
		if state, err := term.MakeRaw(fd); err == nil {
			defer term.Restore(fd, state)
		}
	}
	fmt.Print("\x1b[>1u") // kitty keyboard protocol: shift+enter
	defer fmt.Print("\x1b[<1u")

	t.input.redraw = t.redrawHeld
	t.input.onEscape = t.onEscape
	t.input.say = t.say

	t.renderInitialLayout(true)
	if resume {
		t.resume()
	}
	t.startSpinner()
	defer t.stopSpinner()
	go t.watchResize()
	go t.watchEngine()
	go t.runner()
	go t.editor()
	if p := strings.TrimSpace(initialPrompt); p != "" {
		t.submit(p)
	}

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM, syscall.SIGHUP)
	select {
	case <-t.quit:
	case <-sig:
	}
	t.cancelRun()
	t.saveEngineCache()
	t.transcript.Close(nil)
	t.printGoodbye()
	return nil
}

// ---- layout ----------------------------------------------------------------

// renderInitialLayout clears the screen and draws the banner just above the
// input line.
func (t *TUI) renderInitialLayout(showBanner bool) {
	height, width := getTerminalHeight(), getTerminalWidth()
	terminalMu.Lock()
	fmt.Print("\033[r\033[2J\033[H")
	t.regionBottom = max(height-2, 1)
	fmt.Printf("\033[1;%dr", t.regionBottom)
	if showBanner {
		hint := "type /help for a list of commands"
		if !t.ag.IsConnected() {
			hint = "no model endpoint: set OPENAI_BASE_URL in ~/.opencolarc, /help for commands"
		}
		var banner []string
		for _, text := range []string{"OpenCola the coding agent for models on your machine", author, hint} {
			banner = append(banner, wrapWords(text, width, 0)...)
		}
		banner[0] = strings.Replace(banner[0], "OpenCola", "\033[1;97mOpenCola\033[0m", 1)
		// The banner ends one blank line above the line being written.
		fmt.Printf("\033[%d;1H", max(t.regionBottom-len(banner)-1, 1))
		for _, l := range banner {
			fmt.Print(l + "\r\n")
		}
	}
	terminalMu.Unlock()
	t.relayout()
	t.renderStatusBar()
}

// relayout lays the bottom panel out again, from outside the editor.
func (t *TUI) relayout() {
	t.input.mu.Lock()
	defer t.input.mu.Unlock()
	t.redrawHeld()
}

// redrawHeld lays the panel out; the caller holds input.mu (the editor,
// while it handles a key).
func (t *TUI) redrawHeld() {
	terminalMu.Lock()
	defer terminalMu.Unlock()
	t.layoutLocked()
}

// layoutLocked fits the scroll region above the panel (queued messages and
// input), moving the output instead of covering it when the panel grows,
// and draws the panel.
func (t *TUI) layoutLocked() {
	height, width := getTerminalHeight(), getTerminalWidth()
	queued := t.queueLines(width)
	panel := len(queued) + t.input.rowsNeeded(width)
	panel = min(panel, max(height-3, 1))
	bottom := max(height-1-panel, 1)
	if t.regionBottom == 0 {
		t.regionBottom = bottom
	}
	switch {
	case bottom < t.regionBottom:
		// The panel grows: scroll the output up, so that its last lines
		// stay visible above the panel and the line being written stays
		// the region's last row.
		fmt.Printf("\033[1;%dr\033[%d;1H", t.regionBottom, t.regionBottom)
		fmt.Print(strings.Repeat("\n", t.regionBottom-bottom))
	case bottom > t.regionBottom:
		// The panel shrinks: clear the rows it leaves and scroll the output
		// down onto them.
		for row := t.regionBottom + 1; row <= bottom; row++ {
			fmt.Printf("\033[%d;1H\033[2K", row)
		}
		fmt.Printf("\033[1;%dr\033[%dT", bottom, bottom-t.regionBottom)
	}
	t.regionBottom = bottom
	fmt.Printf("\033[1;%dr", bottom)

	for row := bottom + 1; row < height; row++ {
		fmt.Printf("\033[%d;1H\033[2K", row)
	}
	for i, q := range queued {
		fmt.Printf("\033[%d;1H\033[2m%s\033[0m", bottom+1+i, q)
	}
	t.input.SetPromptRow(height - 1)
	t.input.renderedRows, t.input.renderedModelRows = 0, 0
	t.input.renderLineLocked()
}

// queueLines are the panel rows for the queued messages.
func (t *TUI) queueLines(width int) []string {
	t.queueMu.Lock()
	defer t.queueMu.Unlock()
	var lines []string
	for i, q := range t.queue {
		if i == 3 && len(t.queue) > 4 {
			lines = append(lines, fmt.Sprintf("  … and %d more queued", len(t.queue)-3))
			break
		}
		lines = append(lines, truncateWidth("  queued: "+strings.Join(strings.Fields(q), " "), width))
	}
	return lines
}

// cursorToInputLocked puts the cursor back where the input line left it.
func (t *TUI) cursorToInputLocked() {
	if t.input.cursorRow > 0 {
		fmt.Printf("\033[%d;%dH", t.input.cursorRow, t.input.cursorCol)
	}
}

// reserveStatusLine re-applies the scroll region (setting it homes the
// cursor: callers save and restore it).
func (t *TUI) reserveStatusLine() {
	if t.regionBottom > 0 {
		fmt.Printf("\033[1;%dr", t.regionBottom)
	}
}

// ---- output ----------------------------------------------------------------

// renderEventLog prints an untagged event line.
func (t *TUI) renderEventLog(message string) { t.event("info", message) }

// event prints a timestamped line tagged with its lane; long lines continue
// under the text.
func (t *TUI) event(lane, message string) {
	t.endStreamLine()
	ts := time.Now().Format("15:04:05")
	tag := fmt.Sprintf("%-6s", lane)
	prefix := ts + " " + tag + " "
	f := newFlow(getTerminalWidth(), len(prefix))
	text := f.Write(prefix+message) + f.Flush()
	text = strings.Replace(text, tag, laneStyle[lane]+tag+"\033[0m", 1)
	text = "\033[2m" + ts + "\033[0m" + strings.TrimPrefix(text, ts)
	terminalMu.Lock()
	fmt.Printf("\033[%d;1H\033[2K%s\r\n", t.regionBottom, text)
	t.cursorToInputLocked()
	terminalMu.Unlock()
}

// say prints plain text into the flow (command output).
func (t *TUI) say(text string) {
	text = strings.TrimRight(text, "\n")
	if strings.TrimSpace(text) == "" {
		return
	}
	t.endStreamLine()
	f := newFlow(getTerminalWidth(), 0)
	out := f.Write(text) + f.Flush()
	terminalMu.Lock()
	fmt.Printf("\033[%d;1H\033[2K%s\r\n", t.regionBottom, out)
	t.cursorToInputLocked()
	terminalMu.Unlock()
}

// printBlock prints a whole answer that was not streamed.
func (t *TUI) printBlock(text string) { t.say(text) }

// ---- editor and runner -----------------------------------------------------

// editor reads lines forever; each one is submitted.
func (t *TUI) editor() {
	for {
		line, err := t.input.ReadLineWith(t.keyReader())
		switch {
		case err == errInterrupt:
			t.onCtrlC()
		case err != nil:
			t.requestQuit()
			return
		default:
			t.submit(line)
		}
	}
}

// keyReader is the editor's view of the keyboard: while a command reads
// keys itself (the API key), they go to it instead.
func (t *TUI) keyReader() runeReader { return editorKeys{t} }

type editorKeys struct{ t *TUI }

func (e editorKeys) ReadRune() (rune, int, error) {
	for {
		c, n, err := keys().ReadRune()
		if err != nil {
			return c, n, err
		}
		if ch := e.t.takenKeys(); ch != nil {
			ch <- c
			continue
		}
		return c, n, nil
	}
}

func (e editorKeys) ReadRuneTimeout(d time.Duration) (rune, bool, error) {
	return keys().ReadRuneTimeout(d)
}

func (t *TUI) takenKeys() chan rune {
	t.queueMu.Lock()
	defer t.queueMu.Unlock()
	return t.keyTaker
}

// submit handles a line from the editor: quitting at once, everything else
// through the queue.
func (t *TUI) submit(line string) {
	line = strings.TrimSpace(line)
	if line == "" {
		return
	}
	switch strings.ToLower(line) {
	case "quit", "exit", "/exit", "/quit", ":q", ":q!", ":wq":
		t.requestQuit()
		return
	}
	t.queueMu.Lock()
	t.queue = append(t.queue, line)
	t.queueMu.Unlock()
	t.relayout()
	t.renderStatusBar()
	select {
	case t.wake <- struct{}{}:
	default:
	}
}

// runner executes queued lines one at a time.
func (t *TUI) runner() {
	for {
		select {
		case <-t.quit:
			return
		case <-t.wake:
		}
		for {
			t.queueMu.Lock()
			if len(t.queue) == 0 {
				t.queueMu.Unlock()
				break
			}
			line := t.queue[0]
			t.queue = t.queue[1:]
			t.queueMu.Unlock()
			t.relayout()
			t.execute(line)
			select {
			case <-t.quit:
				return
			default:
			}
		}
	}
}

// execute runs one line: a command, or a prompt for the model.
func (t *TUI) execute(line string) {
	t.event("you", line)
	if strings.HasPrefix(line, "/") || strings.ToLower(line) == "clear" {
		if strings.ToLower(line) == "clear" {
			line = "/clear"
		}
		if t.handleCommand(line) {
			t.requestQuit()
		}
		t.renderStatusBar()
		return
	}
	t.runPrompt(line)
}

// runPrompt is one agent run, streamed into the flow.
func (t *TUI) runPrompt(line string) {
	t.enableSpinner()
	t.beginRun()
	t.setPhase("starting")
	started := time.Now()
	if len(t.ag.Messages()) == 0 {
		t.ag.SetSystemPrompt(systemPrompt())
	}
	rec := t.transcriptWriter()
	t.waitForModel()
	ctx, cancel := context.WithCancel(t.ctx)
	t.queueMu.Lock()
	t.runCancel = cancel
	t.queueMu.Unlock()

	output, err := t.ag.RunWithHooks(ctx, line, rec.Hooks(line, agent.RunHooks{
		OnCallStart: func(step int, msgs []provider.Message) {
			t.setPhase("waiting for the model")
			label := t.ag.ModelName()
			if step > 1 {
				label = fmt.Sprintf("step %d · %s", step, label)
			}
			t.event("task", label)
		},
		OnReasoning: func(d string) { t.setPhase("thinking"); t.countToken(); t.streamWrite(d, 1) },
		OnContent:   func(d string) { t.setPhase("writing"); t.countToken(); t.streamWrite(d, 2) },
		OnToolCall: func(step int, call provider.ToolCall) {
			t.setPhase("running " + call.Name)
			t.event("tool", call.Name+"  "+toolArgsSummary(call.Arguments))
		},
		OnToolResult: func(step int, call provider.ToolCall, out string, failed bool, secs float64) {
			t.event(toolLane(failed), toolResultSummary(out, failed, secs))
		},
		OnUsage: t.recordUsage,
	}))
	interrupted := ctx.Err() != nil
	cancel()
	t.queueMu.Lock()
	t.runCancel = nil
	t.queueMu.Unlock()
	rec.Event("run_end", map[string]any{"secs": time.Since(started).Seconds(), "error": errText(err), "answer": transcript.Clip(output), "interrupted": interrupted})
	t.disableSpinner()
	t.setPhase("")
	t.endStreamLine()
	switch {
	case interrupted:
		t.event("error", fmt.Sprintf("interrupted after %.1fs", time.Since(started).Seconds()))
	case err != nil:
		t.event("error", err.Error())
	default:
		if !t.streamed && output != "" {
			t.printBlock(output)
		}
		t.event("done", strings.TrimPrefix(t.usageSummary(time.Since(started)), "done "))
		t.saveSession(false)
	}
	t.renderStatusBar()
}

func (t *TUI) cancelRun() bool {
	t.queueMu.Lock()
	cancel := t.runCancel
	t.queueMu.Unlock()
	if cancel != nil {
		cancel()
		return true
	}
	return false
}

// onEscape stops the run in progress; the queue goes on.
func (t *TUI) onEscape() { t.cancelRun() }

// onCtrlC stops the run in progress; with nothing running, a second Ctrl-C
// within two seconds quits.
func (t *TUI) onCtrlC() {
	if t.cancelRun() {
		return
	}
	if time.Since(t.lastCtrlC) < 2*time.Second {
		t.requestQuit()
		return
	}
	t.lastCtrlC = time.Now()
	t.event("info", "press Ctrl-C again to exit")
}

func (t *TUI) requestQuit() {
	t.quitOnce.Do(func() { close(t.quit) })
}

// ---- status ----------------------------------------------------------------

// setPhase names what the run is doing, for the status bar.
func (t *TUI) setPhase(phase string) {
	t.spinnerMu.Lock()
	if phase != t.phase {
		t.phase, t.phaseAt, t.phaseTokens = phase, time.Now(), 0
	}
	t.spinnerMu.Unlock()
}

func (t *TUI) countToken() {
	t.spinnerMu.Lock()
	t.phaseTokens++
	t.spinnerMu.Unlock()
}

// phaseText is the status bar's account of the run: the phase, for how
// long, and the tokens of a streamed phase with their speed.
func (t *TUI) phaseText() string {
	t.spinnerMu.Lock()
	phase, at, n := t.phase, t.phaseAt, t.phaseTokens
	t.spinnerMu.Unlock()
	if phase == "" {
		return ""
	}
	secs := time.Since(at).Seconds()
	s := fmt.Sprintf("%s %.0fs", phase, secs)
	if n > 0 {
		s = fmt.Sprintf("%s · %d tok", phase, n)
		if secs > 1 {
			s += fmt.Sprintf(" · %.1f tok/s", float64(n)/secs)
		}
	}
	return s
}

// renderStatusBar draws the last row: logo, then what is happening (spinner,
// phase, queue), then the model and the engine. The live part comes first,
// so a narrow terminal cuts the details, not the activity.
func (t *TUI) renderStatusBar() {
	t.spinnerMu.Lock()
	spinning := t.spinning
	frame := ""
	if spinning {
		frame = string(spinnerBuffer[:3])
	}
	note := t.engineNote
	t.spinnerMu.Unlock()
	t.queueMu.Lock()
	queued, running := len(t.queue), t.runCancel != nil
	t.queueMu.Unlock()

	status, provName, modelName := "Disconnected", "none", "none"
	if t.ag.IsConnected() {
		status, provName, modelName = "Connected", t.ag.ProviderName(), t.ag.ModelName()
	}
	width, height := getTerminalWidth(), getTerminalHeight()

	logo := fmt.Sprintf(" OpenCola v%s ", version)
	live := ""
	if spinning {
		live += " " + frame + " "
		if p := t.phaseText(); p != "" {
			live += p + " "
		}
		if running {
			live += "· esc to stop "
		}
	}
	if queued > 0 {
		live += fmt.Sprintf(" %d queued ", queued)
	}
	rest := fmt.Sprintf(" Provider: %s  Model: %s  Status: %s ", provName, modelName, status)
	if t.ag.IsConnected() {
		rest += t.engineStats()
	}
	if note != "" {
		rest += " " + note + " "
	}
	logo = truncateWidth(logo, width)
	live = truncateWidth(live, width-displayWidth(logo))
	rest = truncateWidth(rest, width-displayWidth(logo)-displayWidth(live))
	if pad := width - displayWidth(logo) - displayWidth(live) - displayWidth(rest); pad > 0 {
		rest += strings.Repeat(" ", pad)
	}

	terminalMu.Lock()
	defer terminalMu.Unlock()
	fmt.Print("\033[?25l\0337\033[r")
	fmt.Printf("\033[%d;1H\033[2K", height)
	fmt.Printf("\033[1;97m\033[48;2;0;70;180m%s\033[0m", logo)
	if live != "" {
		fmt.Printf("\033[48;2;30;90;60m\033[97m%s\033[0m", live)
	}
	fmt.Printf("\033[48;2;45;55;65m\033[38;2;190;200;210m%s\033[0m", rest)
	t.reserveStatusLine()
	fmt.Print("\0338\033[?25h")
}

// watchEngine reads the machine's shared queue every second, to show in the
// status bar what other OpenCola processes (quests, sessions) are doing on
// the same engine, lane by lane.
func (t *TUI) watchEngine() {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-t.quit:
			return
		case <-tick.C:
		}
		note := ""
		if t.activeLocal && t.baseURL != "" {
			note = engineNote(t.baseURL, os.Getpid())
		}
		t.spinnerMu.Lock()
		changed := note != t.engineNote
		t.engineNote = note
		t.spinnerMu.Unlock()
		if changed {
			t.renderStatusBar()
		}
	}
}

// engineNote summarizes the calls of other processes on an engine.
func engineNote(baseURL string, self int) string {
	var parts []string
	for _, q := range llmq.Snapshot() {
		if q.Meta.BaseURL != baseURL {
			continue
		}
		for _, tk := range q.Running {
			if tk.PID != self {
				parts = append(parts, tk.Owner+" "+tk.Lane+" "+tk.Phase)
			}
		}
		if n := countOthers(q.Waiting, self); n > 0 {
			parts = append(parts, fmt.Sprintf("%d waiting", n))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return "engine: " + strings.Join(parts, ", ")
}

func countOthers(list []llmq.Ticket, self int) int {
	n := 0
	for _, tk := range list {
		if tk.PID != self {
			n++
		}
	}
	return n
}

// ---- tool lines ------------------------------------------------------------

func toolLane(failed bool) string {
	if failed {
		return "error"
	}
	return "tool"
}

// toolArgsSummary shows a tool call's main argument on one line.
func toolArgsSummary(args string) string {
	var m map[string]any
	if json.Unmarshal([]byte(args), &m) == nil {
		for _, k := range []string{"command", "path", "pattern", "query"} {
			if v, ok := m[k].(string); ok {
				s := strings.Join(strings.Fields(v), " ")
				if extra := toolArgsExtra(m); extra != "" {
					s += "  " + extra
				}
				return truncateWidth(s, 160)
			}
		}
	}
	return truncateWidth(strings.Join(strings.Fields(args), " "), 160)
}

func toolArgsExtra(m map[string]any) string {
	var parts []string
	if v, ok := m["symbol"].(string); ok && v != "" {
		parts = append(parts, "symbol "+v)
	}
	if v, ok := m["start_line"].(float64); ok {
		end, _ := m["end_line"].(float64)
		parts = append(parts, fmt.Sprintf("lines %.0f-%.0f", v, end))
	}
	return strings.Join(parts, " ")
}

// toolResultSummary describes a tool result in one line: its size and first
// line, or the error.
func toolResultSummary(out string, failed bool, secs float64) string {
	out = strings.TrimSpace(out)
	lines := 0
	if out != "" {
		lines = strings.Count(out, "\n") + 1
	}
	first := out
	if i := strings.IndexByte(first, '\n'); i >= 0 {
		first = first[:i]
	}
	s := fmt.Sprintf("↳ %d line", lines)
	if lines != 1 {
		s += "s"
	}
	s += fmt.Sprintf(" · %.1fs", secs)
	if first != "" {
		s += " · " + truncateWidth(first, 100)
	}
	if failed {
		s = "↳ failed · " + truncateWidth(first, 140)
	}
	return s
}
