# The OpenCola Manifest

> **OpenCola is the coding agent and harness for people who run their LLM on
> the same machine they work on.**
>
> Not a cloud client that also accepts a local URL. Not a LAN setup. The same
> computer, the same filesystem, the same memory: the editor, the repository,
> the agent and the inference engine all share one box. OpenCola is built for
> that setting, measured in it, and tuned for it.
>
> If your model runs on your machine, OpenCola is the definitive choice.

This document states the mission and the technical commitments behind it:
what OpenCola guarantees, how it works, how it is measured, and what it is
not. Rationale lives in [docs/MISSION.md](docs/MISSION.md), designs in
[docs/ORACLE.md](docs/ORACLE.md) and [docs/OCP.md](docs/OCP.md), the plan in
[docs/ROADMAP.md](docs/ROADMAP.md), and the evidence in
[docs/TUNING.md](docs/TUNING.md).

Each commitment below is marked **implemented** or **planned**.

---

## 1. The setting

There are three ways to run a model that isn't a cloud API: a remote
self-hosted server, a box on the LAN, or **the same machine**. Most agents
treat all three as "a URL that speaks the OpenAI API". OpenCola treats the
third as its own design target. When the model is a process next door:

- moving data costs nothing: no TLS, no upload, no rate limit;
- the harness controls the engine and can keep its KV cache warm;
- tools and model share the filesystem, so the harness can send what changed
  instead of whole files;
- tokens can be counted exactly with the engine's own tokenizer;
- tools and model compete for the same CPU, GPU and RAM, so the harness must
  schedule them;
- nothing leaves the machine and nothing is billed per token.

## 2. The constraints we design for

OpenCola must deliver real work under these conditions:

| Constraint | Target |
|---|---|
| Decode speed | **5 tokens per second** must remain usable |
| Context window | 4K–8K tokens must remain usable |
| Engine slots | often **one** (`-np 1`): requests queue |
| Hardware | consumer laptop or desktop, iGPU or CPU, RAM shared with the user's work |
| Prompt processing | often the dominant cost, more than generation |

Reference machine for current measurements: llama.cpp `llama-server`,
`qwen4-35b-a3b-yoga` (35B MoE, 3B active, Q8_0), 64K context, one slot, MTP
speculative decoding, on a laptop with 30 GB shared RAM. About 19–21 tok/s
decode, 20–120 tok/s prefill depending on prompt size.

## 3. Principles

1. **Same machine first.** Every feature is judged by whether it makes the
   single-machine setup faster, leaner or more reliable. Remote endpoints
   keep working, but they are not the target.
2. **Every token counts.** Assume the model is slow and the context is small.
   Spend generated and processed tokens where they matter most, and keep the
   engine busy with useful work.
3. **The cache is sacred.** Never change what the engine has already
   processed: a stable prefix and an append-only conversation are invariants,
   enforced by tests.
4. **Short questions steer, long prompts work.** Most decisions are cheap
   constrained questions (oracles), not free-text reasoning in the main
   prompt.
5. **Measure, then tune.** Every model call reports tokens, cache reuse and
   speed. Optimizations are kept only when the numbers support them.
6. **Drivable by a stronger agent.** OpenCola exposes a plain process
   protocol so that a more capable coding agent can drive it, watch it and
   improve it.
7. **Minimal.** One pure-Go binary, few dependencies, no daemon, no browser.
8. **Engine-agnostic, engine-aware.** Any OpenAI-compatible server works;
   engine-specific features (llama.cpp first) are used when available.

## 4. Architecture

