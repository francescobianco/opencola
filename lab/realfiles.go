package lab

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/scanner"
	"go/token"
	"io"
	"math"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/francescobianco/opencola/autoprompt"
	"github.com/francescobianco/opencola/provider"
)

// RealFiles compares compact actions with rewriting on the source files of a
// real Go project, damaged one token at a time.
type RealFiles struct {
	files, perFile, minLines, maxLines, turns int
	only, skip                                string
	arms                                      string
	seed                                      int64
}

func (*RealFiles) Name() string { return "real-files" }

func (*RealFiles) Summary() string {
	return "do compact actions beat rewriting on real files of 200-500 lines?"
}

func (*RealFiles) About() string {
	return `real-files: compact actions against rewriting, on real source files

Question    On small programs a compact edit repairs as much as rewriting the
            program, for fewer tokens. A rewrite grows with the file and an
            edit does not: how large is the difference on real files, and does
            the model still find the defect?

Method      The Go files of the current project, of 200 to 500 lines, are
            damaged by mutation: one operator or number is changed at random.
            A mutant is kept when it compiles and the project's own tests fail
            on it, twice. Nobody picks the defects. The model gets the file,
            the output of the tests and the source of the failing test, and
            repairs it in at most --turns turns, in two arms:

            direct   one compact edit per turn: LINE|OLD|NEW
            rewrite  the whole corrected file at every turn

            --arms enumerate adds a baseline without a model: one-token
            repairs in random order, until the tests pass.

            Both arms see the same text, and start without the engine's cache.

Reading it  Compare problem by problem: solved, and model time.

Limits      Defects are single tokens, the best case for compact edits. A
            repair is right when the tests pass; "exact" says whether it also
            restores the original. The model gets the right file, and does not
            have to look for it.

Needs       go, and bwrap (bubblewrap): damaged programs and the model's code
            run without network, without the home directory, and can write only
            to a temporary copy.`
}

func (r *RealFiles) Flags(fs *flag.FlagSet) {
	fs.IntVar(&r.files, "files", 0, "how many files (0: all that qualify)")
	fs.IntVar(&r.perFile, "per-file", 1, "defects per file")
	fs.IntVar(&r.minLines, "min", 200, "shortest file, in lines")
	fs.IntVar(&r.maxLines, "max", 500, "longest file, in lines")
	fs.IntVar(&r.turns, "turns", 3, "turns allowed per problem")
	fs.StringVar(&r.arms, "arms", "direct,rewrite", "arms to run (direct, rewrite, enumerate)")
	fs.StringVar(&r.only, "only", "", "only files whose path contains this")
	fs.StringVar(&r.skip, "skip", "", "not the files whose path contains this")
	fs.Int64Var(&r.seed, "seed", 1, "choice of defects and order of trials")
}

const enumerateArm = "enumerate"

type realTrial struct {
	Arm    string `json:"arm"`
	File   string `json:"file"`
	Lines  int    `json:"lines"`
	Defect string `json:"defect"`
	Exact  bool   `json:"exact"` // the repair restores the original file
	autoprompt.Result
}

// ---- mutation --------------------------------------------------------------

type mutant struct {
	offset   int
	old, new string
}

var swaps = map[token.Token]string{
	token.EQL: "!=", token.NEQ: "==", token.LSS: ">", token.GTR: "<", token.LEQ: "<", token.GEQ: ">",
	token.ADD: "-", token.SUB: "+", token.LAND: "||", token.LOR: "&&", token.INC: "--",
}

// mutants lists the one-token changes of a Go file.
func mutants(src []byte) []mutant {
	fset := token.NewFileSet()
	file := fset.AddFile("", -1, len(src))
	var s scanner.Scanner
	s.Init(file, src, nil, 0)
	var out []mutant
	for {
		pos, tok, lit := s.Scan()
		if tok == token.EOF {
			return out
		}
		at := file.Offset(pos)
		if repl, ok := swaps[tok]; ok {
			out = append(out, mutant{at, tok.String(), repl})
		}
		if n, err := strconv.Atoi(lit); tok == token.INT && err == nil {
			out = append(out, mutant{at, lit, strconv.Itoa(n + 1)})
		}
	}
}

func (m mutant) apply(src string) string { return src[:m.offset] + m.new + src[m.offset+len(m.old):] }

