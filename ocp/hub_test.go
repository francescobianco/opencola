package ocp

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/francescobianco/opencola/agent"
	"github.com/francescobianco/opencola/provider"
)

// gatedModel answers a chat only when released.
type gatedModel struct {
	fakeModel
	release chan struct{}
}

func (m gatedModel) Chat(ctx context.Context, msgs []provider.Message, tools []provider.ToolDefinition, h provider.StreamHandler) (provider.Response, error) {
	select {
	case <-m.release:
	case <-ctx.Done():
		return provider.Response{}, ctx.Err()
	}
	return m.fakeModel.Chat(ctx, msgs, tools, h)
}

type hubConn struct {
	t    *testing.T
	conn net.Conn
	in   *bufio.Scanner
}

func dialHub(t *testing.T, path string) *hubConn {
	t.Helper()
	conn, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	return &hubConn{t: t, conn: conn, in: bufio.NewScanner(conn)}
}

func (c *hubConn) send(line string) { c.conn.Write([]byte(line + "\n")) }

// until reads messages until one with the keyword (and matching) arrives.
func (c *hubConn) until(keyword string, match func(map[string]any) bool) map[string]any {
	c.t.Helper()
	c.conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	for c.in.Scan() {
		k, rest, _ := strings.Cut(c.in.Text(), " ")
		var m map[string]any
		_ = json.Unmarshal([]byte(rest), &m)
		if k == keyword && (match == nil || match(m)) {
			return m
		}
	}
	c.t.Fatalf("no %s message: %v", keyword, c.in.Err())
	return nil
}

func TestHubSessionOutlivesItsClients(t *testing.T) {
	model := gatedModel{release: make(chan struct{})}
	srv := New(Config{Version: "test", Main: model, Agent: agent.New(model, nil), Engine: Engine{Provider: "fake"}})
	path := filepath.Join(t.TempDir(), "s.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { srv.ServeHub(ln, nil); close(done) }()

	// A client starts a task and dies in the middle of it.
	a := dialHub(t, path)
	a.until("attached", nil)
	a.send(`task {"id":"t1","prompt":"build it"}`)
	started := a.until("started", byID("t1"))
	if started["seq"] == nil {
		t.Fatalf("messages should carry seq: %v", started)
	}
	lastSeen := int(started["seq"].(float64))
	a.conn.Close()

	// The task goes on without anyone attached and finishes.
	close(model.release)
	time.Sleep(200 * time.Millisecond)

	// A new client attaches and gets what it missed.
	b := dialHub(t, path)
	att := b.until("attached", nil)
	if len(att["jobs"].([]any)) != 0 {
		t.Fatalf("the task should have finished: %v", att)
	}
	b.send(`replay {"from":` + itoa(lastSeen) + `}`)
	res := b.until("result", byID("t1"))
	if res["ok"] != true || !strings.Contains(res["text"].(string), "build it") {
		t.Fatalf("result %v", res)
	}
	b.until("replayok", nil)

	// quit only detaches; the session still answers.
	b.send("quit")
	b.until("detached", nil)
	c := dialHub(t, path)
	c.until("attached", nil)
	c.send("isready")
	if r := c.until("readyok", nil); r["connected"] != true {
		t.Fatalf("%v", r)
	}

	// Two clients see the same messages; shutdown ends the session.
	d := dialHub(t, path)
	d.until("attached", nil)
	c.send(`infer {"id":"i1","prompt":"x"}`)
	d.until("result", byID("i1"))
	d.send("shutdown")
	c.until("bye", nil)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("hub did not stop")
	}
}

func TestDetachWaitsForJobs(t *testing.T) {
	model := gatedModel{release: make(chan struct{})}
	srv := New(Config{Version: "test", Main: model, Agent: agent.New(model, nil)})
	path := filepath.Join(t.TempDir(), "s.sock")
	ln, _ := net.Listen("unix", path)
	stop := make(chan struct{})
	go srv.ServeHub(ln, stop)
	defer close(stop)

	a := dialHub(t, path)
	a.until("attached", nil)
	a.send(`task {"id":"t1","prompt":"p"}`)
	a.until("started", nil)
	a.send(`detach {"wait":true}`)
	time.AfterFunc(300*time.Millisecond, func() { close(model.release) })
	a.until("result", byID("t1")) // arrives before detached
	if d := a.until("detached", nil); len(d["jobs"].([]any)) != 0 {
		t.Fatalf("%v", d)
	}
}

func TestEncodeLine(t *testing.T) {
	for _, c := range []struct {
		kw   string
		p    any
		seq  int
		want string
	}{
		{"bye", nil, 7, `bye {"seq":7}`},
		{"bye", nil, 0, `bye`},
		{"ok", map[string]string{"cmd": "x"}, 3, `ok {"seq":3,"cmd":"x"}`},
		{"ok", map[string]string{}, 4, `ok {"seq":4}`},
	} {
		if got := strings.TrimSpace(string(encodeLine(c.kw, c.p, c.seq))); got != c.want {
			t.Errorf("%s: %q, want %q", c.kw, got, c.want)
		}
	}
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func TestHubStatus(t *testing.T) {
	model := gatedModel{release: make(chan struct{})}
	srv := New(Config{Version: "test", Main: model, Agent: agent.New(model, nil)})
	var mu sync.Mutex
	var last HubStatus
	srv.OnHubStatus = func(st HubStatus) { mu.Lock(); last = st; mu.Unlock() }
	get := func() HubStatus { mu.Lock(); defer mu.Unlock(); return last }
	path := filepath.Join(t.TempDir(), "s.sock")
	ln, _ := net.Listen("unix", path)
	stop := make(chan struct{})
	go srv.ServeHub(ln, stop)
	defer close(stop)

	a := dialHub(t, path)
	a.until("attached", nil)
	a.send(`task {"id":"t1","prompt":"fix the parser"}`)
	a.until("started", nil)
	time.Sleep(1500 * time.Millisecond)
	st := get()
	if st.Clients != 1 || len(st.Jobs) != 1 || st.Jobs[0].Preview != "fix the parser" || st.Jobs[0].Doing != "asking the model" {
		t.Fatalf("running: %+v", st)
	}
	close(model.release)
	a.until("result", byID("t1"))
	time.Sleep(1500 * time.Millisecond)
	st = get()
	if st.Done != 1 || len(st.Jobs) != 0 || st.LastJob == nil || !st.LastJob.OK || !strings.Contains(st.LastJob.Result, "fix the parser") {
		t.Fatalf("finished: %+v %+v", st, st.LastJob)
	}
}
