```
O P E N C O L A
   The coding agent for models that run on your own machine.
```

**OpenCola is a coding agent and harness built for one setup: the LLM runs on
the same machine you code on.**

We don't just mean "local" as in a GPU box on your LAN or a dedicated inference
server. We mean the same computer, the same filesystem, the same kernel. Your
editor, your repo, the agent and the inference engine all share one box.

That changes how a coding agent should work. Most harnesses were designed for
remote APIs: they treat the model as a service across the network. They
serialize files into prompts, send whole contexts on every turn, and guess at
token counts. When the model is a process next door, much of that is
wasted. OpenCola is designed for that setup from the ground up.

> If your model runs on your machine, OpenCola is the harness to use.

## Why same-machine changes everything

When the agent and the model share a machine, the harness can:

- **Skip the network.** It talks to the inference engine over localhost or a
  unix socket, and later in-process. Requests have no TLS, no upload and no
  rate limits.
- **Keep the context warm.** The harness controls the engine, so it can keep
  a stable prompt prefix, reuse the KV cache between turns, and save cache
  slots to disk and restore them between sessions. It doesn't resend and
  re-process the same 20K tokens on every turn.
- **Read files where they live.** Tools work directly on the filesystem, use
  mtimes and diffs, and send the model only what changed. They don't
  re-upload whole files.
- **Count tokens exactly.** It uses the engine's own tokenizer instead of
  estimates, so the context budget of a small local model is used to the last
  token.
- **Share the hardware.** The agent knows its tools and the model compete for
  the same CPU, GPU and RAM. It schedules builds and tests between generations,
  not during them, and watches memory pressure.
- **Manage the model's lifecycle.** It can start, warm up, switch and unload
  the inference engine as part of the session.
- **Squeeze slow models.** It stays useful at 5 tokens per second on modest
  hardware. *Oracle mode* asks short, constrained questions whose answers
  are a few tokens, alongside the main working prompt. Parallel inference
  lanes, overlap between inference and tools, swappable context packs and an
  optional small decision model make the most of every token.
- **Stay private and offline.** Your code never leaves the machine and nothing
  is billed per token. It works on a plane.

The mission and every technical commitment behind it are declared in
[MANIFEST.md](MANIFEST.md). The full rationale is in [docs/MISSION.md](docs/MISSION.md). The design for slow
models is in [docs/ORACLE.md](docs/ORACLE.md), and the plan to get there is in
[docs/ROADMAP.md](docs/ROADMAP.md).

## Status

OpenCola is in transition. The same-machine mission is new, and the codebase
still carries the previous direction, a pilot for the Freebuff CLI. Today:

| Component | State |
|---|---|
| Native agent loop (default) | Works. Streams answers and reasoning, uses the proper tool-call protocol and keeps a stable prompt prefix so the engine's KV cache is reused. |
| Local engines | Works. llama.cpp, Ollama, LM Studio and vLLM are detected on their default ports. Any OpenAI-compatible server works over http or a unix socket. |
| Cache-friendly context | Works. Stable prompt prefix with a project summary, append-only conversation, per-project sessions resumed with `--continue`, and the engine's KV cache saved and restored when llama.cpp runs with `--slot-save-path`. |
| Engine readout | Works. The status bar shows context used against the engine's window, and decode speed. Each run ends with a summary of tokens, cache hits and prefill/decode speed. |
| Tools: `read_file`, `write_file`, `exec` | Work. They are basic and not yet optimized for same-machine use. |
| Freebuff pilot (`--freebuff`) | Legacy. Kept behind a flag and due to be retired. |
| VT emulator / headless pilot | Experimental, from the Freebuff era. See [docs/archive](docs/archive/). |
| Lanes: `infer`, `oracle`, `decide`, `predict` | Works. Oracle and decide answer in one grammar-constrained token, with confidence and a ranking from token probabilities. They can run on a separate decision model. |
| OCP, the OpenCola Control Protocol | Works. `opencola --ocp` lets another program, such as a more capable coding agent, drive OpenCola over stdin/stdout, watch every model call and tool run, and tune it. See [OCP.md](docs/OCP.md). |
| Quests (`opencola quest`) | Works. Endless objectives worked on in fresh, compact cycles, with a progress oracle, model-maintained notes and a journal. See [QUEST.md](docs/QUEST.md). |
| Automatic oracles inside the agent loop, context packs | Not built yet. See [ORACLE.md](docs/ORACLE.md) and the [roadmap](docs/ROADMAP.md). |

## Install

```bash
git clone https://github.com/francescobianco/opencola.git
cd opencola
make build
```

Requires Go 1.25+.

## Quick start with a model on this machine

Start any OpenAI-compatible server locally. For example, llama.cpp:

```bash
llama-server -m ~/models/qwen2.5-coder-7b-instruct-q4_k_m.gguf --port 8080
```

or Ollama:

```bash
ollama serve   # listens on http://localhost:11434/v1
```

Then just run OpenCola. It finds the engine on its own: llama.cpp on `:8080`,
Ollama on `:11434`, LM Studio on `:1234` and vLLM on `:8000`, in that order.
It uses whatever model the engine has loaded.

```bash
./opencola
./opencola "add a Makefile target for lint"
./opencola --cwd ~/my-project
```

### Choosing the endpoint

OpenCola picks the endpoint in this order, same machine first:

1. `OPENAI_BASE_URL` in `~/.opencolarc`, when it isn't a built-in remote
   provider. Use this for an engine on another port or a unix socket.
