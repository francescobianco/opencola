<div align="center">

```
 ██████╗ ██████╗ ███████╗███╗   ██╗ ██████╗ ██████╗ ██╗      █████╗
██╔═══██╗██╔══██╗██╔════╝████╗  ██║██╔════╝██╔═══██╗██║     ██╔══██╗
██║   ██║██████╔╝█████╗  ██╔██╗ ██║██║     ██║   ██║██║     ███████║
██║   ██║██╔═══╝ ██╔══╝  ██║╚██╗██║██║     ██║   ██║██║     ██╔══██║
╚██████╔╝██║     ███████╗██║ ╚████║╚██████╗╚██████╔╝███████╗██║  ██║
 ╚═════╝ ╚═╝     ╚══════╝╚═╝  ╚═══╝ ╚═════╝ ╚═════╝ ╚══════╝╚═╝  ╚═╝
```

### The coding agent for LLMs that run on your own machine.

**No cloud. No tokens billed. No round trips. Your model, your box, your code.**

[![Release](https://img.shields.io/github/v/release/francescobianco/opencola?color=5c2ea8)](https://github.com/francescobianco/opencola/releases/latest)
[![Go](https://img.shields.io/badge/Go-1.25+-00ADD8?logo=go&logoColor=white)](go.mod)
[![License: MIT](https://img.shields.io/badge/license-MIT-5c2ea8)](LICENSE)
[![Local first](https://img.shields.io/badge/runs-100%25%20local-2ea043)](#why-opencola-when-your-llm-is-local)
[![Engines](https://img.shields.io/badge/engines-llama.cpp%20·%20Ollama%20·%20LM%20Studio%20·%20vLLM-444)](#quick-start)

<img src="docs/assets/preview.svg" alt="OpenCola working on a Makefile with a 7B model served by llama.cpp on the same machine" width="900">

<sub>A reconstructed session: a 7B model on llama.cpp, same machine, 95% of the prompt served from the KV cache.</sub>

</div>

---

## Why OpenCola when your LLM is local

Almost every coding agent was designed for a remote API. They treat the model
as a service on the other side of the internet, and a local model as *just
another URL*. That design is the wrong one when the model is a process next
door: it resends the same 20K tokens every turn, guesses token counts, ignores
that your build and your GPU fight for the same RAM, and assumes 100 tokens per
second that a laptop will never give you.

OpenCola starts from the opposite assumption: **the editor, the repo, the agent
and the inference engine share one computer.** Everything follows from that.

| | Cloud-first agents pointed at a local URL | **OpenCola** |
|---|---|---|
| **Prompt prefix** | Rebuilt every turn, so the engine re-reads it | Stable and append-only: the engine's KV cache is reused turn after turn |
| **Resuming a session** | Re-processes the whole conversation | `--continue` restores the conversation *and* the saved KV cache from disk |
| **Token counting** | Estimated | Read from the engine itself: context used against the real window |
| **Slow hardware** | Assumes fast streaming, stalls at 5 tok/s | Built for it: short grammar-constrained *oracle* questions, lanes, compact cycles |
| **Shared CPU/GPU/RAM** | Unaware | Knows tools and model compete; a queue coordinates every process using the engine |
| **Engine setup** | You paste a URL and an API key | Finds llama.cpp, Ollama, LM Studio or vLLM on its own; unix sockets supported |
| **Visibility** | A spinner | Live phase, tok/s, prefill/decode speed, cache hits, and a transcript of every call |
| **Privacy and cost** | Depends on the defaults | Your code never leaves the machine. Free per token. Works on a plane |

### The reasons, one by one

- 🔥 **Keep the context warm.** The harness owns the prompt layout, so the
  system prompt and project summary never move. Each turn only appends, and the
  engine answers the next call from cache instead of re-reading thousands of
  tokens. With llama.cpp's `--slot-save-path` the cache even survives a restart.
- 📏 **Count to the last token.** Small local models have small windows.
  OpenCola reads the context size and usage from the engine, and the status bar
  shows exactly how much is left.
- 🐢 **Squeeze slow models.** At 5 tokens per second every token matters.
  *Oracle* and *decide* lanes ask yes/no and pick-one questions answered in a
  single grammar-constrained token, with confidence taken from the token
  probabilities. They can run on a separate small decision model.
- 🧠 **Share the hardware.** Builds and tests run between generations, a local
  queue keeps several OpenCola processes from trampling one engine, and the
  status bar tells you who is using it.
- ⚡ **Skip the network.** Localhost or a unix socket: no TLS, no upload, no
  rate limits, no outage that isn't yours.
- 🔍 **See where the time goes.** Every session is recorded with prefill and
  decode seconds, queue wait and what each tool result cost the next call.
  `opencola audit` turns it into a report.
- 🤝 **Be driven by a bigger agent.** The OpenCola Control Protocol lets a more
  capable agent drive, observe and tune your local one, in the spirit of UCI
  for chess engines.
- 🔒 **Stay private and offline.** Nothing leaves your machine, nothing is
  billed, and nothing breaks when the Wi-Fi does.

> **If your model runs on your machine, OpenCola is the harness to use.**
> The mission and every technical commitment behind it are in
> [MANIFEST.md](MANIFEST.md).

---

## Quick start

**1. Install it.** Download a prebuilt binary from the
[latest release](https://github.com/francescobianco/opencola/releases/latest)
for Linux, macOS or Windows, on x86_64 or ARM64.

**One line, on Linux and macOS:**

```bash
curl -fsSL https://raw.githubusercontent.com/francescobianco/opencola/main/install.sh | sh
```

The script picks the build for your system, verifies its checksum and installs
`opencola` in `~/.local/bin`. Set `OPENCOLA_VERSION=v2.0.0` to pin a release, or
`OPENCOLA_INSTALL_DIR` to install elsewhere. [Read it first](install.sh) if you
prefer: it is short.

<details>
<summary><b>Linux and macOS, step by step</b></summary>

```bash
OS=$(uname -s | tr A-Z a-z)                                   # linux or darwin
ARCH=$(uname -m | sed 's/x86_64/amd64/; s/aarch64/arm64/')    # amd64 or arm64
TAG=$(curl -fsSL https://api.github.com/repos/francescobianco/opencola/releases/latest | grep -m1 '"tag_name"' | cut -d'"' -f4)
curl -fsSL "https://github.com/francescobianco/opencola/releases/download/$TAG/opencola-$TAG-$OS-$ARCH.tar.gz" | tar xz
mkdir -p ~/.local/bin && install -m 0755 "opencola-$TAG-$OS-$ARCH/opencola" ~/.local/bin/opencola
opencola --version
```

Make sure `~/.local/bin` is on your `PATH`. On macOS the binary is not
signed: if Gatekeeper blocks it, run
`xattr -d com.apple.quarantine ~/.local/bin/opencola`.

</details>

<details>
<summary><b>Windows (PowerShell)</b></summary>

```powershell
$arch = if ($env:PROCESSOR_ARCHITECTURE -eq "ARM64") { "arm64" } else { "amd64" }
$tag  = (Invoke-RestMethod https://api.github.com/repos/francescobianco/opencola/releases/latest).tag_name
$name = "opencola-$tag-windows-$arch"
Invoke-WebRequest "https://github.com/francescobianco/opencola/releases/download/$tag/$name.zip" -OutFile "$name.zip"
Expand-Archive "$name.zip" -DestinationPath .
New-Item -ItemType Directory -Force "$env:LOCALAPPDATA\Programs\opencola" | Out-Null
Move-Item -Force "$name\opencola.exe" "$env:LOCALAPPDATA\Programs\opencola\"
[Environment]::SetEnvironmentVariable("Path", "$([Environment]::GetEnvironmentVariable('Path','User'));$env:LOCALAPPDATA\Programs\opencola", "User")
```

Open a new terminal and run `opencola --version`. Windows Terminal is
recommended. The `exec` tool uses `sh` when one is on the `PATH` (Git for
Windows, MSYS2), otherwise `cmd.exe`.

</details>

<details>
<summary><b>Verify the download</b></summary>

Each release ships a `SHA256SUMS` file. Run this in the folder that holds the
downloaded archive:

```bash
curl -fsSLO "https://github.com/francescobianco/opencola/releases/download/$TAG/SHA256SUMS"
sha256sum -c --ignore-missing SHA256SUMS      # on macOS: shasum -a 256 -c --ignore-missing SHA256SUMS
```

The snippet above pipes the archive straight into `tar`. To verify it, download
it with `curl -fsSLO` first, check it, then unpack it.

</details>

<details>
<summary><b>Build from source</b> (Go 1.25+)</summary>

```bash
git clone https://github.com/francescobianco/opencola.git
cd opencola
make install        # puts opencola in ~/.local/bin
```

</details>

**2. Start a model on this machine**, with any OpenAI-compatible server:

```bash
llama-server -m ~/models/qwen2.5-coder-7b-instruct-q4_k_m.gguf --port 8080 \
             --slot-save-path ~/.cache/llama-slots/     # optional: warm resume
# or
ollama serve
```

**3. Run it.** OpenCola finds the engine by itself: llama.cpp on `:8080`,
Ollama on `:11434`, LM Studio on `:1234` and vLLM on `:8000`, in that order,
and uses whatever model is loaded.

```bash
opencola                                  # interactive TUI
opencola "add a Makefile target for lint" # one task, then exit
opencola --continue                       # pick up where you left off, cache included
```

---

## What's inside

| | |
|---|---|
| 🛠️ **Native agent loop** | Streams reasoning and answers, uses the proper tool-call protocol, keeps a cache-friendly prompt. Tools: `read_file`, `edit_file`, `write_file`, `search`, `exec`, with a syntax check after every edit. |
| 🖥️ **Terminal UI** | Timestamped lanes (`user`, `task`, `tool`, `done`), a live status bar with context and speed, prompt queueing, `cd` like a shell, read-only shell commands answered without the model. |
| 🎯 **Lanes** | `infer`, `oracle`, `decide`, `predict`: one-token answers with confidence and ranking, optionally on a separate decision model. |
| ♾️ **Quests** | `opencola quest` works on an endless objective in short, fresh cycles, with a progress oracle, notes and a journal you can `tail -f`. |
| 📡 **OCP** | `opencola --ocp` exposes every model call and tool run over stdin/stdout for another program to drive. |
| 📊 **Transcripts & audit** | Every session recorded under `.opencola/transcripts/`; `opencola audit` explains where the time went. |

### Status

OpenCola is moving fast. What is done and what is next:

| Component | State |
|---|---|
| Native agent loop, local engine detection, http and unix socket | ✅ Works |
| Stable prompt prefix, per-project sessions, KV cache save/restore | ✅ Works |
| Engine readout: context, tok/s, cache hits, prefill/decode | ✅ Works |
| Tools with post-edit syntax check | ✅ Works, being tuned for same-machine use |
| Lanes, OCP, quests, transcripts and audit | ✅ Works |
| Automatic oracles inside the agent loop, context packs | 🚧 Planned: see [ORACLE.md](docs/ORACLE.md) and the [roadmap](docs/ROADMAP.md) |
| Freebuff pilot (`--freebuff`), VT emulator | 🗄️ Legacy, due to be retired ([archive](docs/archive/)) |

---

## Reference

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

### Quests: endless work on your own machine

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

### Transcripts and audit

Every session (TUI, OCP, quest) is recorded in `.opencola/transcripts/` of the
project, ignored by git, with timestamps and the numbers that matter on a slow
machine: new prompt tokens, prefill and decode seconds, queue wait, and what
each tool result cost the next model call. `opencola audit` turns them into a
report of where the time goes. See [docs/AUDIT.md](docs/AUDIT.md).

### The lab: experiments on the local model

`opencola lab` measures what a model can do and what it costs. The first
experiment, `one-token`, asks whether a hard bug costs more than a typo when
both are fixed by a single generated token. The second, `autoprompt`, tests
[AutoPrompt](docs/AUTOPROMPT.md): a loop of micro-inferences in which the model
names its own strategy before each small action. `diffusion` tests
[progressive code diffusion](docs/DIFFUSION.md): a rough application, made from
a compact specification, that converges piece by piece. See [docs/LAB.md](docs/LAB.md).

### Driving OpenCola from another agent (OCP)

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

### Commands (native agent loop)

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

### Flags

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

### Configuration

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

### Project structure

```
main.go          entry point
cmd/             CLI: arg parsing, the TUI (tui.go, input.go, markdown.go), engine detection,
                 streaming and stats, shell and cd, sessions and KV-cache persistence,
                 quest, panel, audit and --ocp commands, legacy Freebuff pilot
agent/           agent loop and tool orchestration
tools/           read_file, edit_file, write_file, search, exec; syntax check after edits
lanes/           inference lanes: infer, oracle, decide, predict; per-lane statistics
llmq/            local queue that coordinates processes sharing one engine
provider/        streaming OpenAI-compatible client (http or unix socket)
session/         conversation history and per-project snapshots
quest/           endless quests: cycles, journal, notes, progress
ocp/             OpenCola Control Protocol server
transcript/      session recording for audit
autoprompt/      loop of micro-inferences with self-chosen strategies
lab/             experiments on the local model (opencola lab)
config/          JSON and .env config loading
tests/           tmux-based TUI tests, captures and fixtures
docs/            mission, oracle design, OCP spec, quests, tuning journal, roadmap, assets
```

## Further reading

- [MANIFEST.md](MANIFEST.md): the mission and the technical commitments
- [docs/MISSION.md](docs/MISSION.md): why same-machine changes everything
- [docs/ORACLE.md](docs/ORACLE.md): the design for slow models
- [docs/OCP.md](docs/OCP.md): the OpenCola Control Protocol
- [docs/QUEST.md](docs/QUEST.md): endless quests
- [docs/TUNING.md](docs/TUNING.md): what was learned watching it work
- [docs/ROADMAP.md](docs/ROADMAP.md): where it is going

## License

[MIT](LICENSE). By Francesco Bianco.
