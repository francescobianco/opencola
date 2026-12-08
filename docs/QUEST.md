# Quests: endless work, pushed forward

Some objectives have no finish line: "build a Prolog-based LLM", "make this
codebase twice as fast", "explore what a 3B model can do with formal proofs".
They can't be completed, only advanced. With a model on your own machine,
advancing them costs nothing but time, and the machine can keep working while
you do something else.

A **quest** is OpenCola's mode for this kind of work. It never ends. What you
get is not a final answer but the work moving forward, which you can watch:
what the model tried, what came out of it, where it's heading next.

```bash
opencola quest prolog-llm "build a version of an LLM based on Prolog"
tail -f .opencola/quests/prolog-llm/journal.md      # in another terminal
opencola quest status prolog-llm
opencola quest stop prolog-llm                       # pause after the current cycle
opencola quest prolog-llm                            # resume, days later
```

## A quest lives in a git repository

A quest always works in a git repository on the machine where it runs, on
its own **mission branch**, `quest/<name>`:

- **Repository required.** Starting a quest outside a git repository fails.
  The quest works from the repository's root.
- **Mission branch.** On start, OpenCola switches to `quest/<name>`. It
  creates the branch the first time, from `origin/quest/<name>` if someone
  already pushed one. Uncommitted changes to tracked files block the switch.
- **A commit after every cycle**, containing the cycle's work and the
  journal, notes and chat under `.opencola/quests/<name>/`. Volatile files
  (`state.json`, `STOP`) are ignored.
- **A push after every cycle** to `origin`, when the repository has one
  (`--push-every n` to push less often, `--no-push` to keep it local). A
  failed push is logged and shown in the panel; it never stops the quest.
- **Visible to the model.** The brief tells it the branch, that its work is
  committed and pushed, and not to switch branches or rewrite history.

To work directly on an existing branch, such as `main`, start or resume the
quest with `--branch main`. The choice is saved in `quest.json`.

So a quest can be followed from anywhere: `git log origin/quest/<name>`, or
the branch on GitHub, shows one commit per cycle with the journal growing
inside.

**`QUEST.md` is the mission.** If the repository has a `QUEST.md` at its
root, it defines the quest. `opencola quest <name>` with no objective starts
from it. It is read again at every cycle, so editing it (and pushing) steers
the quest. When you give an objective and there is no `QUEST.md`, one is
written from it.

## How a quest works

A quest runs in **cycles**. Each cycle:

1. **Starts a fresh agent session** with a compact brief:
   - the objective;
   - the quest's **notes** (its memory, at most about 1500 characters);
   - the last three journal entries.

   The context stays small however long the quest runs, which matters for
   local models with 4K–8K windows. The system prompt is the same in every
   cycle, so the engine keeps it cached.
2. **Does one concrete increment** with the usual tools: write or improve
   code, run it, test an idea, record a finding. The cycle is capped at 25
   model calls by default.
3. **Reports** with three lines: `DONE`, `RESULT`, `NEXT`.
4. **Asks a one-token oracle**: "did this cycle produce concrete progress?"
   The answer and its confidence give the quest a progress rate. Cycles that
   only planned or failed don't count as progress.
5. **Rewrites the notes**: the model folds the cycle into the quest's memory,
   keeping state, decisions, what works, open threads and next ideas.
6. **Appends a journal entry**, updates the statistics, **commits** the
   cycle on the mission branch and **pushes** it.

Then it rests (`--pause`) and starts the next cycle, until you stop it.

## Files

Everything lives in the workspace, under `.opencola/quests/<name>/`:

| File | Content |
|---|---|
| `journal.md` | one entry per cycle: done, result, next, progress verdict, files changed, tokens. Made for `tail -f`. |
| `notes.md` | the quest's memory, rewritten by the model after every cycle |
| `state.json` | cycles, progress count, failures, tokens, model time, the pid while running |
| `quest.json` | name, objective, creation time |

A journal entry looks like this:

```markdown
## Cycle 12 · 2026-12-08 03:14 (2m41s)

**Done:** added a bigram table as Prolog facts and a predicate that samples the next token

**Result:** generates 20-token sequences from a toy corpus; output is grammatical but repetitive

**Next:** add temperature through weighted random choice over successors

Progress: yes (0.94) · files: kb/bigrams.pl, src/sample.pl · 9 model calls · 41210 prompt tokens (36880 cached) · 1104 generated
```

## Commands and flags

```
opencola quest <name> "<objective>"   start a new quest and run it
opencola quest <name>                 resume it
opencola quest list                   quests of this directory
opencola quest status <name>          progress, statistics, notes
opencola quest stop <name>            stop after the current cycle
opencola quest attach <name>          operator terminal: watch, talk, steer (--json for agents)
opencola quest say <name> "<text>"    one message, prints the reply
opencola quest direct <name> "<text>" standing direction
opencola quest pause|resume <name>
opencola panel [--listen host:port]   web panel, default 127.0.0.1:9903

--cwd <dir>     workspace (default: current directory)
--steps <n>     model calls per cycle (default 25)
--pause <dur>   rest between cycles: 30s, 5m, 1h (default 0)
--cycles <n>    stop after n cycles in this run (default: never)
--no-push       commit after each cycle, but never push
--branch <name> work on this branch instead of quest/<name>, e.g. main (remembered)
--push-every <n> push every n cycles (default 1)
--no-detect     don't look for a local engine
```

Ctrl-C pauses after the current cycle. Press it again to stop at once. Inside
the TUI, `/quest` lists the quests of the current directory.

