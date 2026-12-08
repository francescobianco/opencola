package cmd

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/francescobianco/opencola/agent"
	"github.com/francescobianco/opencola/config"
	"github.com/francescobianco/opencola/provider"
	"github.com/francescobianco/opencola/tools"
	"github.com/francescobianco/opencola/transcript"
	"golang.org/x/term"
)

const version = "2.0.0"
const author = "by Francesco Bianco <bianco@javanile.org>"

type runOptions struct {
	freebuff  bool
	noDetect  bool
	ocp       bool
	continueS bool
	cwd       string
	prompt    string
	showHelp  bool
	showVer   bool
}

// Run is the opencola entry point. By default it starts the native agent loop
// against an OpenAI-compatible endpoint (ideally a model running on this same
// machine). The legacy freebuff pty pilot is still available with --freebuff.
func Run() error {
	if len(os.Args) > 1 && os.Args[1] == "quest" {
		return runQuestCommand(os.Args[2:])
	}
	if len(os.Args) > 1 && os.Args[1] == "session" {
		return runSessionCommand(os.Args[2:])
	}
	if len(os.Args) > 1 && os.Args[1] == "ocp" {
		return runOCPCommand(os.Args[2:])
	}
	if len(os.Args) > 1 && os.Args[1] == "panel" {
		return runPanel(os.Args[2:])
	}
	if len(os.Args) > 1 && os.Args[1] == "audit" {
		return runAudit(os.Args[2:])
	}
	if len(os.Args) > 1 && os.Args[1] == "env" {
		fmt.Println(probeEnvironment().Text())
		return nil
	}
	opts, err := parseArgs(os.Args[1:])
	if err != nil {
		return err
	}

	if opts.showHelp {
		printUsage()
		return nil
	}
	if opts.showVer {
		fmt.Printf("OpenCola v%s\n", version)
		return nil
	}

	if opts.freebuff {
		return runFreebuffMode(pilotOptions{
			cwd:       opts.cwd,
			continueS: opts.continueS,
			prompt:    opts.prompt,
		})
	}

	if opts.cwd != "" {
		if err := os.Chdir(opts.cwd); err != nil {
			return fmt.Errorf("--cwd: %w", err)
		}
	}
	if opts.ocp {
		return runOCPMode(!opts.noDetect, opts.continueS)
	}
	return runAgentMode(opts.prompt, !opts.noDetect, opts.continueS)
}

func parseArgs(args []string) (runOptions, error) {
	var opts runOptions

	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch arg {
		case "--freebuff":
			opts.freebuff = true
		case "--no-detect":
			opts.noDetect = true
		case "--ocp":
			opts.ocp = true
		case "--api":
			// Deprecated: the native agent loop is now the default mode.
		case "--continue":
			opts.continueS = true
		case "--cwd":
			if i+1 >= len(args) {
				return opts, fmt.Errorf("--cwd requires a directory")
			}
			i++
			opts.cwd = args[i]
		case "-h", "--help":
			opts.showHelp = true
		case "-v", "--version":
			opts.showVer = true
		default:
			if strings.HasPrefix(arg, "-") {
				return opts, fmt.Errorf("unknown flag: %s", arg)
			}
			if opts.prompt != "" {
				opts.prompt += " " + arg
			} else {
				opts.prompt = arg
			}
		}
	}

	return opts, nil
}

