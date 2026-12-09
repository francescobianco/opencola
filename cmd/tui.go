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
	"task": "\033[38;5;75m",  // blue
	"tool": "\033[38;5;80m",  // cyan
	"wait": "\033[38;5;178m", // amber
	"fail": "\033[38;5;203m", // red
	"done": "\033[38;5;71m",  // green
	"path": "\033[38;5;180m", // sand
	"user": "\033[1;97m",
	"info": "\033[2m",
}

func runAgentMode(initialPrompt string, detect, resume bool) error {
	// The context is the project around the starting directory; the process
	// works from its root (see workdir.go).
	startDir, _ := os.Getwd()
	project := projectRoot(startDir)
	_ = os.Chdir(project)
	setup := resolveEndpoint(detect)
	ag := agent.New(nil, defaultTools())
	// The system prompt (environment card, project files) is computed in the
	// background and set at the first prompt: startup stays instant.
	go systemPromptIn(project)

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
		cwd:         startDir,
		project:     project,
		promptDir:   project,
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
	if os.Getenv("TERMINAL_EMULATOR") == "" { // JetBrains terminals do not know it
		fmt.Print("\x1b[>1u") // kitty keyboard protocol: shift+enter
		defer fmt.Print("\x1b[<1u")
	}

	t.input.redraw = t.redrawHeld
	t.input.onEscape = t.onEscape
	t.input.say = t.sayHeld
	t.input.cwd = t.workDir

	t.renderInitialLayout(true)
	t.eventMarked("path", prettyPath(startDir), prettyPath(startDir))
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

// ---- screen ----------------------------------------------------------------
//
// Output is printed in the terminal's normal flow and scrolls into its own
// history; only the panel at the bottom (the line being streamed, a blank
// row, the queued messages, the input, a blank row, the status bar) is
// redrawn (the queue above the input, the blank rows always there), with
// relative cursor moves only: no scroll region, no absolute
// rows. That is what works the same in every terminal (xterm, tmux,
// JetBrains, VS Code), and it keeps the scrollback.

// liveScreen is what the TUI knows of the panel on the screen.
type liveScreen struct {
	cursorRow int      // the cursor's row within the panel, 0-based
	minRows   int      // the panel is padded to this height, so it stays at the bottom
	history   []string // the last lines printed, to draw the screen again
}

const historyKeep = 2000

// renderInitialLayout clears the screen and prints the banner, with the
// panel at the bottom.
func (t *TUI) renderInitialLayout(showBanner bool) {
	t.input.mu.Lock()
	defer t.input.mu.Unlock()
	terminalMu.Lock()
	defer terminalMu.Unlock()
	t.scr.history = nil
	if showBanner {
		hint := "type /help for a list of commands"
		if !t.ag.IsConnected() {
			hint = "no model endpoint: set OPENAI_BASE_URL in ~/.opencolarc, /help for commands"
		}
		var banner []string
		for _, text := range []string{"OpenCola the coding agent for models on your machine", author, hint} {
			banner = append(banner, wrapWords(text, getTerminalWidth()-1, 0)...)
		}
		banner[0] = strings.Replace(banner[0], "OpenCola", "\033[1;97mOpenCola\033[0m", 1)
		t.scr.history = append(banner, "") // a blank row, then the log
	}
	t.fullRepaintLocked()
}

// clearScreen empties the output area as Ctrl-L does in a shell: what was
// on the screen scrolls into the terminal's history, where scrolling up
// finds it again. The panel, the queue and the conversation stay; it acts
// at once, also while the model answers.
func (t *TUI) clearScreen() {
	t.input.mu.Lock()
	defer t.input.mu.Unlock()
	terminalMu.Lock()
	defer terminalMu.Unlock()
	height := getTerminalHeight()
	// Take the panel away (it is drawn again below), then scroll the whole
	// screen up from its last row.
	fmt.Print("\r")
	if t.scr.cursorRow > 0 {
		fmt.Printf("\033[%dA", t.scr.cursorRow)
	}
	fmt.Printf("\033[J\033[%d;1H%s", height, strings.Repeat("\n", height-1))
	t.scr.history = nil
	t.repaintLocked(false)
}

// relayout draws the panel again, from outside the editor.
func (t *TUI) relayout() {
	t.input.mu.Lock()
	defer t.input.mu.Unlock()
	t.redrawHeld()
}

// redrawHeld draws the panel; the caller holds input.mu (the editor, while
// it handles a key).
func (t *TUI) redrawHeld() {
	terminalMu.Lock()
	defer terminalMu.Unlock()
	t.paintLocked("")
}

// print adds lines to the output, above the panel.
func (t *TUI) print(text string) {
	t.input.mu.Lock()
	defer t.input.mu.Unlock()
	t.printHeld(text)
}

// printHeld is print for a caller holding input.mu.
func (t *TUI) printHeld(text string) {
	terminalMu.Lock()
	defer terminalMu.Unlock()
	t.commitStreamLocked()
	t.paintLocked(text)
}

// paintLocked prints committed (whole lines) above the panel and draws the
// panel below it, leaving the cursor in the input line.
func (t *TUI) paintLocked(committed string) {
	width, height := getTerminalWidth(), getTerminalHeight()
	committed = strings.ReplaceAll(committed, "\r\n", "\n")
	if committed != "" && !strings.HasSuffix(committed, "\n") {
		committed += "\n"
	}
	newLines := strings.Count(committed, "\n")
	rows, curRow, curCol := t.panelRows(width, height)

	// The panel never shrinks on screen while it can stay at the bottom:
	// blank rows on top fill the place left, until output takes it.
	t.scr.minRows = min(max(len(rows), t.scr.minRows-newLines), height)
	if pad := t.scr.minRows - len(rows); pad > 0 {
		rows = append(make([]string, pad), rows...)
		curRow += pad
	}

	var b strings.Builder
	b.WriteString("\033[?2026h\033[?25l\r")
	if t.scr.cursorRow > 0 {
		fmt.Fprintf(&b, "\033[%dA", t.scr.cursorRow)
	}
	b.WriteString("\033[J")
	if committed != "" {
		b.WriteString(strings.ReplaceAll(committed, "\n", "\033[0m\r\n"))
		lines := strings.Split(strings.TrimSuffix(committed, "\n"), "\n")
		t.scr.history = append(t.scr.history, lines...)
		if over := len(t.scr.history) - historyKeep; over > 0 {
			t.scr.history = append([]string(nil), t.scr.history[over:]...)
		}
	}
	t.writePanel(&b, rows, curRow, curCol)
	fmt.Print(b.String())
}

// fullRepaintLocked draws the whole screen again: the last lines of the
// output, then the panel on the last rows. For a new layout (a resize,
// /clear, the start).
func (t *TUI) fullRepaintLocked() { t.repaintLocked(true) }

// repaintLocked is fullRepaintLocked; with erase false the screen is
// already blank and only the cursor goes home.
func (t *TUI) repaintLocked(erase bool) {
	width, height := getTerminalWidth(), getTerminalHeight()
	rows, curRow, curCol := t.panelRows(width, height)
	room := height - len(rows)
	hist := t.scr.history
	if len(hist) > room {
		hist = hist[len(hist)-room:]
	}
	var b strings.Builder
	b.WriteString("\033[?2026h\033[?25l\033[H")
	if erase {
		b.WriteString("\033[2J")
	}
	b.WriteString(strings.Repeat("\r\n", room-len(hist)))
	for _, l := range hist {
		b.WriteString(truncateWidth(l, width-1) + "\033[0m\r\n")
	}
	t.scr.minRows = len(rows)
	t.writePanel(&b, rows, curRow, curCol)
	fmt.Print(b.String())
}

// writePanel writes the panel rows from the cursor down and puts the cursor
// at (curRow, curCol) of the panel.
func (t *TUI) writePanel(b *strings.Builder, rows []string, curRow, curCol int) {
	for i, row := range rows {
		if i > 0 {
			b.WriteString("\r\n")
		}
		b.WriteString(row + "\033[0m")
	}
	if up := len(rows) - 1 - curRow; up > 0 {
		fmt.Fprintf(b, "\033[%dA", up)
	}
	b.WriteString("\r")
	if curCol > 1 {
		fmt.Fprintf(b, "\033[%dC", curCol-1)
	}
	b.WriteString("\033[?25h\033[?2026l")
	t.scr.cursorRow = curRow
}

// panelRows lays the panel out, every row narrower than the terminal (a
// row that fills the width makes terminals disagree on where the cursor
// is). It returns the rows and the cursor's row and column (1-based).
func (t *TUI) panelRows(width, height int) ([]string, int, int) {
	var rows []string
	if t.pending != "" {
		rows = append(rows, t.pendingRow())
	}
	// Always a blank row above the input and one below it.
	if queued := t.queueLines(width - 1); len(queued) > 0 {
		rows = append(rows, "")
		for _, q := range queued {
			rows = append(rows, "\033[2m"+q)
		}
	}
	rows = append(rows, "")
	in, curRow, curCol := t.input.panelRows(width)
	curRow += len(rows)
	rows = append(rows, in...)
	rows = append(rows, "", t.statusBarText(width-1))
	// Too tall for the terminal: drop rows from the top.
	if over := len(rows) - (height - 1); over > 0 && height > 1 {
		rows = rows[over:]
		curRow = max(curRow-over, 0)
	}
	return rows, curRow, curCol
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
		lines = append(lines, truncateWidth("  queued: "+strings.Join(strings.Fields(q.text), " "), width))
	}
	return lines
}

