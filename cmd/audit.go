package cmd

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/francescobianco/opencola/transcript"
)

// runAudit summarizes transcripts: where the time goes, which tools cost the
// most prefill, repeated reads, cache misses, with suggestions. It is meant
// for a human or a coding agent tuning OpenCola for a slow machine.
func runAudit(args []string) error {
	path, asJSON, top := "", false, 10
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--json":
			asJSON = true
		case "--top":
			if i+1 < len(args) {
				i++
				fmt.Sscan(args[i], &top)
			}
		case "-h", "--help":
			fmt.Println(`Usage: opencola audit [file.jsonl | dir] [--json] [--top n]

Summarizes OpenCola transcripts (default: .opencola/transcripts of the current
directory): time split between prefill, decode, tools and queue; the tools whose
results cost the most prefill; repeated reads; cache misses; suggestions.`)
			return nil
		default:
			path = args[i]
		}
	}
	if path == "" {
		cwd, _ := os.Getwd()
		path = transcript.Dir(cwd)
	}
	files, err := transcriptFiles(path)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return fmt.Errorf("no transcripts in %s", path)
	}
	a := newAudit()
	for _, f := range files {
		if err := a.read(f); err != nil {
			return err
		}
	}
	report := a.report(top)
	if asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(report)
	}
	printAudit(report)
	return nil
}

func transcriptFiles(path string) ([]string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return []string{path}, nil
	}
	files, _ := filepath.Glob(filepath.Join(path, "*.jsonl"))
	sort.Strings(files)
	return files, nil
}

type toolAgg struct {
	Tool         string  `json:"tool"`
	Calls        int     `json:"calls"`
	Failed       int     `json:"failed"`
	ToolSeconds  float64 `json:"tool_seconds"`
	OutputTokens int     `json:"output_tokens_est"`
	MaxTokens    int     `json:"max_tokens_est"`
	PaidTokens   int     `json:"prefill_tokens"`
	PaidSeconds  float64 `json:"prefill_seconds"`
}

type costly struct {
	Tool    string  `json:"tool"`
	Args    string  `json:"args"`
	Tokens  int     `json:"tokens"`
	Seconds float64 `json:"prefill_seconds"`
	Lines   int     `json:"lines"`
	File    string  `json:"transcript"`
}

type laneAgg struct {
	Lane    string  `json:"lane"`
	Calls   int     `json:"calls"`
	Queued  float64 `json:"queued_seconds"`
	Running float64 `json:"run_seconds"`
	Errors  int     `json:"errors"`
}

type audit struct {
	Sessions    []map[string]any
	Calls       int
	CallSecs    float64
	PrefillSecs float64
	DecodeSecs  float64
	NewTokens   int
	Prompt      int
	Cached      int
	Generated   int
	Misses      []map[string]any
	tools       map[string]*toolAgg
	costs       []costly
	lanes       map[string]*laneAgg
	reads       map[string]int
	userTokens  []int
	steps       []int
}

func newAudit() *audit {
	return &audit{tools: map[string]*toolAgg{}, lanes: map[string]*laneAgg{}, reads: map[string]int{}}
}

func num(e map[string]any, k string) float64 { f, _ := e[k].(float64); return f }
func str(e map[string]any, k string) string  { s, _ := e[k].(string); return s }

func (a *audit) tool(name string) *toolAgg {
	t := a.tools[name]
	if t == nil {
		t = &toolAgg{Tool: name}
		a.tools[name] = t
	}
	return t
}