func printUsage() {
	fmt.Println("OpenCola v" + version + " — the coding agent for models that run on your own machine")
	fmt.Println()
	fmt.Println("Usage:")
	fmt.Println("  opencola [flags] [prompt]")
	fmt.Println("  opencola quest <name> [\"<objective>\"]   endless work, pushed forward cycle by cycle (opencola quest --help)")
	fmt.Println("  opencola panel [--listen host:port]       web panel of the quests on this machine (default 127.0.0.1:9903)")
	fmt.Println("  opencola audit [file|dir]                 summarize transcripts in .opencola/transcripts (cost of tools, prefill, cache)")
	fmt.Println("  opencola env                              the environment card given to the model (tools present and absent)")
	fmt.Println()
	fmt.Println("Flags:")
	fmt.Println("  --cwd <dir>     working directory (default: current dir)")
	fmt.Println("  --no-detect     don't look for a local engine (llama.cpp, Ollama, LM Studio, vLLM)")
	fmt.Println("  --ocp           speak the OpenCola Control Protocol on stdin/stdout (see docs/OCP.md)")
	fmt.Println("  session ...     OCP sessions that outlive their clients: start, list, stop (opencola session -h)")
	fmt.Println("  ocp attach <n>  speak OCP to a running session")
	fmt.Println("  --freebuff      legacy: pilot the freebuff CLI in a pty instead of the native agent")
	fmt.Println("  --continue      resume this directory's last conversation (and engine cache, if saved)")
	fmt.Println("  -h, --help      show this help")
	fmt.Println("  -v, --version   print version")
	fmt.Println()
	fmt.Println("Model endpoint, first match wins:")
	fmt.Println("  1. OPENAI_BASE_URL in ~/.opencolarc, when it is not a remote provider")
	fmt.Println("  2. a local engine answering on its default port:")
	fmt.Println("     llama.cpp :8080, Ollama :11434, LM Studio :1234, vLLM :8000")
	fmt.Println("  3. the remote provider saved with /connect")
	fmt.Println()
	fmt.Println("~/.opencolarc:")
	fmt.Println("  OPENAI_BASE_URL=http://localhost:8080/v1   any OpenAI-compatible server on this machine")
	fmt.Println("  OPENAI_MODEL=<model>                       optional; defaults to the first model served")
	fmt.Println("  OPENAI_API_KEY=<key>                       optional for local servers")
	fmt.Println()
	fmt.Println("Inside opencola:")
	fmt.Println("  <prompt> + Enter    run a task")
	fmt.Println("  /help /connect /models /model /reset /clear /status /quit")
	fmt.Println()
}

type providerProfile struct {
	Slug         string
	Label        string
	BaseURL      string
	DefaultModel string
	Models       []provider.ModelInfo
	Local        bool // an engine on this machine: no API key, model from the engine
}

// allProviderProfiles lists local engines first, then remote providers.
func allProviderProfiles() []providerProfile {
	return append(append([]providerProfile{}, localEngineProfiles...), providerProfiles...)
}

var providerProfiles = []providerProfile{
	{
		Slug:         "opencode",
		Label:        "OpenCode",
		BaseURL:      "https://opencode.ai/zen/v1",
		DefaultModel: "qwen3.6-plus",
		Models:       openCodeZenChatModels(),
	},
	{
		Slug:         "opencode-go",
		Label:        "OpenCode Go",
		BaseURL:      "https://opencode.ai/zen/go/v1",
		DefaultModel: "kimi-k2.6",
		Models:       openCodeGoChatModels(),
	},
	{
		Slug:         "opencode-zen",
		Label:        "OpenCode Zen",
		BaseURL:      "https://opencode.ai/zen/v1",
		DefaultModel: "qwen3.6-plus",
		Models:       openCodeZenChatModels(),
	},
}

const spinnerSeed = "...|...||....|.|...||......"

var spinnerBuffer = []byte(spinnerSeed)
var terminalMu sync.Mutex

type TUI struct {
	transcript  *transcript.Writer // session transcript in .opencola/transcripts
	ag          *agent.Agent
	cfg         *config.Config
	cfgPath     string
	envCfg      *config.EnvConfig
	envPath     string
	ctx         context.Context
	input       *InputReader
	models      []provider.ModelInfo
	modelsKey   string
	activeLocal bool           // the active provider is an engine on this machine
	ctxSize     int            // engine context window, 0 if unknown
	usage       provider.Usage // last model call
	streamed    bool           // the current run has printed model output
	flow        *flow          // layout of the streamed block in progress, nil between blocks
	modelReady  chan struct{}  // closed when the engine's model list has been read
	reading     atomic.Bool    // the prompt is waiting for a line
	queued      string         // message entered during the run, sent after it (under spinnerMu)
	stoppable   bool           // a run is in progress: Esc stops it (under spinnerMu)
	streamKind  int            // 0 none, 1 reasoning, 2 content
	streamFresh bool           // drop leading newlines of the next output block
	persist     *persister     // conversation and engine cache of this project
	baseURL     string         // endpoint of the active provider
	sessPrompt  int            // prompt tokens this session
	sessCached  int            // of which reused from the engine cache
	runCalls    int            // model calls in the current run
	runTokens   int            // tokens generated in the current run
	spinning    bool
	spinnerMu   sync.Mutex
	spinnerDone chan struct{}
}

// endpointSetup is the configuration loaded at startup and the endpoint
// chosen from it.
type endpointSetup struct {
	cfg     *config.Config
	cfgPath string
	envCfg  *config.EnvConfig
	envPath string
	active  *config.ProviderConfig // nil when there is nothing to connect to
}

