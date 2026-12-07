# Roadmap

This roadmap moves OpenCola from its previous direction (a pilot for the
Freebuff CLI) to the [same-machine mission](MISSION.md). Phases are ordered by
dependency, not by date.

## Phase 0: Reposition (current)

- [x] Rewrite all documentation in English around the new mission.
- [x] Archive the Freebuff headless-pilot notes (`docs/archive/`).
- [ ] Make the native agent loop the default mode. Move the Freebuff pilot
      behind a flag (for example `--freebuff`), then remove it.
- [ ] Update `opencola --help`, the banner and the status bar to the new
      positioning.
- [ ] Fix `tests/fixtures/demo-project/main.go` (empty file breaks
      `go build ./...`).

## Phase 1: First-class local engines

- [ ] Built-in provider profiles for local engines: llama.cpp `llama-server`,
      Ollama, LM Studio, vLLM. Use sensible default ports and auto-detection
      of running servers on localhost.
- [ ] Unix-socket transport where the engine supports it.
- [ ] Streaming responses in the TUI.
- [ ] Exact token counting through the engine tokenizer (`/tokenize`), shown
      in the status bar as used / available context.

## Phase 2: Cache-friendly context

- [ ] Stable, byte-identical prompt prefix: system prompt, tool schemas and
      project summary.
- [ ] Append-only conversation layout. No rewriting of earlier turns.
- [ ] KV-cache slot save/restore per project (llama.cpp slots). Reopening a
      project resumes warm.
- [ ] Metrics: prompt tokens processed and cached tokens reused per turn,
      plus time to first token.

## Phase 3: Filesystem-native tools

- [ ] File-state tracking (mtime + hash): resend only diffs of files the model
      has already seen.
- [ ] Targeted reads: line ranges, symbol lookup (ctags / tree-sitter),
      ripgrep search.
- [ ] Edit tool based on precise replacements, not whole-file rewrites.
- [ ] Tool output truncation and summarization tuned to small context windows.

## Phase 4: Hardware awareness and lifecycle

- [ ] Optionally start, stop and warm the engine from OpenCola.
- [ ] Detect CPU, RAM and GPU / VRAM, and suggest a model size, quantization
      and context length.
- [ ] Defer heavy tool runs (builds, tests) while generation is in progress.
- [ ] Unload the model when idle and reload it on the next prompt.

## Phase 5: Small-model reliability

- [ ] Grammar / JSON-schema constrained tool calls.
- [ ] Speculative decoding with a draft model, when the engine supports it.
- [ ] Per-model prompt and sampling presets.

## Later / exploratory

- [ ] In-process inference by linking the engine as a library.
- [ ] Shared-memory transport for large tool payloads.
- [ ] Benchmark suite comparing OpenCola with generic harnesses on the same
      local model.
