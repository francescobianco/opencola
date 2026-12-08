package ocp

import (
	"encoding/json"
	"sort"
	"strings"
	"time"
)

// HubStatus is what a detached session is doing, derived from the messages
// it publishes. The session process writes it to a file for the panel.
type HubStatus struct {
	Updated  time.Time   `json:"updated"`
	Seq      int         `json:"seq"`
	Clients  int         `json:"clients"`
	Jobs     []JobStatus `json:"jobs"`
	Done     int         `json:"done"`
	Failed   int         `json:"failed"`
	LastJob  *JobStatus  `json:"last_job,omitempty"`
	Activity string      `json:"activity,omitempty"`
	At       time.Time   `json:"activity_at"`
}

// JobStatus is one job, running or finished.
type JobStatus struct {
	ID       string    `json:"id"`
	Lane     string    `json:"lane"`
	Preview  string    `json:"preview,omitempty"`
	Started  time.Time `json:"started"`
	Step     int       `json:"step,omitempty"`
	Doing    string    `json:"doing,omitempty"`
	Ended    time.Time `json:"ended,omitempty"`
	OK       bool      `json:"ok,omitempty"`
	Error    string    `json:"error,omitempty"`
	Result   string    `json:"result,omitempty"`
	Seconds  float64   `json:"seconds,omitempty"`
	Prompt   int       `json:"prompt_tokens,omitempty"`
	Generate int       `json:"generated_tokens,omitempty"`
}

// hubTracker folds published messages into a HubStatus.
type hubTracker struct {
	st   HubStatus
	jobs map[string]*JobStatus
}

func newHubTracker() *hubTracker { return &hubTracker{jobs: map[string]*JobStatus{}} }

func (t *hubTracker) observe(seq int, keyword string, payload any) {
	now := time.Now()
	t.st.Seq = seq
	var m map[string]any
	if payload != nil {
		data, _ := json.Marshal(payload)
		_ = json.Unmarshal(data, &m)
	}
	str := func(k string) string { s, _ := m[k].(string); return s }
	num := func(v any) int { f, _ := v.(float64); return int(f) }
	id := str("id")
	switch keyword {
	case "started":
		t.jobs[id] = &JobStatus{ID: id, Lane: str("lane"), Preview: str("preview"), Started: now}
		t.activity(now, str("lane")+" "+id+" started")
	case "event":
		j := t.jobs[id]
		if j == nil {
			return
		}
		if step := num(m["step"]); step > 0 {
			j.Step = step
		}
		switch str("type") {
		case "call_start":
			j.Doing = "asking the model"
		case "call_end":
			if u, ok := m["usage"].(map[string]any); ok {
				j.Prompt += num(u["prompt_tokens"])
				j.Generate += num(u["completion_tokens"])
			}
			j.Doing = "model answered"
		case "tool_call":
			j.Doing = str("name") + " " + clip(oneLine(str("args")), 90)
		case "tool_result":
			if f, _ := m["failed"].(bool); f {
				j.Doing = str("name") + " failed"
			}
		default:
			return
		}
		t.activity(now, id+" step "+itoaInt(j.Step)+": "+j.Doing)
	case "result":
		j := t.jobs[id]
		if j == nil {
			j = &JobStatus{ID: id, Lane: str("lane"), Started: now}
		}
		delete(t.jobs, id)
		j.Ended, j.Doing = now, ""
		j.OK, _ = m["ok"].(bool)
		j.Error = str("error")
		j.Seconds, _ = m["wall_seconds"].(float64)
		for _, k := range []string{"text", "answer", "choice"} {
			if v := str(k); v != "" {
				j.Result = clip(oneLine(v), 200)
				break
			}
		}
		if j.OK {
			t.st.Done++
		} else {
			t.st.Failed++
		}
		t.st.LastJob = j
		state := "ok"
		if !j.OK {
			state = "failed: " + j.Error
		}
		t.activity(now, j.Lane+" "+id+" finished, "+state)
	}
}

func (t *hubTracker) activity(now time.Time, s string) {
	t.st.Activity, t.st.At = s, now
}

func (t *hubTracker) status(clients int) HubStatus {
	st := t.st
	st.Updated = time.Now()
	st.Clients = clients
	st.Jobs = make([]JobStatus, 0, len(t.jobs))
	for _, j := range t.jobs {
		st.Jobs = append(st.Jobs, *j)
	}
	sort.Slice(st.Jobs, func(a, b int) bool { return st.Jobs[a].Started.Before(st.Jobs[b].Started) })
	return st
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func clip(s string, n int) string {
	if len([]rune(s)) <= n {
		return s
	}
	return string([]rune(s)[:n]) + "…"
}

func itoaInt(n int) string { b, _ := json.Marshal(n); return string(b) }
