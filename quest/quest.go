// Package quest runs open-ended work: an objective that is never finished,
// only pushed forward, cycle after cycle, by a local model.
//
// Each cycle starts a fresh agent session with a compact brief (objective,
// the quest's notes, the last few cycles), so the context stays small no
// matter how long the quest runs. At the end of a cycle the model reports
// what it did; the harness asks a one-token oracle whether that was real
// progress, has the model rewrite the notes, and appends an entry to a
// human-readable journal. Watching the journal grow is the point.
package quest

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"
)

// Quest is the definition of an endless objective.
type Quest struct {
	Name      string `json:"name"`
	Objective string `json:"objective"`
	// BranchName is the branch the quest works on; empty means quest/<name>.
	BranchName string    `json:"branch,omitempty"`
	Workspace  string    `json:"workspace"`
	Created    time.Time `json:"created"`
}

// State is the running record of a quest.
type State struct {
	Cycles          int       `json:"cycles"`
	Failures        int       `json:"failures"`
	Progress        int       `json:"progress"` // cycles the oracle judged as real progress
	PromptTokens    int       `json:"prompt_tokens"`
	CachedTokens    int       `json:"cached_tokens"`
	GeneratedTokens int       `json:"generated_tokens"`
	ModelCalls      int       `json:"model_calls"`
	Seconds         float64   `json:"seconds"`
	LastCycle       time.Time `json:"last_cycle,omitempty"`
	LastDone        string    `json:"last_done,omitempty"`
	PID             int       `json:"pid,omitempty"`

	// Live fields, meaningful while the quest runs.
	Paused       bool      `json:"paused,omitempty"`
	Clients      int       `json:"clients,omitempty"`  // attached operators
	Activity     string    `json:"activity,omitempty"` // what the quest is doing now
	ActivityAt   time.Time `json:"activity_at,omitempty"`
	CycleStarted time.Time `json:"cycle_started,omitempty"`
	Control      string    `json:"control,omitempty"` // control socket path

	Branch   string    `json:"branch,omitempty"`
	Remote   string    `json:"remote,omitempty"`
	Commits  int       `json:"commits,omitempty"`
	LastPush time.Time `json:"last_push,omitempty"`
	PushErr  string    `json:"push_error,omitempty"`
}

// Running reports whether the process recorded in the state is alive.
func (s State) Running() bool {
	if s.PID <= 0 {
		return false
	}
	return syscall.Kill(s.PID, 0) == nil
}

var slugRe = regexp.MustCompile(`[^a-z0-9]+`)

// Slug turns a name into a directory-safe identifier.
func Slug(name string) string {
	s := strings.Trim(slugRe.ReplaceAllString(strings.ToLower(name), "-"), "-")
	if len(s) > 48 {
		s = strings.TrimRight(s[:48], "-")
	}
	return s
}

// Root is where the quests of a workspace live.
func Root(workspace string) string {
	return filepath.Join(workspace, ".opencola", "quests")
}

// Dir is the data directory of one quest.
func Dir(workspace, name string) string {
	return filepath.Join(Root(workspace), Slug(name))
}

const (
	questFile   = "quest.json"
	stateFile   = "state.json"
	notesFile   = "notes.md"
	journalFile = "journal.md"
	stopFile    = "STOP"
	directFile  = "direction.md"
	chatFile    = "chat.md"
)