func resolveEndpoint(detect bool) endpointSetup {
	cfgPath := config.DefaultConfigPath()
	cfg, err := config.Load(cfgPath)
	if err != nil {
		cfg = &config.Config{}
	}

	envPath := config.DefaultEnvPath()
	envCfg := config.LoadEnv(envPath)

	// Same machine first. A non-remote OPENAI_BASE_URL in ~/.opencolarc wins,
	// then a local engine found on its default port, then the saved remote
	// provider. Local endpoints are never written to config.json.
	local := localEndpointFromEnv(envCfg)
	if local == nil && detect {
		if engine := detectLocalEngine(context.Background(), localEngineProfiles, 500*time.Millisecond); engine != nil {
			local = engine.providerConfig()
		}
	}
	if local == nil && envCfg.APIKey != "" && cfg.ActiveProvider() == nil {
		profile := mustProviderProfile("opencode")
		cfg.AddProvider(config.ProviderConfig{
			Name:     profile.Label,
			Provider: profile.Slug,
			APIKey:   envCfg.APIKey,
			BaseURL:  profile.BaseURL,
			Model:    firstNonEmpty(envCfg.Model, profile.DefaultModel),
		})
		cfg.Save(cfgPath)
	}

	active := local
	if active == nil {
		active = cfg.ActiveProvider()
	}
	if active != nil && active.APIKey == "" && !isLocalProvider(active.Provider) {
		active = nil
	}
	return endpointSetup{cfg: cfg, cfgPath: cfgPath, envCfg: envCfg, envPath: envPath, active: active}
}

// defaultTools returns a fresh tool set for one conversation: the tools
// share a tracker of the files the conversation has already seen.
func defaultTools() []tools.Tool {
	return tools.Default()
}

func runAgentMode(initialPrompt string, detect, resume bool) error {
	fmt.Print("\033[2J\033[H")

	setup := resolveEndpoint(detect)
	ag := agent.New(nil, defaultTools())
	// The system prompt (environment card, project files) is computed in the
	// background and set at the first prompt: startup stays instant.
	go systemPrompt()

	tui := &TUI{
		ag:          ag,
		cfg:         setup.cfg,
		cfgPath:     setup.cfgPath,
		envCfg:      setup.envCfg,
		envPath:     setup.envPath,
		ctx:         context.Background(),
		input:       NewInputReader(),
		spinning:    false,
		spinnerDone: make(chan struct{}),
	}

	tui.persist = newPersister()
	if setup.active != nil {
		tui.connect(setup.active)
	}

	tui.input.LoadHistory(config.DefaultHistoryPath())
	defer tui.input.SaveHistory(config.DefaultHistoryPath())

	tui.renderInitialLayout(true)
	if resume {
		tui.resume()
	}
	tui.startSpinner()
	defer tui.stopSpinner()
	keys() // the only reader of the terminal, from now on
	go tui.watchResize()

	pending := strings.TrimSpace(initialPrompt)
	for {
		tui.renderPrompt()
		tui.refreshInputModelOptions()
		var line string
		if pending != "" {
			line, pending = pending, ""
			fmt.Println(line)
		} else {
			var err error
			tui.reading.Store(true)
			line, err = tui.input.ReadLine()
			tui.reading.Store(false)
			if err != nil {
				tui.printGoodbye()
				break
			}
		}
		tui.input.SetPromptRow(tui.contentBottomRow())

		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}

		if tui.input.IsVimQuit(line) {
			tui.printGoodbye()
			break
		}

		if strings.ToLower(line) == "quit" || strings.ToLower(line) == "exit" {
			tui.printGoodbye()
			break
		}

		if strings.HasPrefix(line, "/") {
			if tui.handleCommand(line) {
				tui.printGoodbye()
				break
			}
			tui.renderStatusBar()
			continue
		}

		if strings.ToLower(line) == "clear" {
			tui.renderInitialLayout(false)
			continue
		}

		tui.enableSpinner()
		tui.beginRun()
		started := time.Now()
		if len(tui.ag.Messages()) == 0 {
			tui.ag.SetSystemPrompt(systemPrompt())
		}
		rec := tui.transcriptWriter()
		tui.waitForModel()
		runCtx, cancelRun := context.WithCancel(tui.ctx)
		stopWatch := tui.watchKeys(cancelRun)
		output, err := tui.ag.RunWithHooks(runCtx, line, rec.Hooks(line, agent.RunHooks{
			OnLog:       tui.renderEventLog,
			OnContent:   func(d string) { tui.streamWrite(d, 2) },
			OnReasoning: func(d string) { tui.streamWrite(d, 1) },
			OnUsage:     tui.recordUsage,
		}))
		interrupted := runCtx.Err() != nil
		cancelRun()
		typed, queued := stopWatch()
		rec.Event("run_end", map[string]any{"secs": time.Since(started).Seconds(), "error": errText(err), "answer": transcript.Clip(output), "interrupted": interrupted})
		tui.disableSpinner()
		tui.endStreamLine()
		if queued {
			pending = typed
		} else {
			tui.input.Prefill(typed)
		}
		switch {
		case interrupted:
			tui.renderEventLog(fmt.Sprintf("interrupted after %.1fs", time.Since(started).Seconds()))
			fmt.Print("\r\n")
			tui.renderStatusBar()
			continue
		case err != nil:
			tui.renderEventLog("\033[31merror:\033[0m " + err.Error())
			fmt.Print("\r\n")
			tui.renderStatusBar()
			continue
		}

		if !tui.streamed && output != "" {
			tui.printBlock(output)
		}
		tui.renderEventLog(tui.usageSummary(time.Since(started)))
		fmt.Print("\r\n")
		tui.renderStatusBar()
		tui.saveSession(false)
	}

	tui.saveEngineCache()
	tui.transcript.Close(nil)
	return nil
}

