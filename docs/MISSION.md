# The OpenCola Mission

## One sentence

OpenCola is the coding agent and harness for people who run their LLM on the
same machine they work on.

## What "same machine" means

There are three common ways to run a model that isn't a cloud API:

1. **Remote, self-hosted.** A GPU server in a datacenter or rented cloud.
2. **LAN.** A dedicated inference box on your local network.
3. **Same machine.** The model runs on the very computer where you edit code,
   next to your editor, your shell and your repository.

Most tools treat all three as "a URL that speaks the OpenAI API". OpenCola
focuses on the third case and treats it as a separate design target. It is
not just a cheaper or more private version of the first two.

## Why it deserves its own harness

Mainstream coding agents grew up around remote APIs, and their architecture
assumes it:

- The model is far away, so everything the model needs is serialized into
  the request.
- Each request is stateless, so the full context is sent again on every turn.
- Tokens are billed and counted remotely, so the client estimates them.
- The model's compute is somebody else's problem, so the client never thinks
  about CPU, GPU or memory.

On a single machine none of these assumptions hold. Keeping them leaves
performance on the table, and local models have little performance to spare.
They are smaller, have shorter contexts and generate more slowly than
frontier APIs. A harness built for them has to waste nothing.

## The advantages we build on

### 1. No transport cost
The harness talks to the engine over localhost, a unix socket or shared
memory, and later possibly in-process by linking the engine as a library.
There is no TLS, no upload and no rate limiting. Large payloads such as file
contents or tool output cost nothing to move.

### 2. Persistent, reusable context
The harness owns the engine, so it can design prompts for the cache:

- Keep the system prompt, tool schemas and project summary as a stable,
  byte-identical prefix so the KV cache is never thrown away.
- Append to the conversation instead of rewriting it.
- Save and restore KV-cache slots on disk (for example llama.cpp slot
  save/restore), so reopening a project resumes from a warm context instead
  of re-processing everything.

Prompt processing is often the slowest part of local inference. Avoiding it
is the biggest win available.

### 3. Filesystem-native tools
Tools run in the same filesystem and process space as the model:

- Read files directly, and track mtimes and content hashes.
- Send diffs and changed hunks, not whole files the model has already seen.
- Use fast local indexes (ripgrep, ctags, tree-sitter, LSP) to pick exactly
  the lines that matter, instead of dumping files into a small context
  window.

### 4. Exact token accounting
Use the engine's own tokenizer, through a local endpoint or in-process. The
context budget is then computed exactly. This matters a lot when the window
is 8K–32K tokens.

### 5. Hardware awareness
The agent's tools and the model share the same CPU, GPU and RAM. The harness:

- Avoids running heavy builds or test suites while the model is generating.
- Watches memory and VRAM pressure and adapts, for example by shortening
  context or deferring work.
- Can pick a quantization, context size or draft model that fits the machine.

### 6. Model lifecycle control
Starting the engine, loading and warming the model, switching models and
unloading when idle become part of the session, not separate chores.

### 7. Reliability tricks for small models
Local engines expose features remote APIs rarely do. Examples are
grammar-constrained decoding (GBNF / JSON schema) for well-formed tool calls,
speculative decoding with a draft model, and fine control over sampling. The
harness uses them to make small models dependable at tool use.

### 8. Private, offline, free per token
Code never leaves the machine. Nothing is billed per token. The agent works
without a network.

## Squeezing slow models

OpenCola must deliver real work even from a **slow model on modest hardware**.
The target is 5 tokens per second with a small context window. It gets there
by managing prompts and parallelism better, not by asking for a bigger GPU:

- **Oracle mode.** Short, constrained questions whose answers are a few
  tokens, often one. They steer the work, so the main prompt doesn't have to
  reason through every decision in long free text.
- **Parallel lanes.** Several inference requests run at once: the main working
  prompt, oracle questions and a decision lane. Generation is
  memory-bandwidth bound, so a few parallel sequences cost little more than
  one.
- **Inference and tools overlap.** Tools start as soon as a call is streamed.
  Files are prefetched while the model generates, and idle inference time
  during builds and tests is put to use.
- **Interchangeable contexts.** Prompts are assembled from context packs
  that are saved and restored as KV-cache states, so a small window can
  serve a large task.
- **A decision model.** An optional small model, driven by the harness with
  constrained prompts, makes the fast, frequent decisions. It can also serve
  as the draft model for speculative decoding.

The design is in [ORACLE.md](ORACLE.md).

## Principles

- **Same machine first.** Every feature is judged by whether it makes the
  single-machine setup faster, leaner or more reliable. Remote endpoints keep
  working through the OpenAI-compatible provider, but they aren't the target.
- **Every token counts.** Assume the model is slow and the context is small.
  Spend generated and processed tokens where they matter most, and keep the
  engine busy with useful work.
- **Minimal.** A small pure-Go binary. Few dependencies. No browser, no
  daemon you didn't ask for.
- **Engine-agnostic, engine-aware.** Work with any OpenAI-compatible local
  server, and use engine-specific features (llama.cpp first) when they are
  available.
- **Measure.** Optimizations are backed by numbers: time to first token,
  prompt tokens processed, tokens reused from cache.

## The choice

If the model runs on your machine, OpenCola is the harness to use.
