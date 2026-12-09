package cmd

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/creack/pty"
	"golang.org/x/term"
)

// ctrlO toggles focus between the freebuff screen and the opencola input
// strip. It is deliberately a key freebuff does not bind.
const ctrlO byte = 0x0f

// chromeRows is the number of terminal rows reserved for opencola at the
// bottom of the screen: one for the input strip, one for the status bar.
const chromeRows = 2

type pilotOptions struct {
	cwd       string
	continueS bool
	prompt    string
}

type pilot struct {
	ptmx          *os.File
	cmd           *exec.Cmd
	input         *InputReader
	focusFreebuff atomic.Bool
	done          chan struct{}
	relayDone     chan struct{}
	binVersion    string
	model         string
	modelAt       time.Time
	hint          string
	hintAt        time.Time
}

func runFreebuffMode(opts pilotOptions) error {
	bin := findFreebuff()
	if bin == "" {
		return errors.New("freebuff CLI not found (install it with: npm install -g freebuff)")
	}

	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return errors.New("opencola freebuff pilot requires an interactive terminal")
	}

	if !freebuffLoggedIn() {
		fmt.Fprintln(os.Stderr, "OpenCola: freebuff is not logged in yet — the login screen will appear inside freebuff (or run: freebuff login)")
	}

	if opts.cwd == "" {
		opts.cwd, _ = os.Getwd()
	}
	if abs, err := filepath.Abs(opts.cwd); err == nil {
		opts.cwd = abs
	}

	fd := int(os.Stdin.Fd())
	state, err := term.MakeRaw(fd)
	if err != nil {
		return err
	}
	defer term.Restore(fd, state)

	cmd := exec.Command(bin, "--cwd", opts.cwd)
	if opts.continueS {
		cmd.Args = append(cmd.Args, "--continue")
	}

	ptmx, err := pty.Start(cmd)
	if err != nil {
		return fmt.Errorf("start freebuff: %w", err)
	}
	defer ptmx.Close()

	p := &pilot{
		ptmx:       ptmx,
		cmd:        cmd,
		input:      NewInputReader(),
		done:       make(chan struct{}),
		relayDone:  make(chan struct{}),
		binVersion: freebuffVersion(bin),
	}
	p.focusFreebuff.Store(true)
	p.setHint("Ctrl-o toggles focus · /help for commands")

	go func() {
		_ = cmd.Wait()
		close(p.done)
	}()
	go p.relay()

	p.resize()
	p.drawChrome()

	if opts.prompt != "" {
		p.injectPrompt(opts.prompt)
	}

	sigCh := make(chan os.Signal, 4)
	notifyResize(sigCh)
	signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(sigCh)

	buf := make([]byte, 1)
	for {
		select {
		case <-p.done:
			p.drainRelay()
			p.exitScreen("Goodbye! Thanks for using OpenCola. See you next time!")
			return nil

		case s := <-sigCh:
			switch {
			case isResizeSignal(s):
				p.resize()
			default:
				p.killFreebuff()
				p.exitScreen("OpenCola interrupted. Goodbye!")
				return nil
			}

		default:
		}

		n, err := os.Stdin.Read(buf)
		if err != nil {
			p.killFreebuff()
			p.exitScreen("Goodbye! Thanks for using OpenCola. See you next time!")
			return nil
		}
		if n == 0 {
			continue
		}

		if p.focusFreebuff.Load() {
			if buf[0] == ctrlO {
				p.focusFreebuff.Store(false)
				p.drawChrome()
				continue
			}
			// Pass-through: every keystroke goes to freebuff untouched.
			if _, err := p.ptmx.Write(buf[:n]); err != nil {
				return err
			}
			continue
		}

		// Focus is on the opencola input strip.
		p.input.abortOnCtrlO = true
		line, err := p.input.ReadLineWith(bufio.NewReader(os.Stdin))
		p.input.abortOnCtrlO = false
		if errors.Is(err, errPromptAbort) || errors.Is(err, errInterrupt) {
			p.focusFreebuff.Store(true)
			p.drawChrome()
			continue
		}
		if err != nil {
			p.killFreebuff()
			p.exitScreen("Goodbye! Thanks for using OpenCola. See you next time!")
			return nil
		}

		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}

		if strings.HasPrefix(line, "/") {
			if p.pilotCommand(line) {
				p.exitScreen("Goodbye! Thanks for using OpenCola. See you next time!")
				return nil
			}
			continue
		}

		p.injectPrompt(line)
		p.focusFreebuff.Store(true)
		p.drawChrome()
	}
}

func (p *pilot) relay() {
	defer close(p.relayDone)

	buf := make([]byte, 32*1024)
	clearSeq := []byte("\x1b[2J")
	altIn := []byte("\x1b[?1049h")
	altOut := []byte("\x1b[?1049l")

	for {
		n, err := p.ptmx.Read(buf)
		if n > 0 {
			chunk := buf[:n]
			terminalMu.Lock()
			_, _ = os.Stdout.Write(chunk)
			if !p.focusFreebuff.Load() ||
				bytes.Contains(chunk, clearSeq) ||
				bytes.Contains(chunk, altIn) ||
				bytes.Contains(chunk, altOut) {
				p.drawChromeLocked()
			}
			terminalMu.Unlock()
		}
		if err != nil {
			return
		}
	}
}

func (p *pilot) drainRelay() {
	select {
	case <-p.relayDone:
	case <-time.After(250 * time.Millisecond):
	}
}

