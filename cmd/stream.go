package cmd

import (
	"context"
	"fmt"
	"github.com/francescobianco/opencola/llmq"
	"os"
	"strings"
	"time"

	"github.com/francescobianco/opencola/config"
	"github.com/francescobianco/opencola/provider"
)

// openProvider builds the provider for p. For an engine on this machine it
// also picks the loaded model when none is configured and reads the context
// window.
func openProvider(p *config.ProviderConfig) (prov provider.Provider, local bool, ctxSize int) {
	prov = newProvider(p.Provider, p.APIKey, p.Model, normalizeProviderBaseURL(p.Provider, p.BaseURL))
	local = isLocalProvider(p.Provider)
	if local {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if p.Model == "" {
			if models, err := prov.ListModels(ctx); err == nil && len(models) > 0 {
				prov.SetModel(models[0].ID)
			}
		}
		if engine, ok := prov.(provider.Engine); ok {
			if n, err := engine.ContextSize(ctx); err == nil {
				ctxSize = n
			}
		}
	}
	return prov, local, ctxSize
}

// connect makes p the active provider.
func (t *TUI) connect(p *config.ProviderConfig) {
	prov, local, ctxSize := openProvider(p)
	t.activeLocal = local
	t.ctxSize = ctxSize
	t.usage = provider.Usage{}
	t.models = nil
	t.modelsKey = ""
	t.baseURL = normalizeProviderBaseURL(p.Provider, p.BaseURL)
	// A person is waiting: TUI calls go before background quests.
	prov, gate := joinQueue(prov, t.baseURL, local, "tui", "interactive")
	if gate != nil {
		gate.OnWait = func(position int, running []string) {
			msg := fmt.Sprintf("waiting for the model: #%d in the shared queue", position)
			if len(running) > 0 {
				msg += ", running now: " + strings.Join(running, ", ")
			}
			t.setPhase(fmt.Sprintf("queued #%d", position))
			t.event("wait", msg)
		}
		gate.OnDone = func(tk llmq.Ticket, err error) {
			t.transcript.Event("engine_call", engineCallFields(tk, err))
		}
	}
	t.ag.SetProvider(prov)
	if local {
		t.resolveModel(prov)
	}
	if t.persist != nil && local {
		t.persist.prepare(prov, t.baseURL)
	}
}

// resume puts back this directory's last conversation and, when possible,
// the engine cache saved with it.
func (t *TUI) resume() {
	prov := t.ag.Provider()
	if prov == nil {
		t.renderEventLog("cannot resume: no model connected")
		return
	}
	snap, warm, err := t.persist.resume(t.ag, prov)
	if err != nil {
		t.renderEventLog("no saved conversation for this directory")
		return
	}
	state := "engine cache cold: the next prompt re-reads the conversation"
	if warm {
		state = "engine cache restored"
	}
	t.renderEventLog(fmt.Sprintf("resumed %d messages from %s (%s)", len(snap.Messages), snap.SavedAt.Format("2006-01-02 15:04"), state))
}

func (t *TUI) saveSession(slotSaved bool) {
	if t.persist == nil {
		return
	}
	if err := t.persist.save(t.ag, t.ag.Provider(), t.baseURL, slotSaved); err != nil {
		fmt.Fprintf(os.Stderr, "could not save the session: %v\n", err)
	}
}

// saveEngineCache asks a local engine to save its KV cache for this
// conversation, so that --continue resumes warm.
func (t *TUI) saveEngineCache() {
	prov := t.ag.Provider()
	if t.persist == nil || !t.activeLocal || prov == nil || len(t.ag.Messages()) == 0 {
		return
	}
	saved, err := t.persist.saveSlot(prov)
	if err != nil {
		fmt.Fprintf(os.Stderr, "could not save the engine cache: %v\n", err)
	}
	if saved {
		t.saveSession(true)
		t.say("Engine cache saved: opencola --continue resumes warm.")
	}
}

// connectLocal checks that a local engine answers, connects to it and makes it
// the endpoint in ~/.opencolarc.
func (t *TUI) connectLocal(p *config.ProviderConfig) {
	prov := newProvider(p.Provider, "", "", normalizeProviderBaseURL(p.Provider, p.BaseURL))
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	models, err := prov.ListModels(ctx)
	cancel()
	if err != nil {
		t.say(fmt.Sprintf("Cannot reach %s at %s: %v", p.Name, p.BaseURL, err))
		return
	}
	if len(models) > 0 {
		p.Model = models[0].ID
	}
	t.connect(p)

	t.envCfg.BaseURL = p.BaseURL
	t.envCfg.Model = ""
	_ = t.envCfg.Save(t.envPath)

	t.say(fmt.Sprintf("Connected to %s at %s, model %s", p.Name, p.BaseURL, t.ag.ModelName()))
	t.renderStatusBar()
}

// resolveModel asks a local engine which models it serves, in the
// background, and switches to the first one when the configured name is not
// among them (a default such as gpt-4o pointed at llama.cpp). The first run
// waits for it, briefly.
func (t *TUI) resolveModel(prov provider.Provider) {
	ready := make(chan struct{})
	t.modelReady = ready
	go func() {
		defer close(ready)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		models, err := prov.ListModels(ctx)
		cancel()
		if err != nil || len(models) == 0 {
			return
		}
		for _, m := range models {
			if m.ID == prov.ModelName() {
				return
			}
		}
		prov.SetModel(models[0].ID)
		t.renderStatusBar()
	}()
}

func (t *TUI) waitForModel() {
	if t.modelReady == nil {
		return
	}
	select {
	case <-t.modelReady:
	case <-time.After(3 * time.Second):
	}
}

