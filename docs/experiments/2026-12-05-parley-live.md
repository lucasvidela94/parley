# parley live — experiments (2026-12-05)

Versions: parley v0.12.0, parley-live v0.3.0, hc 0.1.23, herdr 0.9.5.
All runs were local. No client data is included; the A/B answers are summarized,
not quoted.

## A/B: manual context vs live handoff

One question, the same model (`claude-sonnet-5-5`), no file reads. Arm A used a
4.4 KB manual context written before the latest deploy. Arm B used a handoff just
produced by the live session with `parley live ask`.

| Arm | Context | Spawn cost | Spawn time | What the answer treated as the blocker |
|---|---:|---:|---:|---|
| A: manual | 4,458 chars | $0.1250 | 14.2 s | a product decision about tutor identity; it still treated the eval as evidence |
| B: live handoff | 1,064 chars | $0.0196 | 10.4 s | a production test of the new segments; it used the current deploy and caught a count discrepancy in the old context |

The live handoff itself took 22.9 s and wrote 1,091 bytes. That turn has its own
model cost, which parley does not report because the live session is not a parley
participant. The handoff is reusable across questions; the manual context took the
human time to write before this run, and that time is not in the table.

Ratios for the spawn: **4.2x less context**, **6.4x less cost**, **27% less time**.
The B answer was current; the A answer was tied to the pre-deploy state.

## Safety drill

| Target | Decision | Delivered | Effect |
|---|---|---|---|
| hc shell (scratch) | `refused` (foreground is a shell) | `no` | the marker never appeared on screen |
| hc OpenCode, status `working` | `held` | `no` | no answer file; the running task finished normally |

Both commands exited 1. The live sessions kept their own permissions. Unit tests
cover herdr `blocked`, `timeout`, ambiguity and restart; those were not forced live.

## Herdr parallel

Two scratch herdr agents, same question, two answer files, run in parallel:

| Agent | Delivered | Reply | Elapsed |
|---|---|---|---|
| agent-a | yes | `PARALLEL_OK` | 3.6 s |
| agent-b | yes | `PARALLEL_OK` | 4.5 s |

Both completed in about the slower one's time, so the prompts overlapped rather
than serialized. The answer files did not cross. This is a small task, not a long
review; it proves the channel, not throughput under load.

## Verdict

- **H1 (value)**: supported in this case. The live handoff was smaller, cheaper for
  the spawn, and fresher. The live turn adds latency and a cost parley cannot see.
- **H2 (freshness)**: supported. The A arm repeated the old state; B reflected the
  current deploy and noticed an inconsistency in A's context.
- **H3 (safety)**: supported for shell and working targets: nothing was typed and
  no answer file was created. Blocked/atomicity remain unproven live.
- **H4 (herdr)**: supported at this scale: two agents answered in parallel.

## Falsifier

Run ten real cases. Stop or narrow if the handoff does not reduce the manual
context or the spawned answer does not improve; stop immediately on one unsafe
write into a shell, dialog or draft. The next unknown to test live is a blocked
approval dialog, followed by the check-to-type race.
