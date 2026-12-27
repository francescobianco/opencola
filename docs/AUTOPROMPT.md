# AutoPrompt

> A line of research for OpenCola. The original notes, in Italian, are in
> [research/autoprompt.it.md](research/autoprompt.it.md). This page says what
> is built, how it maps to the notes, and what is not there yet.

**Thesis.** The reasoning a problem needs does not have to become a
proportional number of generated tokens. A model can steer a solution through
a succession of very short inferences, while deterministic engines do the
rest. We do not make the model faster; we look for an architecture in which
its slowness is no longer the main limit.

## The loop

```
 program + failure of its tests
        │
        ▼
 1. adapt   the model names a strategy and a form     "invariant span"
 2. expand  the harness turns the names into a hint, a format and a grammar
 3. act     the model writes one compact action       "8|hi = mid - 1 => hi = mid"
 4. apply   the engine edits the program and runs the tests
 5. observe solved: stop. Otherwise undo, show the failure, back to 1
```

- **Cognitive strategies** say how to look: `invariant`, `boundary`, `race`,
  `symbolic`, `dataflow`, `types`, `constraints`, `decompose`, `deduction`,
  `regression`, `backtrack`, `verify`.
- **Forms** (modelling strategies) say how to write the solution: `char` (one
  character), `span` (a piece of a line), `line` (a whole line), `prune`
  (delete a line).
- **Grammars** make every reply valid by construction: a strategy that exists,
  a line that exists.
- **The conversation only grows**, so the engine's KV cache stays valid and a
  turn pays only for its new lines. This matters more than the generated
  tokens: on a short reply, prefill is most of the cost.
- The engine rejects an edit it cannot apply, or one already tried, and tells
  the model why.

The code is the `autoprompt` package. It needs a model and a `Check` function,
so the agent can use it later; today only the lab does.

## From the notes to the code

| Notes | State |
|---|---|
| 2. Loop: observe, adapt, act, verify | built |
| 3. Cognitive strategies | built as instructions in the context; four also run an analysis (see below) |
| 4. Modelling strategies | `char`, `span`, `line`, `prune`; missing `ast`, `rename`, `template`, `ref`, `compose`, `select`, `param`, `macro`, `reorder`, `generate` |
| 5. Dynamic context, `+ - ~` deltas | partly: each turn names one strategy and one form, which replace the previous ones |
| 7. Action amplification | measured as tokens and seconds per solved problem |
| 9. Total cost of the path | model time, prefill, number of tests and their time are recorded |
| 11. Learning between problems | no; every run records its strategies and outcomes, which is the data it needs |
| 12. Injection techniques | words and grammars; no soft prompts |

## Strategies with an engine

The first run showed that a strategy which is only a word does not help. A
name can now run an analysis and put its findings in the context, so that it
changes what the model knows, not how it is told to think:

| Strategy | Finding |
|---|---|
| `race` | the shortest schedule found that breaks the program, step by step: thread, lines, shared state |
| `boundary`, `invariant`, `verify` | a counterexample: the call that fails, its value, the expected value |

The analyses belong to the problem (`Problem.Analyses`), not to the loop. The
ones above are for the Python problems of the lab. `dataflow`, `symbolic` and
an `ast` form are not built.

Choosing a strategy costs a call and a menu in the prompt: in the first run
`auto` made 80 calls where `direct` made 38, and read 13,510 uncached tokens
against 5,320. The `adaptive` mode acts directly first and asks for a strategy
only after a failure.

## Does it work?

That is an experiment, not an assumption: `opencola lab run autoprompt`. It
repairs the programs of the one-token experiment, this time with no edits
proposed, in four arms:

| Arm | Strategy | Action |
|---|---|---|
| `auto` | chosen by the model | compact |
| `random` | drawn at random | compact |
| `direct` | none | compact |
| `rewrite` | none | the whole program again |

More arms run on request (`--arms`):

| Arm | |
|---|---|
| `adaptive` | direct first, a strategy only after a failure |
| `engine` | `adaptive`, with the analyses |
| `informed` | direct, with all the findings from the start and no choice |
| `enumerate` | no model: one-character mutations in random order until the tests pass |

`informed` separates the value of the information from that of choosing it.
`enumerate` says what the model adds over blind search, when tests are cheap.

`auto` against `direct` is the value of naming a strategy, `auto` against
`random` the value of choosing it, and `direct` against `rewrite` the value of
compact actions alone. Without these controls, a success of the loop could be
credited to AutoPrompt when it belongs to the tests and the retries.

Results are in [LAB.md](LAB.md). An outside review of the first results, in
Italian, is in [research/review-2026-12-27.it.md](research/review-2026-12-27.it.md);
the adaptive mode, the analyses, the baseline and the `priming` experiment
come from it.

## Not built: cumulative actions

The loop undoes every edit that does not pass all the tests. The notes want
partial progress to be kept. That needs two things the lab does not have:
problems with more than one defect, since with a single one no wrong edit is
progress, and a measure of progress, such as the number of failing tests.

