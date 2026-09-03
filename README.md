O P E N C O L A   v 2 . 0 . 0
        Minimal coding agent harness
             for the Freebuff CLI
             by Francesco Bianco

OpenCola keeps the minimal philosophy of pi: a small pure-Go terminal client
with a prompt line, history, tab completion and a status bar. But instead of
paying for models, it pilots the **Freebuff CLI** — a Go-managed pty wraps
`freebuff`, relays its screen byte-for-byte, and injects your prompts. You get
pi-style simplicity and Freebuff's free models.

```
┌──────────────────────────────────────────────────────────┐
│  freebuff (the agent, full UI, fully interactive)        │
│                                                          │
│  > add a Makefile target for lint                        │
│  ✓ found the project, added target, ran it               │
├──────────────────────────────────────────────────────────┤
│> your next prompt                          (opencola)    │
│ OpenCola v2.0.0 · freebuff 0.0.167 · model deepseek/…    │
└──────────────────────────────────────────────────────────┘
```

Freebuff does all the agent work — context, tools, file edits, model routing —
so opencola stays tiny: a pty wrapper, a readline, a status bar. Pure Go.

## Install

```bash
git clone https://github.com/francescobianco/opencola.git
cd opencola
make build

# the freebuff CLI (once)
npm install -g freebuff
freebuff login
```

## Quick Start

```bash
./opencola
# Ctrl-o        toggle focus between freebuff and the opencola input strip
# type a prompt, press Enter → sent to freebuff, focus returns to freebuff
# /help /status /model /quit
```

Or launch straight into a task:

```bash
./opencola "add a Makefile target for lint"
```

Continue a conversation and pick a directory:

```bash
./opencola --continue --cwd ~/my-project
```

## Commands

| Command | Description |
|---|---|
| `<prompt>` + Enter | Send the prompt to freebuff and hand it focus |
| `Ctrl-o` | Toggle focus between freebuff and the opencola input strip |
| `/help` | Show pilot commands |
| `/status` | Show freebuff version, model, focus and cwd |
| `/model` | Show the active freebuff model |
| `/quit` | Stop freebuff and exit opencola |

When focus is on freebuff, every key goes to freebuff untouched — use its own
commands (`/model`, etc.) directly.

## Direct-API Fallback

If the `freebuff` CLI is not installed — or you pass `--api` — opencola falls
back to its built-in agent loop against any OpenAI-compatible endpoint
(`/connect`, `/models`, `/model <slug>`, `/reset`, ...). The old behavior is
preserved for `opencola --api`.

## Configuration

```
~/.config/manicode/settings.json    — freebuff state (model, mode) read by the status bar
~/.config/opencola/config.json      — direct-API providers (fallback mode)
~/.opencolarc                       — direct-API .env (fallback mode)
```

## Project Structure

```
cmd/cli.go       — arg parsing, mode dispatch, direct-API TUI
cmd/pilot.go     — freebuff pty passthrough, chrome overlay, prompt injection
cmd/input.go     — readline with history, tab completion, arrow keys
cmd/terminal.go  — terminal size via ioctl
provider/        — Provider interface + OpenAI SDK implementation (fallback)
agent/           — agent loop, tool orchestration (fallback)
config/          — JSON and .env config loading (fallback)
session/         — conversation message history (fallback)
tools/           — read_file, write_file, exec tools (fallback)
tests/           — tmux-based TUI tests with reference captures
```

## Requirements

- Go 1.25+ to build
- `freebuff` CLI (npm install -g freebuff) for pilot mode
- No tmux, no browser, no API key — the wrapper is a Go-managed pty

## License

MIT