func (p *pilot) resize() {
	w, h := getTerminalWidth(), getTerminalHeight()
	rows := h - chromeRows
	if rows < 1 {
		rows = 1
	}
	_ = pty.Setsize(p.ptmx, &pty.Winsize{Rows: uint16(rows), Cols: uint16(w)})
	p.drawChrome()
}

func (p *pilot) injectPrompt(text string) {
	_, _ = p.ptmx.Write([]byte(text))
	_, _ = p.ptmx.Write([]byte{'\r'})
}

func (p *pilot) killFreebuff() {
	if p.cmd.Process != nil {
		_ = p.cmd.Process.Kill()
	}
}

func (p *pilot) exitScreen(message string) {
	terminalMu.Lock()
	defer terminalMu.Unlock()
	fmt.Print("\x1b[?1049l\x1b[?25h\x1b[r")
	fmt.Print("\x1b[2J\x1b[H")
	fmt.Println()
	fmt.Println(message)
	fmt.Println()
}

func (p *pilot) pilotCommand(line string) bool {
	parts := strings.Fields(line)
	cmd := strings.ToLower(parts[0])

	switch cmd {
	case "/help":
		p.setHint("Ctrl-o focus · prompt+Enter → freebuff · /status · /model · /quit")

	case "/status":
		p.setHint(fmt.Sprintf("freebuff %s · model %s · focus %s · cwd %s",
			p.binVersion, p.modelName(), p.focusName(), p.cwdName()))

	case "/model":
		p.setHint(fmt.Sprintf("model %s · switch inside freebuff (Ctrl-o, then type /model)", p.modelName()))

	case "/quit":
		p.killFreebuff()
		return true

	default:
		p.setHint("unknown pilot command " + cmd + " · /help")
	}

	p.drawChrome()
	return false
}

func (p *pilot) setHint(text string) {
	p.hint = text
	p.hintAt = time.Now()
}

func (p *pilot) cwdName() string {
	cwd, err := os.Getwd()
	if err != nil {
		return "?"
	}
	return cwd
}

func (p *pilot) focusName() string {
	if p.focusFreebuff.Load() {
		return "freebuff"
	}
	return "opencola"
}

func (p *pilot) modelName() string {
	if p.model == "" || time.Since(p.modelAt) > 2*time.Second {
		if m := freebuffModel(); m != "" {
			p.model = m
		}
		p.modelAt = time.Now()
	}
	if p.model == "" {
		return "unknown"
	}
	return p.model
}

func (p *pilot) drawChrome() {
	terminalMu.Lock()
	defer terminalMu.Unlock()
	p.drawChromeLocked()
}

func (p *pilot) drawChromeLocked() {
	w, h := getTerminalWidth(), getTerminalHeight()
	if h < chromeRows+1 {
		return
	}

	status := p.statusText()
	padding := w - len([]rune(status))
	if padding < 0 {
		padding = 0
	}
	status += strings.Repeat(" ", padding)

	logo := " OpenCola v" + version + " "
	logoLen := len([]rune(logo))
	if logoLen > len([]rune(status)) {
		logoLen = len([]rune(status))
	}
	logoPart := string([]rune(status)[:logoLen])
	restPart := string([]rune(status)[logoLen:])

	fmt.Printf("\x1b[%d;1H\x1b[2K", h)
	fmt.Printf("\x1b[1;97m\x1b[48;2;92;46;168m%s\x1b[0m", logoPart)
	fmt.Printf("\x1b[48;2;45;55;65m\x1b[38;2;190;200;210m%s\x1b[0m", restPart)

	if p.focusFreebuff.Load() {
		// Keep the input strip clean while freebuff owns the screen.
		fmt.Printf("\x1b[%d;1H\x1b[2K", h-1)
		return
	}

	p.input.SetPromptRow(h - 1)
	p.input.renderLineLocked()
}

func (p *pilot) statusText() string {
	if p.hint != "" && time.Since(p.hintAt) < 5*time.Second {
		return " " + p.hint + " "
	}
	return fmt.Sprintf(" OpenCola v%s · freebuff %s · model %s · focus %s ",
		version, p.binVersion, p.modelName(), p.focusName())
}

// findFreebuff locates the freebuff CLI: explicit env override, then the
// installed binary, then the npm launcher on PATH.
func findFreebuff() string {
	if bin := os.Getenv("FREE_BUFF_BIN"); bin != "" {
		if info, err := os.Stat(bin); err == nil && !info.IsDir() {
			return bin
		}
	}
	if home, err := os.UserHomeDir(); err == nil {
		bin := filepath.Join(home, ".config", "manicode", "freebuff")
		if info, err := os.Stat(bin); err == nil && !info.IsDir() {
			return bin
		}
	}
	if bin, err := exec.LookPath("freebuff"); err == nil {
		return bin
	}
	return ""
}

func freebuffVersion(bin string) string {
	out, err := exec.Command(bin, "--version").Output()
	if err != nil {
		return "?"
	}
	return strings.TrimSpace(string(out))
}

func freebuffLoggedIn() bool {
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	_, err = os.Stat(filepath.Join(home, ".config", "manicode", "credentials.json"))
	return err == nil
}

func freebuffModel() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	data, err := os.ReadFile(filepath.Join(home, ".config", "manicode", "settings.json"))
	if err != nil {
		return ""
	}
	return parseFreebuffModel(data)
}

func parseFreebuffModel(data []byte) string {
	var settings struct {
		FreebuffModel string `json:"freebuffModel"`
	}
	if err := json.Unmarshal(data, &settings); err != nil {
		return ""
	}
	return settings.FreebuffModel
}