func (a *audit) read(file string) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 32*1024*1024)
	var session map[string]any
	maxStep := 0
	for sc.Scan() {
		var e map[string]any
		if json.Unmarshal(sc.Bytes(), &e) != nil {
			continue
		}
		switch str(e, "ev") {
		case "session_start":
			session = map[string]any{"file": filepath.Base(file), "kind": e["kind"], "name": e["name"], "model": e["model"], "started": e["t"]}
			a.Sessions = append(a.Sessions, session)
		case "user":
			a.userTokens = append(a.userTokens, int(num(e, "est_tokens")))
			if maxStep > 0 {
				a.steps = append(a.steps, maxStep)
			}
			maxStep = 0
		case "call_end":
			a.Calls++
			a.CallSecs += num(e, "secs")
			a.PrefillSecs += num(e, "prefill_s")
			a.DecodeSecs += num(e, "decode_s")
			a.NewTokens += int(num(e, "new_tokens"))
			a.Prompt += int(num(e, "prompt_tokens"))
			a.Cached += int(num(e, "cached_tokens"))
			a.Generated += int(num(e, "generated_tokens"))
			if s := int(num(e, "step")); s > maxStep {
				maxStep = s
			}
			if p, c := num(e, "prompt_tokens"), num(e, "cached_tokens"); p > 1000 && c < p/2 && num(e, "step") > 1 {
				a.Misses = append(a.Misses, map[string]any{"transcript": filepath.Base(file), "t": e["t"], "step": e["step"], "prompt": p, "cached": c})
			}
		case "tool":
			t := a.tool(str(e, "tool"))
			t.Calls++
			t.ToolSeconds += num(e, "secs")
			tok := int(num(e, "est_tokens"))
			t.OutputTokens += tok
			if tok > t.MaxTokens {
				t.MaxTokens = tok
			}
			if e["failed"] == true {
				t.Failed++
			}
			if str(e, "tool") == "read_file" {
				var args struct {
					Path string `json:"path"`
				}
				if json.Unmarshal([]byte(str(e, "args")), &args) == nil && args.Path != "" {
					a.reads[filepath.Base(file)+"\x00"+args.Path]++
				}
			}
		case "tool_cost":
			t := a.tool(str(e, "tool"))
			t.PaidTokens += int(num(e, "tokens"))
			t.PaidSeconds += num(e, "prefill_s")
			a.costs = append(a.costs, costly{Tool: str(e, "tool"), Args: str(e, "args"), Tokens: int(num(e, "tokens")),
				Seconds: num(e, "prefill_s"), Lines: int(num(e, "output_lines")), File: filepath.Base(file)})
		case "engine_call":
			l := a.lanes[str(e, "lane")]
			if l == nil {
				l = &laneAgg{Lane: str(e, "lane")}
				a.lanes[l.Lane] = l
			}
			l.Calls++
			l.Queued += num(e, "queued_s")
			l.Running += num(e, "run_s")
			if str(e, "error") != "" {
				l.Errors++
			}
		case "session_end":
			if session != nil {
				session["seconds"] = e["dt"]
			}
		}
	}
	if maxStep > 0 {
		a.steps = append(a.steps, maxStep)
	}
	return sc.Err()
}

func (a *audit) report(top int) map[string]any {
	tools := make([]*toolAgg, 0, len(a.tools))
	toolSecs := 0.0
	for _, t := range a.tools {
		tools = append(tools, t)
		toolSecs += t.ToolSeconds
	}
	sort.Slice(tools, func(i, j int) bool { return tools[i].PaidSeconds > tools[j].PaidSeconds })
	sort.Slice(a.costs, func(i, j int) bool { return a.costs[i].Seconds > a.costs[j].Seconds })
	costs := a.costs
	if len(costs) > top {
		costs = costs[:top]
	}
	lanes := make([]*laneAgg, 0, len(a.lanes))
	queued := 0.0
	for _, l := range a.lanes {
		lanes = append(lanes, l)
		queued += l.Queued
	}
	sort.Slice(lanes, func(i, j int) bool { return lanes[i].Running > lanes[j].Running })
	var repeated []map[string]any
	for k, n := range a.reads {
		if n > 1 {
			parts := strings.SplitN(k, "\x00", 2)
			repeated = append(repeated, map[string]any{"transcript": parts[0], "path": parts[1], "reads": n})
		}
	}
	sort.Slice(repeated, func(i, j int) bool { return repeated[i]["reads"].(int) > repeated[j]["reads"].(int) })
	cacheRatio := 0.0
	if a.Prompt > 0 {
		cacheRatio = float64(a.Cached) / float64(a.Prompt)
	}
	return map[string]any{
		"sessions": a.Sessions,
		"model": map[string]any{
			"calls": a.Calls, "seconds": a.CallSecs, "prefill_seconds": a.PrefillSecs, "decode_seconds": a.DecodeSecs,
			"prompt_tokens": a.Prompt, "cached_tokens": a.Cached, "new_tokens": a.NewTokens, "generated_tokens": a.Generated,
			"cache_ratio": cacheRatio,
		},
		"tool_seconds":   toolSecs,
		"queue_seconds":  queued,
		"tools":          tools,
		"costliest":      costs,
		"lanes":          lanes,
		"repeated_reads": repeated,
		"cache_misses":   a.Misses,
		"runs":           map[string]any{"count": len(a.userTokens), "avg_prompt_tokens": avgInt(a.userTokens), "avg_steps": avgInt(a.steps)},
		"suggestions":    a.suggest(tools, repeated),
	}
}

func avgInt(xs []int) float64 {
	if len(xs) == 0 {
		return 0
	}
	s := 0
	for _, x := range xs {
		s += x
	}
	return float64(s) / float64(len(xs))
}

