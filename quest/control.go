package quest

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/francescobianco/opencola/lanes"
	"github.com/francescobianco/opencola/provider"
)

// The control channel lets humans and agents attach to a running quest: they
// see what it does as it happens, talk to it, and steer it. It is a unix
// socket speaking JSON lines (see docs/QUEST.md).
//
// Client to quest:
//
//	{"type":"say","text":"...","from":"human"}   talk; also guidance for the next cycle
//	{"type":"direct","text":"..."}               set the standing direction ("" clears it)
//	{"type":"pause"} {"type":"resume"} {"type":"stop"} {"type":"status"}
//
// Quest to client: hello, log, message, reply, direction, paused, resumed,
// status, error. Every message is broadcast to all attached clients.

// Event is one message on the control channel.
type Event map[string]any

// SocketPath is the control socket of a quest. It lives in the temp
// directory because unix socket paths are limited to about 100 bytes.
func SocketPath(q *Quest) string {
	sum := sha256.Sum256([]byte(q.dir()))
	return filepath.Join(os.TempDir(), "opencola-quest-"+hex.EncodeToString(sum[:6])+".sock")
}

type control struct {
	r       *Runner
	ln      net.Listener
	mu      sync.Mutex
	clients map[*client]bool
	closed  bool
	chatMu  sync.Mutex // one chat reply at a time
}

type client struct {
	conn net.Conn
	out  chan []byte
}

func (r *Runner) startControl(ctx context.Context) error {
	path := SocketPath(r.Quest)
	_ = os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	_ = os.Chmod(path, 0o600)
	c := &control{r: r, ln: ln, clients: map[*client]bool{}}
	r.ctl = c
	go func() {
		<-ctx.Done()
		ln.Close()
	}()
	go c.accept()
	return nil
}

func (c *control) close() {
	c.ln.Close()
	_ = os.Remove(SocketPath(c.r.Quest))
	c.mu.Lock()
	c.closed = true
	for cl := range c.clients {
		cl.conn.Close()
	}
	c.mu.Unlock()
}

func (c *control) accept() {
	for {
		conn, err := c.ln.Accept()
		if err != nil {
			return
		}
		cl := &client{conn: conn, out: make(chan []byte, 256)}
		c.mu.Lock()
		c.clients[cl] = true
		c.mu.Unlock()
		c.r.updateLive(func(s *State) { s.Clients = c.count() })
		go c.write(cl)
		cl.send(c.r.hello())
		go c.read(cl)
	}
}

func (c *control) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.clients)
}

func (cl *client) send(e Event) {
	data, _ := json.Marshal(e)
	select {
	case cl.out <- append(data, '\n'):
	default: // a client that does not read loses messages, never blocks the quest
	}
}

func (c *control) write(cl *client) {
	for data := range cl.out {
		if _, err := cl.conn.Write(data); err != nil {
			return
		}
	}
}

func (c *control) drop(cl *client) {
	c.mu.Lock()
	if c.clients[cl] {
		delete(c.clients, cl)
		close(cl.out)
	}
	closed, n := c.closed, len(c.clients)
	c.mu.Unlock()
	cl.conn.Close()
	if !closed { // after close the quest has already cleared its live state
		c.r.updateLive(func(s *State) { s.Clients = n })
	}
}

func (c *control) broadcast(e Event) {
	if c == nil {
		return
	}
	e["time"] = time.Now().Format(time.RFC3339)
	c.mu.Lock()
	defer c.mu.Unlock()
	for cl := range c.clients {
		cl.send(e)
	}
}

func (c *control) read(cl *client) {
	defer c.drop(cl)
	scanner := bufio.NewScanner(cl.conn)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var cmd struct {
			Type string `json:"type"`
			Text string `json:"text"`
			From string `json:"from"`
		}
		if err := json.Unmarshal([]byte(line), &cmd); err != nil {
			cl.send(Event{"type": "error", "message": "invalid JSON command"})
			continue
		}
		c.handle(cl, cmd.Type, cmd.Text, cmd.From)
	}
}

func (c *control) handle(cl *client, kind, text, from string) {
	r := c.r
	if from == "" {
		from = "operator"
	}
	switch kind {
	case "say":
		text = strings.TrimSpace(text)
		if text == "" {
			return
		}
		r.addGuidance(from, text)
		r.Transcript.Event("operator", map[string]any{"from": from, "kind": "say", "text": text})
		c.broadcast(Event{"type": "message", "from": from, "text": text})
		go c.reply(from, text)
	case "direct":
		r.setDirection(strings.TrimSpace(text))
		r.Transcript.Event("operator", map[string]any{"from": from, "kind": "direct", "text": text})
		c.broadcast(Event{"type": "direction", "text": r.Quest.Direction(), "from": from})
	case "pause":
		r.setPaused(true)
		c.broadcast(Event{"type": "paused", "from": from, "text": "the quest will pause after the current cycle"})
	case "resume":
		r.setPaused(false)
		c.broadcast(Event{"type": "resumed", "from": from})
	case "stop":
		_ = r.Quest.RequestStop()
		r.setPaused(false)
		c.broadcast(Event{"type": "log", "text": "stop requested by " + from + ": the quest exits after the current cycle"})
	case "status":
		cl.send(r.statusEvent())
	default:
		cl.send(Event{"type": "error", "message": fmt.Sprintf("unknown command %q", kind)})
	}
}

// reply answers an operator message with the main model. With one engine
// slot the request waits for the cycle's current model call, then runs
// between two of its steps.
func (c *control) reply(from, text string) {
	c.chatMu.Lock()
	defer c.chatMu.Unlock()
	r := c.r
	ctx, cancel := context.WithTimeout(provider.WithLane(context.Background(), "chat"), 30*time.Minute)
	defer cancel()
	res, err := r.Router.Infer(ctx, lanes.InferRequest{
		System:    "You are the agent working on an endless quest. An operator is talking to you while you work. Answer in the operator's language, in at most 4 short sentences: plain prose, no code, no lists. Their messages also guide your next cycle, so if they ask for a change, say how you will apply it.",
		Prompt:    r.chatPrompt(from, text),
		MaxTokens: 200,
		Thinking:  boolPtr(false),
		Target:    "main",
	})
	if err != nil {
		c.broadcast(Event{"type": "error", "message": "reply failed: " + err.Error()})
		return
	}
	answer := strings.TrimSpace(res.Text)
	r.Transcript.Event("chat_reply", map[string]any{"to": from, "secs": res.Seconds, "text": answer})
	r.recordChat("quest", answer)
	c.broadcast(Event{"type": "reply", "to": from, "text": answer, "seconds": res.Seconds})
}
