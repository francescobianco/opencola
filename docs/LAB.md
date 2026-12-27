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

### 2026-12-27: one token against written reasoning, 48 trials

The same 24 problems, asked once each, with up to 600 tokens of reasoning
allowed. Data: `.opencola/lab/one-token/2026-12-27T01-54-24.jsonl`.

| | right | syntax | local logic | algorithm | concurrency |
|---|---|---|---|---|---|
| one token | 20/24 | 6/6 | 6/6 | 5/6 | 3/6 |
| reasoning allowed | 24/24 | 6/6 | 6/6 | 6/6 | 6/6 |

- Allowing text repairs all four failures, for about twice the time of a
  one-token decision, not the hundredfold a long generation would cost.
- In 14 of 24 replies the model wrote only `ANSWER: X`, 5 tokens or so, and
  no reasoning. Two of the four repaired failures (`conc-mutex`,
  `conc-seqlock`) are of this kind. Either the freedom to begin the answer in
  its own way helps, or it is luck: each problem was asked in one position
  only. To settle it: `--think 600 --rotations 4`.
- The timings of this run are noisier than those of the first (another client
  may have used the engine), so read its accuracy, not its cost.

## autoprompt: self-chosen strategies in a loop

Can a model repair a program through tiny actions, and does naming a strategy
before each one help? The technique, the arms and what they separate are in
[AUTOPROMPT.md](AUTOPROMPT.md).

### 2026-12-27: Qwen4-35B-A3B (yoga), 24 problems, 4 arms

Up to 4 turns per problem. Data:
`.opencola/lab/autoprompt/2026-12-27T02-03-11.jsonl`.

| arm | solved | at the first turn | tokens per solved | model seconds per solved |
|---|---|---|---|---|
| `auto` | 22/24 | 13 | 33 | 11.2 |
| `random` | 21/24 | 13 | 57 | 8.9 |
| `direct` | 23/24 | 15 | 28 | 6.0 |
| `rewrite` | 22/24 | 22 | 99 | 8.3 |

- **No benefit from strategies here.** `auto` solves no problem that `direct`
  misses, and takes 1.9 times its model time: one more call per turn, and the
  menu in the prompt. Choosing does not beat chance either (2 against 1).
- **Compact actions are the useful part.** `direct` solves what `rewrite`
  solves, and one more, with 28% of the tokens and 72% of the time.
- **`rewrite` is right at the first turn or never** (22 of 22), while compact
  actions need the feedback of the tests more often.
- **Part of the failures were format, not reasoning.** `auto` lost `conc-aba`
  with the right repair, written between backticks and rejected four times;
  `random` lost `syntax-colon` and `syntax-dict` by writing `|` for `=>`.
  Backticks are now excluded by the grammar; this run predates that.
- **The problems are too easy to tell the arms apart**: 21 to 23 of 24
  everywhere, and no difference is statistically significant. Only
  `conc-seqlock` resists all arms.

This run tests strategies as words in the context. It says nothing yet about
strategies that run an analysis. Next: harder and longer programs, and names
with an engine behind them (`race` showing the schedule that fails).

## real-files: compact actions on real source files

On small programs compact edits repaired as much as rewriting, for a quarter
of the tokens. A rewrite grows with the file and an edit does not, so the gap
should widen on real files, if the model still finds the defect there.

- **Files:** the Go files of the current project, 200 to 500 lines.
- **Defects:** mutation testing. One operator or number is changed at random,
  and kept only if the program compiles and the project's own tests fail on it
  twice. Nobody picks the defects.
- **The model sees** the file, the output of the tests and the source of the
  failing test, the same in both arms.
- **Arms:** `direct` (one compact edit per turn) and `rewrite` (the whole file).
  Both start with the engine's cache off, and reuse it from the second call.
- **Safety:** damaged programs and the model's code run in a bubblewrap sandbox,
  without network or home directory, on a temporary copy of the project.

A full run takes hours: rewriting a file of 330 lines took 5 minutes for one
turn. Use `--files 2`, `--only <path>` or `--turns 1` for a quick look.

### 2026-12-27: stopped after 2 of 14 defects

