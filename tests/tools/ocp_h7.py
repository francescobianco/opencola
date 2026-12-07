#!/usr/bin/env python3
"""H7: do targeted reads cut the time of a question about one function?

The same question about one function of a large file, asked to two OpenCola
binaries (e.g. before and after the phase-4 tools). For each we report the
model calls, the tool calls, the new prompt tokens (prefill) and the time.

usage: tests/tools/ocp_h7.py OLD_BINARY NEW_BINARY [--rounds N]
See docs/TUNING.md.
"""
import json
import os
import sys
import time

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from ocp_bench import OCP  # noqa: E402

QUESTION = "What does the function parseArgs in cmd/cli.go do? Look at the code, then answer in two sentences."


def ask(binary, label):
    oc = OCP(binary)
    for opt in ("main.thinking value false", "main.temperature value 0"):
        oc.send("setoption name " + opt)
        oc.wait_for(lambda k, p: k in ("ok", "error"))
    start = time.time()
    oc.send("task " + json.dumps({"id": "q", "prompt": QUESTION}))
    calls, tools = [], []
    while True:
        k, p = oc.read()
        if p.get("id") != "q":
            continue
        if k == "event" and p.get("type") == "call_end":
            calls.append(p["usage"] | {"seconds": p["seconds"]})
        if k == "event" and p.get("type") == "tool_result":
            tools.append(f'{p["name"]}({p["bytes"]}B)')
        if k == "result":
            break
    wall = time.time() - start
    oc.close() if hasattr(oc, "close") else None
    new = sum(c.get("prompt_tokens", 0) - c.get("cached_tokens", 0) for c in calls)
    row = {"binary": label, "ok": p.get("ok"), "calls": len(calls), "tools": tools, "new_prompt_tokens": new,
           "generated": sum(c.get("completion_tokens", 0) for c in calls), "wall_s": round(wall, 1),
           "answer": (p.get("text") or "")[:160]}
    print(json.dumps(row), flush=True)
    return row


def main():
    args = sys.argv[1:]
    rounds = 1
    if "--rounds" in args:
        i = args.index("--rounds")
        rounds = int(args[i + 1])
        del args[i:i + 2]
    old, new = args[0], args[1]
    for n in range(rounds):
        ask(old, "old")
        ask(new, "new")


if __name__ == "__main__":
    main()