func (t *TUI) beginRun() {
	t.streamed, t.streamKind, t.flow = false, 0, nil
	t.runCalls, t.runTokens = 0, 0
}

// styled wraps text in the style of a kind of output: reasoning is dimmed.
func styled(kind int, text string) string {
	if kind == 1 && text != "" {
		return "\033[2m" + text + "\033[0m"
	}
	return text
}

// streamWrite prints model output as it arrives, laid out between words in
// the terminal's width. kind is 1 for reasoning, shown dimmed, and 2 for the
// answer; a change of kind starts a new line. Whole lines go to the output;
// the line still being written is the first row of the panel.
func (t *TUI) streamWrite(delta string, kind int) {
	t.input.mu.Lock()
	defer t.input.mu.Unlock()
	terminalMu.Lock()
	defer terminalMu.Unlock()

	committed := ""
	if kind != t.streamKind {
		committed = t.closeBlockLocked()
		t.streamKind = kind
		t.streamFresh = true
	}
	if t.streamFresh {
		delta = strings.TrimLeft(delta, "\r\n")
		if delta == "" {
			t.paintLocked(committed)
			return
		}
		t.streamFresh = false
	}
	if t.flow == nil {
		t.flow = newFlow(getTerminalWidth()-1, 0)
	}
	text := t.pending + t.flow.Write(t.md.Write(delta))
	if i := strings.LastIndex(text, "\r\n"); i >= 0 {
		committed += t.styleLines(kind, text[:i])
		text = text[i+2:]
	}
	t.pending = text
	t.streamed = true
	t.paintLocked(committed)
}

// styleLines styles each line on its own (a style must not run across the
// panel) and ends them; bold carries from line to line (t.mdOpen).
func (t *TUI) styleLines(kind int, text string) string {
	var b strings.Builder
	for _, l := range strings.Split(text, "\r\n") {
		b.WriteString(styled(kind, renderBold(l, &t.mdOpen, kind)) + "\n")
	}
	return b.String()
}

// pendingRow is the line still being streamed, styled as it will be.
func (t *TUI) pendingRow() string {
	open := t.mdOpen // a copy: the line is not done
	return styled(t.streamKind, renderBold(t.pending, &open, t.streamKind))
}

// closeBlockLocked ends the streamed block and returns its last lines, to
// be printed, so that whatever comes next starts on a line of its own.
func (t *TUI) closeBlockLocked() string {
	if t.flow == nil {
		return ""
	}
	text := t.pending + t.flow.Write(t.md.Flush()) + t.flow.Flush()
	t.pending, t.flow = "", nil
	text = strings.TrimSuffix(text, "\r\n")
	defer func() { t.mdOpen = false }()
	if text == "" {
		return ""
	}
	return t.styleLines(t.streamKind, text)
}

// commitStreamLocked prints what the streamed block holds, ending it.
func (t *TUI) commitStreamLocked() {
	if c := t.closeBlockLocked(); c != "" {
		t.paintLocked(c)
	}
	t.streamKind = 0
}

// endStreamLine ends the streamed block in progress.
func (t *TUI) endStreamLine() {
	t.input.mu.Lock()
	defer t.input.mu.Unlock()
	terminalMu.Lock()
	defer terminalMu.Unlock()
	t.commitStreamLocked()
}

func (t *TUI) recordUsage(u provider.Usage) {
	t.usage = u
	t.sessPrompt += u.PromptTokens
	t.sessCached += u.CachedTokens
	t.runCalls++
	t.runTokens += u.CompletionTokens
	t.renderStatusBar()
}

// engineStats is the context and speed readout for the status bar.
func (t *TUI) engineStats() string {
	var parts []string
	used := t.usage.PromptTokens + t.usage.CompletionTokens
	switch {
	case t.ctxSize > 0:
		parts = append(parts, fmt.Sprintf("Context: %s/%s %d%%", formatTokens(used), formatTokens(t.ctxSize), used*100/t.ctxSize))
	case used > 0:
		parts = append(parts, "Context: "+formatTokens(used))
	}
	if t.usage.PredictedPerSecond > 0 {
		parts = append(parts, fmt.Sprintf("%.1f tok/s", t.usage.PredictedPerSecond))
	}
	if len(parts) == 0 {
		return ""
	}
	return " " + strings.Join(parts, "  ") + " "
}

// usageSummary is the line printed when a run finishes.
func (t *TUI) usageSummary(elapsed time.Duration) string {
	s := fmt.Sprintf("done in %.1fs", elapsed.Seconds())
	if t.runCalls == 0 {
		return s
	}
	calls := "call"
	if t.runCalls > 1 {
		calls = "calls"
	}
	s += fmt.Sprintf(" · %d model %s · %s tokens generated", t.runCalls, calls, formatTokens(t.runTokens))
	u := t.usage
	if u.PromptTokens > 0 {
		s += fmt.Sprintf(" · last prompt %s", formatTokens(u.PromptTokens))
		if u.CachedTokens > 0 {
			s += fmt.Sprintf(" (%s cached)", formatTokens(u.CachedTokens))
		}
	}
	if u.FirstToken > 0 {
		s += fmt.Sprintf(" · first token %.1fs", u.FirstToken)
	}
	if u.PromptPerSecond > 0 {
		s += fmt.Sprintf(" · prefill %.0f tok/s", u.PromptPerSecond)
	}
	if u.PredictedPerSecond > 0 {
		s += fmt.Sprintf(" · decode %.1f tok/s", u.PredictedPerSecond)
	}
	return s
}

func formatTokens(n int) string {
	if n < 1000 {
		return fmt.Sprintf("%d", n)
	}
	return fmt.Sprintf("%.1fk", float64(n)/1000)
}
