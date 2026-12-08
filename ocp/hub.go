package ocp

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// A hub serves one OCP session to any number of clients over a listener (a
// unix socket), so that the session lives on its own: clients attach and
// detach, and jobs keep running while nobody is attached.
//
// Differences from stdin/stdout mode (see docs/OCP.md, "Detached sessions"):
//
//   - every message carries "seq", a number that grows by one per message;
//   - every client sees every message (they share one session);
//   - on connect the hub sends "attached" with the last seq and the running
//     jobs; "replay {"from":N}" then resends the messages after N that were
//     sent before this client attached, so that nothing is lost or doubled;
//   - "quit" and "detach" end only this client's connection; "detach
//     {"wait":true}" first waits until no job is running;
//   - "shutdown" ends the session: jobs are cancelled and the hub returns.

// HubLogSize is how many messages the hub keeps for replay.
const HubLogSize = 20000

type hubEvent struct {
	seq  int
	line []byte
}

type hub struct {
	s        *Server
	mu       sync.Mutex
	seq      int
	log      []hubEvent
	clients  map[*hubClient]bool
	shutdown chan struct{}
	once     sync.Once
	tracker  *hubTracker
	dirty    bool
}

type hubClient struct {
	conn     net.Conn
	out      chan []byte
	attached int // last seq sent before this client attached
	gone     chan struct{}
	goneOnce sync.Once
}

func (c *hubClient) close() {
	c.goneOnce.Do(func() {
		close(c.gone)
		c.conn.Close()
	})
}

// ServeHub serves the session on ln until a client sends shutdown or stop is
// closed. Then it cancels the running jobs, waits for them, runs BeforeExit
// and returns.
func (s *Server) ServeHub(ln net.Listener, stop <-chan struct{}) error {
	h := &hub{s: s, clients: map[*hubClient]bool{}, shutdown: make(chan struct{}), tracker: newHubTracker(), dirty: true}
	s.emit = h.publish
	if s.OnHubStatus != nil {
		go h.reportStatus()
	}
	go func() {
		select {
		case <-stop:
			h.stop()
		case <-h.shutdown:
		}
		ln.Close()
	}()
	for {
		conn, err := ln.Accept()
		if err != nil {
			break
		}
		go h.serveClient(conn)
	}
	s.cancelAll()
	s.finish() // broadcasts bye
	h.mu.Lock()
	for c := range h.clients {
		close(c.out)
	}
	h.clients = map[*hubClient]bool{}
	h.dirty = true
	h.mu.Unlock()
	h.flushStatus()
	time.Sleep(100 * time.Millisecond) // let writers flush bye
	return nil
}

func (h *hub) stop() { h.once.Do(func() { close(h.shutdown) }) }

// reportStatus hands the session state to OnHubStatus when it changed, at
// most once a second, and every 10 seconds anyway (a heartbeat).
func (h *hub) reportStatus() {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	last := time.Time{}
	for {
		select {
		case <-h.shutdown:
			return
		case <-tick.C:
		}
		h.mu.Lock()
		due := h.dirty || time.Since(last) > 10*time.Second
		h.mu.Unlock()
		if due {
			h.flushStatus()
			last = time.Now()
		}
	}
}

func (h *hub) flushStatus() {
	if h.s.OnHubStatus == nil {
		return
	}
	h.mu.Lock()
	st := h.tracker.status(len(h.clients))
	h.dirty = false
	h.mu.Unlock()
	h.s.OnHubStatus(st)
}

// publish numbers a message, keeps it for replay and sends it to every
// attached client.
func (h *hub) publish(keyword string, payload any) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.seq++
	h.tracker.observe(h.seq, keyword, payload)
	h.dirty = true
	line := encodeLine(keyword, payload, h.seq)
	h.log = append(h.log, hubEvent{h.seq, line})
	if len(h.log) > HubLogSize {
		h.log = h.log[len(h.log)-HubLogSize:]
	}
	for c := range h.clients {
		h.deliver(c, line)
	}
}

// deliver queues a line for a client; a client that cannot keep up is
// dropped rather than slowing the session down. Called with h.mu held.
func (h *hub) deliver(c *hubClient, line []byte) {
	select {
	case c.out <- line:
	default:
		delete(h.clients, c)
		close(c.out)
	}
}

