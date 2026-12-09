package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func run(t *testing.T, tool Tool, args map[string]any) string {
	t.Helper()
	data, _ := json.Marshal(args)
	out, err := tool.Execute(context.Background(), string(data))
	if err != nil {
		t.Fatalf("%s %v: %v", tool.Name(), args, err)
	}
	return out
}

func write(t *testing.T, dir, name, content string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

const goSrc = `package x

import "fmt"

type Agent struct {
	name string
}

func (a *Agent) Run(input string) string {
	if input == "" {
		return "empty"
	}
	return fmt.Sprint(a.name, input)
}

func parseArgs(args []string) map[string]string {
	out := map[string]string{}
	for _, a := range args {
		out[a] = a
	}
	return out
}
`

const prologSrc = `% bigram model
:- dynamic ngram/4.

ngram(the, cat, sat, 2).
ngram(the, dog, ran, 1).

next_word(W1, W2, N) :-
    ngram(W1, W2, N, _).

generate(_, 0, []) :- !.
generate(W, K, [N|Rest]) :-
    K1 is K - 1,
    next_word(W, N, _),
    generate(N, K1, Rest).
`

const pySrc = `import os

class Model:
    def __init__(self):
        self.n = 0

    def step(self, x):
        return x + 1

def main():
    print(Model().step(1))
`

func TestOutline(t *testing.T) {
	cases := []struct {
		file, src string
		want      []string // name:start-end
	}{
		{"a.go", goSrc, []string{"Agent:5-7", "Run:9-14", "parseArgs:16-22"}},
		{"m.pl", prologSrc, []string{"ngram/4:4-5", "next_word/3:7-8", "generate/3:10-14"}},
		{"m.py", pySrc, []string{"Model:3-8", "__init__:4-5", "step:7-8", "main:10-11"}},
	}
	for _, c := range cases {
		var got []string
		for _, s := range Outline(c.file, c.src) {
			got = append(got, s.Name+":"+itoa(s.Start)+"-"+itoa(s.End))
		}
		if strings.Join(got, " ") != strings.Join(c.want, " ") {
			t.Errorf("%s: got %v want %v", c.file, got, c.want)
		}
	}
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func TestReadFileTargeted(t *testing.T) {
	dir := t.TempDir()
	big := write(t, dir, "big.go", goSrc+strings.Repeat("// padding line to make the file large\n", 200))
	state := NewFileState()
	r := ReadFileTool{State: state}

	out := run(t, r, map[string]any{"path": big})
	if !strings.Contains(out, "too large to read whole") || !strings.Contains(out, "parseArgs") || strings.Contains(out, "padding") {
		t.Fatalf("large file should give its outline:\n%s", out)
	}
	out = run(t, r, map[string]any{"path": big, "symbol": "parseArgs"})
	if !strings.Contains(out, "func parseArgs") || !strings.Contains(out, "   22  }") || strings.Contains(out, "func (a *Agent)") {
		t.Fatalf("symbol read:\n%s", out)
	}
	out = run(t, r, map[string]any{"path": big, "symbol": "Agent.Run"})
	if !strings.Contains(out, "lines 9-14") {
		t.Fatalf("method read:\n%s", out)
	}
	out = run(t, r, map[string]any{"path": big, "start_line": 10, "end_line": 12})
	if !strings.Contains(out, "unchanged and already in your context") {
		t.Fatalf("lines inside a seen symbol should not be resent:\n%s", out)
	}
	out = run(t, r, map[string]any{"path": big, "start_line": 1, "end_line": 3})
	if !strings.HasPrefix(out, big+" lines 1-3 of") || !strings.Contains(out, "    3  import") {
		t.Fatalf("range read:\n%s", out)
	}
	out = run(t, r, map[string]any{"path": big, "symbol": "nothere"})
	if !strings.Contains(out, "No definition") {
		t.Fatal(out)
	}
}

func TestReReadAndDiff(t *testing.T) {
	dir := t.TempDir()
	p := write(t, dir, "m.pl", prologSrc)
	tools := Default()
	read, edit := tools[0], tools[1]

	if out := run(t, read, map[string]any{"path": p}); out != prologSrc {
		t.Fatalf("small file whole:\n%s", out)
	}
	if out := run(t, read, map[string]any{"path": p}); !strings.Contains(out, "unchanged since it entered your context") {
		t.Fatalf("re-read:\n%s", out)
	}
	// The model's own edit keeps it in sync: still unchanged afterwards.
	run(t, edit, map[string]any{"path": p, "old_text": "ngram(the, dog, ran, 1).", "new_text": "ngram(the, dog, ran, 3)."})
	if out := run(t, read, map[string]any{"path": p}); !strings.Contains(out, "unchanged") {
		t.Fatalf("after own edit:\n%s", out)
	}
	// A change from outside (another process, a command) comes as a diff.
	content, _ := os.ReadFile(p)
	os.WriteFile(p, []byte(strings.Replace(string(content), "generate(_, 0, []) :- !.", "generate(_, 0, []) :- !.\ngenerate(_, _, []).", 1)), 0o644)
	out := run(t, read, map[string]any{"path": p})
	if !strings.Contains(out, "changed since you last saw it") || !strings.Contains(out, "+generate(_, _, []).") || strings.Contains(out, "ngram(the, cat") {
		t.Fatalf("diff:\n%s", out)
	}
	// Forget: after a rollback the file must be sent again.
	read.(Forgetter).Forget()
	if out := run(t, read, map[string]any{"path": p}); !strings.Contains(out, "ngram(the, cat") {
		t.Fatalf("after forget:\n%s", out)
	}
}

func TestEditFile(t *testing.T) {
	dir := t.TempDir()
	p := write(t, dir, "a.go", goSrc)
	e := EditFileTool{}
	out := run(t, e, map[string]any{"path": p, "old_text": `return "empty"`, "new_text": `return "nothing"`})
	if !strings.Contains(out, "line 11") {
		t.Fatal(out)
	}
	data, _ := os.ReadFile(p)
	if !strings.Contains(string(data), `return "nothing"`) {
		t.Fatal("not edited")
	}
	bad := func(args map[string]any, want string) {
		b, _ := json.Marshal(args)
		if _, err := e.Execute(context.Background(), string(b)); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%v: %v", args, err)
		}
	}
	bad(map[string]any{"path": p, "old_text": "out[a] = b", "new_text": "x"}, "not found")
	bad(map[string]any{"path": p, "old_text": "return", "new_text": "x"}, "appears")
	// Indentation slips are forgiven when the trimmed text is unique.
	run(t, e, map[string]any{"path": p, "old_text": "out := map[string]string{}  ", "new_text": "out := make(map[string]string)"})
}

func TestSearch(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "src/a.go", goSrc)
	write(t, dir, "src/m.pl", prologSrc)
	write(t, dir, "node_modules/x.js", "parseArgs()")
	out := run(t, SearchTool{}, map[string]any{"pattern": `parseArgs\(`, "path": dir})
	if !strings.Contains(out, "src/a.go:16:") || strings.Contains(out, "node_modules") {
		t.Fatalf("search:\n%s", out)
	}
	out = run(t, SearchTool{}, map[string]any{"pattern": "ngram", "path": dir, "glob": "*.pl", "max_results": 2})
	if strings.Count(out, "m.pl:") != 2 || !strings.Contains(out, "more matches not shown") {
		t.Fatalf("limit:\n%s", out)
	}
}

