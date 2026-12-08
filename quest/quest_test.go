package quest

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/francescobianco/opencola/agent"
	"github.com/francescobianco/opencola/lanes"
	"github.com/francescobianco/opencola/provider"
	"github.com/francescobianco/opencola/tools"
)

// cycleModel writes one file per cycle through the write_file tool, then
// reports. Single completions answer the oracle ("A" = yes) and the notes.
type cycleModel struct {
	dir    string
	cycle  int
	briefs []string
	notes  string // when set, the final answer carries a NOTES section
	infers int    // free-text completions (the separate notes call)
}

func (m *cycleModel) Name() string      { return "fake" }
func (m *cycleModel) ModelName() string { return "fake-model" }
func (m *cycleModel) SetModel(string)   {}
func (m *cycleModel) ListModels(context.Context) ([]provider.ModelInfo, error) {
	return nil, nil
}
func (m *cycleModel) Chat(_ context.Context, msgs []provider.Message, _ []provider.ToolDefinition, _ provider.StreamHandler) (provider.Response, error) {
	last := msgs[len(msgs)-1]
	if last.Role == "user" {
		m.cycle++
		m.briefs = append(m.briefs, last.Content)
		args, _ := json.Marshal(map[string]string{
			"path":    filepath.Join(m.dir, "kb", "facts"+string(rune('0'+m.cycle))+".pl"),
			"content": "parent(a, b).\n",
		})
		return provider.Response{ToolCalls: []provider.ToolCall{{ID: "c1", Name: "write_file", Arguments: string(args)}},
			Usage: provider.Usage{PromptTokens: 100, CompletionTokens: 10}}, nil
	}
	content := "I added a fact base.\nDONE: added kb facts\nRESULT: the file loads\nNEXT: add rules"
	if m.notes != "" {
		content += "\nNOTES:\n" + m.notes
	}
	return provider.Response{
		Content: content,
		Usage:   provider.Usage{PromptTokens: 150, CachedTokens: 100, CompletionTokens: 20},
	}, nil
}
func (m *cycleModel) Complete(_ context.Context, req provider.CompletionRequest) (provider.CompletionResult, error) {
	if req.Grammar != "" {
		return provider.CompletionResult{Text: "A"}, nil
	}
	m.infers++
	return provider.CompletionResult{Text: "State: fact base exists. Next: rules."}, nil
}

func gitInit(t *testing.T, dir string) {
	t.Helper()
	for _, args := range [][]string{
		{"init", "-q"}, {"config", "user.email", "t@example.com"}, {"config", "user.name", "t"},
		{"commit", "-q", "--allow-empty", "-m", "init"},
	} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Skipf("git unavailable: %v %s", err, out)
		}
	}
}

func TestQuestRunsCycles(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	gitInit(t, dir)
	q, err := Create(dir, "Prolog LLM", "build a prolog based LLM")
	if err != nil {
		t.Fatal(err)
	}
	if q.Name != "prolog-llm" {
		t.Fatalf("slug %q", q.Name)
	}
	m := &cycleModel{dir: dir}
	r := &Runner{
		Quest:     q,
		NewAgent:  func() *agent.Agent { return agent.New(m, []tools.Tool{tools.WriteFileTool{}}) },
		Router:    lanes.NewRouter(m),
		MaxCycles: 2,
	}
	if err := r.Run(context.Background(), nil); err != nil {
		t.Fatal(err)
	}

	st := q.State()
	if st.Cycles != 2 || st.Progress != 2 || st.Failures != 0 || st.ModelCalls != 4 || st.PID != 0 {
		t.Fatalf("state %+v", st)
	}
	if st.PromptTokens != 500 || st.CachedTokens != 200 || st.LastDone != "added kb facts" {
		t.Fatalf("state %+v", st)
	}
	if q.Notes() != "State: fact base exists. Next: rules." {
		t.Fatalf("notes %q", q.Notes())
	}

	journal, _ := os.ReadFile(q.JournalPath())
	j := string(journal)
	for _, want := range []string{"# Quest: prolog-llm", "## Cycle 1", "## Cycle 2", "**Done:** added kb facts", "**Next:** add rules", "Progress: yes", "files: kb/facts2.pl"} {
		if !strings.Contains(j, want) {
			t.Errorf("journal lacks %q:\n%s", want, j)
		}
	}

	// Cycle 2's brief carries the notes and cycle 1, not the whole history.
	if len(m.briefs) != 2 || !strings.Contains(m.briefs[1], "State: fact base exists") || !strings.Contains(m.briefs[1], "Cycle 1") || !strings.Contains(m.briefs[1], "This is cycle 2") {
		t.Fatalf("brief 2:\n%s", m.briefs[1])
	}
	if !strings.Contains(m.briefs[0], "this is the beginning") {
		t.Fatalf("brief 1:\n%s", m.briefs[0])
	}

	// One commit per cycle.
	out, _ := exec.Command("git", "-C", dir, "log", "--oneline").Output()
	if n := strings.Count(string(out), "quest(prolog-llm): cycle"); n != 2 {
		t.Fatalf("commits:\n%s", out)
	}
}