// ---- output ----------------------------------------------------------------

// renderEventLog prints an untagged event line.
func (t *TUI) renderEventLog(message string) { t.event("info", message) }

// event prints a timestamped line tagged with its lane (four letters:
// user, task, tool, wait, fail, done, info); long lines continue
// under the text.
func (t *TUI) event(lane, message string) { t.eventMarked(lane, message, "") }

// eventMarked is event with one part of the message in evidence (the path
// of a cd).
func (t *TUI) eventMarked(lane, message, mark string) {
	ts := time.Now().Format("15:04:05")
	tag := fmt.Sprintf("%-4s", lane)
	prefix := ts + " " + tag + " "
	f := newFlow(getTerminalWidth()-1, len(prefix))
	text := f.Write(prefix+message) + f.Flush()
	text = strings.Replace(text, tag, laneStyle[lane]+tag+"\033[0m", 1)
	text = "\033[2m" + ts + "\033[0m" + strings.TrimPrefix(text, ts)
	if mark != "" { // only when the wrap left it whole on one line
		text = strings.Replace(text, mark, "\033[1;97m"+mark+"\033[0m", 1)
	}
	t.print(text)
}

// say prints plain text into the flow (command output).
func (t *TUI) say(text string) { t.print(t.sayText(text)) }

// sayHeld is say for a caller holding input.mu (the editor).
func (t *TUI) sayHeld(text string) { t.printHeld(t.sayText(text)) }

