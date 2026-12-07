# Oracle mode and parallel inference

> Design document. The lane primitives (`infer`, `oracle`, `decide`,
> `predict`) and the decision model are implemented and can be driven through
> [OCP](OCP.md). The scheduler, automatic oracles inside the agent loop and
> context packs are not built yet. See the [roadmap](ROADMAP.md).

## The problem: slow models, small machines

OpenCola must stay useful with a model that generates **5 tokens per second**
on modest hardware, with a context window that may be only 4K–8K tokens.

At that speed, the usual agent pattern breaks down. The model "thinks out
loud" for 300 tokens before every tool call, and that takes a minute. One
growing conversation fills a small context in a few turns. Meanwhile the
machine sits idle while tools run, and the model sits idle while the user
reads.

The scarce resource is generated tokens and processed prompt tokens. OpenCola
must spend each one where it has the most value. It must also keep the
inference engine busy at all times with useful work.

## Oracle mode

An **oracle** is a short, sharply-posed question whose answer is a handful of
tokens, often a single one. It is asked to steer the work, not to do it.

> Asked the right way, a 10-token answer can be worth more than a 500-token
> essay.

Examples:

| Oracle question | Answer shape |
|---|---|
| Which of these 12 files most likely contains the bug? | one number |
| Is this test failure caused by the change we just made? | yes / no |
| Next action: read, edit, run tests or ask the user? | one word from a list |
| Does this diff do what the task asked? | yes / no / partly |
| Which function in this file should we look at? | a name from a list |
| Is the main model's plan going off track? | yes / no |

What makes an oracle cheap and reliable:

1. **Constrained output.** The answer is forced into a fixed set of choices
   using grammar-constrained decoding (GBNF / JSON schema). The model can't
   ramble, and the answer is always parseable.
2. **Few generated tokens.** Answers are capped with `max_tokens` (1–10). At
   5 tok/s, a one-token answer costs 0.2 seconds of generation.
3. **Confidence for free.** The token probabilities (logprobs) over the
   allowed choices tell the harness how sure the model is. A confident answer
   is acted on, and an uncertain one escalates to the main prompt or the user.
4. **Small prompts.** On a slow machine, **processing the prompt usually costs
   more than generating the answer**. An oracle prompt must be tiny, or must
   start from a context that is already in the KV cache. The real budget of
   an oracle is its prompt tokens.

Oracles are not a separate feature bolted on. They are how the harness makes
most of its small decisions, instead of asking the main prompt to reason
through them in long free text.

## Parallel lanes

OpenCola is internally **multi-process**. It runs several inference requests
at once, each in its own **lane**:

```
                 ┌──────────────────────────────────────────┐
                 │               scheduler                  │
                 │  priorities · preemption · context packs │
                 └───┬──────────┬───────────┬───────────┬───┘
                     │          │           │           │
              main lane   oracle lanes  decision lane  tool workers
              (the work)  (short Qs)    (small model)  (fs, build, tests)
                     │          │           │           │
                     └──────────┴─────┬─────┘           │
                                      │                 │
                         inference engine(s)       filesystem / shell
                       (parallel slots, shared
                         KV cache, batching)
```

- **Main lane:** the primary working prompt. It writes code, edits and
  explains.
- **Oracle lanes:** short, constrained questions that run alongside the main
  lane to steer it.
- **Decision lane:** a small, fast decision model (see below).
- **Tool workers:** filesystem, search, build and test jobs.

### Why parallel inference is nearly free on a slow machine

When a model generates tokens, local inference (especially on CPU, and often
on consumer GPUs) is limited by **memory bandwidth**, not compute. Producing
one token means streaming the model weights through memory once. Producing one
token for each of 4 sequences in the same batch streams the weights **once**
too.

So running a few sequences in parallel costs only a little more time per step
than running one, and total useful tokens per second grows almost linearly at
first. Engines like llama.cpp expose this with parallel slots and continuous
batching (`--parallel N`). A harness that sends one request at a time leaves
that capacity unused.

The limits are context memory, because each slot needs its own KV cache, and
prompt processing, which is compute-bound and doesn't parallelize for free.
The scheduler has to respect both.

### Overlapping inference and tool time

The engine and the tools should never wait on each other when they don't
have to:

- **Stream tool calls.** Start a tool as soon as its call is complete in the
  stream, before the model finishes the rest of its answer.
- **Prefetch.** While the main lane generates, oracles guess which files and
  symbols it will need next, and tool workers read and index them ahead of
  time.
- **Use idle inference time.** While a build or test suite runs, the engine
  is free. Use it for oracle questions, or to pre-process the next context
  into the KV cache.
- **Respect the hardware.** Light tools (reads, ripgrep) overlap freely with
  inference. Heavy tools (compilers, test suites) compete with the model for
  CPU and RAM, so the scheduler places them deliberately, as described in
  [hardware awareness](MISSION.md#5-hardware-awareness).

## Interchangeable contexts

A small context window can't hold a long conversation. So OpenCola does not
grow one conversation. It builds each prompt from **context packs**:

- **Task brief:** what the user asked, plus constraints.
- **Plan:** current step and done / pending steps.
- **Workspace excerpts:** the exact lines that matter right now.
- **Recent history:** the last few actions and their results, summarized.
- **Project summary:** a stable description of the repository.

Each lane gets only the packs it needs. The main lane gets the brief, the plan
and the excerpts it is editing. An oracle may get only one excerpt and one
question.

On a same-machine engine, packs become **swappable KV states**. The harness
saves a processed pack as a cache slot and restores it on demand, instead of
re-processing it. Switching context is then close to a memory copy, not a
recomputation. This is how a 4K window can serve a task that touches far more
than 4K tokens of code.

## The decision model

Next to the main model, OpenCola can run a **small decision model** (for
example 0.5B–1.5B parameters). It is driven entirely by the harness with
constrained prompts, and makes the fast, frequent decisions:

- route a request: oracle, main lane or user;
- pick the next tool, or which context packs to load;
- judge whether an output is acceptable or needs a retry;
- decide when a task is done.

The decision model never talks to the user. It doesn't write code, and its
outputs are always choices from a list, so its mistakes are bounded and easy
to check. On machines that can't afford two models, the main model handles
oracle and decision lanes with the same constrained prompts.

The same small model can also act as the **draft model for speculative
decoding** of the main model, so it pays for its memory twice.

## What the user sees

- The main lane's work, streamed as it happens.
- A compact line of oracle and decision activity, for example
  `◆ file? → parser.go (0.92)  ◆ tests? → yes`, expandable with `/verbose`.
- Tokens per second, context usage and lane occupancy in the status bar.

## Open questions

- How to share a cached prefix across parallel slots without copying it,
  given what each engine supports.
- When to trust an oracle's confidence and when to escalate.
- How to tune the number of parallel slots to the machine automatically.
- How to measure benefit: wall-clock time to task completion on a fixed
  benchmark, at 5 tok/s, compared with a single-lane agent.