func TestStopRequestPausesAfterCycle(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	gitInit(t, dir)
	q, _ := Create(dir, "q", "objective")
	m := &cycleModel{dir: dir}
	r := &Runner{
		Quest:    q,
		NewAgent: func() *agent.Agent { return agent.New(m, []tools.Tool{tools.WriteFileTool{}}) },
		Router:   lanes.NewRouter(m),
	}
	stop := make(chan struct{})
	close(stop)
	if err := r.Run(context.Background(), stop); err != nil {
		t.Fatal(err)
	}
	if q.State().Cycles != 1 {
		t.Fatalf("cycles %d", q.State().Cycles)
	}
}

func TestCreateValidation(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	if _, err := Create(dir, "a", "x"); err == nil || !strings.Contains(err.Error(), "git") {
		t.Fatalf("created a quest outside a git repository: %v", err)
	}
	gitInit(t, dir)
	if _, err := Create(dir, "!!!", "x"); err == nil {
		t.Error("expected invalid name error")
	}
	if _, err := Create(dir, "a", " "); err == nil {
		t.Error("expected missing objective error")
	}
	Create(dir, "a", "x")
	if _, err := Create(dir, "a", "x"); err == nil {
		t.Error("expected duplicate error")
	}
	if got := List(dir); len(got) != 1 || got[0].Name != "a" {
		t.Errorf("list %+v", got)
	}
}

func TestParseReport(t *testing.T) {
	rep := ParseReport("Some prose.\n**DONE:** wrote the parser\nthat handles facts\n- RESULT: 3 tests pass\nNEXT: add unification")
	if rep.Done != "wrote the parser that handles facts" || rep.Result != "3 tests pass" || rep.Next != "add unification" {
		t.Fatalf("%+v", rep)
	}
	if got := ParseReport("just text\nmore"); got.Done != "just text" {
		t.Fatalf("fallback %+v", got)
	}
}