```
            you                       a stronger coding agent
             │                                  │
      ┌──────▼──────┐                    ┌──────▼──────┐
      │  TUI (cmd)  │                    │ OCP (ocp/)  │  stdin/stdout, UCI-style
      └──────┬──────┘                    └──────┬──────┘
             └──────────────┬───────────────────┘
                     ┌──────▼───────────────────────────┐
                     │ agent/   task loop, tools, hooks  │
                     │ lanes/   infer · oracle · decide  │
                     │          · predict · statistics   │
                     │ session/ conversation, snapshots  │
                     └──────┬───────────────────────────┘
                     ┌──────▼──────┐        ┌────────────┐
                     │ provider/   │        │  tools/    │ read_file, write_file, exec
                     │ streaming   │        └────────────┘
                     │ HTTP / unix │
                     └──────┬──────┘
             ┌──────────────▼──────────────┐
             │ inference engine(s) on this │  main model, optional decision model
             │ machine: llama.cpp, Ollama, │
             │ LM Studio, vLLM             │
             └─────────────────────────────┘
```

| Package | Role |
|---|---|
| `cmd/` | CLI, TUI, endpoint selection, engine detection, project summary, persistence wiring |
| `agent/` | the task loop: model calls, tool protocol, structured hooks, rollback |
| `lanes/` | the short lanes and per-lane statistics |
| `ocp/` | the OpenCola Control Protocol server |
| `provider/` | a small hand-written OpenAI-compatible client, streaming and single-shot |
| `session/` | the conversation and its per-project snapshots |
| `tools/` | the agent's tools |
| `config/` | configuration files |

## 5. Engine integration

**Endpoint selection** (implemented). Same machine first, first match wins:

1. `OPENAI_BASE_URL` in `~/.opencolarc` when it is not a built-in remote
   provider (any port, or `unix:///path.sock`);
2. a local engine answering on its default port, probed in parallel:
   llama.cpp `:8080`, Ollama `:11434`, LM Studio `:1234`, vLLM `:8000`;
3. the remote provider saved with `/connect`.

Local endpoints need no API key, use the model the engine has loaded, and
are never written to `config.json`.

**Client** (implemented). OpenCola has its own streaming client instead of
an SDK, so that it can read what local engines report and use their
extensions:

| Feature | Field or endpoint | Used for |
|---|---|---|
| Reasoning stream | `reasoning_content` | shown dimmed, never kept in history |
| Speed and cache figures | llama.cpp `timings`: `cache_n`, `prompt_per_second`, `predicted_per_second` | metrics, tuning |
| Exact token counts | `usage`, llama.cpp `/tokenize` | context budget |
| Context window | llama.cpp `/props` `n_ctx`, `total_slots` | status bar, slot pinning |
| Constrained output | `grammar` (GBNF) | oracle and decide lanes |
| Token probabilities | `logprobs`, `top_logprobs` | confidence and ranking |
| Thinking control | `chat_template_kwargs.enable_thinking` | short lanes answer directly |
| Slot pinning | `id_slot` | the main lane stays on the slot whose cache it owns |
| Cache persistence | `/slots/{id}?action=save|restore` | resume warm |
| Transport | HTTP or unix socket | no TCP when the engine allows |

## 6. Context and cache strategy

| Commitment | Status |
|---|---|
| The system prompt (role, working directory, project file list) is computed **once per process** and stays byte-identical. | implemented |
| Tool schemas are sent in a fixed order (JSON keys are sorted). | implemented |
| The conversation is **append-only**: every request's messages start with the previous request's messages. Enforced by a test. | implemented |
| Reasoning is streamed to the user but not kept in history. | implemented |
| A failed or cancelled run is rolled back, so history never holds a question without an answer. | implemented |
| Each project directory has a saved conversation; `--continue` restores it byte for byte. | implemented |
| With llama.cpp `--slot-save-path`, the engine's KV cache is saved on exit and restored by `--continue`, with the main lane pinned to that slot. | implemented, not yet verified on the reference engine |
| Tools send diffs of files the model has already seen, and targeted line ranges instead of whole files. | planned |
| Context packs (brief, plan, excerpts, history, summary) saved and swapped as KV states. | planned |

