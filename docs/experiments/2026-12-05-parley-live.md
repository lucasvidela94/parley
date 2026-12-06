# parley live — experiments (2026-12-05)

Versions: parley v0.12.0, parley-live v0.3.0, hc 0.1.23, herdr 0.9.5.
All runs were local. No client data is included; the A/B answers are summarized,
not quoted.

## A/B: isolated rerun

The first A/B ran both arms through the same `claude` participant. Parley keys a
harness session by participant and directory, and Claude reports a cumulative cost
(D27), so B inherited A's history and B's recorded cost was a subtraction artifact.
Those first numbers (B at $0.0196) are invalid.

The clean run used two aliases, `ab-a` and `ab-b`, both pinned to
`claude-sonnet-5-5`, and reset their sessions between questions. Three questions,
same two contexts:

| Q | A: manual | B: live handoff | A answer | B answer |
|---|---|---|---|---|
| q1 | $0.1181 · 11.7 s | $0.1078 · 8.5 s | one-PR/product blocker | current names/prod state |
| q2 | $0.1149 · 9.6 s | $0.1106 · 11.2 s | eval/denominator | prod test of the new segments |
| q3 | $0.1156 · 9.7 s | $0.1089 · 9.3 s | no single PR with four causes | no renames without confirmation |

Context: **4,458 chars** (A) vs **1,064 chars** (B), 4.2x smaller. The spawn cost
and time, however, are within ~6% (B slightly cheaper/faster on average), not
proportional to the context. The model spends on reasoning and output as much as
on the prompt.

The live handoff itself took 22.9 s and wrote 1,091 bytes. For one question, the B
path is slower end to end (handoff + spawn, about 33 s) than A (about 10 s). The
handoff is reusable across questions, and A's manual context took the human time to
write before this run; that time is not in the table.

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

- **H1 (value)**: partially supported. Freshness is real; spawn cost and time are
  not proportional to the smaller context. `parley live` is a freshness tool, not a
  cost optimization. The live turn adds latency and a cost parley cannot see.
- **H2 (freshness)**: supported. In all three questions the A answer used the old
  state and B used the current one.
- **H3 (safety)**: supported for shell and working targets: nothing was typed and
  no answer file was created. Blocked/atomicity remain unproven live.
- **H4 (herdr)**: supported at this scale: two agents answered in parallel.

## Methodology lesson

Session continuity is per participant and directory. An A/B with one participant
sees the previous arm's history. Use separate aliases or `parley session reset`
between arms; otherwise the comparison is contaminated.

## Falsifier

Run ten real cases. Stop or narrow if the handoff does not improve the freshness
of the spawned answer, or if the human effort to produce the handoff exceeds the
manual context it replaces. Stop immediately on one unsafe write into a shell,
dialog or draft. The next unknown to test live is a blocked approval dialog,
followed by the check-to-type race.
