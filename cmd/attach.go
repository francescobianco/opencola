package cmd

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"strings"
	"time"

	"github.com/francescobianco/opencola/quest"
)

// dialQuest connects to the control socket of a running quest.
func dialQuest(workspace, name string) (*quest.Quest, net.Conn, error) {
	q, err := quest.Load(workspace, name)
	if err != nil {
		return nil, nil, err
	}
	st := q.State()
	if !st.Running() {
		return q, nil, fmt.Errorf("quest %s is not running: start it with opencola quest %s", q.Name, q.Name)
	}
	path := st.Control
	if path == "" {
		path = quest.SocketPath(q)
	}
	conn, err := net.Dial("unix", path)
	if err != nil {
		return q, nil, fmt.Errorf("cannot attach to %s: %w", q.Name, err)
	}
	return q, conn, nil
}

func sendCommand(conn net.Conn, cmd map[string]string) error {
	data, _ := json.Marshal(cmd)
	_, err := conn.Write(append(data, '\n'))
	return err
}

func defaultOperator() string {
	if u := os.Getenv("USER"); u != "" {
		return u
	}
	return "operator"
}

// questAttach opens an operator session on a running quest: live events on
// screen, and every line typed is a message to the quest. With asJSON, the
// raw protocol is exchanged instead, for programs and agents.
func questAttach(workspace, name, as string, asJSON bool) error {
	q, conn, err := dialQuest(workspace, name)
	if err != nil {
		return err
	}
	defer conn.Close()

	done := make(chan struct{})
	go func() {
		defer close(done)
		scanner := bufio.NewScanner(conn)
		scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
		for scanner.Scan() {
			if asJSON {
				fmt.Println(scanner.Text())
				continue
			}
			var e map[string]any
			if json.Unmarshal(scanner.Bytes(), &e) == nil {
				printEvent(e, as)
			}
		}
		if !asJSON {
			fmt.Println("\n[detached: the quest has stopped]")
		}
	}()

	if !asJSON {
		fmt.Printf("attached to quest %s as %s. Type to talk to it; /help for commands, /quit to detach.\n", q.Name, as)
	}
	input := bufio.NewScanner(os.Stdin)
	input.Buffer(make([]byte, 64*1024), 1024*1024)
	for input.Scan() {
		line := strings.TrimSpace(input.Text())
		if line == "" {
			continue
		}
		if asJSON && strings.HasPrefix(line, "{") {
			if _, err := conn.Write([]byte(line + "\n")); err != nil {
				return err
			}
			continue
		}
		if line == "/quit" || line == "/detach" {
			return nil
		}
		cmd, ok := operatorCommand(line, as)
		if !ok {
			fmt.Println(attachHelp)
			continue
		}
		if err := sendCommand(conn, cmd); err != nil {
			return err
		}
	}
	if asJSON {
		// End of input: keep reading until the quest closes or a short grace
		// period passes, so replies to the last messages are not lost.
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	}
	return nil
}

const attachHelp = `commands:
  <text>            talk to the quest; it also guides the next cycle
  /direct <text>    set the standing direction (followed every cycle); /direct alone clears it
  /pause            pause after the current cycle
  /resume           resume
  /status           show progress
  /stop             stop the quest after the current cycle
  /quit             detach (the quest keeps running)`

func operatorCommand(line, as string) (map[string]string, bool) {
	if !strings.HasPrefix(line, "/") {
		return map[string]string{"type": "say", "text": line, "from": as}, true
	}
	word, rest, _ := strings.Cut(line, " ")
	switch word {
	case "/direct":
		return map[string]string{"type": "direct", "text": strings.TrimSpace(rest), "from": as}, true
	case "/pause", "/resume", "/status", "/stop":
		return map[string]string{"type": word[1:], "from": as}, true
	}
	return nil, false
}

func printEvent(e map[string]any, me string) {
	str := func(k string) string { s, _ := e[k].(string); return s }
	switch e["type"] {
	case "hello":
		fmt.Printf("\n\033[1mquest %s\033[0m · %v cycles · %s\n", str("name"), e["cycles"], str("objective"))
		if d := str("direction"); d != "" {
			fmt.Printf("direction: %s\n", d)
		}
		if a := str("activity"); a != "" {
			fmt.Printf("now: %s\n", a)
		}
		if recent, ok := e["recent"].([]any); ok && len(recent) > 0 {
			fmt.Printf("last: %s\n", compactText(fmt.Sprint(recent[len(recent)-1]), 300))
		}
	case "log":
		fmt.Printf("\033[2m%s\033[0m\n", str("text"))
	case "activity":
		// shown in the panel and in status; too chatty for the terminal
	case "message":
		if str("from") != me {
			fmt.Printf("\033[36m%s>\033[0m %s\n", str("from"), str("text"))
		}
	case "reply":
		fmt.Printf("\033[1;33mquest>\033[0m %s\n", str("text"))
	case "direction":
		fmt.Printf("\033[35mdirection (%s):\033[0m %s\n", str("from"), orNone(str("text")))
	case "paused", "resumed":
		fmt.Printf("\033[35m%s by %s\033[0m %s\n", e["type"], str("from"), str("text"))
	case "status":
		data, _ := json.MarshalIndent(e, "", "  ")
		fmt.Println(string(data))
	case "error":
		fmt.Printf("\033[31merror:\033[0m %s\n", str("message"))
	}
}

func orNone(s string) string {
	if s == "" {
		return "(cleared)"
	}
	return s
}

// questOneShot sends one command and, for "say", waits for the reply.
func questOneShot(workspace, name string, cmd map[string]string, timeout time.Duration) error {
	_, conn, err := dialQuest(workspace, name)
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := sendCommand(conn, cmd); err != nil {
		return err
	}
	want := map[string]string{"say": "reply", "direct": "direction", "pause": "paused", "resume": "resumed", "status": "status", "stop": "log"}[cmd["type"]]
	deadline := time.Now().Add(timeout)
	_ = conn.SetReadDeadline(deadline)
	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		var e map[string]any
		if json.Unmarshal(scanner.Bytes(), &e) != nil || e["type"] != want {
			if e["type"] == "error" {
				return fmt.Errorf("%v", e["message"])
			}
			continue
		}
		if want == "reply" && e["to"] != cmd["from"] {
			continue
		}
		switch want {
		case "reply":
			fmt.Println(e["text"])
		case "status":
			data, _ := json.MarshalIndent(e, "", "  ")
			fmt.Println(string(data))
		default:
			fmt.Printf("%s: %v\n", want, e["text"])
		}
		return nil
	}
	return fmt.Errorf("no answer within %s", timeout)
}