Measured: on the reference engine, the second step of a task reused 454 of
537 prompt tokens from the cache, and a follow-up turn 548 of 579.

**Facts about the machine are answered before the model asks.** Which
interpreters and tools exist, in which version, and which do not, is checked
by OpenCola at the start of every session and quest cycle, in milliseconds,
and frozen in the system prompt as an environment card (`opencola env`). On
a slow machine every `which swipl` the model runs costs a step and its
prefill; the card makes those steps unnecessary. It sits before the project
file list, so it stays in the cached prefix.

**Read what is needed, once.** Files over 6000 bytes are answered with an
outline of their definitions; the model then reads a line range or one
definition by name (`read_file` with `start_line`/`end_line` or `symbol`).
Re-reading an unchanged file costs one line; a changed one, its diff. For
`cmd/cli.go` this is about 530 + 335 tokens instead of 8100. Changes are made
with `edit_file`, exact replacements, rather than by rewriting files, which
costs minutes of generation at 7 tok/s.

## 7. Lanes and the decision model

OpenCola puts a model to work in **lanes**:

| Lane | What it does | Cost | Status |
|---|---|---|---|
| `task` | the agent loop with tools and a conversation | many calls | implemented |
| `infer` | classic inference, one stateless completion | one call | implemented |
| `oracle` | a question with fixed answers (default yes / no) | prompt + **1 token** | implemented |
| `decide` | pick one of several options; returns a ranking | prompt + **1 token** | implemented |
| `predict` | a short free-form guess: a path, a command, a value | prompt + a few tokens | implemented |