// transcriptWriter opens the session transcript at the first prompt, when
// the model is known.
func (t *TUI) transcriptWriter() *transcript.Writer {
	if t.transcript != nil {
		return t.transcript
	}
	cwd, err := os.Getwd()
	if err != nil {
		return nil
	}
	info := map[string]any{"version": version}
	if p := t.ag.Provider(); p != nil {
		info["provider"], info["model"] = p.Name(), p.ModelName()
	}
	w, err := transcript.Open(cwd, "tui", "", info)
	if err == nil {
		t.transcript = w
	}
	return t.transcript
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func (t *TUI) renderInitialLayout(showBanner bool) {
	height := getTerminalHeight()
	width := getTerminalWidth()

	// Clear status bar with spaces to prevent scrollback leak
	fmt.Printf("\033[%d;1H", height)
	fmt.Print("\033[2K")
	fmt.Print(strings.Repeat(" ", width))

	fmt.Print("\033[2J\033[H")
	t.reserveStatusLine()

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
		// The banner ends one blank line above the prompt.
		for i := len(banner) + 2; i < t.initialPromptRow(); i++ {
			fmt.Print("\r\n")
		}
		for _, l := range banner {
			fmt.Print(l + "\r\n")
		}
	}

	t.input.SetPromptRow(t.initialPromptRow())
	fmt.Printf("\033[%d;1H", t.initialPromptRow())
	fmt.Print("\033[2K")
	fmt.Print("> ")
	fmt.Printf("\033[%d;1H\033[2K", t.contentBottomRow())

	t.renderStatusBar()
}

func (t *TUI) renderPrompt() {
	row := t.input.promptRow
	if row <= 0 {
		row = t.contentBottomRow()
		t.input.SetPromptRow(row)
	}
	terminalMu.Lock()
	defer terminalMu.Unlock()
	t.reserveStatusLine()
	fmt.Printf("\033[%d;1H\033[2K> ", row)
}

func (t *TUI) contentBottomRow() int {
	height := getTerminalHeight()
	if height < 2 {
		return 1
	}
	return height - 1
}

func (t *TUI) initialPromptRow() int {
	row := getTerminalHeight() - 2
	if row < 1 {
		return 1
	}
	return row
}

func (t *TUI) reserveStatusLine() {
	height := getTerminalHeight()
	if height > 1 {
		fmt.Printf("\033[1;%dr", height-1)
	}
}

