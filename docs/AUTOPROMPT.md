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
| 3. Cognitive strategies | built as instructions in the context; no analysis (dataflow graph, symbolic engine) runs behind a name yet |
| 4. Modelling strategies | `char`, `span`, `line`, `prune`; missing `ast`, `rename`, `template`, `ref`, `compose`, `select`, `param`, `macro`, `reorder`, `generate` |
| 5. Dynamic context, `+ - ~` deltas | partly: each turn names one strategy and one form, which replace the previous ones |
| 7. Action amplification | measured as tokens and seconds per solved problem |
| 9. Total cost of the path | model time with prefill is recorded; test time is not |
| 11. Learning between problems | no; every run records its strategies and outcomes, which is the data it needs |
| 12. Injection techniques | words and grammars; no soft prompts |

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

`auto` against `direct` is the value of naming a strategy, `auto` against
`random` the value of choosing it, and `direct` against `rewrite` the value of
compact actions alone. Without these controls, a success of the loop could be
credited to AutoPrompt when it belongs to the tests and the retries.

Results are in [LAB.md](LAB.md).