To keep a quest running after you close the terminal, run it under `tmux`,
`nohup` or a systemd user unit:

```bash
systemd-run --user --unit=quest-prolog --collect \
  -p WorkingDirectory=$PWD opencola quest prolog-llm
```

## Attach: watch, talk, steer

A running quest opens a control socket. Anyone on the machine, human or agent,
can attach to it:

```bash
opencola quest attach prolog-llm            # an operator terminal
```

The terminal shows what the quest does as it happens: tool calls, cycle
reports, other operators' messages. Every line you type is a message to the
quest. The model answers between two of its steps, and the message also
guides the next cycle: it goes into that cycle's brief. Commands:

| Command | Effect |
|---|---|
| `<text>` | talk; the quest replies, and the next cycle reads the message |
| `/direct <text>` | standing direction, in every brief until changed (`/direct` alone clears it) |
| `/pause`, `/resume` | pause after the current cycle; resume (also skips the rest) |
| `/status` | progress and statistics |
| `/stop` | stop after the current cycle |
| `/quit` | detach; the quest keeps running |

One-shot versions for scripts: `opencola quest say <name> "text"` (prints the
reply), `quest direct`, `quest pause`, `quest resume`.

**For agents**, `opencola quest attach <name> --json` speaks the raw protocol:
JSON lines on stdin and stdout. Over ssh, a coding agent can supervise a quest
on another machine:

```
→ {"type":"say","text":"what are you working on?","from":"claude"}
← {"type":"message","from":"claude","text":"what are you working on?"}
← {"type":"reply","to":"claude","text":"...","seconds":41.2}
→ {"type":"direct","text":"keep everything in pure ISO Prolog"}
← {"type":"direction","text":"keep everything in pure ISO Prolog","from":"operator"}
```

Events from the quest: `hello` (on attach: objective, direction, notes, recent
cycles), `log`, `activity`, `cycle_start`, `report`, `message`, `reply`,
`direction`, `paused`, `resumed`, `status`, `error`. They go to every attached
client, so a human and an agent can watch the same quest together.

Operator messages are kept in `chat.md` and the direction in `direction.md`.

## The panel

```bash
opencola panel                        # http://127.0.0.1:9903
opencola panel --listen 0.0.0.0:9903  # reachable from the LAN
```

A single read-only page lists every quest on the machine. It always shows
something fresh, even on a model that takes minutes per call:

- **Engine card.** The model, its slots, and what each slot is doing, read
  directly from llama.cpp's `/slots` (tokens decoded so far). Then every
  OpenCola call running or waiting in the shared queue.
- **Live line per quest.** One of:
  - `queued #n`: the call is waiting for the model, and for how long;
  - `prefill`: new prompt tokens processed out of the total, with a
    progress bar (llama.cpp `return_progress`), and the cached part;
  - `generating`: tokens so far, tok/s, time since the last token.

  Then what the quest is doing (tool, bookkeeping) and for how long, and how
  long the cycle has been running.
- **Running totals.** Model calls, prompt, cached and generated tokens, and
  model time grow after every model call, not only at the end of a cycle.
- **History.** Cycles, progress rate, branch, commits, last push, the latest
  cycle reports, the notes and the full journal.

The page polls every 2 seconds and recomputes elapsed times every second. A
call that has not reported for more than 10 seconds is flagged. Quests register in `~/.config/opencola/quests.json` when they are
created or started. The panel only reads: steering happens through `attach`.

## Several quests, one model: the shared queue

A local model is one resource. Every model call of a quest takes a place in
a machine-wide queue for its engine, under `~/.config/opencola/queue/`. As
many calls run at once as the engine has slots (`total_slots` from `/props`);
the others wait.

- **Priorities.** Interactive sessions and operator chat first, then oracles and decisions, then
  inference (notes), then task steps. At equal priority, calls run in
  arrival order, so quests on the same engine take turns step by step.
- **Robust.** Slots are held with `flock`, so a crashed quest frees its slot
  at once; tickets of dead processes are discarded.
- **Visible.** Each ticket carries its live progress, which the panel shows.
- **Sessions too.** Interactive TUI sessions and OCP sessions on a local
  engine join the same queue. A TUI call has the highest priority (a person
  is waiting) and, when it has to wait, the TUI says so: its position and
  what is running now (`waiting for the model: position 1 in the queue,
  running now: prolog-llm (task)`). OCP calls keep their lanes. Their
  transcripts record each call's queue time (`engine_call`, `queued_s`).

Start as many quests as you like on one engine: they coordinate on their
own. With `-np 1`, taking turns step by step costs prefill when the engine
switches between conversations; llama.cpp's `--cache-ram` keeps that small
(see [TUNING.md](TUNING.md), H2).

## Tips

- **Give it a repository of its own.** A quest writes files and runs
  commands. A dedicated repository with a remote makes its work reviewable
  from anywhere. To push from another machine, a deploy key with write
  access, scoped to that one repository, is enough.
- **Write the objective as a direction, not a task.** "Build a Prolog-based
  LLM, starting from n-gram models expressed as facts" gives the first
  cycles somewhere to start.
- **Read the notes.** They are what the model believes about the state of
  the work. If they drift, edit `notes.md` by hand: the next cycle reads
  your version.
- **Watch the progress rate.** A falling rate means the quest is stuck, for
  example looping on the same failure. That is the time to step in.

## Planned

- Smarter cycles: an oracle that decides between continuing the current
  thread and switching to another open thread from the notes.
- Running between the main lane's turns, using idle engine time.
