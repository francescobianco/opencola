package lab

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"time"

	"github.com/francescobianco/opencola/autoprompt"
)

// analyses are the engines behind the strategies, for the Python problems.
func (p Problem) analyses(python string) map[string]autoprompt.Analysis {
	values := func(ctx context.Context, code string) (string, error) {
		return p.analyze(ctx, python, code, valuesScript, p.Test)
	}
	return map[string]autoprompt.Analysis{
		"boundary":  values,
		"invariant": values,
		"verify":    values,
		"race": func(ctx context.Context, code string) (string, error) {
			if !strings.HasPrefix(p.Test, explore) {
				return "", nil // no threads
			}
			return p.analyze(ctx, python, code, scheduleScript, strings.TrimPrefix(p.Test, explore))
		},
	}
}

func (p Problem) analyze(ctx context.Context, python, code, script, test string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, python, "-I", "-W", "ignore", "-")
	cmd.Stdin = strings.NewReader("CODE = " + pyString(code) + "\nTEST = " + pyString(test) + "\n" + script)
	out, err := cmd.Output()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		return "", err
	}
	if err != nil {
		return "", nil // no finding: the hint stands alone
	}
	return strings.TrimSpace(string(out)), nil
}

// valuesScript shows what the failing assertion compared: the counterexample.
const valuesScript = `
import ast, sys
def short(x):
    r = repr(x)
    return r if len(r) < 200 else r[:200] + "..."
g = {}
try:
    exec(compile(CODE, "program", "exec"), g)
    exec(compile(TEST, "tests", "exec"), g)
except AssertionError as e:
    tb, frame = e.__traceback__, None
    while tb:
        if tb.tb_frame.f_code.co_filename == "tests":
            frame, line = tb.tb_frame, tb.tb_lineno
        tb = tb.tb_next
    for node in ast.walk(ast.parse(TEST)):
        if isinstance(node, ast.Assert) and node.lineno <= line <= node.end_lineno:
            local = {**frame.f_globals, **frame.f_locals}
            ev = lambda n: eval(compile(ast.Expression(n), "x", "eval"), local)
            parts = node.test.values if isinstance(node.test, ast.BoolOp) else [node.test]
            for part in parts:
                if ev(part):
                    continue
                if isinstance(part, ast.Compare) and len(part.ops) == 1:
                    a, b = part.left, part.comparators[0]
                    print("Counterexample:", ast.unparse(a), "is", short(ev(a)) + ", but the test wants", ast.unparse(part) + (", with " + ast.unparse(b) + " = " + short(ev(b)) if not isinstance(b, (ast.Constant, ast.List, ast.UnaryOp)) else ""))
                    names = sorted({n.id for n in ast.walk(part) if isinstance(n, ast.Name) and n.id in frame.f_locals and frame.f_locals is not frame.f_globals or isinstance(n, ast.Name) and n.id in g and isinstance(g[n.id], (int, list, tuple, str))})
                    if names:
                        print("where", ", ".join(n + " = " + short(local[n]) for n in names))
                break
            break
`

// scheduleScript finds the shortest schedule that breaks the program and
// tells it step by step: which thread ran, which lines, and the shared state.
const scheduleScript = `
import itertools, sys
class S:
    pass
best = None
def explore(make, depth):
    global best
    n = len(make()[1])
    for d in range(min(depth, 9) + 1):
        for plan in itertools.product(range(n), repeat=d):
            state, threads, check = make()
            live, steps = dict(enumerate(threads)), []
            def step(i):
                if i not in live:
                    return
                lines = []
                def local(f, ev, arg):
                    if ev == "line":
                        lines.append(f.f_lineno)
                    return local
                sys.settrace(lambda f, ev, arg: local if f.f_code.co_filename == "program" else None)
                try:
                    next(live[i])
                except StopIteration:
                    del live[i]
                finally:
                    sys.settrace(None)
                    seen = " ".join(k + "=" + repr(v) for k, v in vars(state).items())
                    steps.append((i, lines, seen))
                check(state, False)
            why = None
            try:
                for i in plan:
                    step(i)
                for turn in range(60):
                    if not live:
                        break
                    step(turn % n)
                if live:
                    why = "the threads wait for ever"
                else:
                    check(state, True)
            except AssertionError as e:
                why = "the requirement is violated here"
            except Exception as e:
                why = type(e).__name__ + ": " + str(e)
            if why and (best is None or len(steps) < len(best[0])):
                best = (steps, why)
        # A violation is told by its shortest schedule; a deadlock by any.
        if best and len(best[0]) <= d + n:
            break
    if best:
        steps, why = best
        print("A schedule that breaks the program:")
        for k, (i, lines, seen) in enumerate(steps[:12]):
            ran = "lines " + ",".join(map(str, lines)) if lines else "outside this code"
            print("%d. thread %d runs %s -> %s" % (k + 1, i, ran, seen))
        print(("... " if len(steps) > 12 else "") + why)
        sys.exit(0)
g = {"explore": explore, "S": S}
exec(compile(CODE, "program", "exec"), g)
exec(compile(TEST, "tests", "exec"), g)
`