func (t *TUI) renderStatusBar() {
	t.spinnerMu.Lock()
	spinning := t.spinning
	frame := ""
	if spinning {
		frame = string(spinnerBuffer[:3])
	}
	queued, stoppable := t.queued, t.stoppable
	t.spinnerMu.Unlock()

	status := "Disconnected"
	provName := "none"
	modelName := "none"

	if t.ag.IsConnected() {
		status = "Connected"
		provName = t.ag.ProviderName()
		modelName = t.ag.ModelName()
	}

	width := getTerminalWidth()
	height := getTerminalHeight()

	// The spinner sits right after the logo, so a narrow terminal truncates
	// the details, never the sign that the model is working.
	logo := fmt.Sprintf(" OpenCola v%s ", version)
	rest := ""
	if spinning {
		rest += " " + frame + " "
		if stoppable {
			rest += "esc to stop "
		}
		if queued != "" {
			rest += " queued: " + truncateWidth(queued, 24) + " "
		}
	}
	rest += fmt.Sprintf(" Provider: %s  Model: %s  Status: %s ", provName, modelName, status)
	if t.ag.IsConnected() {
		rest += t.engineStats()
	}
	logo = truncateWidth(logo, width)
	rest = truncateWidth(rest, width-displayWidth(logo))
	pad := width - displayWidth(logo) - displayWidth(rest)
	if pad > 0 {
		rest += strings.Repeat(" ", pad)
	}

	terminalMu.Lock()
	defer terminalMu.Unlock()

	fmt.Print("\033[?25l")
	fmt.Print("\033[s")
	fmt.Print("\033[r")
	fmt.Printf("\033[%d;1H", height)
	fmt.Print("\033[2K")

	fmt.Printf("\033[1;97m\033[48;2;0;70;180m%s\033[0m", logo)
	fmt.Printf("\033[48;2;45;55;65m\033[38;2;190;200;210m%s\033[0m", rest)
	t.reserveStatusLine()
	fmt.Print("\033[u")
	fmt.Print("\033[?25h")
}

// renderEventLog prints a timestamped line; long ones continue under the
// text, indented past the time.
func (t *TUI) renderEventLog(message string) {
	t.endStreamLine()
	ts := "[" + time.Now().Format("15:04:05") + "] "
	terminalMu.Lock()
	fmt.Printf("\033[%d;1H\033[2K", t.contentBottomRow())
	f := newFlow(getTerminalWidth(), len(ts))
	fmt.Print(f.Write(ts+message) + f.Flush() + "\r\n")
	terminalMu.Unlock()
	t.renderStatusBar()
}

func (t *TUI) handleCommand(input string) bool {
	parts := strings.Fields(input)
	cmd := strings.ToLower(parts[0])

	switch cmd {
	case "/help":
		fmt.Println("Available commands:")
		printTable([][2]string{
			{"/connect <provider>", "Connect to a provider: " + strings.Join(providerSlugs(), ", ")},
			{"/connect local <url>", "Connect to an engine on this machine (http or unix:// socket)"},
			{"/model <slug>", "Select a model"},
			{"/models", "Open model selector"},
			{"/reset", "Reset conversation"},
			{"/clear", "Clear the screen"},
			{"/status", "Show current status"},
			{"/exit, /quit, :q", "Exit the program"},
			{"quit, exit", "Exit the program (no slash)"},
			{"Esc, Ctrl-C", "While the model answers: stop it"},
			{"Enter", "While the model answers: send what you typed after it"},
		})

	case "/connect":
		if len(parts) < 2 {
			fmt.Println("Usage: /connect <provider>")
			fmt.Printf("  providers: %s\n", strings.Join(providerLabels(), ", "))
			return false
		}

		provType := parts[1]
		if provType == localProviderSlug {
			if len(parts) < 3 {
				fmt.Println("Usage: /connect local <base-url>   e.g. http://127.0.0.1:8080/v1 or unix:///run/llama.sock")
				return false
			}
			t.connectLocal(&config.ProviderConfig{Name: localProviderSlug, Provider: localProviderSlug, BaseURL: parts[2]})
			return false
		}
		profile, ok := findProviderProfile(provType)
		if ok && profile.Local {
			base := profile.BaseURL
			if len(parts) >= 3 {
				base = parts[2]
			}
			t.connectLocal(&config.ProviderConfig{Name: profile.Label, Provider: profile.Slug, BaseURL: base})
			return false
		}
		if !ok {
			fmt.Printf("Unknown provider: %s\n", provType)
			fmt.Printf("Available: %s\n", strings.Join(providerLabels(), ", "))
			return false
		}

		apiKey, err := readAPIKey(profile.Label)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error reading API key: %v\n", err)
			return false
		}
		apiKey = strings.TrimSpace(apiKey)

		if apiKey == "" {
			fmt.Println("API key is required")
			return false
		}

		baseURL := profile.BaseURL
		t.connect(&config.ProviderConfig{
			Name:     profile.Label,
			Provider: profile.Slug,
			APIKey:   apiKey,
			BaseURL:  baseURL,
			Model:    profile.DefaultModel,
		})
		t.cfg.AddProvider(config.ProviderConfig{
			Name:     profile.Label,
			Provider: profile.Slug,
			APIKey:   apiKey,
			BaseURL:  baseURL,
			Model:    profile.DefaultModel,
		})
		t.cfg.Save(t.cfgPath)

		t.envCfg.APIKey = apiKey
		t.envCfg.BaseURL = baseURL
		t.envCfg.Save(t.envPath)

		fmt.Printf("Connected to %s\n", profile.Label)
		t.renderStatusBar()

	case "/model", "/models":
		if !t.ag.IsConnected() {
			fmt.Println("Not connected to any provider. Use /connect first.")
			return false
		}

		if len(parts) >= 2 {
			selected := parts[1]
			if label, ok := t.selectModel(selected); ok {
				fmt.Printf("Selected model: %s (%s)\n", label, selected)
			}
			return false
		}

		models, err := t.ag.ListModels(t.ctx)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			return false
		}

		selected := showModelMenu(models)
		if selected != "" {
			if label, ok := t.selectModel(selected); ok {
				fmt.Printf("Selected model: %s (%s)\n", label, selected)
			}
		}

	case "/quest", "/quests":
		cwd, _ := os.Getwd()
		if err := questList(cwd); err != nil {
			fmt.Println(err)
		}
		fmt.Println("Run a quest in another terminal: opencola quest <name> \"<objective>\"")

	case "/reset":
		t.ag.Reset()
		fmt.Println("Session reset")

	case "/clear":
		t.renderInitialLayout(false)

	case "/status":
		if t.ag.IsConnected() {
			fmt.Printf("Provider: %s  Model: %s%s\n", t.ag.ProviderName(), t.ag.ModelName(), t.engineStats())
			if t.sessPrompt > 0 {
				fmt.Printf("Session: %s prompt tokens, %s from the engine cache (%d%%)\n",
					formatTokens(t.sessPrompt), formatTokens(t.sessCached), t.sessCached*100/t.sessPrompt)
			}
		} else {
			fmt.Println("Not connected. Start a local engine or use /connect.")
		}
		t.renderStatusBar()

	case "/spin":
		t.toggleSpinner()

	case "/exit", "/quit":
		return true

	default:
		fmt.Printf("Unknown command: %s. Type /help for available commands.\n", cmd)
	}

	return false
}