func (m mutant) describe(src string) string {
	return fmt.Sprintf("line %d: %s became %s", 1+strings.Count(src[:m.offset], "\n"), m.old, m.new)
}

// ---- running the project's tests in a sandbox --------------------------------

// goProject runs the tests of a private copy of a project.
type goProject struct {
	copyDir, cache, modcache, goroot string
}

func (g goProject) test(ctx context.Context, pkg string) (bool, string, error) {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	home, err := os.UserHomeDir()
	if err != nil {
		return false, "", err
	}
	args := []string{"--ro-bind", "/", "/", "--dev", "/dev", "--proc", "/proc", "--tmpfs", "/tmp", "--tmpfs", home, "--tmpfs", "/run",
		"--unshare-all", "--die-with-parent", "--new-session",
		"--ro-bind", g.modcache, g.modcache, "--ro-bind", g.goroot, g.goroot,
		"--bind", g.copyDir, "/tmp/project", "--bind", g.cache, "/tmp/gocache", "--chdir", "/tmp/project",
		"--clearenv", "--setenv", "HOME", home, "--setenv", "PATH", filepath.Join(g.goroot, "bin") + ":/usr/bin:/bin",
		"--setenv", "GOCACHE", "/tmp/gocache", "--setenv", "GOMODCACHE", g.modcache, "--setenv", "GOFLAGS", "-mod=mod",
		"--setenv", "GOPROXY", "off", "--setenv", "GOTOOLCHAIN", "local",
		"go", "test", "-count=1", "-timeout", "30s", "./" + pkg}
	out, err := exec.CommandContext(ctx, "bwrap", args...).CombinedOutput()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		return false, "", err
	}
	return err == nil, string(out), nil
}

var goFailure = regexp.MustCompile(`(?m)^(--- FAIL: .*|\s+\S+_test\.go:\d+: .*|panic: .*|\S+\.go:\d+:\d+: .*)$`)

// failureLines keeps what matters of the output of go test.
func failureLines(out string) string {
	var keep []string
	for _, l := range goFailure.FindAllString(out, 4) {
		if l = strings.TrimSpace(l); len(l) > 300 {
			l = l[:300] + "..."
		}
		keep = append(keep, l)
	}
	if keep == nil {
		return "the tests do not finish"
	}
	return strings.Join(keep, "\n")
}

var failedTest = regexp.MustCompile(`--- FAIL: (\w+)`)

// testSource is the source of the first failed test, up to 60 lines.
func testSource(dir, out string) string {
	m := failedTest.FindStringSubmatch(out)
	if m == nil {
		return ""
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*_test.go"))
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		fset := token.NewFileSet()
		tree, err := parser.ParseFile(fset, f, src, 0)
		if err != nil {
			continue
		}
		for _, d := range tree.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok && fn.Name.Name == m[1] {
				text := string(src[fset.Position(fn.Pos()).Offset:fset.Position(fn.End()).Offset])
				if lines := strings.Split(text, "\n"); len(lines) > 60 {
					text = strings.Join(lines[:60], "\n") + "\n..."
				}
				return text
			}
		}
	}
	return ""
}

// ---- preparation -------------------------------------------------------------

type realCase struct {
	project  goProject
	file     string
	original string
	defect   mutant
	purpose  string
}

// copyProject copies the files git tracks.
func copyProject(ctx context.Context, from, to string) error {
	cmd := exec.CommandContext(ctx, "git", "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	cmd.Dir = from
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("git ls-files: %w", err)
	}
	for _, name := range strings.Split(strings.TrimRight(string(out), "\x00"), "\x00") {
		if strings.HasPrefix(name, ".opencola/") {
			continue
		}
		info, err := os.Lstat(filepath.Join(from, name))
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(from, name))
		if err != nil {
			return err
		}
		dst := filepath.Join(to, name)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dst, data, info.Mode().Perm()); err != nil {
			return err
		}
	}
	return nil
}