// sendTo sends a message to one client only, without a seq: it is about the
// connection, not the session.
func (h *hub) sendTo(c *hubClient, keyword string, payload any) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.clients[c] {
		h.deliver(c, encodeLine(keyword, payload, 0))
	}
}

// encodeLine writes "keyword {json}" with seq added to the payload object.
func encodeLine(keyword string, payload any, seq int) []byte {
	data := []byte("{}")
	if payload != nil {
		if d, err := json.Marshal(payload); err == nil {
			data = d
		}
	}
	if seq > 0 && len(data) > 1 && data[0] == '{' {
		head := `{"seq":` + strconv.Itoa(seq)
		if strings.TrimSpace(string(data[1:])) == "}" {
			data = []byte(head + "}")
		} else {
			data = append([]byte(head+","), data[1:]...)
		}
	}
	if payload == nil && seq == 0 {
		return []byte(keyword + "\n")
	}
	return []byte(keyword + " " + string(data) + "\n")
}

func (h *hub) serveClient(conn net.Conn) {
	c := &hubClient{conn: conn, out: make(chan []byte, 4096), gone: make(chan struct{})}
	go func() {
		w := bufio.NewWriter(conn)
		for line := range c.out {
			w.Write(line)
			if len(c.out) == 0 {
				if w.Flush() != nil {
					break
				}
			}
		}
		w.Flush()
		c.close()
	}()

	h.mu.Lock()
	c.attached = h.seq
	h.clients[c] = true
	h.dirty = true
	h.deliver(c, encodeLine("attached", map[string]any{"seq": h.seq, "jobs": h.s.runningJobs(), "clients": len(h.clients)}, 0))
	h.mu.Unlock()

	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		keyword, rest, _ := strings.Cut(line, " ")
		switch keyword {
		case "replay":
			h.replay(c, rest)
		case "quit", "detach":
			var opts struct {
				Wait bool `json:"wait"`
			}
			_ = json.Unmarshal([]byte(strings.TrimSpace(rest)), &opts)
			if opts.Wait {
				h.waitIdle(c)
			}
			h.sendTo(c, "detached", map[string]any{"jobs": h.s.runningJobs()})
			h.drop(c)
			return
		case "shutdown":
			h.stop()
			return
		default:
			h.s.handleMu.Lock()
			h.s.handle(line)
			h.s.handleMu.Unlock()
		}
	}
	// The client went away (closed, killed): the session goes on.
	h.drop(c)
}

func (h *hub) drop(c *hubClient) {
	h.mu.Lock()
	if h.clients[c] {
		delete(h.clients, c)
		close(c.out) // the writer flushes what is queued and closes
		h.dirty = true
	}
	h.mu.Unlock()
}

// replay resends the messages after "from" that were sent before this client
// attached; later ones it receives live.
func (h *hub) replay(c *hubClient, rest string) {
	var req struct {
		From int `json:"from"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(rest)), &req); err != nil && strings.TrimSpace(rest) != "" {
		if n, err := strconv.Atoi(strings.TrimSpace(rest)); err == nil {
			req.From = n
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.clients[c] {
		return
	}
	sent, missed := 0, 0
	if len(h.log) > 0 && h.log[0].seq > req.From+1 {
		missed = min(h.log[0].seq-req.From-1, c.attached-req.From)
	}
	for _, e := range h.log {
		if e.seq > req.From && e.seq <= c.attached {
			h.deliver(c, e.line)
			sent++
		}
	}
	payload := map[string]any{"from": req.From, "to": c.attached, "replayed": sent}
	if missed > 0 {
		payload["missed"] = missed
	}
	h.deliver(c, encodeLine("replayok", payload, 0))
}

// waitIdle blocks until no job runs, or the client goes away.
func (h *hub) waitIdle(c *hubClient) {
	for len(h.s.runningJobs()) > 0 {
		select {
		case <-c.gone:
			return
		case <-h.shutdown:
			return
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// runningJobs lists the ids of the jobs in progress.
func (s *Server) runningJobs() []string {
	s.jobsMu.Lock()
	defer s.jobsMu.Unlock()
	ids := make([]string, 0, len(s.jobs))
	for id := range s.jobs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// String describes the hub state, for logs.
func (h *hub) String() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return fmt.Sprintf("seq %d, %d clients", h.seq, len(h.clients))
}
