# Progressive code diffusion

> A second line of research for OpenCola, next to [AutoPrompt](AUTOPROMPT.md).
> The original notes, in Italian, are in
> [research/code-diffusion.it.md](research/code-diffusion.it.md).

**Idea.** Do not write an application from the first token to the last.
Materialize a rough version of all of it at once, cheaply, and let it converge
to a working state, guided by an error that a machine can measure. It borrows
the shape of image diffusion, not the mathematics: the model is an ordinary
autoregressive one, and the harness does the rest.

```
 requirements
     │  the model writes a specification, a few lines under a grammar
     ▼
 entity player name:text rating:int
 entity match white:int black:int result:text
 logic standings()
     │  a deterministic engine builds the module; functions are still empty
     ▼
 rough application ──► E = share of acceptance tests that fail
     ▲                      │
     │                      ▼
     └── one node rewritten: the function a failing test points at
         kept unless E grows, also when the application does not work yet
```

The first version must be nearly free. If the model generated it, we would
pay for wrong code and then pay again to correct it.

## From the notes to the code

| Notes | State |
|---|---|
| 2. Compact description, materialized by an engine | built, for entities with storage and named functions |
| 3. Error function | the share of failing tests; a program that does not compile, or lacks a function, fails its tests, so E_c and E_f are inside it, not weighted apart |
| 3. Partial progress is kept | built: the cumulative actions AutoPrompt still lacks |
| 4. Other sources for the first version (templates, fragments, small models) | one template |
| 5. Union with AutoPrompt | no: corrections rewrite a function, they do not use compact edits yet |
| 5. Program as a graph of nodes | a flat list of nodes: functions, and the specification itself |
| Database, user interface, deploy | no |

Run it with `opencola lab run diffusion`; `--task tournament` takes about two
minutes. Method and limits: `opencola lab show diffusion`. Results:
[LAB.md](LAB.md).