// prepare finds perFile defects of one file that its tests detect.
func (r *RealFiles) prepare(ctx context.Context, g goProject, file string) ([]realCase, error) {
	pkg := filepath.Dir(file)
	path := filepath.Join(g.copyDir, file)
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	src := string(data)
	defer os.WriteFile(path, data, 0o644)
	if ok, _, err := g.test(ctx, pkg); err != nil || !ok {
		return nil, err // tests that fail by themselves (here, in the sandbox) say nothing
	}
	list := mutants(data)
	h := int64(0)
	for _, c := range file {
		h = h*31 + int64(c)
	}
	rand.New(rand.NewSource(r.seed+h)).Shuffle(len(list), func(i, j int) { list[i], list[j] = list[j], list[i] })
	var out []realCase
	for _, m := range list[:min(len(list), 25)] {
		if len(out) == r.perFile {
			break
		}
		if err := os.WriteFile(path, []byte(m.apply(src)), 0o644); err != nil {
			return nil, err
		}
		ok, text, err := g.test(ctx, pkg)
		if err != nil {
			return nil, err
		}
		// A build error gives the place away, and a hang says too little.
		if ok || strings.Contains(text, "[build failed]") || !strings.Contains(text, "--- FAIL") {
			continue
		}
		if again, _, err := g.test(ctx, pkg); err != nil || again {
			continue
		}
		purpose := "file " + file + " of a Go project."
		if t := testSource(filepath.Join(g.copyDir, pkg), text); t != "" {
			purpose += " A test that fails:\n\n" + t
		}
		out = append(out, realCase{project: g, file: file, original: src, defect: m, purpose: purpose})
	}
	return out, nil
}

func (r *RealFiles) candidates(dir string) ([]string, error) {
	var out []string
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && path != dir && strings.HasPrefix(d.Name(), ".") {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		if n := bytes.Count(data, []byte("\n")); n >= r.minLines && n <= r.maxLines && strings.Contains(rel, r.only) && (r.skip == "" || !strings.Contains(rel, r.skip)) {
			out = append(out, rel)
		}
		return nil
	})
	return out, err
}

func (r *RealFiles) Run(ctx context.Context, env *Env) error {
	var arms []autoprompt.Mode
	for _, a := range strings.Split(r.arms, ",") {
		if a = strings.TrimSpace(a); a != "direct" && a != "rewrite" && a != enumerateArm {
			return fmt.Errorf("unknown arm %q", a)
		}
		arms = append(arms, autoprompt.Mode(a))
	}
	comp, ok := env.Provider.(provider.Completer)
	if !ok {
		return errors.New("this provider does not support single completions")
	}
	if _, err := exec.LookPath("bwrap"); err != nil {
		return errors.New("bwrap (bubblewrap) is needed: damaged code must not run on the open machine")
	}
	goenv, err := exec.CommandContext(ctx, "go", "env", "GOMODCACHE", "GOROOT").Output()
	if err != nil {
		return fmt.Errorf("go is needed: %w", err)
	}
	dirs := strings.Split(strings.TrimSpace(string(goenv)), "\n")
	if len(dirs) != 2 {
		return errors.New("go env gave no GOMODCACHE and GOROOT")
	}
	tmp, err := os.MkdirTemp("", "opencola-lab-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	cache := filepath.Join(tmp, "gocache")
	if err := os.Mkdir(cache, 0o755); err != nil {
		return err
	}

	files, err := r.candidates(env.Dir)
	if err != nil {
		return err
	}
	fmt.Fprintf(env.Log, "looking for defects the tests detect in %d files\n", len(files))
	found := make([][]realCase, len(files))
	errs := make([]error, len(files))
	sem := make(chan struct{}, 4) // go test is parallel by itself
	var wg sync.WaitGroup
	for i, f := range files {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			g := goProject{copyDir: filepath.Join(tmp, strconv.Itoa(i)), cache: cache, modcache: dirs[0], goroot: dirs[1]}
			if errs[i] = copyProject(ctx, env.Dir, g.copyDir); errs[i] == nil {
				found[i], errs[i] = r.prepare(ctx, g, f)
			}
		}()
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return err
	}
	rng := rand.New(rand.NewSource(r.seed))
	rng.Shuffle(len(found), func(i, j int) { found[i], found[j] = found[j], found[i] })
	var cases []realCase
	n := 0
	for _, f := range found {
		if len(f) > 0 && (r.files == 0 || n < r.files) {
			cases = append(cases, f...)
			n++
		}
	}
	if len(cases) == 0 {
		return errors.New("no file has a defect that its tests detect")
	}
	fmt.Fprintf(env.Log, "%d defects in %d files\n", len(cases), n)

	// The arms of a defect run one after the other, in random order, so that
	// an interrupted run still has whole pairs.
	for i, c := range cases {
		rng.Shuffle(len(arms), func(i, j int) { arms[i], arms[j] = arms[j], arms[i] })
		for _, arm := range arms {
			t, err := r.trial(ctx, comp, c, arm)
			if err != nil {
				return fmt.Errorf("%s, %s: %w", arm, c.file, err)
			}
			if err := env.Record(t); err != nil {
				return err
			}
			mark := "not solved"
			if t.Solved {
				mark = "solved"
			}
			fmt.Fprintf(env.Log, "%2d/%d  %-7s  %-24s %3d lines  %-10s  %d turns  %5d tokens  %.0fs\n", i+1, len(cases), arm, c.file, t.Lines, mark, len(t.Turns), t.Cost.Generated, t.Cost.ModelS)
		}
	}
	return nil
}

