---
name: parley
description: Carry any exchange to another coding-agent harness — a question, review, challenge, debate, doubt or decision. Use when the user wants another harness or model to answer, review, challenge or decide; "ask claude", "parley with <model>", "parley con <modelo>".
---

# parley

parley is a channel. It carries messages between harnesses and stores them. You choose the shape:
a question, a doubt, a correction, a review, a debate, a negotiation, a check-in, a provocation,
a note, or something that has no name yet. The record holds who spoke, what they said, when, and
with which model. That record is the only shared structure; the exchange is yours.

## Tools

MCP server `parley`: `participants`, `live_list`, `live_ask`, `open_conversation`, `send_message`,
`read_conversation`, `close_conversation`, `list_conversations`, `models`, `usage`.

Same operations from a shell:

```bash
parley participants
parley participants --json
parley models opencode --json
parley send --to claude "message"                    # one message, one turn
parley send --to claude --in cnv_123 "follow-up"     # continue
parley live ask t1d --question q.md --answer a.md   # live context (needs parley-live)
parley open --topic "..." --context "..." [--context-file handoff.md] [--max-turns N]
parley read cnv_123 --tail 4                         # or --offset/--limit
parley cancel cnv_123
parley close cnv_123 --note "..."
parley usage --since 7d
```

`close` is optional: close a conversation when closing helps; otherwise leave it open.

`live_list` and `live_ask` appear in the tool list only when `parley-live` is installed.

Use a name from `participants`. When the user's name is absent, show the list and ask.

## Context is data

Pass a short `context` inline, or a file with `--context-file` (`-` reads stdin); the two merge.
Use the file when the context is already written, long, or lives in an open session. It is input:
the shape of the exchange stays yours.

When the context lives in a live terminal (hc, Rex, Orca, another session), ask that environment
for the part you need, save it, and pass the file. Keep the raw screen out; ask for the part that
matters. The live session runs with the human's permissions; parley's read-only default stops at
the channel. A live session joins the channel only when it speaks through parley.

If the MCP server exposes `live_list` and `live_ask`, they are the short path:

```text
live_list(env="hc")
live_ask(target="t1d", question="Handoff en 3 bullets: estado, bloqueante, próximo paso.")
```

`live_ask` takes the question inline, writes it to a temp file, sends a short pointer and
returns the answer. Pass that answer as `context` to `open_conversation` or `send_message`.
The live session keeps its own permissions; this does not enforce read-only. The shell
fallback is `parley live ask <target> --question q.md --answer a.md`.

## Models

A participant is the address; a model is what it runs. The id is opaque and each harness spells
it its own way (D11): `opencode-go/kimi-k3` and `opencode-go/kimi-k3.1-pro` are different models.

Resolve a model the user names:

1. `participants`: a participant whose **name** matches wins; if its configured model matches,
   use that participant.
2. `models(participant)` for the harness that can run it; match the exact id, not a prefix.
3. One candidate: state the participant and model, then `send_message(to, model, message)`. The
   turn spends credits and the transcript records that author.
4. Several candidates: show them and ask. Pick from the list.
5. None: show `participants` and ask; offer a durable alias:
   `parley participant add kimi --harness opencode --model opencode-go/kimi-k3`.
6. A harness with no listing (Claude Code): use a configured participant or ask for the exact id.

A one-off model gets its own harness session; the history still travels in the prompt. For an
effort tier, pass `effort` only when the harness declares one (Claude Code: low, medium, high,
xhigh, max); Cursor and OpenCode carry it in the model id.

Two participants on one harness with different models are two voices; keep both in the channel so
the record shows who spoke. For an independent check, pick a participant whose model differs from
the author's: `participants` and `models(participant)` show configured and reported models. A
model marked `(declared)` is the author's own claim (`PARLEY_MODEL`); say it is unverified. When
neither model is known, say the independence is unknown. `usage` shows failures and cost per
participant and model.

## Shapes that have worked

These are examples. Use one, several, or invent another.

- **One message.** `send_message(to, message)` and report the reply.
- **A thread.** `open_conversation`, then sends; `read_conversation` when you need the record.
  Close it when closing helps.
- **A doubt or a correction.** Send the part that is unresolved or wrong, with evidence; ask for
  the smallest thing that settles it. A doubt can stay a doubt.
- **A review.** Form your own position first, with evidence; ask the other side to attack it. One
  or two rounds is often enough; stop when the disagreement is clear. Write a record with your own
  tools if the project needs one.
- **Several voices.** The same question to N participants, then synthesize. Voices may disagree;
  that is a result. The MCP server handles calls concurrently, but two sends to the same
  participant serialize; for real parallelism across participants you can also run the sends
  from a shell in the background.
- **A long turn.** `send_message` blocks. Run a turn that may outlast the client from a shell,
  then `read` and `cancel` as needed. Over MCP, `ping` answers mid-turn, the client can send
  `notifications/cancelled`, and closing stdin cancels in-flight turns.

If one voice must edit, give it its own `dir` (a worktree) and `write=true`; the rest stay
read-only. Two sends to the same participant in the same directory serialize; different
participants (or the same participant in different directories) run in parallel.

## Sessions and roles

A conversation starts a fresh harness session and resumes only within itself; ephemeral sends
start fresh. Participants configured with `session_scope: "directory"` keep one session per
directory shared across conversations. Use a fresh conversation for an independent review; use
a `directory`-scoped participant only when you want cross-conversation memory.

Questions are stored with role `question` and shown as `author (asking)` in `read` and history;
answers and failed turns are `reply`. `usage` splits rows by role too, so an identity named like a
participant does not merge questions and replies.

## Guardrails

- **A timeout is a failure to answer.** Say the other side did not answer; it is not agreement.
- **Read the classified failure.** `turn failed (quota)`, `(auth)` or `(trust)` means the turn did
  not happen; read the raw text for the reset date or fix. An unclassified failure may be transient.
- **Writing needs two switches.** The default is read-only; `write=true` on the call and
  `permission: "write"` in the config run the recipient in its harness's write mode. Pass it only
  when the change is the point, and say so when reporting. Read the label `participants` shows:
  it states what the read-only flag actually blocks per harness (some only block edits, not
  shell or MCP); `not enforced` means the harness has no read-only flag. Read-only is not a
  sandbox and user hooks or injected prompts may still act.
- **Large prompts.** Harnesses that take the prompt as a command-line argument refuse prompts of
  128 KiB or more (30 KiB on Windows) before spending a turn; pass a shorter context or split.
- **Budget.** When the user is short on credits, open with `max_turns`. A killed client leaves the
  provider's turn running and billed; closing the MCP client now cancels its in-flight turns.
- **One turn per participant.** Two concurrent sends to the same participant serialize: the
  second waits for the first, inside its own timeout, then sees its reply. Different participants
  run in parallel; two that share a directory edit it side by side. Session continuity follows
  `session_scope` (`conversation` by default; `directory` opts into shared memory).
- **Send pointers.** Paths, prior decisions and constraints; let the peer read.
- **Evidence first.** Ground every technical claim in `file:line`, a command, or tool output; state
  the rest as an open question.
- **Report the record.** Tell the human what was said, what is still disputed, and where the record
  lives. A parley can end open and still be useful.