2. A local engine answering on its default port. Skip this step with
   `--no-detect`.
3. The remote provider saved with `/connect`.

```bash
# ~/.opencolarc
OPENAI_BASE_URL=http://127.0.0.1:8081/v1     # or unix:///run/llama.sock
# OPENAI_MODEL=...                           optional: defaults to the first model the engine serves
# OPENAI_API_KEY=...                         optional: local engines usually don't need one
```

Local endpoints are never written to `config.json`.

## Quests: endless work on your own machine

Some objectives can't be finished, only pushed forward: "build a Prolog-based
LLM". A quest works on one nonstop, in short cycles that keep the context small.
Each cycle does one concrete increment and reports it in a journal you can
watch grow:

```bash
opencola quest prolog-llm "build a version of an LLM based on Prolog"
tail -f .opencola/quests/prolog-llm/journal.md
opencola quest status prolog-llm
opencola quest attach prolog-llm     # talk to it and steer it while it works
opencola panel                       # web panel on http://127.0.0.1:9903
```

Details: [docs/QUEST.md](docs/QUEST.md).

## Transcripts and audit

Every session (TUI, OCP, quest) is recorded in `.opencola/transcripts/` of the
project, ignored by git, with timestamps and the numbers that matter on a slow
machine: new prompt tokens, prefill and decode seconds, queue wait, and what
each tool result cost the next model call. `opencola audit` turns them into a
report of where the time goes. See [docs/AUDIT.md](docs/AUDIT.md).

## Driving OpenCola from another agent (OCP)

OpenCola is meant to be driven, observed and tuned by a more capable coding
agent. `opencola --ocp` speaks a line protocol on stdin/stdout, in the spirit
of UCI for chess engines:

```bash
$ printf '%s\n' 'oracle {"id":"o1","question":"Is Go garbage-collected?"}' | ./opencola --ocp
started {"id":"o1","lane":"oracle"}
result {"id":"o1","lane":"oracle","ok":true,"answer":"yes","confidence":0.9963,"ranking":[...],"usage":{...}}
bye
```

The full specification is in [docs/OCP.md](docs/OCP.md). What has been
learned from watching OpenCola work is in [docs/TUNING.md](docs/TUNING.md).

## Commands (native agent loop)

| Command | Description |
|---|---|
| `<prompt>` + Enter | Send a task to the agent |
| `/connect <engine> [url]` | Connect to a local engine: `llamacpp`, `ollama`, `lmstudio`, `vllm` |
| `/connect local <url>` | Connect to any engine on this machine (`http://…` or `unix:///…`) |
| `/connect <provider>` | Connect to a built-in remote provider (asks for an API key) |
| `/status` | Show provider, model, context and speed |
| `/models` | List the models available on the endpoint |
| `/model <slug>` | Switch model |
| `/reset` | Clear the conversation |
| `/help` | Show all commands |
| `/quit` | Exit |

## Flags

| Flag | Description |
|---|---|
| `--cwd <dir>` | Working directory (default: current directory) |
| `--continue` | Resume this directory's last conversation, and the engine cache if one was saved |
| `--no-detect` | Don't look for a local engine on the default ports |
| `--ocp` | Speak the OpenCola Control Protocol on stdin/stdout |
| `--freebuff` | Legacy: pilot the Freebuff CLI in a pty instead of the native agent |
| `-h`, `--help` | Show help |
| `-v`, `--version` | Print version |

`--api` is still accepted for compatibility but does nothing: the native agent
is now the default.

## Configuration

```
~/.opencolarc                    .env-style endpoint config (OPENAI_BASE_URL, OPENAI_MODEL, OPENAI_API_KEY)
~/.config/opencola/config.json   saved providers
~/.config/opencola/history       prompt history
~/.config/opencola/sessions/     one saved conversation per project directory (for --continue)
```

To resume warm, start llama.cpp with a slot directory:
`llama-server ... --slot-save-path ~/.cache/llama-slots/`. OpenCola then saves
the engine's KV cache when it exits and restores it on `--continue`, so the
first prompt doesn't re-read the whole conversation.

## Project structure

```
main.go          entry point
cmd/cli.go       arg parsing, mode dispatch, native agent TUI
cmd/engines.go   local engine profiles and detection
cmd/stream.go    streaming output, engine stats, connection helpers
cmd/project.go   system prompt and project summary (stable prompt prefix)
cmd/persist.go   session snapshots and engine KV-cache save/restore
cmd/input.go     readline: history, tab completion, multi-line editing
cmd/terminal.go  terminal size via ioctl
cmd/pilot.go     legacy Freebuff pty pilot
cmd/vt.go        minimal VT screen emulator (headless pilot, experimental)
cmd/ocp.go       --ocp mode wiring
cmd/quest.go     the quest command
quest/           endless quests: cycles, journal, notes, progress
agent/           agent loop and tool orchestration
lanes/           inference lanes: infer, oracle, decide, predict; per-lane statistics
ocp/             OpenCola Control Protocol server
provider/        Provider interface and a small streaming OpenAI-compatible client (http or unix socket)
session/         conversation history and per-project snapshots
tools/           read_file, write_file, exec
config/          JSON and .env config loading
tests/           tmux-based TUI tests, captures and fixtures
docs/            mission, oracle-mode design, OCP spec, quests, tuning journal, roadmap, archived notes
```

## License

MIT. By Francesco Bianco.