func (t *TUI) refreshInputModelOptions() {
	if !t.ag.IsConnected() {
		t.models = nil
		t.modelsKey = ""
		t.input.SetModelOptions(nil, "")
		return
	}

	key := t.ag.ProviderName()
	if key != t.modelsKey || len(t.models) == 0 {
		if profile, ok := findProviderProfileByLabel(key); ok && len(profile.Models) > 0 {
			t.models = profile.Models
			t.modelsKey = key
		} else {
			models, err := t.ag.ListModels(t.ctx)
			if err == nil {
				t.models = models
				t.modelsKey = key
			}
		}
	}

	t.input.SetModelOptions(t.models, t.ag.ModelName())
}

func (t *TUI) selectModel(slug string) (string, bool) {
	slug = strings.TrimSpace(slug)
	if slug == "" {
		return "", false
	}

	label := slug
	for _, model := range t.models {
		if model.ID == slug {
			if model.Name != "" {
				label = model.Name
			}
			break
		}
	}

	t.ag.SetModel(slug)
	if active := t.cfg.ActiveProvider(); active != nil && !t.activeLocal {
		active.Model = slug
		_ = t.cfg.Save(t.cfgPath)
	}
	t.envCfg.Model = slug
	_ = t.envCfg.Save(t.envPath)
	t.input.SetModelOptions(t.models, slug)
	t.renderStatusBar()

	return label, true
}

func readAPIKey(providerName string) (string, error) {
	terminalMu.Lock()
	defer terminalMu.Unlock()

	fmt.Printf("Please enter your API key for %s: ", providerName)

	fd := int(os.Stdin.Fd())
	state, err := term.MakeRaw(fd)
	if err != nil {
		fmt.Println()
		return "", err
	}
	defer term.Restore(fd, state)

	var input strings.Builder
	reader := keys()

	for {
		ch, _, err := reader.ReadRune()
		if err != nil {
			fmt.Println()
			return input.String(), err
		}

		switch ch {
		case '\r', '\n':
			fmt.Print("\r\n")
			return input.String(), nil
		case 3:
			fmt.Print("\r\n")
			return "", fmt.Errorf("interrupt")
		case 127, '\b':
			if input.Len() > 0 {
				value := []rune(input.String())
				value = value[:len(value)-1]
				input.Reset()
				input.WriteString(string(value))
			}
		default:
			if ch >= 32 {
				input.WriteRune(ch)
			}
		}
	}
}

