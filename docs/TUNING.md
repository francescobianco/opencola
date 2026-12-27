# Tuning journal

Observations from watching OpenCola work through [OCP](OCP.md), with the
hypotheses they suggest and the experiments to settle them. Newest first.
Each entry records the setup, because numbers only mean something for a
given machine, model and engine configuration.

---

## 2026-12-10: audit of the night of 9 December (cycles 14-50)

From the quest's own repository (journal and commits): the Mac was not
reachable for the transcripts, so per-call figures (thinking cuts, `cd`
notes, check notes) wait until it is back.

The quest ran from 01:51 to 10:55: 37 cycles, 14.4 minutes each on
average. At 10:57 cycle 50 failed with "server is shutting down": the
engine stopped (the Mac went to sleep or was turned off) and nothing ran
after.

| cycles | binary | generated / cycle | prompt / cycle | cached | min / cycle |
|---|---|---|---|---|---|
| 7-11 | H10-H12 | 3948 | 63k | 92% | 13.6 |
| 12-13 | + thinking budget, no `cd` | 3102 | 73k | 88% | 14.8 |
| 14-50 | + check fix | 2410 | 69k | 86% | 14.4 |

- **Efficiency.** Generated tokens per cycle fell 39% (3948 to 2410): the
  thinking budget and the shorter final answer work. The cycle did not get
  shorter, because the prompt grew (63k to 69k tokens a cycle) and the
  cache hit fell a little; where the time goes now needs the transcripts.
