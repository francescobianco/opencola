# Roadmap

This roadmap moves OpenCola from its previous direction (a pilot for the
Freebuff CLI) to the [same-machine mission](MISSION.md). Phases are ordered by
dependency, not by date.

## Phase 0: Reposition (current)

- [x] Rewrite all documentation in English around the new mission.
- [x] Archive the Freebuff headless-pilot notes (`docs/archive/`).
- [x] Make the native agent loop the default mode. Move the Freebuff pilot
      behind `--freebuff`.
- [x] Honor a custom `OPENAI_BASE_URL` in `~/.opencolarc` as a local endpoint
      (no API key required, model auto-detected).
- [x] Run the prompt given on the command line in the native agent.
- [x] Update `opencola --help` and the banner to the new positioning.
- [x] Fix `tests/fixtures/demo-project/main.go` (empty file broke
      `go build ./...`).
- [ ] Remove the Freebuff pilot (`cmd/pilot.go`, `cmd/vt.go`, captures) once
      nothing depends on it.

## Phase 1: First-class local engines (done)

- [x] Built-in provider profiles for local engines: llama.cpp `llama-server`,
      Ollama, LM Studio, vLLM, with auto-detection on their default ports.
- [x] Unix-socket transport (`unix:///path/to/engine.sock`).
- [x] Streaming responses in the TUI, with reasoning shown dimmed.
- [x] Exact token counts from the engine, shown in the status bar as used /
      available context (window read from llama.cpp `/props`). Each run ends
      with a summary of cache reuse and prefill/decode speed.
- [x] `Tokenize` through the engine tokenizer (llama.cpp `/tokenize`),
      available to the context budgeting of phase 2.
- [x] Proper tool-call protocol (assistant `tool_calls` + `tool` messages)
      and a stable tool order, required by chat templates and by the cache.
- [x] Own streaming client instead of an SDK, to read engine-specific fields
      (`reasoning_content`, llama.cpp `timings` and `cache_n`).

## Phase 2: Cache-friendly context (done)

- [x] Stable, byte-identical prompt prefix: system prompt with a project
      summary (tracked files), computed once per process; tool schemas in a
      fixed order.
- [x] Append-only conversation layout, enforced by a test. Reasoning is not
      kept; failed or cancelled runs are rolled back.
- [x] Session snapshots per project directory; `--continue` resumes the
      conversation byte for byte.
- [x] KV-cache slot save/restore per project (llama.cpp `/slots`, needs
      `--slot-save-path`): saved on exit, restored by `--continue`, with the
      main lane pinned to its slot.
- [x] Metrics: prompt tokens, cached tokens and time to first token per call;
      session cache-hit rate in `/status`.

## Phase 2b: Control protocol and lanes (done)

Pulled forward so that OpenCola can be driven, watched and tuned by a more
capable coding agent while the rest is built.

- [x] OCP, the OpenCola Control Protocol (`opencola --ocp`): a UCI-style
      line protocol on stdin/stdout. Spec: [OCP.md](OCP.md).
- [x] Lanes as harness primitives: `infer`, `oracle`, `decide`, `predict`,
      plus the `task` agent loop, running concurrently with job ids and
      `stop`.
- [x] Oracle and decide: one grammar-constrained token, confidence and
      ranking from token probabilities renormalized over the valid options.
- [x] Predict: short bounded answer with geometric-mean confidence.
- [x] Optional decision model (`decision.url`) serving the short lanes.
- [x] Task observability: per-call and per-tool events, `trace`, session
      dump, per-lane statistics.
- [x] Tuning journal: [TUNING.md](TUNING.md).

## Phase 2c: Quests (done)

- [x] `opencola quest`: endless objectives worked on in fresh, compact
      cycles; `DONE` / `RESULT` / `NEXT` reports; progress oracle; notes
      rewritten by the model; journal, statistics, optional commit per cycle.
      See [QUEST.md](QUEST.md).
- [x] Attach: control socket per quest; operator terminal and JSON mode for
      agents; chat, standing direction, pause/resume; `opencola panel` on 9903.
- [x] Git-native quests: mission branch, commit and push per cycle,
      `QUEST.md` as the mission.
- [x] Shared queue for the local model (`llmq`): machine-wide, per engine,
      slot-aware, lane priorities; live progress in the panel.
- [ ] Join the queue from the TUI and OCP sessions too.
- [x] Transcripts of every session in `.opencola/transcripts/`, with tool
      cost attribution; `opencola audit`. See [AUDIT.md](AUDIT.md).
- [ ] Thread selection: an oracle chooses between continuing and switching
      to another open thread from the notes.

## Phase 3: Oracle mode and parallel lanes

Design: [ORACLE.md](ORACLE.md).

- [ ] Internal scheduler with lanes (main, oracle, decision, tool workers),
      priorities and preemption.
- [ ] Concurrent requests to the engine using parallel slots
      (llama.cpp `--parallel`), with slot count tuned to the machine.
- [x] Oracle primitive: constrained choices, `max_tokens` cap, logprob
      confidence (see phase 2b).
- [ ] Escalation when an oracle is uncertain.
- [ ] The agent loop consults oracles on its own: relevant file / symbol,
      next action, "did the change work?", "is the plan off track?".
- [ ] Streamed tool calls, so tools start before the answer is complete.
- [ ] Prefetch of likely files during generation, and use of idle inference
      time during builds and tests.
- [ ] Context packs (brief, plan, excerpts, history, project summary),
      saved and restored as KV-cache states.
- [x] Optional decision model next to the main model (see phase 2b).
- [ ] The decision model also used as the speculative-decoding draft.
- [ ] Benchmark: time to task completion at 5 tok/s, single lane compared
      with oracle and parallel lanes.

## Phase 4: Filesystem-native tools (next: highest measured impact)

Measured on the reference engine: a whole-file read of about 8.5K tokens costs
81 s of prefill. Targeted reads are the biggest available win; see
[TUNING.md](TUNING.md).

- [x] File-state tracking (content hash): an unchanged re-read costs one
      line, a changed file costs its diff; forgotten on rollback and reset.
- [x] Targeted reads: line ranges, definitions by name (Go, JS/TS, Rust,
      C-like, Python, Prolog, shell; built-in, no ctags needed), and an
      outline instead of the content for files over 6000 bytes.
- [x] `search`: regular expressions across the project, bounded output, no
      external program.
- [x] `edit_file`: exact unique replacements instead of whole-file rewrites
      (decode is the other cost of a slow model).
- [x] `exec` output clipped to its start and end.
- [ ] Measure on the reference engine (H7) and on the Mac quest (audit).
- [ ] tree-sitter grade symbol extraction; summarization of long outputs.

## Phase 5: Hardware awareness and lifecycle

- [ ] Optionally start, stop and warm the engine from OpenCola.
- [ ] Detect CPU, RAM and GPU / VRAM, and suggest a model size, quantization
      and context length.
- [ ] Defer heavy tool runs (builds, tests) while generation is in progress.
- [ ] Unload the model when idle and reload it on the next prompt.

## Phase 6: Small-model reliability

- [ ] Grammar / JSON-schema constrained tool calls.
- [ ] Speculative decoding with a draft model, when the engine supports it.
- [ ] Per-model prompt and sampling presets.

## Later / exploratory

- [ ] In-process inference by linking the engine as a library.
- [ ] Shared-memory transport for large tool payloads.
- [ ] Benchmark suite comparing OpenCola with generic harnesses on the same
      local model.