// Create writes a new quest, or fails if one with that name exists. The
// workspace must be a git repository. The objective may be empty when the
// repository has a QUEST.md; otherwise a QUEST.md is written from it.
func Create(workspace, name, objective string) (*Quest, error) {
	if Slug(name) == "" {
		return nil, fmt.Errorf("invalid quest name %q", name)
	}
	if _, err := RepoRoot(workspace); err != nil {
		return nil, err
	}
	missionPath := filepath.Join(workspace, MissionFile)
	mission, _ := os.ReadFile(missionPath)
	hasMission := strings.TrimSpace(string(mission)) != ""
	objective = strings.TrimSpace(objective)
	switch {
	case objective == "" && !hasMission:
		return nil, fmt.Errorf("a quest needs an objective, or a %s in the repository", MissionFile)
	case objective == "":
		objective = missionSummary(string(mission))
	case !hasMission:
		if err := os.WriteFile(missionPath, []byte("# Quest: "+Slug(name)+"\n\n"+objective+"\n"), 0o644); err != nil {
			return nil, err
		}
	}
	dir := Dir(workspace, name)
	if _, err := os.Stat(filepath.Join(dir, questFile)); err == nil {
		return nil, fmt.Errorf("quest %q already exists", name)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	q := &Quest{Name: Slug(name), Objective: objective, Workspace: workspace, Created: time.Now()}
	if err := writeJSON(filepath.Join(dir, questFile), q); err != nil {
		return nil, err
	}
	header := fmt.Sprintf("# Quest: %s\n\n> %s\n\nStarted %s. This quest has no end: each cycle pushes it forward.\n",
		q.Name, q.Objective, q.Created.Format("2006-01-02 15:04"))
	if err := os.WriteFile(filepath.Join(dir, journalFile), []byte(header), 0o644); err != nil {
		return nil, err
	}
	Register(workspace)
	return q, nil
}

func Load(workspace, name string) (*Quest, error) {
	var q Quest
	if err := readJSON(filepath.Join(Dir(workspace, name), questFile), &q); err != nil {
		return nil, fmt.Errorf("no quest %q in %s", name, workspace)
	}
	q.Workspace = workspace
	return &q, nil
}

// List returns the quests of a workspace, by name.
func List(workspace string) []Quest {
	entries, _ := os.ReadDir(Root(workspace))
	var out []Quest
	for _, e := range entries {
		if q, err := Load(workspace, e.Name()); err == nil {
			out = append(out, *q)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (q *Quest) dir() string { return Dir(q.Workspace, q.Name) }

func (q *Quest) State() State {
	var s State
	_ = readJSON(filepath.Join(q.dir(), stateFile), &s)
	return s
}

func (q *Quest) saveState(s State) error {
	return writeJSON(filepath.Join(q.dir(), stateFile), s)
}

func (q *Quest) Notes() string {
	data, _ := os.ReadFile(filepath.Join(q.dir(), notesFile))
	return strings.TrimSpace(string(data))
}

func (q *Quest) saveNotes(notes string) error {
	return os.WriteFile(filepath.Join(q.dir(), notesFile), []byte(strings.TrimSpace(notes)+"\n"), 0o644)
}

// Direction is the operator's standing direction, followed in every cycle
// until changed.
func (q *Quest) Direction() string {
	data, _ := os.ReadFile(filepath.Join(q.dir(), directFile))
	return strings.TrimSpace(string(data))
}

func (q *Quest) saveDirection(text string) error {
	path := filepath.Join(q.dir(), directFile)
	if text == "" {
		err := os.Remove(path)
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	return os.WriteFile(path, []byte(text+"\n"), 0o644)
}

// ChatPath is the log of conversations with operators.
func (q *Quest) ChatPath() string { return filepath.Join(q.dir(), chatFile) }

func (q *Quest) appendChat(who, text string) {
	f, err := os.OpenFile(q.ChatPath(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "\n**%s** · %s\n\n%s\n", who, time.Now().Format("2006-01-02 15:04"), text)
}

// JournalPath is the human-readable log of the quest.
func (q *Quest) JournalPath() string { return filepath.Join(q.dir(), journalFile) }

func (q *Quest) appendJournal(text string) error {
	f, err := os.OpenFile(q.JournalPath(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.WriteString(text)
	return err
}

// RequestStop asks a running quest to stop after its current cycle.
func (q *Quest) RequestStop() error {
	return os.WriteFile(filepath.Join(q.dir(), stopFile), []byte(time.Now().Format(time.RFC3339)+"\n"), 0o644)
}

func (q *Quest) stopRequested() bool {
	_, err := os.Stat(filepath.Join(q.dir(), stopFile))
	return err == nil
}

func (q *Quest) clearStop() { _ = os.Remove(filepath.Join(q.dir(), stopFile)) }

// RecentCycles returns the last n journal entries, oldest first.
func (q *Quest) RecentCycles(n int) []string {
	data, err := os.ReadFile(q.JournalPath())
	if err != nil {
		return nil
	}
	parts := strings.Split(string(data), "\n## Cycle ")
	if len(parts) <= 1 {
		return nil
	}
	entries := parts[1:]
	if len(entries) > n {
		entries = entries[len(entries)-n:]
	}
	for i, e := range entries {
		entries[i] = "Cycle " + strings.TrimSpace(e)
	}
	return entries
}

func writeJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func readJSON(path string, v any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}

// missionSummary is the first line of prose in a QUEST.md, skipping titles.
func missionSummary(text string) string {
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "#") {
			return compact(line, 200)
		}
	}
	return compact(strings.TrimLeft(text, "# \n"), 200)
}