func (t *TUI) sayText(text string) string {
	text = strings.TrimRight(text, "\n")
	if strings.TrimSpace(text) == "" {
		return ""
	}
	f := newFlow(getTerminalWidth()-1, 0)
	return f.Write(text) + f.Flush()
}

// printBlock prints a whole answer that was not streamed, with its bold.
func (t *TUI) printBlock(text string) {
	text = t.sayText(markdownText(text))
	if text == "" {
		return
	}
	open := false
	var b strings.Builder
	for _, l := range strings.Split(strings.TrimSuffix(text, "\r\n"), "\r\n") {
		b.WriteString(renderBold(l, &open, 2) + "\n")
	}
	t.print(b.String())
}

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
	case "/clear", "clear":
		t.clearScreen()
		return
	}
	if arg, ok := cdArgument(line); ok { // navigation is immediate
		t.changeDir(arg)
		return
	}
	t.queueMu.Lock()
	t.queue = append(t.queue, queuedLine{text: line, dir: t.workDir()})
	t.queueMu.Unlock()
	t.relayout()
	t.renderStatusBar()
	select {
	case t.wake <- struct{}{}:
	default:
	}
}

// queuedLine is a line waiting for the runner, with the directory it was
// sent from (cd acts at once, the line later).
type queuedLine struct{ text, dir string }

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
			item := t.queue[0]
			t.queue = t.queue[1:]
			t.queueMu.Unlock()
			t.relayout()
			t.execute(item.text, item.dir)
			select {
			case <-t.quit:
				return
			default:
			}
		}
	}
}

// execute runs one line: a command, or a prompt for the model.
func (t *TUI) execute(line, dir string) {
	t.event("user", line)
	if cmd, ok := shellCommand(line, dir); ok {
		t.runShell(cmd, dir)
		t.renderStatusBar()
		return
	}
	if strings.HasPrefix(line, "/") {
		if t.handleCommand(line) {
			t.requestQuit()
		}
		t.renderStatusBar()
		return
	}
	// A prompt works in the project of the directory it was sent from.
	if note := t.enterProject(dir); note != "" {
		line = note + "\n\n" + line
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
		t.ag.SetSystemPrompt(systemPromptIn(t.project))
	}
	line = t.withShellContext(line)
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
		t.event("fail", fmt.Sprintf("interrupted after %.1fs", time.Since(started).Seconds()))
	case err != nil:
		t.event("fail", err.Error())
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

// renderStatusBar draws the status bar again (with the rest of the panel).
func (t *TUI) renderStatusBar() { t.relayout() }

// statusBarText is the last row: logo, then what is happening (spinner,
// phase, queue), then the model and the engine. The live part comes first,
// so a narrow terminal cuts the details, not the activity.
func (t *TUI) statusBarText(width int) string {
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
	out := "\033[1;97m\033[48;2;92;46;168m" + logo + "\033[0m"
	if live != "" {
		out += "\033[48;2;30;90;60m\033[97m" + live + "\033[0m"
	}
	return out + "\033[48;2;45;55;65m\033[38;2;190;200;210m" + rest + "\033[0m"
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
		return "fail"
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
