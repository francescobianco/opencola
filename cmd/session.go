package cmd

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/francescobianco/opencola/ocp"
)

// Detached sessions: an OCP session that lives on its own, so that the
// program driving it (Claude, a script, a person) can attach, detach and
// come back without killing it. See docs/OCP.md, "Detached sessions".

const sessionUsage = `Usage:
  opencola session start <name> [--cwd dir] [--continue] [--no-detect]
                                   start a session in the background
  opencola session serve <name> [...]  run it in the foreground (for launchd, systemd)
  opencola session list [--json]   sessions on this machine
  opencola session stop <name>     end a session (running jobs are cancelled)
  opencola ocp attach <name> [--from N] [--no-wait]
                                   speak OCP to a session on stdin/stdout

A session keeps running when its clients go away. Messages carry a seq;
--from N first replays the messages after N. At the end of input attach
waits for running jobs (--no-wait leaves at once; the jobs go on).`

// sessionInfo is ~/.config/opencola/sessions/<name>.json.
type sessionInfo struct {
	Name      string    `json:"name"`
	Workspace string    `json:"workspace"`
	PID       int       `json:"pid"`
	Socket    string    `json:"socket"`
	Log       string    `json:"log"`
	Started   time.Time `json:"started"`
	Stopped   time.Time `json:"stopped,omitempty"`
	Version   string    `json:"version"`
	Alive     bool      `json:"alive"` // computed by list
}

var sessionName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

func sessionsDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".opencola", "detached")
	}
	// Not "sessions": that directory holds the saved TUI conversations.
	return filepath.Join(home, ".config", "opencola", "detached")
}

func sessionSocket(name string) string {
	sum := sha256.Sum256([]byte(sessionsDir() + "/" + name))
	return filepath.Join(os.TempDir(), "opencola-session-"+hex.EncodeToString(sum[:6])+".sock")
}

func loadSession(name string) (sessionInfo, error) {
	var info sessionInfo
	data, err := os.ReadFile(filepath.Join(sessionsDir(), name+".json"))
	if err != nil {
		return info, fmt.Errorf("no session %q (see opencola session list)", name)
	}
	if err := json.Unmarshal(data, &info); err != nil {
		return info, err
	}
	info.Alive = info.Stopped.IsZero() && processAlive(info.PID) && socketAnswers(info.Socket)
	return info, nil
}

func saveSession(info sessionInfo) error {
	_ = os.MkdirAll(sessionsDir(), 0o755)
	info.Alive = false
	data, _ := json.MarshalIndent(info, "", "  ")
	return os.WriteFile(filepath.Join(sessionsDir(), info.Name+".json"), data, 0o644)
}

// sessionStatePath is the live state a session writes for the panel.
func sessionStatePath(name string) string {
	return filepath.Join(sessionsDir(), name+".state.json")
}

func loadSessionState(name string) (ocp.HubStatus, bool) {
	var st ocp.HubStatus
	data, err := os.ReadFile(sessionStatePath(name))
	if err != nil || json.Unmarshal(data, &st) != nil {
		return st, false
	}
	return st, true
}

// allSessions lists the registered sessions, running first, then the most
// recently started.
func allSessions() []sessionInfo {
	entries, _ := os.ReadDir(sessionsDir())
	var list []sessionInfo
	for _, e := range entries {
		n, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok || strings.HasSuffix(n, ".state") {
			continue
		}
		if info, err := loadSession(n); err == nil && info.Name == n {
			list = append(list, info)
		}
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].Alive != list[j].Alive {
			return list[i].Alive
		}
		return list[i].Started.After(list[j].Started)
	})
	return list
}