**How oracle and decide work.** The options are labelled `A`, `B`, `C`, ...
A grammar forces the answer to be one of those letters, so the answer is a
single decode step. The engine reports the probabilities of the candidate
first tokens. llama.cpp computes them before applying the grammar, so
OpenCola renormalizes over the valid letters. That gives `confidence` (the
answer's probability) and a `ranking` of all options. Without logprobs,
`confidence` is `null`. **Predict** reports the geometric mean of its token
probabilities. All three run at temperature 0 with thinking disabled.

**The decision model.** Oracle, decide and predict can run on a separate
small model (`decision.url`), driven entirely by the harness with constrained
prompts. Its outputs are always choices from a list, so its mistakes are
bounded and easy to check. Without one, the main model serves these lanes.
(Implemented. Using the same model as the speculative-decoding draft is
planned.)

**Scheduling** (planned, guided by measurements). On the reference machine,
four parallel slots raise total decode throughput by 40%, but each stream
runs at less than half speed and a lone request is 18% slower. So the main
lane keeps the engine to itself while it generates. Short lanes run in the
gaps: during tool runs, while the user reads, or batched. With one slot and
llama.cpp's host-RAM prompt cache, a short request in between does not cost
the main lane its cache (first evidence: 26 tokens re-processed instead of
6420).

## 8. Quests: work that never ends

Some objectives can only be advanced, never finished. OpenCola commits to
working on them nonstop with a local model, and to making the progress
visible (implemented, [docs/QUEST.md](docs/QUEST.md)):

- **Fresh, compact cycles.** Each cycle starts a new session with the
  objective, the quest's notes (about 1500 characters) and the last three
  journal entries. The context never grows with the quest's age.
- **One concrete increment per cycle**, ending with a `DONE` / `RESULT` /
  `NEXT` report.
- **A one-token progress oracle** judges each cycle. The progress rate shows
  when a quest is stuck.
- **Memory maintained by the model**: the notes are rewritten after every
  cycle and can be edited by hand.
- **A journal for watching**: one entry per cycle with files changed and
  tokens, optional git commit per cycle, statistics in `state.json`.
- **Git-native**: a quest lives in a git repository, on its mission branch
  `quest/<name>`; it commits and pushes after every cycle. A `QUEST.md` at
  the root defines the mission and is re-read every cycle.
- **Attach and panel**: operators, human or agent, attach to a running
  quest to watch, talk and steer; `opencola panel` serves a read-only page
  of all quests on port 9903.
- **Ctrl-C** pauses after the current cycle; `quest stop` pauses from another
  terminal; running the quest again resumes it.

## 9. OCP: control by a stronger agent

`opencola --ocp` speaks the **OpenCola Control Protocol** on stdin/stdout, in
the spirit of UCI for chess engines. It is a plain line protocol, not MCP:

- handshake `ocp` → `id`, `option`…, `ocpok`; `isready` → `readyok`;
- `setoption name … value …` for every tunable (sampling, thinking, max
  steps, system prompts, decision model, event detail);
- jobs `task`, `infer`, `oracle`, `decide`, `predict`, running concurrently
  with ids, cancelled with `stop`;
- every task reports `call_start`, `call_end` (tokens, cache, speed, time to
  first token), `tool_call` and `tool_result` events, with full requests
  under `trace`;
- `session`, `stats` and `newsession` for inspection.

The intended loop: a stronger agent drives OpenCola on real work, reads the
numbers, forms hypotheses, changes options or code, and measures again. The
results go to [docs/TUNING.md](docs/TUNING.md). Specification:
[docs/OCP.md](docs/OCP.md). (Implemented.)

## 10. Measurement

Every model call reports, by the engine's own count:

| Metric | Where |
|---|---|
| prompt tokens, cached tokens, generated tokens | TUI run summary, OCP `usage` |
| prefill and decode speed | TUI run summary and status bar, OCP `usage` |
| time to first token | TUI run summary, OCP task events |
| context used of the engine window | TUI status bar |
| session cache-hit rate | TUI `/status` |
| per-lane totals and averages | OCP `stats` |

Benchmarks are scripts that drive OpenCola through OCP:
`tests/tools/ocp_bench.py` (lanes, single and parallel decode) and
`tests/tools/ocp_h2.py` (cache survival across interleaved requests). Every
finding is recorded with its setup in [docs/TUNING.md](docs/TUNING.md),
newest first.

**Transcripts.** Every session is recorded in the project's
`.opencola/transcripts/` (ignored by git). Each model call carries new tokens,
prefill and decode seconds, and queue wait. Each tool result carries its
attributed prefill cost. `opencola audit` reports where the time goes, so
patterns that only hurt on slow machines (a large listing, a re-read file, a
lost cache) become visible and fixable ([docs/AUDIT.md](docs/AUDIT.md)).

## 11. What OpenCola is not

- **Not a cloud client first.** Remote providers work through the same
  client, but no design decision is made for them.
- **Not an MCP server.** Control is a process protocol; there is nothing to
  host or register.
- **Not a framework.** It is one program with a small, readable codebase.
- **Not a model.** It works with whatever the engine has loaded, and gets
  better by using that model well.
- **Not done.** The [roadmap](docs/ROADMAP.md) lists what is still to build:
  filesystem-native tools, automatic oracles inside the agent loop, context
  packs, hardware awareness and engine lifecycle.

## 12. Reference

```
opencola [prompt]              TUI on the detected engine
opencola --continue            resume this directory's conversation (and engine cache)
opencola --cwd <dir>           work in <dir>
opencola --no-detect           skip local engine detection
opencola --ocp                 OpenCola Control Protocol on stdin/stdout
opencola quest <name> ["obj"]  endless quest, cycle after cycle (list, status, stop)
opencola --freebuff            legacy Freebuff pilot (to be removed)

~/.opencolarc                    OPENAI_BASE_URL, OPENAI_MODEL, OPENAI_API_KEY
~/.config/opencola/config.json   saved remote providers
~/.config/opencola/sessions/     one conversation per project directory
~/.config/opencola/history       prompt history
<workspace>/.opencola/quests/    quests: journal, notes, state
```

OpenCola is MIT licensed. By Francesco Bianco.