func TestExecClipsLongOutput(t *testing.T) {
	out := run(t, ExecTool{MaxBytes: 600}, map[string]any{"command": "seq 1 2000"})
	if len(out) > 900 || !strings.Contains(out, "omitted") || !strings.HasPrefix(out, "1\n2\n") || !strings.HasSuffix(strings.TrimSpace(out), "2000") {
		t.Fatalf("clip (%d bytes):\n%s", len(out), out)
	}
	if out := run(t, ExecTool{}, map[string]any{"command": "echo hi"}); out != "hi\n" {
		t.Fatalf("%q", out)
	}
}

func TestExecRunsInDir(t *testing.T) {
	dir := t.TempDir()
	out := run(t, ExecTool{Dir: dir}, map[string]any{"command": "pwd"})
	if real, _ := filepath.EvalSymlinks(dir); strings.TrimSpace(out) != dir && strings.TrimSpace(out) != real {
		t.Fatalf("pwd %q, want %q", out, dir)
	}
}

func TestExecTimeoutKillsTheWholeGroup(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "still-running")
	start := time.Now()
	// A child of sh that loops and keeps the output open, like swipl did.
	out, err := ExecTool{Timeout: 500 * time.Millisecond}.Execute(context.Background(),
		`{"command":"echo begin; (while true; do sleep 0.1; done; ) ; echo never"}`)
	if err == nil || !strings.Contains(out, "stopped after 500ms") || !strings.Contains(out, "begin") {
		t.Fatalf("out %q err %v", out, err)
	}
	if time.Since(start) > 4*time.Second {
		t.Fatalf("took %s", time.Since(start))
	}
	// The model can ask for more time, within the cap.
	out, err = ExecTool{Timeout: 200 * time.Millisecond}.Execute(context.Background(),
		`{"command":"sleep 0.5; echo done > `+marker+`; echo ok","timeout_s":2}`)
	if err != nil || !strings.Contains(out, "ok") {
		t.Fatalf("timeout_s ignored: %q %v", out, err)
	}
	// Nothing waits on stdin.
	out, err = ExecTool{Timeout: 2 * time.Second}.Execute(context.Background(), `{"command":"cat; echo eof"}`)
	if err != nil || !strings.Contains(out, "eof") {
		t.Fatalf("stdin not closed: %q %v", out, err)
	}
}