Data: `.opencola/lab/real-files/2026-12-27T02-37-46.jsonl`. Too few to conclude
anything; they show the size of the costs.

| file | lines | `direct` | `rewrite` |
|---|---|---|---|
| `quest/control.go` | 234 | solved, 16 tokens, 28 s | solved, 2046 tokens, 144 s |
| `ocp/hub.go` | 330 | not solved in 3 turns, 384 tokens, 69 s | solved, 4483 tokens, 299 s |

The failure on `ocp/hub.go` is the harness's, not the model's: its first edit
was the right one, `err != nil` to `err == nil`, followed by noise that the
engine pasted into the file. The engine now drops it; the run predates that.

### 2026-12-27: the edit format, on the same two files

Models wrote `LINE|OLD|NEW` whatever they were told, so that is now the
format. A piece cannot contain a single bar, and one closing bar is allowed.
`direct` alone, compared with the `rewrite` of the interrupted run:

| file | `direct` | `rewrite` |
|---|---|---|
| `ocp/hub.go` | turn 1, 34 tokens, 38 s | 4483 tokens, 299 s |
| `quest/control.go` | turn 2, 31 tokens, 33 s | 2046 tokens, 144 s |

Both restore the original line. The first turn on `control.go` was lost to a
closing `||`, handled since. The format was adjusted on these very files, so
this shows that it works, not how often: that needs other defects.

### 2026-12-27: `race` on `conc-seqlock`

One problem, one run per arm, 4 turns: `direct`, `adaptive`, `engine` and
`informed` all fail. All 16 edits were applicable, so the format is not the
cause. All 16 are in the reader; the defect is in the writer (`s.seq += 2`).
Even with the failing schedule in front of it from the start (`informed`), the
model never looked there. Data:
`.opencola/lab/autoprompt/2026-12-27T02-52-09.jsonl`.

`priming` and the `enumerate` baseline have not been run on Qwen4 yet.

## priming: preparatory tokens before a decision

In the reasoning run, `conc-mutex` and `conc-seqlock` were wrong as a bare
letter and right as `ANSWER: D`, five tokens with no reasoning in them. Four
things differed at once: the prefix, the wording of the prompt, the grammar,
and luck (one position only). `priming` separates them.

The harness writes the start of the model's reply and reads the probabilities
of the next token. Nine prefixes (none, four with a meaning, random words,
meaningless symbols) and two prompt wordings are asked at all four positions.
One suspect is the grammar itself: it allowed only a bare `A`, while after a
colon the natural token is ` A`, with a space, which is a different token. So
each distribution is read three ways: bare letters, letters with or without a
space, and all tokens.

## diffusion: a rough application that converges

Is it cheaper to write an application from start to end, or to materialize a
rough version of all of it and correct it piece by piece? The technique is in
[DIFFUSION.md](DIFFUSION.md). Three small Python applications, 6 acceptance
tests each; E is the share of tests that fail.

### 2026-12-27: Qwen4-35B-A3B (yoga), 3 applications

Both arms complete all three. Data: `.opencola/lab/diffusion/`.

| application | `diffusion` | `whole` |
|---|---|---|
| tournament | 386 tokens, 32 s | 1276 tokens, 72 s (2 versions) |
| library | 448 tokens, 38 s | 3567 tokens, 205 s (5 versions) |
| expenses | 414 tokens, 34 s | 729 tokens, 41 s (1 version) |
| total | 1248 tokens, 104 s | 5572 tokens, 318 s |

- **The rough version is nearly free**: 33 to 45 tokens of specification.
- **The gain is in the corrections.** Where `whole` is right at once
  (expenses) it is almost as fast. Where it is not, it pays for the whole
  module again, and two rewrites of library were no better than the first.
  A correction in `diffusion` is one function.
- **What favours `diffusion` here:** the engine has a template for exactly the
  storage these tasks need, so the model writes about half of the code. On an
  application the template does not fit, the start would be worse.
- Three tasks and one run each: an indication, not a proof.

## Adding an experiment

Implement `lab.Experiment` (name, summary, about, flags, run, report) in a new
file of `lab/` and add it to `lab.All`. Pass every model call to `env.Record`,
and compute the report only from the recorded trials.