func (r *RealFiles) trial(ctx context.Context, comp provider.Completer, c realCase, arm autoprompt.Mode) (realTrial, error) {
	broken := c.defect.apply(c.original)
	path := filepath.Join(c.project.copyDir, c.file)
	defer os.WriteFile(path, []byte(c.original), 0o644)
	result := func(res autoprompt.Result, err error) (realTrial, error) {
		return realTrial{Arm: string(arm), File: c.file, Lines: strings.Count(c.original, "\n"), Defect: c.defect.describe(c.original),
			Exact: res.Solved && strings.TrimSpace(res.Code) == strings.TrimSpace(c.original), Result: res}, err
	}
	if arm == enumerateArm {
		// One at a time: the candidates share the copy of the project.
		return result(enumerate(ctx, repairs(broken), r.seed, 1, func(ctx context.Context, code string) (bool, error) {
			if err := os.WriteFile(path, []byte(code), 0o644); err != nil {
				return false, err
			}
			ok, _, err := c.project.test(ctx, filepath.Dir(c.file))
			return ok, err
		}))
	}
	loop := &autoprompt.Loop{Model: comp, Mode: arm, MaxTurns: r.turns, ColdStart: true, RewriteTokens: len(broken)/2 + 500}
	return result(loop.Run(ctx, autoprompt.Problem{Language: "Go", Purpose: c.purpose, Code: broken,
		Check: func(ctx context.Context, code string) (bool, string, error) {
			if err := os.WriteFile(path, []byte(code), 0o644); err != nil {
				return false, "", err
			}
			ok, out, err := c.project.test(ctx, filepath.Dir(c.file))
			if ok || err != nil {
				return ok, "", err
			}
			return false, failureLines(out), nil
		}}))
}

// ---- report ------------------------------------------------------------------

