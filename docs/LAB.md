# The lab

`opencola lab` runs experiments on the model behind OpenCola. The rest of the
project makes a slow local model useful; the lab asks what such a model can do
at all, and at what cost. Every experiment states a hypothesis, records every
model call, and computes its report from the recorded data.

```bash
opencola lab list                          # the experiments
opencola lab show one-token                # hypothesis, method, limits
opencola lab run one-token                 # run, record, report
opencola lab run one-token --think 400     # also with written reasoning
opencola lab report one-token              # the last run again
```

Runs are saved in `.opencola/lab/<experiment>/<time>.jsonl`: a header (model,
flags, version), then one line per trial. They are small and not ignored by
git, so results can be committed next to the code that produced them.

The lab measures the local engine and joins its shared queue. It refuses a
remote endpoint unless `--remote` is given: timings would include the network
and other people's load. Close other clients of the engine while it runs.

## one-token: cognitive difficulty against the cost of inference

Fixing a typo and fixing a race condition can both take one character. Does
the hard one cost the model more?

In a transformer, a forward pass over a prompt of a given length takes the
same operations whatever the prompt means. So the expected answer is no, and
difficulty should show up as wrong answers instead. That makes the useful
question: **how hard can a problem be and still be solved by one decision?**
Where that works, a coding agent can stay effective on a very slow model: the
model picks an elementary action, and a deterministic engine carries it out.

| | |
|---|---|
| Problems | 24 Python programs, each with one wrong character: 6 each for syntax, local logic, algorithm, concurrency |
| Decision | 4 proposed one-character edits, at least two on the line of the bug; the model answers with one letter |
| Truth | the unit tests, run on every edit before the trials; for concurrency they explore thread schedules exhaustively up to a depth |
| Held equal | prompt length in tokens (padded), one generated token, thinking off, prompt cache off |
| Bias | the right letter rotates over A-D, the order of trials is random |
| Second arm | `--think N`: the same problems with up to N tokens of written reasoning |

**What one token costs.** It is tempting to count one decode step (0.2 s at
5 tok/s). In fact the first token comes out of the prompt's own forward pass:
llama.cpp reports 0 ms of decode for it. The whole cost of a one-token
decision is **prefill**, so what makes decisions cheap is a short prompt, or
one already in the KV cache.

**Limits.** The model chooses a repair; it does not find one unaided. Levels
are graded by hand. Classic algorithms may be remembered rather than
understood. With 6 problems per level the intervals are wide: read a run as
an indication, not as proof.

### 2026-12-27: Qwen4-35B-A3B (yoga), 96 trials

Prompts of 456 tokens, 4 rotations. Data:
`.opencola/lab/one-token/2026-12-27T01-46-39.jsonl`.

| level | accuracy | 95% interval | solved at every rotation | time | cost against level 1 |
|---|---|---|---|---|---|
| 1 syntax | 100% | 61-100% | 6/6 | 4.30 s | |
| 2 local logic | 96% | 56-100% | 5/6 | 4.27 s | x0.993 (0.974-1.011) |
| 3 algorithm | 88% | 48-98% | 5/6 | 4.38 s | x1.019 (0.998-1.041) |
| 4 concurrency | 71% | 33-92% | 3/6 | 4.34 s | x1.009 (0.993-1.021) |

- **H1 holds.** Every level costs the same as a typo, within 5%.
- **H2 is consistent with the data, not proven.** Accuracy falls level by
  level, but with 6 problems each the intervals overlap.
- **Failures are concentrated in a few problems.** Of the 11 wrong answers, 9
  come from three problems (`algo-knapsack`, `conc-mutex`, `conc-seqlock`),
  each right once in 4, which is chance. On the last two the model answered A
  every time. Moving the right letter exposes this; asking once would not.

## Adding an experiment

Implement `lab.Experiment` (name, summary, about, flags, run, report) in a new
file of `lab/` and add it to `lab.All`. Pass every model call to `env.Record`,
and compute the report only from the recorded trials.
