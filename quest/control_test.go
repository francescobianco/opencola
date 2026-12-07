package quest

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/francescobianco/opencola/agent"
	"github.com/francescobianco/opencola/lanes"
	"github.com/francescobianco/opencola/tools"
)

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestOperatorAttachTalksAndSteers(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	gitInit(t, dir)
	q, _ := Create(dir, "steer", "build something endless")
	m := &cycleModel{dir: dir}
	r := &Runner{
		Quest:     q,
		NewAgent:  func() *agent.Agent { return agent.New(m, []tools.Tool{tools.WriteFileTool{}}) },
		Router:    lanes.NewRouter(m),
		MaxCycles: 2,
		Pause:     time.Minute, // the operator's resume skips it
	}
	done := make(chan error)
	go func() { done <- r.Run(context.Background(), nil) }()

	waitFor(t, "first cycle", func() bool { return q.State().Cycles == 1 })
	conn, err := net.Dial("unix", q.State().Control)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	events := bufio.NewScanner(conn)
	next := func(kind string) map[string]any {
		t.Helper()
		conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		for events.Scan() {
			var e map[string]any
			json.Unmarshal(events.Bytes(), &e)
			if e["type"] == kind {
				return e
			}
		}
		t.Fatalf("no %s event", kind)
		return nil
	}
	send := func(cmd map[string]string) {
		data, _ := json.Marshal(cmd)
		conn.Write(append(data, '\n'))
	}

	if hello := next("hello"); hello["name"] != "steer" || hello["cycles"] != float64(1) {
		t.Fatalf("hello %v", hello)
	}
	waitFor(t, "client count", func() bool { return q.State().Clients == 1 })

	send(map[string]string{"type": "say", "text": "focus on the parser", "from": "francesco"})
	if msg := next("message"); msg["from"] != "francesco" {
		t.Fatalf("message %v", msg)
	}
	if reply := next("reply"); reply["to"] != "francesco" || reply["text"] == "" {
		t.Fatalf("reply %v", reply)
	}
	send(map[string]string{"type": "direct", "text": "keep everything in pure Prolog", "from": "claude"})
	if d := next("direction"); d["text"] != "keep everything in pure Prolog" {
		t.Fatalf("direction %v", d)
	}
	send(map[string]string{"type": "resume"})

	if err := <-done; err != nil {
		t.Fatal(err)
	}
	conn.Close()
	time.Sleep(50 * time.Millisecond) // let the server side notice
	brief := m.briefs[1]
	for _, want := range []string{"Standing direction from the operator (follow it): keep everything in pure Prolog", "francesco: focus on the parser"} {
		if !strings.Contains(brief, want) {
			t.Fatalf("cycle 2 brief lacks %q:\n%s", want, brief)
		}
	}
	if q.Direction() != "keep everything in pure Prolog" {
		t.Fatalf("direction not persisted: %q", q.Direction())
	}
	if st := q.State(); st.PID != 0 || st.Control != "" || st.Clients != 0 {
		t.Fatalf("live state not cleared: %+v", st)
	}
}
