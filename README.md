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

The full rationale is in [docs/MISSION.md](docs/MISSION.md). The design for slow
models is in [docs/ORACLE.md](docs/ORACLE.md), and the plan to get there is in
[docs/ROADMAP.md](docs/ROADMAP.md).

## Status

OpenCola is in transition. The same-machine mission is new, and the codebase
still carries the previous direction, a pilot for the Freebuff CLI. Today:

| Component | State |
|---|---|
| Native agent loop (default) | Works. Supports any OpenAI-compatible endpoint, including local servers such as llama.cpp `llama-server`, Ollama, LM Studio and vLLM. |
| Tools: `read_file`, `write_file`, `exec` | Work. They are basic and not yet optimized for same-machine use. |
| Freebuff pilot (`--freebuff`) | Legacy. Kept behind a flag and due to be retired. |
| VT emulator / headless pilot | Experimental, from the Freebuff era. See [docs/archive](docs/archive/). |
| Same-machine optimizations | Not built yet. See the [roadmap](docs/ROADMAP.md). |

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

Point OpenCola at it in `~/.opencolarc`:

```bash
OPENAI_BASE_URL=http://localhost:8080/v1
# OPENAI_MODEL=qwen2.5-coder-7b-instruct   optional: defaults to the first model the server lists
# OPENAI_API_KEY=...                       optional: local servers usually don't need one
```

Then run it, optionally with a task straight away:

```bash
./opencola
./opencola "add a Makefile target for lint"
./opencola --cwd ~/my-project
```

A custom `OPENAI_BASE_URL` always takes precedence over remote providers saved
with `/connect`.

## Commands (native agent loop)

| Command | Description |
|---|---|
| `<prompt>` + Enter | Send a task to the agent |
| `/connect <provider>` | Connect to a built-in remote provider |
| `/models` | List the models available on the endpoint |
| `/model <slug>` | Switch model |
| `/reset` | Clear the conversation |
| `/help` | Show all commands |
| `/quit` | Exit |

## Flags

| Flag | Description |
|---|---|
| `--cwd <dir>` | Working directory (default: current directory) |
| `--freebuff` | Legacy: pilot the Freebuff CLI in a pty instead of the native agent |
| `--continue` | Legacy: continue the last Freebuff conversation (only with `--freebuff`) |
| `-h`, `--help` | Show help |
| `-v`, `--version` | Print version |

`--api` is still accepted for compatibility but does nothing: the native agent
is now the default.

## Configuration

```
~/.opencolarc                    .env-style endpoint config (OPENAI_BASE_URL, OPENAI_MODEL, OPENAI_API_KEY)
~/.config/opencola/config.json   saved providers
~/.config/opencola/history       prompt history
```

## Project structure

```
main.go          entry point
cmd/cli.go       arg parsing, mode dispatch, native agent TUI
cmd/input.go     readline: history, tab completion, multi-line editing
cmd/terminal.go  terminal size via ioctl
cmd/pilot.go     legacy Freebuff pty pilot
cmd/vt.go        minimal VT screen emulator (headless pilot, experimental)
agent/           agent loop and tool orchestration
provider/        Provider interface and OpenAI-compatible implementation
session/         conversation history
tools/           read_file, write_file, exec
config/          JSON and .env config loading
tests/           tmux-based TUI tests, captures and fixtures
docs/            mission, oracle-mode design, roadmap, archived notes
```

## License

MIT. By Francesco Bianco.