func (a *audit) suggest(tools []*toolAgg, repeated []map[string]any) []string {
	var out []string
	model := a.PrefillSecs + a.DecodeSecs
	if model > 0 && a.PrefillSecs/model > 0.6 {
		out = append(out, fmt.Sprintf("Prefill is %.0f%% of model time: every token put into the context is expensive here. Shrink tool outputs before anything else.", 100*a.PrefillSecs/model))
	}
	for _, t := range tools {
		if t.Calls == 0 {
			continue
		}
		avg := t.OutputTokens / t.Calls
		if avg > 1200 {
			out = append(out, fmt.Sprintf("%s returns about %d tokens per call (max %d) and cost %.0fs of prefill in total: cap or summarize its output, or offer a targeted variant.", t.Tool, avg, t.MaxTokens, t.PaidSeconds))
		}
		if t.Failed*3 > t.Calls && t.Calls >= 3 {
			out = append(out, fmt.Sprintf("%s fails %d times out of %d: each failure costs a model step; check its description and arguments.", t.Tool, t.Failed, t.Calls))
		}
	}
	probes, probeSecs := 0, 0.0
	for _, c := range a.costs {
		if c.Tool == "exec" && isProbe(c.Args) {
			probes++
			probeSecs += c.Seconds
		}
	}
	if probes > 0 {
		out = append(out, fmt.Sprintf("The model probed the environment %d times (which, command -v, --version, looking for binaries), costing %.0fs of prefill plus a model step each: the environment card in the system prompt should answer these; check what it misses.", probes, probeSecs))
	}
	listing := 0.0
	n := 0
	for _, c := range a.costs {
		if c.Tool == "exec" && (strings.Contains(c.Args, "ls ") || strings.Contains(c.Args, "ls\"") || strings.Contains(c.Args, "find ") || strings.Contains(c.Args, "tree")) || c.Tool == "list_files" {
			listing += c.Seconds
			n++
		}
	}
	if n > 0 {
		out = append(out, fmt.Sprintf("Directory listings ran %d times and cost %.0fs of prefill: give the model a compact project map up front, and keep listings short in large directories.", n, listing))
	}
	if len(repeated) > 0 {
		out = append(out, fmt.Sprintf("%d files were read more than once in the same session (top: %s, %d times): what is already in the context should not be read again.", len(repeated), repeated[0]["path"], repeated[0]["reads"]))
	}
	if len(a.Misses) > 0 {
		out = append(out, fmt.Sprintf("%d model calls re-processed more than half of a large prompt: the cache was lost (another conversation on the slot, or a changed prefix).", len(a.Misses)))
	}
	return out
}

func printAudit(r map[string]any) {
	m := r["model"].(map[string]any)
	fmt.Printf("OpenCola audit · %d session(s)\n\n", len(r["sessions"].([]map[string]any)))
	fmt.Printf("Model   %d calls · %.0fs · prefill %.0fs · decode %.0fs\n", m["calls"], m["seconds"], m["prefill_seconds"], m["decode_seconds"])
	fmt.Printf("Tokens  %d prompt (%.0f%% cached) · %d new · %d generated\n", m["prompt_tokens"], 100*m["cache_ratio"].(float64), m["new_tokens"], m["generated_tokens"])
	fmt.Printf("Tools   %.0fs · Queue %.0fs\n", r["tool_seconds"], r["queue_seconds"])
	runs := r["runs"].(map[string]any)
	fmt.Printf("Runs    %d · prompt ≈%.0f tokens · %.1f steps on average\n", runs["count"], runs["avg_prompt_tokens"], runs["avg_steps"])

	fmt.Printf("\nTools by prefill cost (tokens their results added to the next call)\n")
	fmt.Printf("  %-14s %6s %6s %10s %10s %10s %9s\n", "tool", "calls", "fail", "avg tok", "max tok", "prefill", "tool s")
	for _, t := range r["tools"].([]*toolAgg) {
		avg := 0
		if t.Calls > 0 {
			avg = t.OutputTokens / t.Calls
		}
		fmt.Printf("  %-14s %6d %6d %10d %10d %9.0fs %8.1fs\n", t.Tool, t.Calls, t.Failed, avg, t.MaxTokens, t.PaidSeconds, t.ToolSeconds)
	}
	if costs := r["costliest"].([]costly); len(costs) > 0 {
		fmt.Printf("\nCostliest tool results\n")
		for _, c := range costs {
			fmt.Printf("  %6.0fs %6d tok %5d lines  %s %s\n", c.Seconds, c.Tokens, c.Lines, c.Tool, compactText(c.Args, 90))
		}
	}
	if lanes := r["lanes"].([]*laneAgg); len(lanes) > 0 {
		fmt.Printf("\nEngine calls by lane (shared queue)\n")
		for _, l := range lanes {
			fmt.Printf("  %-8s %5d calls · running %6.0fs · queued %6.0fs (avg %.1fs)\n", l.Lane, l.Calls, l.Running, l.Queued, l.Queued/float64(max(l.Calls, 1)))
		}
	}
	if rep := r["repeated_reads"].([]map[string]any); len(rep) > 0 {
		fmt.Printf("\nFiles read more than once in a session\n")
		for i, x := range rep {
			if i == 8 {
				break
			}
			fmt.Printf("  %dx %s\n", x["reads"], x["path"])
		}
	}
	if s := r["suggestions"].([]string); len(s) > 0 {
		fmt.Printf("\nSuggestions\n")
		for _, x := range s {
			fmt.Printf("  - %s\n", x)
		}
	}
}

// isProbe tells whether a shell command only asks what is installed.
func isProbe(args string) bool {
	for _, p := range []string{"which ", "command -v", "type -p", "--version", " -v\"", "ls /opt/homebrew", "ls /usr/local/bin", "brew list", "whereis "} {
		if strings.Contains(args, p) {
			return true
		}
	}
	return false
}
