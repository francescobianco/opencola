# OCP: the OpenCola Control Protocol

OCP lets another program drive OpenCola through standard input and output,
the way chess GUIs drive engines with UCI. The intended controller is a more
capable coding agent: it starts OpenCola, gives it work, watches every model
call and tool run, and tunes OpenCola's options until it uses the local model
as efficiently as possible.

OCP is deliberately not MCP. It is a plain process protocol: no server, no
schema negotiation, nothing to install. Anything that can start a process and
read lines can be a controller, including a shell script.

```bash
opencola --ocp            # same endpoint selection as the TUI
opencola --ocp --no-detect --cwd ~/project
opencola --ocp --continue  # resume this directory's last task conversation
```

With `--continue`, `readyok` carries `"resumed":{"messages":N,"cache_warm":bool}`.
The task conversation is saved after every successful task, and the engine's
KV cache on exit when the engine supports it.

With `--ocp` the session belongs to its controller: it ends with the
controller's input. For work that must survive the controller (a long task,
a controller that restarts), use a detached session.

## Detached sessions

A detached session is an OCP session that lives on its own, like a quest. It
does not depend on the program that started it: the controller attaches,
gives work, detaches or dies, and comes back later for the results.

```bash
opencola session start night --cwd ~/project   # background, own process group, no terminal
opencola ocp attach night                       # OCP on stdin/stdout, same protocol
opencola ocp attach night --from 412            # first replay what came after seq 412
opencola session list                           # name, state, pid, workspace
opencola session stop night                     # cancel running jobs and end it
opencola session serve night                    # foreground, for launchd or systemd
```

The protocol is the same as with `--ocp`, with these differences:

- Every message about the session carries `"seq"`, which grows by one per
  message. Keep the last one you saw.
- On connect the session sends `attached {"seq":N,"jobs":[...],"clients":K}`:
  the last seq so far and the jobs running.
- `replay {"from":S}` resends the messages after `S` up to the `attached`
  seq, then `replayok {"from":S,"to":N,"replayed":R}`. Later messages arrive
  live, so nothing is lost or repeated. It keeps the last 20000 messages;
  older ones are reported as `"missed"`.
- Jobs keep running when no client is attached. A client that closes its
  connection or dies only detaches.
- `quit` and `detach` end only your connection (`detached {"jobs":[...]}`);
  `detach {"wait":true}` first waits until no job runs. `opencola ocp
  attach` sends it at the end of its input, so `printf 'task ...' | opencola
  ocp attach night` returns with the result; `--no-wait` leaves at once.
- `shutdown` ends the session for everyone: running jobs are cancelled, then
  `bye`.
- Several clients can attach at once. They share the session and all see
  every message.

The session's calls join the machine's shared queue under its name, its
transcript is `.opencola/transcripts/<time>-session-<name>.jsonl` in the
workspace, its log, registry entry and live state are in
`~/.config/opencola/detached/`. The panel (`opencola panel`) shows every
session: running jobs with their step and current action, the session's
calls in the shared queue, clients attached, and the last result.

## Conventions

- One message per line, UTF-8, `\n` terminated.
- A message is a **keyword**, optionally followed by a space and a payload.
- Messages from OpenCola always carry a JSON object as payload, or nothing.
- Commands to OpenCola take a JSON object, or plain text where noted.
- Empty lines and lines starting with `#` are ignored.
- stdout carries only protocol messages. Diagnostics, if any, go to stderr.
- Jobs run concurrently. Every job has an `id`, and every message about a job
  carries it. Messages about different jobs can interleave.

## Session lifecycle

```
> ocp
< id {"name":"OpenCola","version":"2.0.0","protocol":1,"lanes":["task","infer","oracle","decide","predict"]}
< option {"name":"main.thinking","type":"bool","default":"true","value":"true","description":"..."}
< ...
< ocpok
> isready
< readyok {"connected":true,"main":{"provider":"llama.cpp","model":"qwen4-35b-a3b-yoga","base_url":"http://127.0.0.1:8080/v1","ctx":65536,"local":true}}
> oracle {"id":"o1","question":"Is the bug in the parser?"}
< started {"id":"o1","lane":"oracle"}
< result {"id":"o1","lane":"oracle","ok":true,"answer":"yes","confidence":0.93,...}
> quit
< bye
```

- `quit` cancels running jobs, waits for their `result` messages, then
  answers `bye` and exits.
- End of input waits for running jobs to finish, then answers `bye`. So
  piping a script into `opencola --ocp` works:
  `printf 'oracle is Go compiled?\n' | opencola --ocp`.

## Commands

| Command | Payload | Answer |
|---|---|---|
| `ocp` | none | `id`, one `option` per option, `ocpok` |
| `isready` | none | `readyok {connected, main, decision}` |
| `options` | none | one `option` per option with its current value, `optionsok` |
| `setoption` | `name <name> value <value>` (UCI syntax; `\n` in the value means newline) | `ok` or `error` |
| `task` | `{"id","prompt"}` or plain text | `started`, `event`s, `result` |
| `infer` | `{"id","prompt","system","max_tokens","temperature","thinking","target"}` or plain text | `started`, `result` |
| `oracle` | `{"id","question","choices","context","target"}` or plain text (a yes/no question) | `started`, `result` |
| `decide` | `{"id","situation","options":[{"id","description"}],"context","target"}` | `started`, `result` |
| `predict` | `{"id","prompt","context","max_tokens","stop","target"}` or plain text | `started`, `result` |
| `stop` | a job id, `{"id"}`, or nothing for all jobs | `ok`, then the jobs' `result` with `"error":"cancelled"` |
| `newsession` | none | `ok`: clears the task conversation |
| `session` | none | `session {"messages":[...]}`: the task conversation |
| `stats` | none | `stats {"lanes":{...}}`: totals per lane, finished calls only |
| `resetstats` | none | `ok` |
| `quit` | none | `bye` |

