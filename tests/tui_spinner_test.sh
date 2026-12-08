#!/usr/bin/env bash
set -euo pipefail

SELF="$(realpath "$0")"
ROOT="$(dirname "$(dirname "$SELF")")"
BINARY="${ROOT}/opencola"
REFERENCE="${ROOT}/tests/fixtures/reference"

TMUX_SESSION="opencola-test-$$"
TEST_HOME="$(mktemp -d)"

PASS=0
FAIL=0

cleanup() {
    tmux kill-session -t "$TMUX_SESSION" 2>/dev/null || true
    rm -rf "$TEST_HOME"
}
trap cleanup EXIT
trap cleanup INT

capture_visible() {
    tmux capture-pane -t "$TMUX_SESSION" -p
}

last_line_clean() {
    capture_visible | tail -1 | sed 's/[[:space:]]*$//'
}

full_text() {
    capture_visible | sed 's/[[:space:]]*$//'
}

start_tmux() {
    tmux new-session -d -s "$TMUX_SESSION" -x 80 -y 24
    sleep 0.3
}

# Tests exercise the native agent loop (the default mode); the legacy pilot
# (--freebuff) requires the freebuff CLI and a logged-in session.
send() {
    tmux send-keys -t "$TMUX_SESSION" "$@"
}

wait_for() {
    sleep "$1"
}

assert_contains() {
    local name="$1"
    local needle="$2"
    local haystack="$3"

    echo -n "  TEST  $name ... "
    if echo "$haystack" | grep -Fq "$needle"; then
        echo "PASS"
        PASS=$((PASS + 1))
    else
        echo "FAIL"
        echo "    Expected to contain: '$needle'"
        echo "    $(echo "$haystack" | head -c 120)"
        FAIL=$((FAIL + 1))
    fi
}

assert_not_contains() {
    local name="$1"
    local needle="$2"
    local haystack="$3"

    echo -n "  TEST  $name ... "
    if echo "$haystack" | grep -Fq "$needle"; then
        echo "FAIL"
        echo "    Expected not to contain: '$needle'"
        FAIL=$((FAIL + 1))
    else
        echo "PASS"
        PASS=$((PASS + 1))
    fi
}

assert_eq() {
    local name="$1"
    local expected="$2"
    local actual="$3"

    echo -n "  TEST  $name ... "
    if [ "$expected" = "$actual" ]; then
        echo "PASS"
        PASS=$((PASS + 1))
    else
        echo "FAIL"
        echo "    Expected: '$expected'"
        echo "    Actual:   '$actual'"
        FAIL=$((FAIL + 1))
    fi
}

###############################################################################
echo ""
echo "TUI Layout & Spinner Tests"
echo "=========================="
echo ""

cd "$ROOT"

# ============================================================================
echo "[1] Initial Layout"
start_tmux
send "env HOME=${TEST_HOME} ${BINARY} --no-detect" Enter
wait_for 1

VISIBLE=$(full_text)

assert_contains "Program renders OpenCola" "OpenCola" "$VISIBLE"
assert_contains "Banner main line" "OpenCola the coding agent for models on your machine" "$VISIBLE"

assert_contains "Banner author line" "by Francesco Bianco" "$VISIBLE"
assert_contains "Banner endpoint hint" "no model endpoint: set OPENAI_BASE_URL" "$VISIBLE"

STATUS_LINE=$(last_line_clean)
assert_eq "Status bar initial format" \
    " OpenCola v2.0.0  Provider: none  Model: none  Status: Disconnected" \
	"$STATUS_LINE"

# The prompt has a blank row above and one below, then the status bar.
PROMPT_LINE=$(capture_visible | tail -3 | head -1 | sed 's/[[:space:]]*$//')
BLANK_BELOW=$(capture_visible | tail -2 | head -1 | sed 's/[[:space:]]*$//')
BLANK_ABOVE=$(capture_visible | tail -4 | head -1 | sed 's/[[:space:]]*$//')
assert_eq "Initial prompt is third from the bottom" ">" "$PROMPT_LINE"
assert_eq "Initial blank row between prompt and status bar" "" "$BLANK_BELOW"
assert_eq "Initial blank row above the prompt" "" "$BLANK_ABOVE"