func TestSyntaxCheckAfterWrite(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) string {
		args, _ := json.Marshal(map[string]string{"path": filepath.Join(dir, name), "content": content})
		out, err := WriteFileTool{}.Execute(context.Background(), string(args))
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	for name, bad := range map[string]string{
		"a.py":   "def f(:\n    pass\n",
		"a.json": "{\"a\": 1,\n \"b\": }\n",
		"a.sh":   "if true; then\n echo x\n",
		"a.go":   "package a\nfunc f( {\n}\n",
	} {
		if name == "a.go" && !have("gofmt") {
			continue
		}
		if out := write(name, bad); !strings.Contains(out, "syntax error") {
			t.Errorf("%s: no syntax error reported: %q", name, out)
		}
	}
	for name, good := range map[string]string{
		"b.py": "def f():\n    pass\n", "b.json": "{\"a\": 1}\n", "b.sh": "echo ok\n", "b.go": "package a\n\nfunc f() {}\n", "b.txt": "{{{",
	} {
		if out := write(name, good); strings.Contains(out, "OpenCola check") {
			t.Errorf("%s: false alarm: %q", name, out)
		}
	}
	if out := write("bad2.json", "{\n\"a\": 1,\n\"b\": }"); !strings.Contains(out, "line 3") {
		t.Errorf("json line: %q", out)
	}
}

func TestTimeoutDiagnosis(t *testing.T) {
	busy, err := ExecTool{Timeout: 1500 * time.Millisecond}.Execute(context.Background(),
		`{"command":"python3 -c 'while True: pass'"}`)
	if err == nil || !strings.Contains(busy, "infinite loop") || !strings.Contains(busy, "In Python") {
		t.Fatalf("busy: %q", busy)
	}
	idle, _ := ExecTool{Timeout: 800 * time.Millisecond}.Execute(context.Background(), `{"command":"sleep 30"}`)
	if !strings.Contains(idle, "idle") || !strings.Contains(idle, "sleep") {
		t.Fatalf("idle: %q", idle)
	}
	if d := timeoutDiagnosis(2*time.Minute, time.Minute, []procSample{{"sh", 0}, {"swipl", 99.8}}); !strings.Contains(d, "call_with_depth_limit") {
		t.Fatalf("prolog hint: %q", d)
	}
}

func TestPrologCheck(t *testing.T) {
	if !have("swipl") {
		t.Skip("swipl not installed")
	}
	dir := t.TempDir()
	check := func(content string) string {
		p := filepath.Join(dir, "x.pl")
		os.WriteFile(p, []byte(content), 0o644)
		return CheckSyntax(context.Background(), p)
	}
	if n := check("parent(a, b).\nfoo(X :- bar(X).\n"); !strings.Contains(n, "syntax error") || !strings.Contains(n, "x.pl:2") {
		t.Fatalf("syntax: %q", n)
	}
	if n := check("p(X, Y) :- q(X).\nq(1).\n"); !strings.Contains(n, "singleton") || !strings.Contains(n, "Y") {
		t.Fatalf("singleton: %q", n)
	}
	if n := check(":- op(700, xfx, ===>).\nrule(a ===> b).\n:- initialization(halt(3)).\n"); n != "" {
		t.Fatalf("good file flagged (or a directive was run): %q", n)
	}
}

func TestExecDropsLeadingCdToItsDir(t *testing.T) {
	dir := t.TempDir()
	e := ExecTool{Dir: dir}
	cases := []struct{ cmd, want string }{
		{"cd " + dir + " && ls -la", "ls -la"},
		{"cd '" + dir + "'; ls", "ls"},
		{"cd \"" + dir + "/\" && go test ./...", "go test ./..."},
		{"cd . && ls", "ls"},
		{"cd /elsewhere && ls", ""},
		{"cd sub && ls", ""},
		{"ls && cd " + dir, ""},
		{"cd " + dir, ""},
	}
	for _, c := range cases {
		args, _ := json.Marshal(map[string]any{"command": c.cmd, "timeout_s": 5})
		out, note := e.NormalizeArgs(string(args))
		var m map[string]any
		_ = json.Unmarshal([]byte(out), &m)
		if c.want == "" {
			if out != string(args) || note != "" {
				t.Errorf("%q changed to %s", c.cmd, out)
			}
			continue
		}
		if m["command"] != c.want || m["timeout_s"] != float64(5) || note == "" {
			t.Errorf("%q: got %s (note %q)", c.cmd, out, note)
		}
	}
}

// A relative path in a subdirectory, as the model writes it: the checker
// runs in the file's directory and must still find the file (the Mac quest
// got a false syntax error on every edit of src/lm.pl).
func TestSyntaxCheckRelativePathInSubdir(t *testing.T) {
	dir := t.TempDir()
	old, _ := os.Getwd()
	defer os.Chdir(old)
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	write := func(path, content string) string {
		args, _ := json.Marshal(map[string]string{"path": path, "content": content})
		out, err := WriteFileTool{}.Execute(context.Background(), string(args))
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	if out := write("src/ok.py", "x = 1\n"); strings.Contains(out, "OpenCola check") {
		t.Errorf("false alarm: %q", out)
	}
	if out := write("src/bad.py", "def f(:\n"); !strings.Contains(out, "syntax error") || strings.Contains(out, "No such file") {
		t.Errorf("bad file: %q", out)
	}
	if have("swipl") {
		if out := write("src/ok.pl", "a(1).\nb(X) :- a(X).\n"); strings.Contains(out, "OpenCola check") {
			t.Errorf("prolog false alarm: %q", out)
		}
	}
}