func (r *RealFiles) Report(w io.Writer, run RunFile) error {
	type pair struct{ direct, rewrite *realTrial }
	pairs := map[string]*pair{}
	var blind []realTrial
	var keys []string
	for _, raw := range run.Trials {
		var t realTrial
		if err := json.Unmarshal(raw, &t); err != nil {
			return err
		}
		if t.Arm == enumerateArm {
			blind = append(blind, t)
			continue
		}
		k := fmt.Sprintf("%04d %s %s", t.Lines, t.File, t.Defect)
		if pairs[k] == nil {
			pairs[k] = &pair{}
			keys = append(keys, k)
		}
		if t.Arm == string(autoprompt.Direct) {
			pairs[k].direct = &t
		} else {
			pairs[k].rewrite = &t
		}
	}
	sort.Strings(keys)
	h := run.Header
	fmt.Fprintf(w, "real-files · %s (%s) · %s\n\n", h.Model, h.Provider, h.Started.Format("2006-01-02 15:04"))
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	if len(blind) > 0 {
		solved, tests, secs := 0, 0, 0.0
		fmt.Fprintln(tw, "  without a model\tlines\tdefect\tsolved\ttests\ttime")
		for _, t := range blind {
			fmt.Fprintf(tw, "  %s\t%d\t%s\t%v\t%d\t%.0fs\n", t.File, t.Lines, t.Defect, t.Solved, t.Cost.Tests, t.Cost.CheckS)
			tests += t.Cost.Tests
			secs += t.Cost.CheckS
			if t.Solved {
				solved++
			}
		}
		tw.Flush()
		d := float64(max(1, solved))
		fmt.Fprintf(w, "\n  blind search solves %d/%d, with %.0f tests and %.0fs of testing per problem solved\n\n", solved, len(blind), float64(tests)/d, secs/d)
		if len(pairs) == 0 {
			return nil
		}
	}
	fmt.Fprintln(tw, "  file\tlines\tdefect\tdirect\t\t\trewrite\t\t")
	cell := func(t *realTrial) string {
		mark := "no"
		if t.Solved {
			mark = fmt.Sprintf("turn %d", len(t.Turns))
			if !t.Exact {
				mark += "*"
			}
		}
		return fmt.Sprintf("%s\t%d tok\t%.0fs", mark, t.Cost.Generated, t.Cost.ModelS)
	}
	var n, wins, losses int
	var sum [2]struct {
		solved, first, tokens int
		secs, prefill         float64
	}
	var logs []float64
	for _, k := range keys {
		p := pairs[k]
		if p.direct == nil || p.rewrite == nil {
			continue
		}
		n++
		fmt.Fprintf(tw, "  %s\t%d\t%s\t%s\t%s\n", p.direct.File, p.direct.Lines, p.direct.Defect, cell(p.direct), cell(p.rewrite))
		for i, t := range []*realTrial{p.direct, p.rewrite} {
			s := &sum[i]
			if t.Solved {
				s.solved++
				if len(t.Turns) == 1 {
					s.first++
				}
			}
			s.tokens += t.Cost.Generated
			s.secs += t.Cost.ModelS
			s.prefill += t.Cost.PrefillS
		}
		if p.direct.Solved && !p.rewrite.Solved {
			wins++
		}
		if p.rewrite.Solved && !p.direct.Solved {
			losses++
		}
		logs = append(logs, math.Log(p.rewrite.Cost.ModelS/p.direct.Cost.ModelS))
	}
	if n == 0 {
		// One arm only: say what it did, there is nothing to compare.
		for _, k := range keys {
			for _, t := range []*realTrial{pairs[k].direct, pairs[k].rewrite} {
				if t != nil {
					fmt.Fprintf(w, "  %s  %s, %d lines, %s: solved %v, %d turns, %d tokens, %.0fs\n", t.Arm, t.File, t.Lines, t.Defect, t.Solved, len(t.Turns), t.Cost.Generated, t.Cost.ModelS)
				}
			}
		}
		return nil
	}
	tw.Flush()
	fmt.Fprintln(w, "\n  * the tests pass, but the file differs from the original")
	fmt.Fprintln(w)
	tw = tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "  arm\tsolved\t1st turn\ttokens/solved\tmodel s/solved\tof which prefill")
	for i, arm := range []string{"direct", "rewrite"} {
		s := sum[i]
		d := float64(max(1, s.solved))
		fmt.Fprintf(tw, "  %s\t%d/%d\t%d\t%.0f\t%.0f\t%.0f%%\n", arm, s.solved, n, s.first, float64(s.tokens)/d, s.secs/d, 100*s.prefill/s.secs)
	}
	tw.Flush()
	fmt.Fprintf(w, "\n  direct solves %d that rewrite does not, misses %d that it does; sign test p = %.2f\n", wins, losses, signTest(wins, losses))
	if n >= minProblems {
		lo, hi := meanCI(logs, 1)
		fmt.Fprintf(w, "  rewrite takes x%.1f the model time of direct (95%% interval %.1f-%.1f, geometric mean over problems)\n", math.Exp(mean(logs)), math.Exp(lo), math.Exp(hi))
	}
	return nil
}

// meanCI is the 95% bootstrap interval of a mean.
func meanCI(xs []float64, seed int64) (lo, hi float64) {
	rng := rand.New(rand.NewSource(seed))
	ms := make([]float64, 4000)
	for i := range ms {
		for range xs {
			ms[i] += xs[rng.Intn(len(xs))] / float64(len(xs))
		}
	}
	sort.Float64s(ms)
	return ms[len(ms)*25/1000], ms[len(ms)*975/1000]
}