echo ""

# ============================================================================
echo "[2] Spinner Animation"
send "/spin" Enter
wait_for 0.3

# After 300ms (6 ticks) the frame should have changed from "..."
STATUS_LINE_AFTER=$(last_line_clean)
assert_contains "Spinner activated statusbar still has logo" \
    "OpenCola v2.0.0" "$STATUS_LINE_AFTER"

# The frame sits right after the logo, so a narrow terminal never cuts it.
echo -n "  TEST  Spinner frame advanced ... "
case "$STATUS_LINE_AFTER" in
    *"v2.0.0  "[.\|][.\|][.\|]"  "*"Status: Disconnected"*)
        echo "PASS  (line: '$STATUS_LINE_AFTER')"
        PASS=$((PASS + 1))
        ;;
    *)
        echo "FAIL  (spinner suffix not visible)"
        FAIL=$((FAIL + 1))
        ;;
esac

sleep 0.3

# After another 300ms, frame should have advanced again
STATUS_LINE_LATER=$(last_line_clean)
echo -n "  TEST  Spinner frame keeps advancing ... "
if [ "$STATUS_LINE_AFTER" != "$STATUS_LINE_LATER" ]; then
    echo "PASS  (changed: '${STATUS_LINE_AFTER##* }' -> '${STATUS_LINE_LATER##* }')"
    PASS=$((PASS + 1))
else
    echo "FAIL  (same frame: '${STATUS_LINE_AFTER##* }')"
    FAIL=$((FAIL + 1))
fi

send "/spin" Enter
wait_for 0.2

# After turning off, frame should be back to " - "
STATUS_LINE_OFF=$(last_line_clean)
assert_eq "Status bar after spinner off" \
    " OpenCola v2.0.0  Provider: none  Model: none  Status: Disconnected" \
    "$STATUS_LINE_OFF"

echo ""

# ============================================================================
echo "[3] Commands"
send "/help" Enter
wait_for 0.3

VISIBLE=$(full_text)
assert_contains "/help shows Available commands" "Available commands:" "$VISIBLE"
assert_contains "/help shows /connect" "/connect" "$VISIBLE"
assert_contains "/help shows /models" "/models" "$VISIBLE"

send "clear" Enter
wait_for 0.3

VISIBLE=$(full_text)
assert_not_contains "Clear hides startup banner" "OpenCola the coding agent for models on your machine" "$VISIBLE"
assert_not_contains "Clear hides credits" "by Francesco Bianco" "$VISIBLE"

# The prompt has a blank row above and one below, then the status bar.
PROMPT_LINE=$(capture_visible | tail -3 | head -1 | sed 's/[[:space:]]*$//')
BLANK_BELOW=$(capture_visible | tail -2 | head -1 | sed 's/[[:space:]]*$//')
BLANK_ABOVE=$(capture_visible | tail -4 | head -1 | sed 's/[[:space:]]*$//')
assert_eq "Clear prompt is third from the bottom" ">" "$PROMPT_LINE"
assert_eq "Clear blank row between prompt and status bar" "" "$BLANK_BELOW"
assert_eq "Clear blank row above the prompt" "" "$BLANK_ABOVE"

STATUS_LINE=$(last_line_clean)
assert_eq "Status bar after clear" \
    " OpenCola v2.0.0  Provider: none  Model: none  Status: Disconnected" \
    "$STATUS_LINE"

echo ""

# ============================================================================
echo "[4] Exit"
send "/exit" Enter
wait_for 0.3

VISIBLE=$(full_text)
assert_contains "Goodbye message on exit" \
    "Goodbye! Thanks for using OpenCola. See you next time!" \
    "$VISIBLE"

echo ""

# ============================================================================
echo "=========================="
echo "Results: $PASS passed, $FAIL failed"
echo "=========================="

if [ $FAIL -gt 0 ]; then
    exit 1
fi