func (t *TUI) startSpinner() {
	go func() {
		ticker := time.NewTicker(50 * time.Millisecond)
		defer ticker.Stop()

		for {
			select {
			case <-t.spinnerDone:
				return
			case <-ticker.C:
				t.spinnerMu.Lock()
				if t.spinning {
					first := spinnerBuffer[0]
					copy(spinnerBuffer[:len(spinnerBuffer)-1], spinnerBuffer[1:])
					spinnerBuffer[len(spinnerBuffer)-1] = first
				}
				spinning := t.spinning
				t.spinnerMu.Unlock()
				if spinning {
					t.renderStatusBar()
				}
			}
		}
	}()
}

func (t *TUI) stopSpinner() {
	select {
	case <-t.spinnerDone:
	default:
		close(t.spinnerDone)
	}
}

func (t *TUI) toggleSpinner() {
	t.spinnerMu.Lock()
	defer t.spinnerMu.Unlock()

	t.spinning = !t.spinning
	spinnerBuffer = []byte(spinnerSeed)
}

func (t *TUI) enableSpinner() {
	t.spinnerMu.Lock()
	defer t.spinnerMu.Unlock()

	t.spinning = true
	spinnerBuffer = []byte(spinnerSeed)
}

func (t *TUI) disableSpinner() {
	t.spinnerMu.Lock()
	defer t.spinnerMu.Unlock()

	t.spinning = false
}

func (t *TUI) printGoodbye() {
	t.stopSpinner()
	fmt.Print("\033[r")
	fmt.Print("\033[2J\033[H")
	fmt.Println()
	fmt.Println("Goodbye! Thanks for using OpenCola. See you next time!")
	fmt.Println()
}

func showModelMenu(models []provider.ModelInfo) string {
	if len(models) == 0 {
		fmt.Println("No models available")
		return ""
	}

	maxShow := 4
	if len(models) < maxShow {
		maxShow = len(models)
	}

	selected := 0
	offset := 0

	fd := int(os.Stdin.Fd())
	state, _ := term.MakeRaw(fd)
	defer term.Restore(fd, state)

	reader := keys()

	renderMenu := func() {
		fmt.Println()
		for i := 0; i < maxShow; i++ {
			idx := offset + i
			if idx >= len(models) {
				break
			}
			cursor := "  "
			if idx == selected {
				cursor = "> "
			}
			name := models[idx].Name
			if name == "" {
				name = models[idx].ID
			}
			if name == models[idx].ID {
				fmt.Printf("%s %s\n", cursor, models[idx].ID)
			} else {
				fmt.Printf("%s %s (%s)\n", cursor, name, models[idx].ID)
			}
		}
	}

	clearMenu := func() {
		fmt.Printf("\033[%dA", maxShow+1)
		for i := 0; i < maxShow+1; i++ {
			fmt.Print("\033[2K\033[G")
		}
	}

	renderMenu()

	for {
		b, _, _ := reader.ReadRune()
		switch b {
		case 'A':
			if selected > 0 {
				selected--
				if selected < offset {
					offset = selected
				}
			}
			clearMenu()
			renderMenu()

		case 'B':
			if selected < len(models)-1 {
				selected++
				if selected >= offset+maxShow {
					offset = selected - maxShow + 1
				}
			}
			clearMenu()
			renderMenu()

		case '\r', '\n':
			clearMenu()
			fmt.Print("\033[1A\033[2K\033[G")
			return models[selected].ID
		}
	}
}

// localProviderSlug names the endpoint configured by a custom OPENAI_BASE_URL
// in ~/.opencolarc, typically an inference server running on this machine.
const localProviderSlug = "local"