- **Failures.** 5 of 37: four hit the step limit without a final answer
  (cycles 28, 29, 30, 47: the cycle's work is committed but not reported),
  one is the engine shutting down.
- **The real problem is going in circles.** Nine hours on one 163-line
  file: cycles 15-26 on the tokenizer, 31-49 on a generation that fails
  silently. The model also broke what worked: pick_at/4 deleted by an
  edit and restored (cycles 12 and 27), a syntax error put into
  weighted_next/3 (cycle 46, fixed in 49). The smoke test was never
  confirmed to pass end to end. Yet the judge said "progress" 32 times out
  of 37 (average 0.93): it judges the report, not the code.
- **Journal.** In 7 cycles "Done" begins with the text of earlier steps
  ("…Fixing:DONE: …"): the run's answer joins the content of every step
  without a separator, and DONE is only found at the start of a line.

What to do next:

1. **Progress from a check, not from the judge.** OpenCola runs the
   project's test (here `tests/smoke.pl`, declared in the mission) after
   each cycle and writes its outcome in the journal and the next brief.
   The judge sees it; a cycle that turns a passing test into a failing one
   is a regression, said as such (or reverted).
2. **Regressions in edits.** After an edit, OpenCola tells the model which
   definitions disappeared from the file (a predicate, a function), like
   the syntax check does.
3. **The step limit.** When a cycle stops without a final answer, ask for
   the report with one more call without tools (the work is there).
4. **Journal.** Take the report from the last step's answer, and find DONE
   anywhere in it.
5. **The Mac.** Keep it awake while a quest runs (`caffeinate -s` around
   the quest, or the energy settings).

## 2026-12-09: thinking budget and the `cd` habit (implemented)

- **Thinking budget.** The long final answers were mostly thinking (5244
  characters of reasoning in cycle 7's last call, 8021 in another call;
  most calls stay under 2000). A quest call now thinks at most 3000
  characters (`--think`, 0 for no limit): past it the call is stopped and
  made again with `enable_thinking: false`. The prompt is the same, so the
  engine has it cached. Logged as `reasoning_cut` in the transcript and
  `✂` in the quest log.
- **Shorter final answer.** DONE, RESULT and NEXT are one line each,
  nothing before them, and the notes hold no code or commands.
- **`cd` removed from the conversation.** The habit is in-context
  imitation: cycles 7 and 10 have no `cd`, while in cycles 8 and 9, once
  the model wrote one, every later call copied it. exec now drops a
  leading `cd <workspace> &&` from the call before it is kept, so there is
  nothing to copy, and says so once per run.

## 2026-12-09: audit of cycles 7 and 8 (phase 4, H10-H12, `--cache-ram 2048`)

Both cycles judged as progress (0.78, 0.95), 14m49s and 11m43s. 25 task
calls: prefill 522 s, **decode 1119 s**, 90% of prompt tokens cached.

- **H11, mixed.** The notes now come from the final answer and the separate
  notes call (102 s in cycle 5) is gone. But the final answer grew: 2016
  generated tokens and 306 s in cycle 7, 812 tokens and 124 s in cycle 8.
  Writing the notes inside the answer costs as much decode as the call it
  replaced, or more. Next: cap the final answer (a token limit on the last
  step), or ask for the notes as a short diff of the old ones.
- **H10, works from the third cycle.** Step 1 had 0 cached tokens in cycles
  7 and 8 (about 105 s of prefill each), then 1874 of 2723 in cycle 9
  (35 s). The prefix is now stable; why cycle 8 missed the cache (the
  oracle in between, or the restore from `--cache-ram`) is to be checked.
- **H12, partial.** Most commands of cycle 8 still start with `cd
  /Users/.../prolog-llm &&`, despite the rule in the system prompt. A
  model this small follows the habit over the rule: OpenCola could strip a
  leading `cd <workspace> &&` itself, or say it in the exec tool's
  description, which sits next to every call.
- **Phase 4.** Edits go through `edit_file` (4 calls, 134 tokens of result
  each) instead of rewriting files. `src/lm.pl` (124 lines, under the
  outline threshold) is still read whole once per cycle, about 50 s.
- **Diagnostics** (timeouts, loops, syntax checks, repeats) fired 4 times;
  no command hung.

## 2026-12-09: the night the quest waited 23 hours on one command

**What happened.** Cycle 6 started at 00:57. At 01:04 the model ran
`swipl -q -g "consult(...), vocabulary(V) ..."`; `vocabulary/1`, still
buggy, looped forever. `exec` had no deadline, so the quest waited on it
until the morning: 22 h 50 min, 1370 CPU minutes. No cycle ended, so the
stop, the engine restart with `--cache-ram` and every measurement of
phase 4 and H10-H12 never happened. The engine sat idle all night.

**Principle.** A small local model does not notice by itself that a
program loops, that a file it wrote does not parse, or that it is running
in circles. The environment has to notice, and put a clear diagnosis in
the context. Fixes:

- **Deadline.** `exec` stops a command after 120 s (`timeout_s` up to
  600). Commands run in their own process group and the whole group is
  killed; stdin is empty.
- **Loop diagnosis.** Before killing, OpenCola looks at the group's
  processes: one burning a core with no output is reported as almost
  certainly an infinite loop, with hints for the language (Prolog: base
  case never reached, left recursion, failure-driven `repeat`, unbounded
  generators; `call_with_depth_limit/3`, `call_with_time_limit/2`). A quiet
  group is reported as waiting for input, the network or a lock.
- **Syntax check on every write and edit**, with the language's own parser
  (swipl reading terms without running directives, python3 ast, gofmt -e,
  bash -n, node --check, JSON). Prolog singleton variables are reported
  too: in a weak model's Prolog they are usually the bug.
- **Circles.** The same call with the same result, or the same failure for
  the third time, gets a note telling the model to change something first.

## 2026-12-08: first audit of the Mac quest (cycles 3 to 5)

**Setup.** Mac, Intel i7-6700HQ, CPU-only llama.cpp, qwen4-35b-a3b
IQ2_XXS, `--parallel 1`, no `--cache-ram`. Quest `prolog-llm`, 12 steps per
cycle. Three transcripts: cycle 3 (twice, interrupted once), cycle 4, cycle
5. Measured: prefill 20 to 26 tok/s, decode 5.5 to 6.5 tok/s.

| | All (43 calls) | Cycle 5 only |
|---|---|---|
| model time | 2038 s | 671 s |
| prefill | 845 s (41%) | 305 s |
| **decode** | **1159 s (57%)** | 368 s |
| prompt tokens cached | 90% | 88% |
| tool time | 5 s | 1 s |
| queue wait | 0 s | 0 s |

### Findings

1. **H9 confirmed: the environment card stops the probing.** Cycles 3 and 4
   spent 5 steps on `which swipl gprolog brew`, `command -v brew`, `ls
   /opt/homebrew/bin` and so on (about 20 s each). Cycle 5, the first with
   the card: no `which`, one `swipl --version` piggybacked on an `ls`.
2. **The last-step note saves cycles.** Cycles 3 and 4 used all 12 steps and
   ended without an answer: about 25 minutes of model time with no report.
   Cycle 5 got the note, answered at step 12 without tools, and was judged
   progress (0.95).
3. **On this machine decode costs more than prefill.** Every step generates
   100 to 200 tokens even for a short tool call: 15 to 20 s per step before
   any prefill. Two avoidable patterns: every `exec` starts with `cd
   /Users/francesco/Develop/_/prolog-llm && ` (about 15 tokens, although
   commands already run in the workspace), and test programs are retyped
   inline with `printf ':- consult(...)'` instead of living in a test file.
4. **A cycle starts with 90 s of prefill, and nothing is cached across
   cycles.** Step 1 processes about 1900 tokens with 8 cached. The brief is
   about 1200 tokens: the whole QUEST.md, 1500 characters of notes, 3 recent
   cycles. The system prompt changes every cycle because its file list
   changes. Between cycles the oracle and the notes evict the only slot, and
   without `--cache-ram` the prefix is not restored.
5. **Bookkeeping costs a fifth of a cycle.** The notes rewrite takes 102 s
   (1061 prompt tokens, 460 generated); the progress oracle 20 s. A 10-minute
   cycle spends 2 minutes on its own memory.
6. **`src/lm.pl` is read at the start of every cycle** (1300 to 1500 tokens,
   55 to 70 s), and twice within one session. Phase 4 turns the second read
   into one line. The first read remains: the file is under the 6000-byte
   outline threshold.

### Hypotheses

- **H10: a stable quest prefix.** Put mission and rules in the system prompt
  and the file list at the end of the brief (or leave it out for quests).
  Together with `--cache-ram` on the engine, step 1 should drop from about
  1900 new tokens to the brief's variable part.
- **H11: cheaper memory.** Ask for the notes in the final answer of the cycle,
  where the context already holds everything, instead of a separate call
  that re-reads 1000 tokens. Or cap the rewrite at about 250 tokens.
- **H12: fewer generated tokens per step.** Tell the model that commands run
  in the workspace, so it stops writing `cd <workspace> &&`. Encourage test
  files over inline test programs.

**Implemented** (to be measured from the next Mac cycles):

- H10: a quest's system prompt is base + environment card + the quest's
  stable context (mission, how cycles work, repository, rules, report
  format). The file list moved to the end of the brief. The brief now holds
  only what changes: cycle number, direction, operator messages, notes,
  recent cycles, files.
- H11: the final answer ends with a `NOTES:` section; when present, it
  becomes the notes and the separate notes call is skipped (kept as a
  fallback).
- H12: the base system prompt says commands already run in the working
  directory, to keep tests in files, and to change files with `edit_file`.
  Quest commands run in the quest's workspace.
- Engine: `--cache-ram 2048` on the Mac. It was already on with the default
  of 8192 MiB, too large next to a 10 GB mmap'd model in 16 GB of RAM.

---

## 2026-12-08: phase 4, targeted reads (H7 confirmed)

**Change.** New tool set (`tools.Default()`): `read_file` with outline,
ranges and symbols; file-state tracking; `search`; `edit_file`; clipped
`exec` output. Cost of answering "what does parseArgs do" from
`cmd/cli.go`, measured in bytes of tool output:

| Way | Tokens (est.) | Prefill at 106 tok/s | at 14 tok/s (Mac) |
|---|---|---|---|
| whole file | 8100 | 76 s | 9.6 min |
| outline, then `symbol: parseArgs` | 530 + 335 | 8 s | 62 s |

**H7, confirmed** (`tests/tools/ocp_h7.py OLD NEW`, local server,
qwen4-35b-a3b-yoga, `-np 1`, ctx 65536): the same question ("what does
parseArgs in cmd/cli.go do?") to the binary before and after phase 4.

| binary | calls | reads | new prompt tokens | generated | wall |
|---|---|---|---|---|---|
| before | 2 | whole file, 28.6 KB | 10342 | 102 | 90.6 s |
| **after** | 3 | outline 1.9 KB + `parseArgs` 1.2 KB | **3043** | 151 | **35.9 s** |

-70% new tokens, -60% wall time, at the cost of one more step. The gain is
smaller than the 10x of the prefill alone: the per-call overhead (decode,
system prompt) stays. Both answers are correct. Major page faults of
llama-server stayed at 66, so no paging of the mapped model during the
run (yoga-ai's check: compare `majflt`, field 12 of
`/proc/<pid>/stat`, before and after).

Note from yoga-ai on earlier prefill measurements: under the "balanced"
power profile the GPU drops from 2250 to about 1700 MHz after 15 s of load,
so a long prefill runs mostly throttled, and one repeated right away is
10-15% slower. With little free RAM the mapped model can also page. Both
lower absolute numbers. The new kernel does work after a `--cache-ram`
restore (n_past > 0): yoga-ai's A/B shows 86.1 s → 70.0 s on 8684 new
tokens.

---

## 2026-12-08: whole-file read with yoga-ai's prefill kernel (patch 0006)

**Setup.** Same as the H2 run (`tests/tools/ocp_h2.py`, `-np 1`,
`--cache-ram 2048`), engine rebuilt with the new flash-attention prefill
kernel. `cmd/cli.go` has grown a little since.

| Run | New tokens | Context reached | Prefill | Model call |
|---|---|---|---|---|
| 2026-12-07, old kernel | 8527 | 9.4K | 106 tok/s | 81 s |
| new kernel, A | 9012 | 10.3K | 112 tok/s | 82 s |
| new kernel, B | 9012 | 10.3K | 108 tok/s | 84 s |
| first call (empty cache), 1234 tokens | 1234 | 1.2K | 141 tok/s | 20 s |

**Reading.** On this path the gain is 2–6%, not the expected 107 → 150
tok/s at 8K. Possible reasons, to check with yoga-ai: the kernel may not
engage when the batch starts from a cached prefix (1260 tokens restored
from `--cache-ram`), or the end-to-end figure includes work the kernel
benchmark does not.

The conclusion of H2/H7 is unchanged: a whole-file read costs more than
a minute here, and targeted reads remain the larger win. The first call of
a session is now 1234 tokens because the system prompt carries the
environment card: 20 s once per session, cached afterwards.

---

## 2026-12-08: the quest spends steps probing the machine

**Observed** on the reference Mac quest (prefill about 14 tok/s, 12 steps
per cycle). Cycle 1 and cycle 3 each spent several steps on questions about
the machine, not the problem:

- `which swipl gprolog brew`, `command -v brew`, `ls /opt/homebrew/bin`;
- then `curl` against swipl-prolog.org to download and build SWI-Prolog.

Each step costs a model call: its prefill, about 40 s here, plus the
generation. The answers never change within a session, and OpenCola can
compute them in milliseconds without the model.

**Change.** The environment card (`cmd/envcard.go`, `opencola env`) lists the
OS, interpreters and tools with versions, tools installed off PATH (with the
full path) and tools that are absent. It tells the model to trust the card
rather than probe. It is part of the system prompt, before the project
files, so it stays in the cached prefix. Quests rebuild it every cycle, so
installing something shows up in the next cycle.

**H9: the environment card removes probing steps.** Measure with
`opencola audit`, which now counts and prices probes (`which`, `command -v`,
`--version`, looking for binaries). Expect zero probes for tools on the
card, and fewer steps per cycle.

---

## 2026-12-07: H2 confirmed with OpenCola's own flow

**Setup.** Reference engine, `-np 1`, `--cache-ram 2048`. Script
`tests/tools/ocp_h2.py`, 2 rounds, conditions alternated, thinking off,
temperature 0. Turn 1 reads `cmd/cli.go` with `read_file` (about 8.5K
tokens); condition B sends a 79-token oracle before turn 2.

| Condition | Round | Turn 2 prompt | Cached | Re-processed | Model call (s) | First token (s) |
|---|---|---|---|---|---|---|
| A: no oracle | 1 | 9449 | 9419 | 30 | 4.11 | – |
| B: oracle between | 1 | 9449 | 9445 | **4** | 3.12 | – |
| A: no oracle | 2 | 9449 | 9419 | 30 | 4.16 | – |
| B: oracle between | 2 | 9449 | 9445 | **4** | 2.99 | 0.83 |

The oracle itself reused 75 of its 79 prompt tokens in round 2: its prompt was
still in the host-RAM cache from round 1.

### Conclusions

- **H2 is refuted: with one slot, an oracle between task turns costs the task
  nothing.** llama.cpp's host-RAM prompt cache restores the conversation. Turn
  2 re-processed 4 tokens instead of 9449. The small difference between A
  (30) and B (4) is about how the last assistant turn is cached, and is
  negligible at this scale.
- **Short lanes can run between task steps on a single slot.** Together with
  H1, this is the scheduling rule for now: one slot, the main lane generates
  alone, and oracles go in the gaps.

### The finding that matters most

**Reading a whole file is the expensive part.** In turn 1, the call after
`read_file` had to prefill 8527 new tokens. At 106 tok/s that took **81 s**,
while the 11 generated tokens took half a second. On this machine, a tool
result of a few thousand tokens costs more than a minute.

This moves phase 4 (filesystem-native tools) up in priority:

- **H7: targeted reads cut turn time by an order of magnitude.** Compare
  `read_file` of a whole file with a symbol or line-range read (for example
  `parseArgs` only, about 40 lines) on the same question. Expect about 1K
  tokens instead of 8.5K, so about 10 s of prefill instead of 81 s.
- **H8: tool outputs need a token budget.** Cap and summarize tool results,
  for example the first N lines with a pointer to the rest, and measure answer
  quality against the saved prefill.

---

## 2026-12-07: H2, first evidence (measured by the yoga-ai session)

**Setup.** Same engine, `-np 1`, `--cache-ram 2048`, `/v1/chat/completions`
at temperature 0. Measured by the yoga-ai session on the same machine,
outside OpenCola.

| Step | Prefill tokens |
|---|---|
| Conversation with a long system prompt | 6420 |
| A short, unrelated request in between | 37 |
| Turn 2 of the conversation | **26** |

**Conclusion (provisional).** With one slot, a short request in between does
**not** cost the agent its cache: llama.cpp's host-RAM prompt cache
(`--cache-ram`) restores the conversation, and only the new tokens are
processed. yogaco's logs show the same after side requests. This supports
running oracles between task steps on a single slot.

**Still to do.** Confirm with OpenCola's own flow (`tests/tools/ocp_h2.py`:
a 10K-token tool-heavy turn, an oracle, then turn 2) once the server is free.
Check whether the restore holds when the task's context is larger than the
`--cache-ram` budget.

---

## 2026-12-07: H1, one slot vs four slots

**Setup.** As below. Compared `-np 1` with `-np 4 -kvu` (unified KV cache: each
slot can use the full 64K window). Measured with `tests/tools/ocp_bench.py`,
2 rounds each. Scenarios: four short lanes sent together; one 128-token
generation; four 128-token generations sent together (`infer`, thinking off).

| Scenario | `-np 1` | `-np 4 -kvu` | Change |
|---|---|---|---|
| 4 short lanes together, wall | 6.25 / 5.08 s | 8.05 (cold) / 4.13 s | about −20% warm |
| 1 generation, wall | 7.57 / 7.44 s | 8.88 / 8.94 s | **+18% slower** |
| 4 generations together, wall | 30.1 / 29.8 s | 20.2 / 21.9 s | **−30%** |
| 4 generations, total decode | 17.0 / 17.2 tok/s | 25.4 / 23.4 tok/s | **+40%** |
| 4 generations, decode per stream | 19.4–22.0 tok/s | 6.9–9.5 tok/s | ÷2.5 |
| Free RAM during the run | about 2 GB | 0–1 GB | tighter |

All answers were identical in both configurations.

### Conclusions

- **H1 is confirmed for total throughput, not for latency.** Four parallel
  streams give 40% more tokens per second in total. But each stream runs at
  less than half speed, and a lone request is about 18% slower. This matches
  the note in yoga-ai's `model.sh` ("NP>1: decode collapses"), which was about
  a single agent's speed.
- **Short lanes gain little.** They are bound by prefill, which is
  compute-bound and does not batch for free.
- **Implication for the scheduler:** parallel slots don't make the main lane
  faster. The main task should keep the engine to itself while it generates.
  Oracles and predictions belong in the gaps: during tool runs, while the user
  reads, or batched together when several are pending. The interleaving
  described in [ORACLE.md](ORACLE.md#overlapping-inference-and-tool-time)
  matters more than raw parallelism on this machine.
- **Recommended engine config for now: `-np 1`.** Revisit once the
  scheduler can keep several lanes busy, or with a separate small decision
  model (H5).

### Next experiments

- **H2** (oracle calls evict the task's KV cache with one slot) is now the
  most important open question, because the conclusion above puts oracles
  between task steps on the same slot.
- **H6: `-np 2` as a middle ground.** One slot for the main lane and one for
  short lanes. Measure main-lane decode while an oracle runs alongside.

---

## 2026-12-07: first OCP session on qwen4-35b-a3b-yoga

**Setup.** llama.cpp `llama-server` on the same machine, model
`qwen4-35b-a3b-yoga` (35B MoE, 3B active, Q8_0), `-c 65536 -np 1`, flash
attention, MTP speculative decoding (`--spec-type draft-mtp
--spec-draft-n-max 1`), `--cache-ram 2048`.

### Measurements

| Lane | Prompt tokens | Cached | Generated | Prefill tok/s | Decode tok/s | Model call (s) |
|---|---|---|---|---|---|---|
| infer | 39 | 0 | 47 | 19 | 18.6 | 5.1 |
| predict | 91 | 0 | 5 | 50 | 13.8 | 7.6* |
| oracle | 76 | 0 | 1 | 47 | – | 9.6* |
| decide | 134 | 39 | 1 | 54 | – | 11.4* |
| task, step 1 | 428 | 0 | 26 | 118 | 20.8 | 5.1 |
| task, step 2 | 537 | 454 | 12 | 44 | 19.4 | 2.4 |

\* Includes waiting in the engine's queue: the four short jobs were sent
together.

The answers were right: the oracle said yes (0.996), decide picked
`read_test_output` (0.9997), predict named `provider/openai.go` (0.998).

### Observations

1. **One slot serializes the lanes.** With `-np 1` the engine runs one request
   at a time. The oracle needed about 1.6 s of compute but waited 9.6 s.
   Parallel lanes need parallel slots.
2. **Prefill, not decode, is the cost of short lanes.** An oracle answer is a
   single token (essentially free), but its 76-token prompt took about 1.6 s.
   This confirms the premise of [ORACLE.md](ORACLE.md): the oracle budget is
   prompt tokens.
3. **Small prompts prefill slowly.** Prefill speed rises with prompt size:
   19 tok/s at 39 tokens, about 50 at 76–134, 118 at 428. A per-request
   fixed cost seems to dominate small prompts.
4. **The task lane reuses its cache well.** In step 2, 454 of 537 prompt
   tokens came from the KV cache, thanks to the stable system prompt, the
   fixed tool order and the append-only conversation.
5. **Decode is about 19–21 tok/s** on a single stream.

### Hypotheses and next experiments

- **H1: more slots raise total throughput.** Restart the engine with
  `-np 4`, possibly with a unified KV cache (`--kv-unified`) so slots don't
  split the 64K context into 16K pieces. Measure the same four jobs sent
  together: total wall time and per-job queue time.
- **H2: oracle calls evict the task's KV cache with one slot.** Send an
  oracle between two task steps and compare `cached_tokens` of the next task
  call with and without it. `--cache-ram` may soften this by keeping prompts
  in host memory.
- **H3: a per-request fixed cost exists.** Time `infer` with prompts of 10,
  50, 100, 200 and 400 tokens and fit time = a + b·tokens. If `a` is large,
  batching several oracle questions into one prompt may beat separate calls.
- **H4: a shared oracle prefix gets cached.** Put stable material (system
  prompt, then the shared context) before the question and options, and send
  several oracles over the same context. Check `cached_tokens`.
- **H5: a small decision model helps on this machine.** Load a 0.5–1.5B model
  as a second engine, set `decision.url`, and compare speed and agreement
  with the main model on the same oracle set.
