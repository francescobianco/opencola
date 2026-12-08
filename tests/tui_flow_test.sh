#!/usr/bin/env bash
# The TUI against a fake model with scripted, streamed answers
# (tests/tools/fake_llm.py): streaming layout, keys typed during a run,
# interrupts, errors, tools, resize. Needs tmux and python3.
set -uo pipefail

ROOT="$(dirname "$(dirname "$(realpath "$0")")")"
BIN="${BIN:-$ROOT/opencola}"
PORT=${PORT:-18123}
T="opencola-flow-$$"
H="$(mktemp -d)"
PASS=0
FAIL=0

cleanup() {
    tmux kill-session -t "$T" 2>/dev/null
    kill "$FAKE" 2>/dev/null
    rm -rf "$H"
}
trap cleanup EXIT INT

python3 "$ROOT/tests/tools/fake_llm.py" "$PORT" --delay 0.02 &
FAKE=$!
for _ in $(seq 1 50); do curl -sf -m1 "http://127.0.0.1:$PORT/health" >/dev/null && break; sleep 0.1; done
mkdir -p "$H/proj"
printf 'OPENAI_BASE_URL=http://127.0.0.1:%s/v1\n' "$PORT" > "$H/.opencolarc"
tmux new-session -d -s "$T" -x 80 -y 24 "cd $H/proj && HOME=$H TERM=xterm-256color $BIN --no-detect; sleep 60"
sleep 1.5

screen() { tmux capture-pane -t "$T" -p | sed 's/[[:space:]]*$//'; }
history() { tmux capture-pane -t "$T" -p -S - | sed 's/[[:space:]]*$//'; }
status_line() { screen | tail -1; }
prompt() { tmux send-keys -t "$T" -l "$1"; tmux send-keys -t "$T" Enter; }
check() { # name, condition (0 = pass), detail
    if [ "$2" -eq 0 ]; then echo "  PASS  $1"; PASS=$((PASS + 1)); else echo "  FAIL  $1: $3"; FAIL=$((FAIL + 1)); fi
}
has() { grep -qF -- "$2" <<<"$1"; }

echo "[1] the model the engine serves"
has "$(status_line)" "Model: fake-model"; check "status bar shows the engine's model" $? "$(status_line)"

echo "[2] streaming lays text out between words"
prompt "slow answer please"
sleep 2
tmux send-keys -t "$T" -l "typed during the run"
sleep 6
out=$(history)
answer=$(sed -n '/querying model/,/done in/p' <<<"$out" | sed '1d;$d' | tr '\n' ' ' | sed 's/ *$//')
[ "$answer" = "This answer arrives slowly, one word at a time, so the screen can be watched mid-stream." ]
check "answer intact, broken only between words" $? "'$answer'"
! has "$(sed -n '/querying model/,/done in/p' <<<"$out")" "typed during"
check "keys typed during the run are not echoed into the answer" $? "$(sed -n '/querying model/,/done in/p' <<<"$out")"
has "$(screen | tail -2 | head -1)" "> typed during the run"
check "what was typed waits in the next prompt" $? "$(screen | tail -2 | head -1)"
tmux send-keys -t "$T" C-u
for i in $(seq 1 21); do tmux send-keys -t "$T" BSpace; done

echo "[3] Esc and Ctrl-C stop a run, the session goes on"
prompt "slow again"
sleep 1.5
tmux send-keys -t "$T" Escape
sleep 1
has "$(screen)" "interrupted after"; check "Esc interrupts" $? "$(screen | tail -5)"
prompt "slow third"
sleep 1.5
tmux send-keys -t "$T" C-c
sleep 1
[ "$(history | grep -c 'interrupted after')" -ge 2 ]; check "Ctrl-C interrupts without quitting" $? "$(screen | tail -5)"
prompt "hello"
sleep 1.5
has "$(screen)" "Hello! I am a fake model"; check "the next prompt works" $? "$(screen | tail -5)"

echo "[4] errors, tools, reasoning"
prompt "error please"
sleep 1.5
has "$(screen)" "error: chat"; check "server error shown in the flow" $? "$(screen | tail -4)"
prompt "use the tool"
sleep 2
has "$(screen)" "running tool: exec" && has "$(screen)" "tool-line-1 and tool-line-2"
check "tool call then answer" $? "$(screen | tail -8)"
prompt "think first"
sleep 2
tmux capture-pane -t "$T" -p -e | grep -q $'\e\[2mThe user wants'
check "reasoning is dimmed" $? "no dim escape before the reasoning"

echo "[5] Enter during a run queues the message"
prompt "slow queue test"
sleep 1.5
tmux send-keys -t "$T" -l "hello queued"
tmux send-keys -t "$T" Enter
sleep 0.4
has "$(status_line)" "queued: hello queued"; check "status bar shows the queued message" $? "$(status_line)"
sleep 7
has "$(screen)" "> hello queued" && [ "$(screen | grep -c 'Hello! I am a fake model')" -ge 1 ]
check "queued message sent after the run" $? "$(screen | tail -6)"

echo "[6] resize during a long answer"
prompt "long answer"
sleep 1
tmux resize-window -t "$T" -x 60 -y 20
sleep 8
st=$(status_line)
case "$st" in " OpenCola v2.0.0"*) r=0 ;; *) r=1 ;; esac
check "status bar intact on the last row" $r "'$st'"
has "$(history)" "End of the long answer." && has "$(history)" "30. item number 30 of the list"
check "nothing of the answer lost" $? "$(screen | tail -6)"
long=$(history | awk 'length > 60' | grep -v 'OpenCola v2.0.0' | sed -n '/word0/,$p')
[ -z "$long" ]; check "lines laid out in the new width" $? "$long"

echo
echo "Results: $PASS passed, $FAIL failed"
[ "$FAIL" -eq 0 ]