func socketAnswers(path string) bool {
	conn, err := net.DialTimeout("unix", path, time.Second)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

type sessionOptions struct {
	detect, resume, wait bool
	from                 int
	json                 bool
}

func runSessionCommand(args []string) error {
	opts := sessionOptions{detect: true, wait: true, from: -1}
	var positional []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch a {
		case "-h", "--help":
			fmt.Println(sessionUsage)
			return nil
		case "--cwd":
			if i+1 >= len(args) {
				return errors.New("--cwd requires a value")
			}
			i++
			if err := os.Chdir(args[i]); err != nil {
				return fmt.Errorf("--cwd: %w", err)
			}
		case "--continue":
			opts.resume = true
		case "--no-detect":
			opts.detect = false
		case "--no-wait":
			opts.wait = false
		case "--json":
			opts.json = true
		case "--from":
			if i+1 >= len(args) {
				return errors.New("--from requires a value")
			}
			i++
			n, err := strconv.Atoi(args[i])
			if err != nil || n < 0 {
				return errors.New("--from takes a seq number")
			}
			opts.from = n
		default:
			if strings.HasPrefix(a, "-") {
				return fmt.Errorf("unknown option %s\n\n%s", a, sessionUsage)
			}
			positional = append(positional, a)
		}
	}
	if len(positional) == 0 {
		fmt.Println(sessionUsage)
		return nil
	}
	cmd, rest := positional[0], positional[1:]
	if cmd == "list" {
		return listSessions(opts.json)
	}
	if len(rest) != 1 {
		return fmt.Errorf("%s needs a session name\n\n%s", cmd, sessionUsage)
	}
	name := rest[0]
	if !sessionName.MatchString(name) {
		return fmt.Errorf("invalid session name %q: letters, digits, '.', '_' and '-'", name)
	}
	switch cmd {
	case "start":
		return startSession(name, opts)
	case "serve":
		return serveSession(name, opts)
	case "stop":
		return stopSession(name)
	case "attach":
		return attachSession(name, opts)
	}
	return fmt.Errorf("unknown session command %q\n\n%s", cmd, sessionUsage)
}

// runOCPCommand handles "opencola ocp attach <name>".
func runOCPCommand(args []string) error {
	if len(args) == 0 || args[0] != "attach" {
		return fmt.Errorf("usage: opencola ocp attach <name> [--from N] [--no-wait]\n(for a session tied to stdin/stdout use opencola --ocp)")
	}
	return runSessionCommand(append([]string{"attach"}, args[1:]...))
}

// startSession runs "opencola session serve" detached from this process and
// its terminal, and waits until it accepts connections.
func startSession(name string, opts sessionOptions) error {
	if info, err := loadSession(name); err == nil && info.Alive {
		return fmt.Errorf("session %s is already running (pid %d)", name, info.PID)
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cwd, _ := os.Getwd()
	_ = os.MkdirAll(sessionsDir(), 0o755)
	logPath := filepath.Join(sessionsDir(), name+".log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer logFile.Close()
	args := []string{"session", "serve", name}
	if !opts.detect {
		args = append(args, "--no-detect")
	}
	if opts.resume {
		args = append(args, "--continue")
	}
	cmd := exec.Command(exe, args...)
	cmd.Dir = cwd
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	detachProcess(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()

	socket := sessionSocket(name)
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case err := <-exited:
			return fmt.Errorf("session %s exited at start (%v); see %s", name, err, logPath)
		case <-time.After(100 * time.Millisecond):
		}
		if socketAnswers(socket) {
			fmt.Printf("session %s started (pid %d) in %s\n  attach: opencola ocp attach %s\n  log:    %s\n", name, cmd.Process.Pid, cwd, name, logPath)
			return nil
		}
	}
	return fmt.Errorf("session %s did not open its socket in 30s; see %s", name, logPath)
}

// serveSession is the session process itself.
func serveSession(name string, opts sessionOptions) error {
	signal.Ignore(syscall.SIGHUP)
	socket := sessionSocket(name)
	if socketAnswers(socket) {
		return fmt.Errorf("session %s is already running", name)
	}
	_ = os.Remove(socket)
	ln, err := net.Listen("unix", socket)
	if err != nil {
		return err
	}
	_ = os.Chmod(socket, 0o600)
	// Remove the socket at the end only if it is still ours: a session with
	// the same name may have started meanwhile and created its own.
	if ul, ok := ln.(*net.UnixListener); ok {
		ul.SetUnlinkOnClose(false)
	}
	mine, _ := os.Stat(socket)
	defer func() {
		if cur, err := os.Stat(socket); err == nil && mine != nil && os.SameFile(cur, mine) {
			_ = os.Remove(socket)
		}
	}()

	cwd, _ := os.Getwd()
	info := sessionInfo{Name: name, Workspace: cwd, PID: os.Getpid(), Socket: socket,
		Log: filepath.Join(sessionsDir(), name+".log"), Started: time.Now(), Version: version}
	if err := saveSession(info); err != nil {
		return err
	}
	log := func(format string, a ...any) {
		fmt.Fprintf(os.Stderr, "%s %s\n", time.Now().Format("2006-01-02 15:04:05"), fmt.Sprintf(format, a...))
	}
	log("session %s serving in %s (pid %d, %s)", name, cwd, info.PID, socket)

	cfg, closeTranscript := buildOCPConfig(opts.detect, opts.resume, "session", name)
	defer closeTranscript()

	stop := make(chan struct{})
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT)
	go func() {
		s := <-sig
		log("received %v: shutting down", s)
		close(stop)
	}()
	srv := ocp.New(cfg)
	statePath := sessionStatePath(name)
	srv.OnHubStatus = func(st ocp.HubStatus) {
		data, _ := json.Marshal(st)
		tmp := statePath + ".tmp"
		if os.WriteFile(tmp, data, 0o644) == nil {
			_ = os.Rename(tmp, statePath)
		}
	}
	err = srv.ServeHub(ln, stop)
	if cur, lerr := loadSession(name); lerr == nil && cur.PID == info.PID {
		info.Stopped = time.Now()
		_ = saveSession(info)
	}
	log("session %s stopped", name)
	return err
}

