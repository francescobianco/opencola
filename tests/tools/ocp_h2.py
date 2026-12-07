#!/usr/bin/env python3
"""H2: does a short lane between two task turns evict the task's KV cache?

With one engine slot, an oracle sent between two turns of the agent occupies
the slot with a different prompt. If the engine cannot restore the task's
prefix afterwards (llama.cpp keeps prompts in host RAM with --cache-ram), the
next task turn re-processes the whole conversation.

Two conditions, alternated to cancel drift:
  A  task turn 1, task turn 2
  B  task turn 1, oracle, task turn 2
For turn 2 we compare prompt tokens, cached tokens and model-call time.

usage: tests/tools/ocp_h2.py [path/to/opencola] [--rounds N] [--json out.json]
See docs/TUNING.md.
"""
import json
import os
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from ocp_bench import OCP  # noqa: E402

TURN1 = "Use read_file to read cmd/cli.go. Then reply with one line: how many top-level functions does it define, roughly?"
TURN2 = "Without using any tool, in one line: what does parseArgs in that file do?"
ORACLE = {"question": "Does a Makefile usually live in the repository root?"}


def task(oc, job_id, prompt):
    """Run a task; return its result and the usage of each model call."""
    oc.send("task " + json.dumps({"id": job_id, "prompt": prompt}))
    calls = []
    while True:
        k, p = oc.read()
        if p.get("id") != job_id:
            continue
        if k == "event" and p.get("type") == "call_end":
            calls.append({"seconds": p["seconds"], **p["usage"]})
        if k == "result":
            return p, calls


def run_condition(oc, name, n, with_oracle):
    oc.send("newsession")
    oc.wait_for(lambda k, p: k == "ok" and p.get("cmd") == "newsession")
    r1, calls1 = task(oc, f"{name}{n}-t1", TURN1)
    row = {"condition": name, "round": n, "turn1_ok": r1.get("ok"), "turn1_calls": calls1}
    if with_oracle:
        _, results = oc.run_group([("oracle", ORACLE)])
        o = results[0]
        row["oracle"] = {"answer": o.get("answer"), "seconds": o.get("seconds"), **o.get("usage", {})}
    r2, calls2 = task(oc, f"{name}{n}-t2", TURN2)
    first = calls2[0] if calls2 else {}
    row.update({
        "turn2_ok": r2.get("ok"),
        "turn2_text": (r2.get("text") or "")[:80],
        "turn2_first_call": first,
        "turn2_reprocessed": first.get("prompt_tokens", 0) - first.get("cached_tokens", 0),
    })
    return row


def main():
    args = sys.argv[1:]
    binary, rounds, out = "./opencola", 2, None
    while args:
        a = args.pop(0)
        if a == "--rounds":
            rounds = int(args.pop(0))
        elif a == "--json":
            out = args.pop(0)
        else:
            binary = a

    oc = OCP(binary)
    print("engine:", json.dumps(oc.ready.get("main")))
    for opt in ("main.thinking value false", "main.temperature value 0"):
        oc.send("setoption name " + opt)
        oc.wait_for(lambda k, p: k in ("ok", "error"))

    rows = []
    for n in range(1, rounds + 1):
        for name, with_oracle in (("A", False), ("B", True)):
            row = run_condition(oc, name, n, with_oracle)
            rows.append(row)
            print(json.dumps(row))
    oc.close()

    print("\nturn 2, first model call:")
    print(f"{'cond':4} {'round':5} {'prompt':>7} {'cached':>7} {'reproc':>7} {'secs':>6}")
    for r in rows:
        f = r["turn2_first_call"]
        print(f"{r['condition']:4} {r['round']:5} {f.get('prompt_tokens', 0):7} {f.get('cached_tokens', 0):7} "
              f"{r['turn2_reprocessed']:7} {f.get('seconds', 0):6}")
    if out:
        with open(out, "w") as fh:
            json.dump({"engine": oc.ready.get("main"), "rows": rows}, fh, indent=2)


if __name__ == "__main__":
    main()
