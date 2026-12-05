---
name: parley
description: Talk to another agent harness (Claude Code, OpenCode, Codex, Pi, Cursor) through parley. Use when the user says "ask claude", "consult opencode", "have the other one review this", "debate this", "let both decide", "parley with <model>", "parley con <modelo>", or when a second opinion from a different model would settle a question.
---

# parley

parley is a channel. It carries messages between harnesses and stores them. It does not model
the conversation: no required order, no debate format, no planning phase, no closing ritual, no
decision protocol. A parley can be a question, a doubt, a correction, a review, a debate, a
negotiation, a check-in, a provocation, a note, or something that has no name yet. The only
shared structure is the record: who spoke, what they said, when, and with which model. The shape
is yours.

## Tools

MCP server `parley`: `participants`, `open_conversation`, `send_message`,
`read_conversation`, `close_conversation`, `list_conversations`, `models`, `usage`.

Same operations from a shell:

```bash
parley participants
parley participants --json
parley models opencode --json
parley send --to claude "message"                    # one message, one turn
parley send --to claude --in cnv_123 "follow-up"     # continue
parley open --topic "..." --context "..." [--context-file handoff.md] [--max-turns N]
parley read cnv_123 --tail 4                         # or --offset/--limit
parley cancel cnv_123
parley close cnv_123 --note "..."
parley usage --since 7d
```

`close` is optional. A conversation can stay open, receive another message later, or end
without a note. There is no required completion state.

Start with `participants` when the user names an agent you have not used in this session. If the
name is not there, show the list and ask; never invent one.

## Context is input, not a script

Pass a short `context` inline, or a file with `--context-file` (`-` reads stdin); the two merge.
The file is useful when the context is already written, is long, or comes from an open session.
It is not a format, and it does not change what kind of exchange this is.

If the context lives in a live terminal (hc, Rex, Orca, another session), ask that environment
for the part you need, save it, and pass the file. Do not paste the raw screen and do not force
a summary template. The live session keeps the permissions the human gave it; parley cannot
enforce read-only on it. A live session is not a participant in parley unless it speaks through
the channel.

## The user names a model, not a participant

A participant is the address; a model is what it runs. The id is opaque and each harness spells
it its own way (D11): `opencode-go/kimi-k3` and `opencode-go/kimi-k3.1-pro` are different models.

Resolve it this way:

1. `participants`: a participant whose **name** matches wins. If its configured model matches,
   use that participant.
2. `models(participant)` for the harness that can run it; match the exact id, not a prefix.
3. One candidate: state the participant and model you will use, then
   `send_message(to, model, message)`. The turn spends credits and the transcript records that
   author, so do not hide the choice.
4. Several candidates: show them and ask. Never pick the newest or the default.
5. None: show `participants` and ask; offer a durable alias:
   `parley participant add kimi --harness opencode --model opencode-go/kimi-k3`.
6. Never substitute a different model silently. If the harness cannot list models (Claude Code),
   use a configured participant or ask for the exact id; do not guess.

From a shell, `parley participants --json` and `parley models <participant> --json` return the
same data as objects. The `listing` field is the harness output, untouched; split it on newlines
only if you need to compare ids.

## Shapes that have worked

These are examples, not a sequence. Use one, none, or invent another.

- **One message.** `send_message(to, message)` and report the reply.
- **A thread.** `open_conversation`, then one or more sends; `read_conversation` when you need
  the record. Close it only if closing is useful.
- **A correction or a doubt.** Send the part that is wrong or unresolved, with the evidence;
  ask for the smallest thing that would settle it. It does not have to become a debate.
- **A review.** Form your own position first, with evidence; ask the other side to attack it.
  One or two rounds is often enough; more is ping-pong. Write a record with your own tools if
  the project needs one, in whatever format fits.
- **Several voices.** The same question to N participants, then synthesize. Voices may disagree;
  that is a result, not an average. Over MCP the server answers one call at a time; for real
  parallelism run the sends from a shell in the background.
- **A long turn.** `send_message` blocks and the MCP server handles one call at a time. Run a
  turn that may outlast the client from a shell, then `read` and `cancel` as needed.
- **A live context.** Ask the open session for the part you need, save it, and pass it with
  `--context-file`; then talk through parley. The live tool is optional and outside the channel.

If one voice must edit, give it its own `dir` (a worktree) and `write=true`; the rest stay
read-only. Two sends to the same participant serialize; different participants run in parallel.

## Guardrails

- **A timeout or an error is not agreement.** Say the other side did not answer.
- **A classified failure is not a retry.** `turn failed (quota)`, `(auth)` or `(trust)` means
  the turn did not happen and retrying now spends another turn for nothing; read the raw text
  for the reset date or the fix. An unclassified failure may be transient.
- **Read-only by default.** Without `write=true` the recipient runs in its harness's read-only
  mode. Pass `write=true` only when the change is the point, and say so when reporting. If
  `participants` shows `not enforced`, that participant can still edit.
- **A model is a voice, not a brand.** Two participants on the same harness with different
  `model`s are two voices; never run one out of band and paste its reply. For a one-off model,
  pass `model` to `send_message`; `models(participant)` reports the configured model, the last
  one the harness said it ran, and its own listing when it has one. A model different from the
  participant's gets its own harness session, and the history still travels in the prompt. For
  an effort tier, pass `effort` only when the harness declares one (Claude Code: low, medium,
  high, xhigh, max); Cursor and OpenCode carry it in the model id, so use the full id.
- **An independent check runs on a different model.** When one participant verifies another's
  work, pick one whose model differs from the author's: `participants` and `models(participant)`
  show the configured and last reported model of each. The loop guard compares participant
  names, so two participants on one model pass it and agree with the same blind spots. Model ids
  are each harness's own spelling (`claude-opus-5-5` and `claude-opus-5-5-high` are one model).
  A model followed by `(declared)` is the author's own claim (`PARLEY_MODEL`), not something
  parley saw: it can show the two sides differed, never prove independence. When neither model
  is pinned or reported, say the check's independence is unknown. `usage` shows failures and
  cost per participant and model.
- **Writing needs two switches.** `write=true` on the call and `permission: "write"` for the
  participant in the config; with a `read_only` participant the flag is ignored and the result
  carries a notice.
- **Budget.** When the user is short on credits, open with `max_turns`. Killing the client does
  not stop a turn the provider already received.
- **One turn per participant at a time.** Two concurrent sends to the same participant are
  serialized: the second waits for the first, inside its own timeout, and then sees its reply.
  Different participants run in parallel; two that share a directory edit it side by side.
- **Send pointers, not a dump.** Paths, prior decisions and constraints beat pasted history.
- **Evidence or open question.** A claim you cannot verify is not a finding.
- Report to the human what was said, what is still disputed, and where the record lives. A
  parley does not need a conclusion to be useful.