func stopSession(name string) error {
	info, err := loadSession(name)
	if err != nil {
		return err
	}
	if !info.Alive {
		fmt.Printf("session %s is not running\n", name)
		return nil
	}
	conn, err := net.Dial("unix", info.Socket)
	if err != nil {
		return err
	}
	defer conn.Close()
	conn.Write([]byte("shutdown\n"))
	conn.SetReadDeadline(time.Now().Add(2 * time.Minute))
	sc := bufio.NewScanner(conn)
	for sc.Scan() {
		if strings.HasPrefix(sc.Text(), "bye") {
			break
		}
	}
	// Wait for the process to exit, so that a new session with this name
	// can start right away.
	for i := 0; i < 100 && processAlive(info.PID); i++ {
		time.Sleep(100 * time.Millisecond)
	}
	fmt.Printf("session %s stopped\n", name)
	return nil
}

// attachSession bridges stdin/stdout to a session's socket.
func attachSession(name string, opts sessionOptions) error {
	info, err := loadSession(name)
	if err != nil {
		return err
	}
	if !info.Alive {
		return fmt.Errorf("session %s is not running: start it with opencola session start %s", name, name)
	}
	conn, err := net.Dial("unix", info.Socket)
	if err != nil {
		return err
	}
	defer conn.Close()
	if opts.from >= 0 {
		fmt.Fprintf(conn, "replay {\"from\":%d}\n", opts.from)
	}
	received := make(chan struct{})
	go func() {
		io.Copy(os.Stdout, conn)
		close(received)
	}()
	go func() {
		sc := bufio.NewScanner(os.Stdin)
		sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
		for sc.Scan() {
			if _, err := conn.Write(append(sc.Bytes(), '\n')); err != nil {
				return
			}
		}
		// End of input: leave, after the running jobs unless --no-wait.
		if opts.wait {
			conn.Write([]byte("detach {\"wait\":true}\n"))
		} else {
			conn.Write([]byte("detach\n"))
		}
	}()
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	select {
	case <-received:
	case <-sig: // closing the connection detaches; the session goes on
	}
	return nil
}

func listSessions(asJSON bool) error {
	list := allSessions()
	if asJSON {
		data, _ := json.MarshalIndent(list, "", "  ")
		fmt.Println(string(data))
		return nil
	}
	if len(list) == 0 {
		fmt.Println("no sessions (start one with opencola session start <name>)")
		return nil
	}
	for _, s := range list {
		state := "stopped"
		if s.Alive {
			state = fmt.Sprintf("running, pid %d, up %s", s.PID, time.Since(s.Started).Round(time.Second))
		}
		fmt.Printf("%-20s %-36s %s\n", s.Name, state, s.Workspace)
	}
	return nil
}