// localEndpointFromEnv returns a provider for OPENAI_BASE_URL when it points
// somewhere other than a built-in remote profile, or nil. A URL matching a
// known local engine gets that engine's name and no API key.
func localEndpointFromEnv(env *config.EnvConfig) *config.ProviderConfig {
	baseURL := strings.TrimRight(strings.TrimSpace(env.BaseURL), "/")
	if baseURL == "" {
		return nil
	}
	for _, profile := range providerProfiles {
		if strings.TrimRight(profile.BaseURL, "/") == baseURL {
			return nil
		}
	}
	for _, profile := range localEngineProfiles {
		if strings.TrimRight(profile.BaseURL, "/") == baseURL {
			return &config.ProviderConfig{
				Name:     profile.Label,
				Provider: profile.Slug,
				BaseURL:  baseURL,
				Model:    env.Model,
			}
		}
	}
	return &config.ProviderConfig{
		Name:     localProviderSlug,
		Provider: localProviderSlug,
		BaseURL:  baseURL,
		APIKey:   env.APIKey,
		Model:    env.Model,
	}
}

func newProvider(slug, apiKey, model, baseURL string) provider.Provider {
	profile, ok := findProviderProfile(slug)
	if !ok {
		return provider.NewOpenAI(slug, apiKey, model, baseURL)
	}
	if model == "" {
		model = profile.DefaultModel
	}
	return provider.NewOpenAI(profile.Label, apiKey, model, normalizeProviderBaseURL(slug, baseURL), profile.Models)
}

func normalizeProviderBaseURL(slug string, baseURL string) string {
	profile, ok := findProviderProfile(slug)
	if !ok {
		return firstNonEmpty(baseURL, "https://api.openai.com/v1")
	}
	if profile.Local {
		return firstNonEmpty(baseURL, profile.BaseURL)
	}
	return profile.BaseURL
}

func findProviderProfile(slug string) (providerProfile, bool) {
	for _, profile := range allProviderProfiles() {
		if profile.Slug == slug {
			return profile, true
		}
	}
	return providerProfile{}, false
}

func findProviderProfileByLabel(label string) (providerProfile, bool) {
	for _, profile := range allProviderProfiles() {
		if profile.Label == label {
			return profile, true
		}
	}
	return providerProfile{}, false
}

func mustProviderProfile(slug string) providerProfile {
	profile, ok := findProviderProfile(slug)
	if !ok {
		panic("unknown provider profile: " + slug)
	}
	return profile
}

func providerSlugs() []string {
	slugs := make([]string, 0, len(providerProfiles))
	for _, profile := range allProviderProfiles() {
		slugs = append(slugs, profile.Slug)
	}
	return slugs
}

func providerLabels() []string {
	labels := make([]string, 0, len(providerProfiles))
	for _, profile := range allProviderProfiles() {
		labels = append(labels, fmt.Sprintf("%s (%s)", profile.Label, profile.Slug))
	}
	return labels
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func openCodeZenChatModels() []provider.ModelInfo {
	return []provider.ModelInfo{
		{ID: "qwen3.6-plus", Name: "Qwen3.6 Plus"},
		{ID: "qwen3.5-plus", Name: "Qwen3.5 Plus"},
		{ID: "minimax-m2.7", Name: "MiniMax M2.7"},
		{ID: "minimax-m2.5", Name: "MiniMax M2.5"},
		{ID: "minimax-m2.5-free", Name: "MiniMax M2.5 Free"},
		{ID: "glm-5.1", Name: "GLM 5.1"},
		{ID: "glm-5", Name: "GLM 5"},
		{ID: "kimi-k2.5", Name: "Kimi K2.5"},
		{ID: "kimi-k2.6", Name: "Kimi K2.6"},
		{ID: "big-pickle", Name: "Big Pickle"},
		{ID: "deepseek-v4-flash-free", Name: "DeepSeek V4 Flash Free"},
		{ID: "ring-2.6-1t-free", Name: "Ring 2.6 1T Free"},
		{ID: "nemotron-3-super-free", Name: "Nemotron 3 Super Free"},
	}
}

func openCodeGoChatModels() []provider.ModelInfo {
	return []provider.ModelInfo{
		{ID: "glm-5.1", Name: "GLM 5.1"},
		{ID: "glm-5", Name: "GLM 5"},
		{ID: "kimi-k2.5", Name: "Kimi K2.5"},
		{ID: "kimi-k2.6", Name: "Kimi K2.6"},
		{ID: "deepseek-v4-pro", Name: "DeepSeek V4 Pro"},
		{ID: "deepseek-v4-flash", Name: "DeepSeek V4 Flash"},
		{ID: "mimo-v2.5", Name: "MiMo-V2.5"},
		{ID: "mimo-v2.5-pro", Name: "MiMo-V2.5-Pro"},
		{ID: "qwen3.6-plus", Name: "Qwen3.6 Plus"},
		{ID: "qwen3.5-plus", Name: "Qwen3.5 Plus"},
	}
}
