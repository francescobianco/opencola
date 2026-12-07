#!/usr/bin/env python3
"""Benchmark OpenCola's lanes through OCP.

Drives `opencola --ocp`, sends groups of jobs at the same time and reports
wall time, per-job model time and aggregate decode throughput. Used to
compare engine configurations (for example llama.cpp -np 1 vs -np 4); see
docs/TUNING.md.

usage: tests/tools/ocp_bench.py [path/to/opencola] [--rounds N] [--json out.json]
"""
import json
import subprocess
import sys
import time

SHORT_JOBS = [
    ("oracle", {"question": "Is Go a garbage-collected language?"}),
    ("decide", {
        "situation": "A unit test fails right after we edited parser.go. We have not looked at the failure output yet.",
        "options": [
            {"id": "read_test_output", "description": "read the failing test output"},
            {"id": "revert", "description": "revert the edit to parser.go"},
            {"id": "rewrite", "description": "rewrite parser.go from scratch"},
            {"id": "ask_user", "description": "ask the user what to do"},
        ],
    }),
    ("predict", {
        "context": "Project layout: main.go, cmd/cli.go, cmd/input.go, provider/openai.go, agent/agent.go",
        "prompt": "Which file most likely defines the HTTP client that talks to the model? Reply with the path only.",
    }),
    ("oracle", {"question": "Does a Makefile usually live in the repository root?"}),
]

DECODE_PROMPTS = [
    "Explain how a hash map works, in detail.",
    "Explain how garbage collection works in Go, in detail.",
    "Explain how TCP congestion control works, in detail.",
    "Explain how a B-tree index works, in detail.",
]
DECODE_TOKENS = 128


class OCP:
    def __init__(self, binary):
        self.p = subprocess.Popen([binary, "--ocp"], stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                                  text=True, bufsize=1)
        self.send("ocp")
        self.wait_for(lambda k, _: k == "ocpok")
        self.send("isready")
        _, ready = self.wait_for(lambda k, _: k == "readyok")
        if not ready.get("connected"):
            sys.exit("opencola is not connected to a model")
        self.ready = ready

    def send(self, line):
        self.p.stdin.write(line + "\n")
        self.p.stdin.flush()

    def read(self):
        line = self.p.stdout.readline()
        if not line:
            sys.exit("opencola exited")
        keyword, _, rest = line.strip().partition(" ")
        return keyword, (json.loads(rest) if rest else {})

    def wait_for(self, match):
        while True:
            k, payload = self.read()
            if k == "error":
                print("error:", payload, file=sys.stderr)
            if match(k, payload):
                return k, payload

    def run_group(self, jobs):
        """Send all jobs at once; return (wall seconds, results by id)."""
        ids = []
        start = time.monotonic()
        for n, (lane, payload) in enumerate(jobs):
            job_id = f"{lane}-{n}-{time.monotonic_ns()}"
            ids.append(job_id)
            self.send(f"{lane} " + json.dumps(dict(payload, id=job_id)))
        results = {}
        while len(results) < len(ids):
            k, payload = self.read()
            if k == "result" and payload.get("id") in ids:
                results[payload["id"]] = payload
        return time.monotonic() - start, [results[i] for i in ids]

    def close(self):
        self.send("quit")
        self.p.wait(timeout=30)


def summarize(name, wall, results):
    gen = sum(r.get("usage", {}).get("completion_tokens", 0) for r in results)
    prompt = sum(r.get("usage", {}).get("prompt_tokens", 0) for r in results)
    failed = [r for r in results if not r.get("ok")]
    row = {
        "scenario": name,
        "jobs": len(results),
        "failed": len(failed),
        "wall_s": round(wall, 2),
        "job_s": [r.get("seconds") for r in results],
        "prompt_tokens": prompt,
        "generated_tokens": gen,
        "aggregate_decode_tok_s": round(gen / wall, 2) if wall else 0,
        "per_job_decode_tok_s": [r.get("usage", {}).get("decode_tok_s") for r in results],
        "answers": [r.get("answer") or (r.get("text") or "")[:40] for r in results],
    }
    if failed:
        row["errors"] = [r.get("error") for r in failed]
    return row


def main():
    args = sys.argv[1:]
    binary = "./opencola"
    rounds = 2
    out = None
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
    decode = lambda p: ("infer", {"prompt": p, "max_tokens": DECODE_TOKENS, "thinking": False})

    rows = []
    for r in range(rounds):
        for name, jobs in [
            ("short-lanes x4 together", SHORT_JOBS),
            ("decode x1", [decode(DECODE_PROMPTS[0])]),
            ("decode x4 together", [decode(p) for p in DECODE_PROMPTS]),
        ]:
            wall, results = oc.run_group(jobs)
            row = summarize(name, wall, results)
            row["round"] = r + 1
            rows.append(row)
            print(json.dumps(row))
    oc.close()
    if out:
        with open(out, "w") as f:
            json.dump({"engine": oc.ready.get("main"), "rows": rows}, f, indent=2)


if __name__ == "__main__":
    main()
