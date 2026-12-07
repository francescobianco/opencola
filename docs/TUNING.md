# Tuning journal

Observations from watching OpenCola work through [OCP](OCP.md), with the
hypotheses they suggest and the experiments to settle them. Newest first.
Each entry records the setup, because numbers only mean something for a
given machine, model and engine configuration.

---

## 2026-12-07: first OCP session on qwen4-35b-a3b-yoga

**Setup.** llama.cpp `llama-server` on the same machine, model
`qwen4-35b-a3b-yoga` (35B MoE, 3B active, Q8_0), `-c 65536 -np 1`, flash
attention, MTP speculative decoding (`--spec-type draft-mtp
--spec-draft-n-max 1`), `--cache-ram 2048`.

### Measurements

| Lane | Prompt tokens | Cached | Generated | Prefill tok/s | Decode tok/s | Model call (s) |
|---|---|---|---|---|---|---|
| infer | 39 | 0 | 47 | 19 | 18.6 | 5.1 |
| predict | 91 | 0 | 5 | 50 | 13.8 | 7.6* |
| oracle | 76 | 0 | 1 | 47 | – | 9.6* |
| decide | 134 | 39 | 1 | 54 | – | 11.4* |
| task, step 1 | 428 | 0 | 26 | 118 | 20.8 | 5.1 |
| task, step 2 | 537 | 454 | 12 | 44 | 19.4 | 2.4 |

\* Includes waiting in the engine's queue: the four short jobs were sent
together.

The answers were right: the oracle said yes (0.996), decide picked
`read_test_output` (0.9997), predict named `provider/openai.go` (0.998).

### Observations

1. **One slot serializes the lanes.** With `-np 1` the engine runs one request
   at a time. The oracle needed about 1.6 s of compute but waited 9.6 s.
   Parallel lanes need parallel slots.
2. **Prefill, not decode, is the cost of short lanes.** An oracle answer is a
   single token (essentially free), but its 76-token prompt took about 1.6 s.
   This confirms the premise of [ORACLE.md](ORACLE.md): the oracle budget is
   prompt tokens.
3. **Small prompts prefill slowly.** Prefill speed rises with prompt size:
   19 tok/s at 39 tokens, about 50 at 76–134, 118 at 428. A per-request
   fixed cost seems to dominate small prompts.
4. **The task lane reuses its cache well.** In step 2, 454 of 537 prompt
   tokens came from the KV cache, thanks to the stable system prompt, the
   fixed tool order and the append-only conversation.
5. **Decode is about 19–21 tok/s** on a single stream.

### Hypotheses and next experiments

- **H1: more slots raise total throughput.** Restart the engine with
  `-np 4`, possibly with a unified KV cache (`--kv-unified`) so slots don't
  split the 64K context into 16K pieces. Measure the same four jobs sent
  together: total wall time and per-job queue time.
- **H2: oracle calls evict the task's KV cache with one slot.** Send an
  oracle between two task steps and compare `cached_tokens` of the next task
  call with and without it. `--cache-ram` may soften this by keeping prompts
  in host memory.
- **H3: a per-request fixed cost exists.** Time `infer` with prompts of 10,
  50, 100, 200 and 400 tokens and fit time = a + b·tokens. If `a` is large,
  batching several oracle questions into one prompt may beat separate calls.
- **H4: a shared oracle prefix gets cached.** Put stable material (system
  prompt, then the shared context) before the question and options, and send
  several oracles over the same context. Check `cached_tokens`.
- **H5: a small decision model helps on this machine.** Load a 0.5–1.5B model
  as a second engine, set `decision.url`, and compare speed and agreement
  with the main model on the same oracle set.
