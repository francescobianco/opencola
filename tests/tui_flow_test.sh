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
    sleep 0.3
    rm -rf "$H" 2>/dev/null
}
trap cleanup EXIT INT

python3 "$ROOT/tests/tools/fake_llm.py" "$PORT" --delay 0.02 &
FAKE=$!
for _ in $(seq 1 50); do curl -sf -m1 "http://127.0.0.1:$PORT/health" >/dev/null && break; sleep 0.1; done
mkdir -p "$H/proj" "$H/other/.git" "$H/other/src"
printf 'line one\nline two\n' > "$H/proj/notes.txt"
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

echo "[1b] typing redraws the input line in place"
for c in c i a o; do tmux send-keys -t "$T" -l "$c"; sleep 0.1; done
sleep 0.2
s=$(screen)
[ "$(grep -c '^> ' <<<"$s")" -eq 1 ] && [ "$(tail -3 <<<"$s" | head -1)" = "> ciao" ] && [ -z "$(tail -2 <<<"$s" | head -1)" ] && [ -z "$(tail -4 <<<"$s" | head -1)" ]
check "one prompt, blank rows above and below it" $? "$(tail -5 <<<"$s")"
for i in 1 2 3 4; do tmux send-keys -t "$T" BSpace; done
sleep 0.2

echo "[2] streaming lays text out between words"
prompt "slow answer please"
sleep 2
tmux send-keys -t "$T" -l "typed during the run"
sleep 6
out=$(history)
answer=$(sed -n '/ task /,/ done /p' <<<"$out" | sed '1d;$d' | tr '\n' ' ' | sed 's/ *$//')
[ "$answer" = "This answer arrives slowly, one word at a time, so the screen can be watched mid-stream." ]
check "answer intact, broken only between words" $? "'$answer'"
! has "$(sed -n '/ task /,/ done /p' <<<"$out")" "typed during"
check "keys typed during the run are not echoed into the answer" $? "$(sed -n '/ task /,/ done /p' <<<"$out")"
has "$(screen | tail -3 | head -1)" "> typed during the run"
check "the input line stays live during the run" $? "$(screen | tail -3 | head -1)"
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
has "$(screen)" "fail chat: chat completion: HTTP 500"; check "server error shown in the flow" $? "$(screen | tail -4)"
prompt "use the tool"
sleep 2
has "$(screen)" "tool exec  echo tool-line-1" && has "$(screen)" "↳ 2 lines" && has "$(screen)" "tool-line-1 and tool-line-2"
check "tool call then answer" $? "$(screen | tail -8)"
prompt "think first"
sleep 2
tmux capture-pane -t "$T" -p -e | grep -q $'\e\[2mThe user wants'
check "reasoning is dimmed" $? "no dim escape before the reasoning"

echo "[5] messages sent during a run wait in a queue"
prompt "slow queue test"
sleep 1.5
prompt "hello queued"
prompt "think queued"
sleep 0.4
q=$(screen | tail -6 | head -2)
has "$q" "queued: hello queued" && has "$q" "queued: think queued"
check "queued messages shown above the input" $? "$q"
[ -z "$(screen | tail -4 | head -1)" ]; check "blank row between the queue and the input" $? "$(screen | tail -6)"
has "$(status_line)" "2 queued"; check "status bar counts the queue" $? "$(status_line)"
has "$(status_line)" "writing"; check "status bar shows the phase" $? "$(status_line)"
sleep 8
s=$(screen)
has "$s" "user hello queued" && has "$s" "user think queued" && has "$s" "two paragraphs" && ! has "$(screen | tail -4)" "queued:"
check "queued messages run in order, the queue empties" $? "$(screen | tail -8)"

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

echo "[7] /clear empties the screen, the scrollback keeps it, also during an answer"
prompt "slow before clear"
sleep 1.5
prompt "/clear"
sleep 0.4
s=$(screen)
! has "$s" "slow before clear" && has "$(status_line)" "writing" && [ "$(tail -3 <<<"$s" | head -1)" = ">" ]
check "cleared at once; the run and the panel go on" $? "$(tail -6 <<<"$s")"
has "$(history)" "user slow before clear"
check "what was on the screen is still in the scrollback" $? "$(history | tail -12)"
sleep 7
has "$(screen)" "watched" && ! has "$(screen)" "user /clear"
check "the answer goes on after the clear, no echo of /clear" $? "$(screen | tail -6)"

echo "[8] read-only shell commands run without the model"
requests() { curl -s "http://127.0.0.1:$PORT/stats" | python3 -c 'import json,sys; print(json.load(sys.stdin)["chat_requests"])'; }
before=$(requests)
prompt "ls"
sleep 0.6
prompt "cat notes.txt"
sleep 0.6
s=$(screen)
has "$s" "notes.txt" && has "$s" "line two" && has "$s" "no model call" && [ "$(requests)" = "$before" ]
check "ls and cat run at once, no model call" $? "requests $before -> $(requests); $(screen | tail -8)"
prompt "find the bug in notes.txt"
sleep 1
has "$(history)" "You said: [The user ran these commands" && has "$(history)" '$ ls  (1 line)' && has "$(history)" '$ cat notes.txt  (2 lines)'
check "the next prompt carries a compact record of them" $? "$(screen | tail -8)"

echo "[9] cd moves at once; the context follows the project at the next prompt"
b=$(history | grep -A3 "type /help")
[ -z "$(sed -n 2p <<<"$b")" ] && grep -qE "^[0-9:]{8} path ~/proj$" <<<"$(sed -n 3p <<<"$b")"
check "after the banner a blank row, then the starting directory as a path line" $? "$b"
tmux send-keys -t "$T" -l "cd ../ot"; tmux send-keys -t "$T" Tab; sleep 0.3
has "$(screen | tail -3 | head -1)" "> cd ../other/"; check "Tab completes the directory" $? "$(screen | tail -3 | head -1)"
tmux send-keys -t "$T" Enter; sleep 0.4
before=$(requests)
has "$(screen)" "path ~/other · project other:" && has "$(screen)" "starts" && [ "$(requests)" = "$before" ]
check "cd is immediate, says the project changes, no model call" $? "$(screen | tail -5)"
prompt "cd src"; sleep 0.3
prompt "ls"; sleep 0.5
has "$(screen)" "path ~/other/src" && ! has "$(screen)" "project src"
check "cd inside the same project does not change project" $? "$(screen | tail -6)"
prompt "first in other"; sleep 3
s=$(history)
has "$s" "context: ~/other · new session" && has "$s" "[The user is now in src/" && has "$s" '$ ls  ('
check "a prompt in another project switches the context" $? "$(tail -8 <<<"$s")"
prompt "cd ~/proj"; sleep 0.3
prompt "back home"; sleep 2
s=$(history)
has "$s" "context: ~/proj · resumed" && has "$s" "You said: back home"
check "going back resumes the first project's conversation" $? "$(tail -8 <<<"$s")"

echo "[10] markdown bold is drawn as bold"
prompt "bold please"; sleep 1
line=$(tmux capture-pane -e -t "$T" -p | grep "This is" | tail -1)
plain=$(screen | grep "This is" | tail -1)
[ "$plain" = 'This is very important and `a**b` stays; done.' ] && has "$line" $'\033[1mvery important' && has "$line" $'\033[1mdone'
check "** markers become bold, code keeps them" $? "$plain | $(cat -v <<<"$line")"

echo
echo "Results: $PASS passed, $FAIL failed"
[ "$FAIL" -eq 0 ]
