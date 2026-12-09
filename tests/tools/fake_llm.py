#!/usr/bin/env python3
"""A fake OpenAI-compatible LLM server with scripted, streamed answers.

For testing the TUI and the agent loop without a model. The scenario is
chosen by a keyword in the last user message:

  hello   a short answer
  think   reasoning first, then a multi-paragraph answer
  tool    a tool call (exec), then an answer that uses its output
  long    a long answer: 40 lines, a line wider than the terminal, code
  slow    a short answer, one word every 0.4 s
  error   HTTP 500
  (else)  echoes the prompt

Usage: fake_llm.py PORT [--delay SECONDS]   (delay between tokens, default 0.03)
"""
import json
import sys
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

DELAY = 0.03
if "--delay" in sys.argv:
    DELAY = float(sys.argv[sys.argv.index("--delay") + 1])

LONG = "\n".join(
    ["Here is the long answer, line by line:", ""]
    + [f"{i:2d}. item number {i} of the list" for i in range(1, 31)]
    + ["", "A very long line follows: " + " ".join(f"word{i}" for i in range(60)), "",
       "```go", "func main() {", "\tfmt.Println(\"hello\")", "}", "```", "", "End of the long answer."]
)


def words(text):
    """Split text into stream deltas that keep spaces and newlines."""
    out, cur = [], ""
    for ch in text:
        cur += ch
        if ch in " \n":
            out.append(cur)
            cur = ""
    if cur:
        out.append(cur)
    return out


class Handler(BaseHTTPRequestHandler):
    chat_requests = 0  # POSTs received, for tests that check no call was made

    protocol_version = "HTTP/1.1"

    def log_message(self, *a):
        pass

    def send_json(self, obj, code=200):
        body = json.dumps(obj).encode()
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self):
        if self.path.startswith("/v1/models") or self.path.startswith("/models"):
            return self.send_json({"data": [{"id": "fake-model"}]})
        if self.path.startswith("/props"):
            return self.send_json({"total_slots": 1, "default_generation_settings": {"n_ctx": 8192}})
        if self.path.startswith("/stats"):
            return self.send_json({"chat_requests": Handler.chat_requests})
        if self.path.startswith("/health"):
            return self.send_json({"status": "ok"})
        self.send_json({"error": "not found"}, 404)

    def do_POST(self):
        Handler.chat_requests += 1
        try:
            self.answer()
        except (BrokenPipeError, ConnectionResetError):
            pass  # the client stopped reading (an interrupted run)

    def answer(self):
        req = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        msgs = req.get("messages", [])
        last_user = next((m.get("content") or "" for m in reversed(msgs) if m["role"] == "user"), "")
        after_tool = msgs and msgs[-1]["role"] == "tool"
        key = next((k for k in ("hello", "think", "tool", "long", "slow", "error", "bold") if k in last_user.lower()), "")

        if key == "error":
            return self.send_json({"error": {"message": "scripted failure"}}, 500)

        reasoning, content, tool_call, delay = "", "", None, DELAY
        if key == "hello":
            content = "Hello! I am a fake model, answering from a script."
        elif key == "think":
            reasoning = "The user wants a considered answer.\nFirst I weigh the options.\nThen I answer."
            content = "After thinking, here is the answer.\n\nIt has two paragraphs, and this is the second one."
        elif key == "tool" and not after_tool:
            reasoning = "I should look at the files first."
            tool_call = {"name": "exec", "arguments": json.dumps({"command": "echo tool-line-1; echo tool-line-2"})}
        elif key == "tool":
            content = "The command printed two lines: tool-line-1 and tool-line-2. Done."
        elif key == "long":
            content = LONG
        elif key == "bold":
            # Markers split across chunks, as a tokenizer does.
            content = ["This is ", "*", "*very", " important*", "* and ", "`a*", "*b`", " stays; ", "**done**", "."]
        elif key == "slow":
            content = "This answer arrives slowly, one word at a time, so the screen can be watched mid-stream."
            delay = 0.4
        else:
            content = "You said: " + last_user

        if not req.get("stream"):
            if isinstance(content, list):
                content = "".join(content)
            msg = {"role": "assistant", "content": content}
            return self.send_json({"choices": [{"message": msg, "finish_reason": "stop"}],
                                   "usage": {"prompt_tokens": 100, "completion_tokens": len(content.split())}})

        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Cache-Control", "no-cache")
        self.send_header("Connection", "close")
        self.end_headers()

        def ev(obj):
            self.wfile.write(b"data: " + json.dumps(obj).encode() + b"\n\n")
            self.wfile.flush()

        n = 0
        for d in words(reasoning):
            ev({"choices": [{"delta": {"reasoning_content": d}}]})
            n += 1
            time.sleep(delay)
        for d in (content if isinstance(content, list) else words(content)):
            ev({"choices": [{"delta": {"content": d}}]})
            n += 1
            time.sleep(delay)
        finish = "stop"
        if tool_call:
            ev({"choices": [{"delta": {"tool_calls": [{"index": 0, "id": "call_1", "type": "function",
                                                        "function": {"name": tool_call["name"], "arguments": ""}}]}}]})
            ev({"choices": [{"delta": {"tool_calls": [{"index": 0, "function": {"arguments": tool_call["arguments"]}}]}}]})
            finish = "tool_calls"
        prompt = 120 + 40 * len(msgs)
        ev({"choices": [{"delta": {}, "finish_reason": finish}],
            "usage": {"prompt_tokens": prompt, "completion_tokens": n, "prompt_tokens_details": {"cached_tokens": prompt - 40}},
            "timings": {"prompt_n": 40, "prompt_ms": 80, "prompt_per_second": 500.0,
                        "predicted_n": n, "predicted_ms": n * delay * 1000, "predicted_per_second": round(1 / max(delay, 0.001), 1)}})
        self.wfile.write(b"data: [DONE]\n\n")
        self.wfile.flush()
        self.close_connection = True


if __name__ == "__main__":
    ThreadingHTTPServer(("127.0.0.1", int(sys.argv[1])), Handler).serve_forever()