`id` is optional in every job. Without it OpenCola assigns `<lane>-<n>` and
reports it in `started`.

`target` selects the model for a job: `"main"`, `"decision"`, or empty for the
lane's default (see below).

## The lanes

Each job runs in a **lane**, a way of putting a model to work. The design
rationale is in [ORACLE.md](ORACLE.md).

| Lane | What it does | Default model | Typical cost |
|---|---|---|---|
| `task` | The agent loop: conversation, tools, multiple model calls. One session; one task at a time. | main | many calls |
| `infer` | Classic inference: one stateless completion. | main | one call |
| `oracle` | A question with a fixed set of answers (default: yes / no). | decision, else main | prompt + **1 token** |
| `decide` | Pick one of several options for a situation. Returns a ranking. | decision, else main | prompt + **1 token** |
| `predict` | A short free-form guess: a path, a command, a value. | decision, else main | prompt + a few tokens |

**Oracle and decide** label the options `A`, `B`, `C`, ... and constrain the
answer to one letter with a grammar. The answer costs a single decode step.
The probabilities of the letters, renormalized over the valid ones, give
`confidence` and `ranking`. When the engine does not report token
probabilities, `confidence` is `null` and `ranking` is omitted.

**Predict** asks for the bare answer, at temperature 0, with a token cap.
`confidence` is the geometric mean of the token probabilities.

Thinking is disabled in oracle, decide and predict, so reasoning models answer
directly.

### Results

Every job ends with exactly one `result`:

```json
{"id":"d1","lane":"decide","ok":true,"answer":"read_test_output","index":0,
 "confidence":0.9997,
 "ranking":[{"choice":"read_test_output","p":0.9997},{"choice":"ask_user","p":0.0003}],
 "model":"qwen4-35b-a3b-yoga","seconds":1.62,"wall_seconds":11.37,
 "usage":{"prompt_tokens":134,"completion_tokens":1,"cached_tokens":39,"prefill_tok_s":53.71,"decode_tok_s":0}}
```

| Field | Meaning |
|---|---|
| `ok`, `error` | Outcome. A cancelled job has `"error":"cancelled"`. |
| `seconds` | Time of the model call, including any wait in the engine's queue. |
| `wall_seconds` | Time from `started` to `result`. |
| `usage` | Tokens by the engine's own count: `cached_tokens` came from the KV cache. `prefill_tok_s` and `decode_tok_s` are reported by llama.cpp. In task events, `ttft_s` is the time to the first streamed token. |
| lane fields | `text` (task, infer, predict), `steps` (task), `answer` / `index` / `confidence` / `ranking` (oracle, decide), `confidence` (predict). |

### Task events

A task reports what happens inside it as `event` messages:

| `type` | Fields |
|---|---|
| `call_start` | `step`, `messages` (conversation length), `request` (full messages, with `trace`) |
| `call_end` | `step`, `seconds`, `usage`, `finish`, `tool_calls`, `text`, `reasoning` |
| `tool_call` | `step`, `call_id`, `name`, `args` |
| `tool_result` | `step`, `call_id`, `name`, `failed`, `seconds`, `bytes`, `preview`, `output` (with `trace`) |
| `token`, `reasoning_token` | `text`: live output, only with `events.tokens` |

A failed or cancelled task is rolled back: the conversation does not keep a
question without an answer.

## Options

Options are announced in the handshake and changed with `setoption`, like UCI.

| Option | Type | Default | Effect |
|---|---|---|---|
| `main.temperature` | float | engine default | Sampling temperature of the task lane. |
| `main.thinking` | bool | true | Let reasoning models think in the task lane. |
| `main.max_steps` | int | 50 | Maximum model calls in one task. |
| `main.system_prompt` | string | built in | System prompt of the task lane, from the next `newsession`. |
| `decision.url` | string | empty | Endpoint of a separate decision model. Empty: use the main model. |
| `decision.model` | string | first served | Model name at `decision.url`. |
| `oracle.system` | string | built in | System prompt of oracle and decide. |
| `predict.system` | string | built in | System prompt of predict. |
| `predict.max_tokens` | int | 16 | Default token cap of predict. |
| `events.tokens` | bool | false | Stream task output token by token. |
| `trace` | bool | false | Include full requests and tool outputs in task events. |

## Errors

Malformed commands, unknown options and refused jobs produce
`error {"message", "id"?}`. A job that fails after `started` reports it in its
`result` instead. OpenCola never exits on an error, only on `quit` or end of
input.

## Versioning

`protocol` in `id` is bumped on incompatible changes. New commands, options,
event types and result fields may be added without a bump. Controllers must
ignore what they don't know.

## Example: a controller session in bash

```bash
coproc OC { opencola --ocp; }
echo ocp >&"${OC[1]}"
while read -r line <&"${OC[0]}"; do [[ $line == ocpok ]] && break; done
echo 'setoption name main.thinking value false' >&"${OC[1]}"
echo 'task {"id":"t1","prompt":"Find where the HTTP client is defined"}' >&"${OC[1]}"
while read -r line <&"${OC[0]}"; do
  echo "$line"
  [[ $line == result* ]] && break
done
echo stats >&"${OC[1]}"; read -r line <&"${OC[0]}"; echo "$line"
echo quit >&"${OC[1]}"
```