func TestMissionBranchQuestFileAndPush(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	remote := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", "--bare", remote).CombinedOutput(); err != nil {
		t.Skipf("git unavailable: %v %s", err, out)
	}
	dir := t.TempDir()
	gitInit(t, dir)
	exec.Command("git", "-C", dir, "remote", "add", "origin", remote).Run()
	os.WriteFile(filepath.Join(dir, "QUEST.md"), []byte("# Prolog LLM\n\nGrow a language model out of Prolog facts.\n"), 0o644)

	if _, err := Create(dir, "pl", ""); err != nil { // QUEST.md is enough
		t.Fatal(err)
	}
	q, _ := Load(dir, "pl")
	m := &cycleModel{dir: dir}
	r := &Runner{
		Quest:     q,
		NewAgent:  func() *agent.Agent { return agent.New(m, []tools.Tool{tools.WriteFileTool{}}) },
		Router:    lanes.NewRouter(m),
		MaxCycles: 2,
		NoControl: true,
	}
	if err := r.Run(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if branch, _ := git(dir, "rev-parse", "--abbrev-ref", "HEAD"); branch != "quest/pl" {
		t.Fatalf("on branch %q", branch)
	}
	// The mission and the branch are in the stable context (system prompt),
	// not in the brief that changes every cycle.
	if ctx := r.SystemContext(); !strings.Contains(ctx, "Grow a language model out of Prolog facts") || !strings.Contains(ctx, "on the branch quest/pl") {
		t.Fatalf("system context:\n%s", ctx)
	}
	if strings.Contains(m.briefs[0], "Grow a language model") {
		t.Fatalf("the mission should not be repeated in the brief:\n%s", m.briefs[0])
	}
	// The remote has the branch with one commit per cycle, journal included,
	// and without the volatile state.
	log, err := git(remote, "log", "--oneline", "quest/pl")
	if err != nil || strings.Count(log, "quest(pl): cycle") != 2 {
		t.Fatalf("remote log %v:\n%s", err, log)
	}
	files, _ := git(remote, "ls-tree", "-r", "--name-only", "quest/pl")
	if !strings.Contains(files, ".opencola/quests/pl/journal.md") || strings.Contains(files, "state.json") {
		t.Fatalf("remote files:\n%s", files)
	}
	if st := q.State(); st.Commits != 2 || st.LastPush.IsZero() || st.Branch != "quest/pl" {
		t.Fatalf("state %+v", st)
	}
	// Editing QUEST.md steers the next brief.
	os.WriteFile(filepath.Join(dir, "QUEST.md"), []byte("Focus on tokenization."), 0o644)
	if !strings.Contains(r.SystemContext(), "Focus on tokenization.") {
		t.Fatal("QUEST.md not re-read")
	}
}

func TestQuestOnMainBranch(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	gitInit(t, dir)
	git(dir, "branch", "-M", "main")
	q, _ := Create(dir, "m", "objective")
	if err := q.SetBranch("main"); err != nil {
		t.Fatal(err)
	}
	q, _ = Load(dir, "m")
	if q.Branch() != "main" {
		t.Fatalf("branch %q not remembered", q.Branch())
	}
	m := &cycleModel{dir: dir}
	r := &Runner{Quest: q, NewAgent: func() *agent.Agent { return agent.New(m, []tools.Tool{tools.WriteFileTool{}}) },
		Router: lanes.NewRouter(m), MaxCycles: 1, NoControl: true}
	if err := r.Run(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if b, _ := git(dir, "rev-parse", "--abbrev-ref", "HEAD"); b != "main" {
		t.Fatalf("on %q", b)
	}
	if log, _ := git(dir, "log", "--oneline", "main"); !strings.Contains(log, "quest(m): cycle 1") {
		t.Fatalf("main log:\n%s", log)
	}
	if err := q.SetBranch("bad name"); err == nil {
		t.Fatal("accepted an invalid branch")
	}
}

func TestNotesFromFinalAnswer(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	gitInit(t, dir)
	q, _ := Create(dir, "n", "objective")
	m := &cycleModel{dir: dir, notes: "State: facts in kb/.\nOpen: rules, tests."}
	r := &Runner{Quest: q, NewAgent: func() *agent.Agent { return agent.New(m, []tools.Tool{tools.WriteFileTool{}}) },
		Router: lanes.NewRouter(m), MaxCycles: 1, NoControl: true,
		FileList: func() string { return "Project files (1):\nkb/facts1.pl" }}
	if err := r.Run(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if q.Notes() != "State: facts in kb/.\nOpen: rules, tests." {
		t.Fatalf("notes %q", q.Notes())
	}
	if m.infers != 0 {
		t.Fatalf("a separate notes call was made (%d)", m.infers)
	}
	if !strings.Contains(m.briefs[0], "Project files (1)") {
		t.Fatalf("file list missing from the brief:\n%s", m.briefs[0])
	}
	rep := ParseReport("DONE: a\nRESULT: b\nNEXT: c\nNOTES: line one\nline two")
	if rep.Next != "c" || rep.Notes != "line one\nline two" {
		t.Fatalf("%+v", rep)
	}
}
