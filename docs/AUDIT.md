# Transcripts and audit

On a slow machine, the costs that matter are not the ones you expect. For an
agent on a fast model, `ls` is free. At 14 tokens per second of prefill, a
listing of a large directory can cost a minute before the model writes its
first token. Patterns like this only show up if every session is recorded
with the right numbers, and then reviewed.

OpenCola records every session, TUI, OCP and quest, as a transcript inside
the project, and `opencola audit` turns transcripts into a cost report. Both
are meant for a human or a coding agent tuning OpenCola.

## Where

```
<project>/.opencola/transcripts/2026-12-08T00-12-03-quest-prolog-llm.jsonl
<project>/.opencola/transcripts/2026-12-08T09-30-11-tui.jsonl
<project>/.opencola/transcripts/2026-12-08T10-02-45-ocp.jsonl
```

`.opencola/.gitignore` lists `transcripts/`, so transcripts stay out of git.
A quest's journal and notes, under `.opencola/quests/`, are still committed.

## Format

One JSON object per line. Every event has `t` (wall clock, RFC 3339 with
nanoseconds), `dt` (seconds since the session started) and `ev`.

| Event | Fields |
|---|---|
| `session_start` | kind (tui, ocp, quest), name, model, provider, base_url, version, cwd, pid; for quests mission, branch, slots, max_steps |
| `user` | the prompt or the quest brief: text, chars, est_tokens |
| `call_start` | step, messages, context_chars, est_context_tokens |
| `call_end` | step, secs, ttft_s, prompt_tokens, cached_tokens, **new_tokens**, prefill_tok_s, decode_tok_s, **prefill_s**, decode_s, generated_tokens, finish, content, reasoning_chars, tool_calls |
| `tool` | step, tool, args, secs, failed, output_chars, output_lines, est_tokens, output (first 6000 bytes) |
| `tool_cost` | the price of a tool result, paid by the next model call: tool, args, output size, **tokens** and **prefill_s** attributed to it |
| `engine_call` | every call through the shared queue, any lane: lane, queued_s, run_s, ttft_s, prompt and cached tokens, generated |
| `run_end` | TUI: secs, error, answer |
| `ocp_job` | OCP: request and result of every job |
| quest | `cycle_start`, `report`, `oracle`, `notes`, `commit`, `push`, `operator`, `chat_reply`, `cycle_end` |
| `session_end` | final figures |

**How `tool_cost` is computed.** The tokens a model call had to process anew
(`prompt_tokens − cached_tokens`) are mostly the tool results added since the
previous call. They are split among those results in proportion to their
size. `prefill_s` is the same share of the call's prefill time. It is an
estimate (the chat template adds a little), but it ranks tools correctly, and
it is the number to watch.

## Audit

```bash
opencola audit                         # all transcripts of this project
opencola audit .opencola/transcripts/2026-12-08T00-12-03-quest-prolog-llm.jsonl
opencola audit --json                  # for agents
```

The report shows:

- **Where the time goes**: model time split into prefill and decode, tool
  time, time waiting in the shared queue.
- **Tokens**: prompt, cached share, new, generated; prompt size and steps per
  run.
- **Tools by prefill cost**: calls, failures, average and maximum output
  tokens, prefill seconds their results caused.
- **Costliest tool results**: the single calls that cost the most, with their
  arguments.
- **Engine calls by lane**: how long each lane ran and waited.
- **Files read more than once** in a session.
- **Suggestions** from the patterns found, for example: prefill dominates;
  a tool's results are too large; listings are expensive; files are re-read;
  the cache was lost.

## The loop

1. Let OpenCola work: a quest overnight, a day of TUI sessions.
2. Run `opencola audit`, or have a coding agent read the report and the raw
   transcripts.
3. Turn a finding into a hypothesis in [TUNING.md](TUNING.md), change
   OpenCola (a tool's output cap, a default project map, a prompt rule),
   and measure again.
