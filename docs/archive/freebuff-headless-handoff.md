# Archived: Freebuff headless pilot handoff

> **Archived.** This note describes OpenCola's previous direction: driving the
> Freebuff CLI as a hidden agent engine. The project has since been refocused
> on [same-machine inference](../MISSION.md). It is kept for reference,
> because the VT emulator (`cmd/vt.go`) and the findings below may still be
> useful. Original status: 2026-09-03.

## Goal

In v2.0.0, opencola is a *visible pilot*. It opens `freebuff` in a pty and
relays its screen byte-for-byte, adding only an input strip at the bottom. The
user sees freebuff's TUI, including its banner, chrome **and ads**.

The goal of this work was to make **freebuff invisible**. It would run under
the hood as the agent engine, and the user would see only opencola's terminal:
prompt, agent output and status bar.

```
today                                 goal
┌────────────────────┐                ┌────────────────────┐
│ freebuff screen    │                │ opencola UI        │
│  banner, Ad, boxes │  ── becomes →  │  > prompt          │
├────────────────────┤                │  ⚒ Read main.go    │
│ > opencola input   │                │  answer…           │
└────────────────────┘                └────────────────────┘
   1:1 pty relay                        freebuff hidden
                                        (pty + VT emulator)
```

## Architecture decision (verified in practice)

**Hook into the process I/O** (pty), not into files on disk.

| hypothesis | outcome |
| --- | --- |
| read `~/.config/manicode/projects/<p>/chats/<ts>/chat-messages.json` | **rejected**: during a 55s run the file is never written (only `log.jsonl` appears). No streaming. |
| tail `log.jsonl` | **rejected**: 3 lines of infrastructure logging, no turn content |
| emulate the screen from the pty stream | **chosen**: the only live source |

Freebuff's output is a full-screen TUI. It enters the **alt-screen**
(`CSI ?1049h`), uses absolute positioning (`CSI r;cH`) and never uses `2J`.
As a bonus, it **delimits every frame** with synchronized output
`CSI ?2026h` / `?2026l` (291 frames in the first capture), so no timeout
heuristic is needed to know when a frame is complete.

## Done in that session

* **`cmd/vt.go`**: a minimal pure-Go VT emulator (~470 lines). It has a
  ground/ESC/CSI/OSC parser, a cell grid, a scroll region, insert/delete for
  lines and characters, and a compact wcwidth for box-drawing and emoji. It
  exposes `Lines()` (screen as text), `onFrame` (end of a synchronized frame)
  and `reply` (to answer terminal queries).
  - Answers `CSI 6n` (cursor position report). Freebuff/opentui sends it 3
    times on startup to measure cells, and answering avoids waiting for a
    timeout.
  - Implements `OSC 66` (opentui text sizing): the payload is text to draw,
    not a command.
* **`cmd/vt_test.go`**: regression tests on the real capture. They cover
  screen reconstruction, box alignment (an indirect wcwidth check), cursor
  report, OSC 66 and scrolling.
* **`tests/captures/freebuff-session-200x100.raw`**: a recorded real session
  (prompt + reasoning + `Read` tool + answer + both ads).
  `freebuff-startup-80x24.raw` covers startup and the take-over dialog.
* **`tests/tools/capture_freebuff.py`**: regenerates the fixtures.

## Anatomy of the freebuff screen (from `freebuff-session-200x100.raw`)

Content is **anchored at the bottom**. The transcript grows upward and
scrolls off once it fills the screen.

```
155-160   ASCII art banner  FREEBUFF
162       "Freebuff will run commands on your behalf to help you build."
164-165   "Directory <cwd>"
167       "  [02:15 AM]"                     ← turn header
168       "  <user prompt> ⎘"
170-175   "• Thinking" + indented text       ← preview that MUTATES while streaming
177-180   ╭ … "Ad" … "coderabbit.ai ↗" … ╯   ← inline AD in the transcript
182       "• Read main.go"                   ← tool block (stable line)
184-185   "• Thinking"
187       "main.go contains only …"          ← final answer
188       "                    ⎘ • 5s • △▽"  ← turn meta (duration)
189       "DeepSeek V4 Flash … 14.8K (1%)    ✕ End session"   ← status
190-194   ╭ … "Clerk" … "Ad" … ╯             ← fixed AD above the input
195-199   ╭ input box ╯  "Enter a coding task or / for commands"
```

Useful markers:
* ad = a `╭…╯` box with `Ad` at the end of a line (often + `domain ↗`)
* idle/ready = `Enter a coding task or / for commands` is present
* model and credits = line `… · unlimited · 14.8K (1%)`
* turn duration = meta line `• 5s •`

## Findings that are costly to rediscover

1. **Single-instance lock.** If another instance is alive
   (`~/.config/manicode/freebuff-instance-owner.json` → `pid`), a dialog
   appears: *"Freebuff is already running / Only one freebuff instance is
   allowed at a time"*, with `Take over` / `Exit` buttons. A single `\r`
   takes over, because `Take over` is already focused. **Handle this at
   startup**, otherwise the first prompt lands inside the dialog.
2. **Enter must be sent separately.** Writing `prompt + "\r"` in one write
   leaves the text in the box without submitting it. It needs two writes
   with a gap (~1-2s in the capture; probably much less is enough).
3. `adsEnabled: true` lives in `~/.config/manicode/settings.json`. **We don't
   touch it.** Ads disappear because we never draw freebuff's screen, not
   because we disable their flag.
4. The active model is `freebuffModel` in the same settings.json (already
   read by `freebuffModel()` in `cmd/pilot.go`).
5. `tests/fixtures/demo-project/main.go` is **empty** and breaks
   `go build ./...` (use `go build .`). Pre-existing, fix when convenient.

## Planned next steps (not pursued)

1. **`cmd/headless.go`**, the hidden pilot:
   - pty on a **tall** virtual screen (e.g. 200 rows × real width)
   - freebuff's bytes **never** reach stdout, only the `vtScreen`
   - startup: handle take-over, wait for `Enter a coding task…`, then take a
     **baseline snapshot** so already-visible content is never printed
   - prompt submission: text, pause, `\r`
2. **Block parser** on the transcript: classify `user` / `thinking` / `tool` /
   `text` / `ad` / `meta`, and drop `ad`, `user` and the banner.
3. **Streamer**: align the current frame's blocks with those already rendered
   (match on the tail, not by index, because the transcript scrolls) and emit
   only the delta. The `• Thinking` preview rewrites itself while streaming,
   so show it as a status and print it fully only with `/verbose`.
4. **opencola UI**: reuse the status bar and `InputReader` from `cmd/cli.go`.
5. **Wiring**: hidden mode as default, the relay behind `--freebuff-ui`,
   `--api` unchanged.

## How to resume

```bash
go test ./cmd -run TestVT -v
python3 tests/tools/capture_freebuff.py /tmp/p "prompt" 95 /tmp/x.raw
```
