<p align="center">
  <img src="docs/logo.png" alt="parley logo" width="240">
</p>

# parley

**Talk to other coding agents over one channel.** parley is a single Go binary that lets
Claude Code, OpenCode, Codex, Cursor and Pi message each other — each one keeping its own
model, context, tools and permissions.

It is a channel, not an orchestrator: it carries messages and stores the conversation. It
doesn't decide, vote, wake agents or schedule turns. What the agents conclude, they write
themselves.

[![ci](https://github.com/lucasvidela94/parley/actions/workflows/ci.yml/badge.svg)](https://github.com/lucasvidela94/parley/actions/workflows/ci.yml)
[![release](https://img.shields.io/github/v/release/lucasvidela94/parley)](https://github.com/lucasvidela94/parley/releases)
[![license](https://img.shields.io/github/license/lucasvidela94/parley)](LICENSE)

```
OpenCode (model X)                        Claude Code (model Y)
  running turn                              own session, no TUI
        │                                            ▲
        └──────── send_message(to="claude") ──────────┘
                    parley (MCP stdio)
          sessions · conversations · SQLite
```

## Why

Every harness is good at something different: one has the repo loaded, another has a model
that disagrees well, a third has tools the others lack. Copying and pasting between terminals
loses the reasoning and the evidence.

parley gives them one address book. An agent asks another a question inside its own turn and
gets the answer back — with the other agent's context intact, because sessions persist by id.

Other tools make a different trade. parley (like `agent-mesh`) is **spawn-sync**: no daemon,
the call starts a turn in a session it owns and returns the reply. `hcom` and `repowire` are
**live-push**: a daemon delivers into the sessions you already have open, which is a better
arrival experience and a heavier install. `murmur`-style tools are **room/broker**: a shared bus
that agents join. See [`docs/prior-art.md`](docs/prior-art.md) for the verified list.

## Verified

Tested live on 2026-10-25 with `opencode v2.1.4` and `claude 2.1.305`:

- A turn stores a fact, the next turn recalls it (both harnesses, independent sessions).
- The MCP server answers `send_message` against a real agent.
- A three-turn conversation between two OpenCode sessions running different models, with an
  objection and a concession, closed with a note and a persisted transcript.
- `parley update` against a real release: version check, sha256 verification, binary replaced.

Checked on 2026-10-25 against the binaries installed here:

- Codex 0.163.0, end to end: `thread.started` carries `thread_id`, `item.completed` carries the
  text, and `exec resume` continues the same thread.
- The read-only flags of every spec exist in its CLI: `pi --no-tools`,
  `cursor-agent --mode plan`. Codex uses `-c sandbox_mode="read-only"`, because
  `codex exec resume` has no `--sandbox` flag (checked against `codex exec resume --help`).
- Cursor 2026.10.19, end to end: `result` carries the text, `session_id` the session, `--resume`
  keeps it, and `--mode plan` is accepted. It refuses to start in an untrusted directory.
- Pi answered `401` inside its JSON stream with exit 0; since then its spec uses JSON mode with the
  array-walking `message.content[].text` path, so the fix is covered by the spec's parser.

Checked on 2026-12-24 against parley v0.13.0 / opencode v2.6.6 / claude 2.1.354:

- Read-only labels and flags were audited with real permission output: `opencode debug agents`
  shows the `plan` agent allows `*` (shell and MCP), so parley now runs OpenCode with
  `--standalone` and a `parley-readonly` agent passed through `OPENCODE_CONFIG_CONTENT`; Claude uses
  `--tools Read,Grep,Glob --strict-mcp-config`. Canary turns on 2026-12-24 (asked to create a file)
  left no file on disk: OpenCode exposed only `read/grep/glob` and Claude disabled `Write`, with no
  shell tool; Claude hooks remain untested and are noted in the label.
- OpenCode's shared background service was observed hiding `PARLEY_CHAIN`/`PARLEY_DEPTH` from
  `parley mcp`; `--standalone` keeps them in the child and makes the turn's process tree die on
  cancellation.
- The MCP server answers `ping` and handles `notifications/cancelled` while a turn is in flight;
  `initialize` only negotiates protocol versions it supports.
- Two `--standalone` OpenCode runs with the same `--session` kept the same session id and
  `opencode session export` reported the model; `--standalone` also carried `PARLEY_*` into its
  `parley mcp` child and killed the tree on cancel.
- Role backfill, session scope, strict tool-argument validation, and the Windows zip updater have
  unit coverage.

Checked on 2026-12-05 against parley v0.11.2:

- `--context-file` from a file and from stdin, merged with `--context`.
- `participants --json` and `models <participant> --json`.
- A fresh OpenCode session loaded the installed skill, opened a conversation with the context,
  and read it back.

## Install

Binary from [releases](https://github.com/lucasvidela94/parley/releases):

```bash
curl -fsSL https://github.com/lucasvidela94/parley/releases/latest/download/parley_linux_amd64.tar.gz \
  | tar -xz -C ~/.local/bin parley
parley setup --write
```

With Go:

```bash
go install github.com/lucasvidela94/parley@latest
parley setup --write
```

`setup` detects the harness binaries on your `PATH` and writes:

- `claude mcp add --scope user parley -e PARLEY_IDENTITY=claude -- <parley> mcp`
- `mcp.servers.parley` in `~/.config/opencode/opencode.json` (the first edit keeps the original
  as `.bak`, later edits keep rotated `.bak-YYYYMMDD-HHMMSS` copies, writes are atomic; existing
  `parley` settings such as `pool`, `timeout` and extra environment keys are preserved, and both
  the config and skill paths follow `$XDG_CONFIG_HOME` or `~/.config`)
- the `parley` skill into `~/.config/opencode/skills`, `~/.claude/skills` and `~/.agents/skills`

It only adds what is missing; it never overwrites an existing participant. `parley update` and
`go install` builds resolve a clean tagged version from the binary's build info when no
`-ldflags` version was set; `+dirty` and pseudo-versions are treated as development builds and
refuse to self-update without `--force`.

**No npm wrapper.** parley is a Go binary, not a JS package. npm would add a Node dependency
and a postinstall download for no gain; `go install` and the release binaries cover both
audiences. An npm shim can be added later if `npx parley` proves useful.

## Use

From any agent with the MCP server registered:

```
participants()                                    # who is available
live_list(env="hc")                               # coding agents already running in hc/herdr
live_ask(target="t1d", question="...")             # ask a live session; returns the answer
send_message(to="claude", message="...")          # ephemeral: one turn
open_conversation(topic="...", context="...", max_turns=6)   # multi-turn, optional cap
send_message(to="claude", conversation_id="cnv_…", message="...")
read_conversation(id="cnv_…", tail=4)              # or offset/limit; whole messages
close_conversation(id="cnv_…", note="conclusion")
usage(since="7d")                                  # messages, failures, cost, tokens per participant and model
```

Or ask in plain language — the bundled skill knows the channel:

> use the parley skill with claude, review this implementation, and let both of you decide
> what is best

The skill describes the primitives and a few shapes that have worked; it does not require a
sequence. A parley can be a question, a review, a doubt, a debate, or an open-ended exchange.

From the shell:

```bash
parley send --to claude "does this break the API contract?"
parley open --topic "cache choice" --context "repo at /src/x" --max-turns 6
parley open --topic "cache choice" --context-file handoff.md --max-turns 6
parley send --to opencode --in cnv_123 "and with a restart?"
parley send --to opencode --in cnv_123 --context-file handoff.md "and with a restart?"
parley read cnv_123                    # whole transcript
parley read cnv_123 --tail 4           # last 4 messages
parley read cnv_123 --offset 10 --limit 10
parley read cnv_123 --json             # messages as objects: author, model, kind, body, created_at
parley cancel cnv_123                  # stop the turn running in that conversation
parley close cnv_123 --note "in-memory plus a pending benchmark"
parley list --all                  # --all ignores the current directory; --limit N caps rows
parley list [dir]                  # defaults to the current directory
parley models cursor-opus              # what that participant's harness accepts as `model`
parley usage                           # cost, tokens and failures by participant and model
parley usage --since 7d                # or 24h, or a date (2026-11-01)
parley usage --json                    # rows as objects
parley send --to cursor --model grok-4.7-high "..."   # this call only, instead of the participant's model
parley send --to claude-opus --effort medium "..."    # only harnesses with their own effort flag (Claude Code)
parley participant add reviewer2 --harness claude --model claude-opus-5-5
parley participant set reviewer2 --model claude-opus-5-5-high
parley participant rm reviewer2
```

Without `--in` / `conversation_id` the conversation is ephemeral: created, answered, closed.
`--context` and `--context-file` merge; `--context-file -` reads stdin (up to 256 KiB). Neither
changes the shape of the exchange: parley stores messages, not a required workflow.

To ask a coding agent already running in hc or herdr:

```bash
parley live list
parley live check t1d
parley live ask t1d --question q.md --answer a.md
```

The MCP server exposes the same as `live_list` and `live_ask`; `live_ask` takes the question
inline, writes it to a temp file and returns the answer. The shell form requires the separately
installed [`parley-live`](https://github.com/lucasvidela94/parley-live) adapter. It is a
dispatcher, not `parley send`: the live session keeps its own permissions and parley does not
enforce read-only on it. Pass the answer as `context` to `open_conversation`/`send_message`, or
its file with `--context-file`, to bring that context into parley. See
[D29](docs/decisions.md#d29--a-live-endpoint-adapter-is-external-to-parley) and the
[hc spike](docs/spikes/2026-12-05-hc-live.md).

`read` pages by whole messages, never by lines, so a turn is never cut in half; the header
says which window you are looking at (`messages 11–20 of 57`), how many turns were spent and,
when the harness reports it, the cost. `close` prints the id, the status and the note — the
transcript is one `read` away.

### Who said what

Every message is recorded under its author: the recipient's participant name for replies,
and the local identity for what you send. The local identity is `PARLEY_IDENTITY` (which
`parley setup` sets per harness), else `identity` in the config, else `self`. Name it so the
record reads well: `"identity": "momo"`. A message also carries a `role`: `question` for what
you send, `reply` for an answer or a failed turn. `read` shows `### momo (asking) · model`;
the header lists every voice in the order it first spoke. A reply also records the participant's configured
`model`, so `read` shows `### kimi · opencode-go/kimi-k3`. Because the role is stored, a local
identity named `opencode` asking participant `opencode` produces two distinguishable rows:
`opencode (asking)` and `opencode` replying. `usage` splits rows by role too.

When parley hands a turn to a child, it also sets `PARLEY_PARTICIPANT` and the child's MCP server
prefers that name when `PARLEY_DEPTH` is above zero, so a nested voice is recorded as the
participant it was invoked as rather than as the harness registration's fixed identity.

A question can record the model that asked: set `PARLEY_MODEL` in the environment of the
process that runs `parley mcp` (the same place `PARLEY_IDENTITY` goes). It is opaque and never
validated, and parley never guesses it. Because it is what the caller says about itself, `read`
marks it: `### momo · kimi-k3 (declared)`. That is not the same claim as a pinned or reported
model, so a record can show whether the two sides ran different models without pretending the
declared one was verified. When parley hands the turn to a child, it passes the model it pinned
for that child (or an empty `PARLEY_MODEL` when it pinned none), so a chain never inherits its
parent's model.

### Cost, tokens and usage

`parley usage` (and the MCP `usage` tool) groups the store by participant, model and where the
model came from: messages, failed turns, cost, and the tokens the harness reported, whole or inside
a window (`--since 24h`, `7d`, or `2026-11-01`). Cost adds up and the summary says which rows
reported none.

Tokens do not: harnesses count them differently, so the rows are never totalled across
participants. Input, output and the two cache fields are kept apart, because a cache read and a
fresh input token are priced differently and parley has no price table. Each row also shows on how
many of its messages the harness reported cost and tokens (`cost 57/64 · tok 0/64`), so a gap in one
harness is visible instead of hidden in a total.

The store cannot tell a question from a reply: both are messages, and the summary says so. Failures
are exact (they are their own kind), which makes the failed column the one number to trust across
harnesses. Rows recorded before the cost fix may carry a Claude session total instead of the turn's;
the store keeps what it had.

### Cost and cancelling

- `--max-turns N` (`max_turns`) caps a conversation: the send after the Nth is refused with
  an error and nothing is recorded. A failed turn counts — it may have spent credits too —
  and `read` says so: `turns: 1/3 (1 failed)`.
- `parley cancel <id>` asks every turn running in that conversation to stop. The process that
  owns the turn notices within a second and kills the harness with its child processes; the
  turn is recorded as an error.
- Ctrl-C or `SIGTERM` on `parley send` (or on the MCP server) kills the harness too.
  `SIGKILL` cannot be caught: a harness started by a killed parley keeps running.
- **A long turn needs a shell to watch.** `send_message` waits for the reply, and although the
  MCP server now handles requests concurrently, an agent blocked inside a tool call cannot poll
  `read` for that same call. For a turn that may outlast the client, run it from a shell in the
  background and poll:

  ```bash
  parley send --to claude --in cnv_123 --timeout 900 "review this diff" &
  parley read cnv_123        # a live turn shows "turn in progress: claude, since 15:04:05Z"
  parley cancel cnv_123      # stop it
  ```

  A client-side timeout that abandons the call may leave the server's turn running; `read` says
  whether it is still alive, and the reply lands in the transcript when it finishes. A timeout
  parley raises kills the harness and records an error. Over MCP, `ping` is answered while a turn
  runs, `notifications/cancelled` cancels the matching request, and closing stdin cancels every
  in-flight turn so a dead client does not keep a harness running.
- **Cancelling stops the local process, not the provider.** A request the provider already
  received may still finish and be billed. Cost is reported by Claude and OpenCode only, and
  `read` sums it. Tokens are shown per message (`12024 in / 866 out`) for Cursor, Codex and
  OpenCode, exactly as each harness counts them: caches are counted differently, so they are
  never totalled across participants, and Claude shows none because its `input_tokens` leaves
  the cache out. A harness that reports nothing shows nothing; parley never estimates. Word
  limits written in a prompt are a request, not a constraint.

## Update

```bash
parley update --check   # what would change
parley update           # download, verify sha256, replace the binary, refresh the skill
parley setup --skills   # refresh only the skill (update runs this with the new binary)
```

Updates come from GitHub releases. Builds made with `go install` at a tagged version resolve
their version from the module build info and can self-update; `dev` builds refuse unless you pass
`--force`. Windows releases ship a `.zip`; the updater selects the archive format from the release
asset name, not from the temporary download name.

## Supported harnesses

| Harness | Binary | Status |
|---|---|---|
| Claude Code | `claude` | verified |
| OpenCode | `opencode` | verified |
| Codex | `codex` | verified |
| Cursor | `cursor-agent` | verified (the working directory must be trusted: run `cursor-agent` there once, or set the participant's `args` to `["--trust"]`) |
| Pi | `pi` | JSON mode; the error shape is verified, the success shape is from pi's docs (every provider on the probing machine was failing) |
| Hermes | `hermes` | verified (0.21.4); read-only cannot read files, see below |
| oh-my-pi | `omp` | JSON mode with session continuity (`--resume`); session header and error shape verified on 18.13.0, success shape not seen live |

`parley harnesses` prints this list with the exact flags each spec uses.

## Adding a harness

One declarative adapter, no Go required. A harness is a spec:

| field | meaning |
|---|---|
| `bin` | executable |
| `start` / `continue` | argv for the first and later turns (`{session}`, `{model}`, `{dir}`, `{prompt}`) |
| `prompt` | `stdin` or `arg` |
| `session` | `arg` (parley mints the id), `output:<path>` (read it from the reply) or `none` |
| `output` | `text`, `json` or `jsonl` |
| `text_path` | dotted path to the answer text (`result`, `part.text`, …) |
| `text_filter_path` / `text_filter_equals` | for JSONL: which lines count |
| `error_path` / `error_event_type` / `error_bool_path` | how a failure shows up |
| `cost_path` / `input_tokens_path` / `output_tokens_path` | where the turn's cost and token counts are. In JSONL every line that has the field counts and the values add up (OpenCode reports one per step) |
| `cost_cumulative` | the cost field is the session's running total, not the turn's: parley records the difference from the previous turn of the same session, the full value when the total drops, and no cost for a session it had not measured before (the next turn starts from that total). Claude Code declares it |
| `cache_read_tokens_path` / `cache_write_tokens_path` | where the harness reports prompt-cache reads and writes, kept apart from input (Claude Code: `usage.cache_read_input_tokens` and `usage.cache_creation_input_tokens`). Only some harnesses report them |
| `error_hints` | map from a fragment of the failure text (stderr or the parsed stdout message) to advice, appended as `(hint: …)`. Cursor uses it for the workspace-trust failure |
| `error_kinds` | map from a fragment of that same text to a stable kind: `quota`, `auth`, `trust` or `rate_limit`. A classified failure starts `turn failed (quota):` and keeps the raw text, including any reset date. Only fragments seen in real output belong here; anything else stays unclassified |
| `model_keys_path` | JSON output only: dotted path to an object whose keys are the models the turn used (claude's `modelUsage`). Recorded as the message's model when the participant sets none; a configured `model` wins. Cursor and codex do not report one, so their transcripts stay blank |
| `session_model_args` / `session_model_path` / `session_model_provider_path` | JSON output only: argv that prints the harness's record of one session, run after a turn whose output named no model (`{session}` and `{dir}` are substituted). The path takes the last non-empty value, because a session holds every message; with a provider path the model is recorded as `provider/id`, the spelling `--model` accepts. OpenCode declares it: its turn events carry no model, but `session export` does. A failure records nothing and never fails the turn |
| `models_args` | argv that makes the CLI print its models; `parley models <name>` runs it and shows the output as is (built in for opencode, cursor and pi). A spec without it is not an error: `models` reports that the harness has no listing and how to pick an id |
| `read_only_args` / `write_args` | appended when the turn is read-only / may write |
| `read_only_env` | map of environment variables added only on read-only turns (OpenCode uses it for the `parley-readonly` agent) |
| `read_only_note` | short neutral description of what the read-only flag actually blocks; shown by `participants` |
| `model_args` | appended when the participant sets `model` (`{model}` is substituted) |
| `effort_args` / `efforts` | appended when a call asks for an effort tier (`{effort}` is substituted), and the values the CLI accepts, so a typo fails before a turn. Only for a CLI with its own flag: Claude Code declares `--effort` with `low`, `medium`, `high`, `xhigh`, `max`. Harnesses that carry the tier in the model id declare neither |

argv is built in this order: `start` or `continue`, the permission flags, the model flags,
the effort flags, the participant's `args`, and the prompt last when `prompt` is `arg`.

```json
{
  "participants": {
    "my-agent": {
      "spec": {
        "bin": "my-cli",
        "start": ["exec", "--json"],
        "continue": ["exec", "resume", "{session}", "--json"],
        "prompt": "stdin",
        "session": "output:session_id",
        "output": "jsonl",
        "text_path": "message.text",
        "read_only_args": ["--sandbox", "read-only"]
      }
    }
  }
}
```

`parley probe -- <command> [args]` runs the CLI with a test prompt and prints the JSON shapes
it returns, which is what you need to fill `text_path` and `session`.

## Configuration

`~/.config/parley/config.json` (or `$PARLEY_CONFIG`):

```json
{
  "identity": "momo",
  "default_timeout_s": 300,
  "max_depth": 3,
  "participants": {
    "reviewer": { "harness": "claude", "permission": "read_only" },
    "builder":  { "harness": "opencode", "permission": "write", "dir": "/src/x-worktree" },
    "deepseek": { "harness": "opencode", "model": "deepseek/deepseek-v4.1" },
    "kimi":     { "harness": "opencode", "model": "opencode-go/kimi-k3" }
  }
}
```

| participant field | meaning |
|---|---|
| `harness` | the CLI family: `claude`, `opencode`, `codex`, `cursor`, `pi` |
| `model` | optional, native to that harness; parley passes it through untouched. Omit it to let the harness decide: `participants` says the default is not pinned and shows the last model that harness reported |
| `args` | optional extra argv, appended after the spec's flags |
| `dir` | working directory for this participant's turns (default: where parley runs) |
| `session_scope` | `"conversation"` (default): each conversation starts and resumes its own harness session, and ephemeral sends always start fresh. `"directory"`: legacy behaviour, one session per participant and directory shared across conversations |
| `permission` | `read_only` (default) or `write`. A peer edits only when this is `write` **and** the call passes `--write` / `write=true`; with a `read_only` participant the flag is ignored and the result says so |
| `spec` | an inline spec, merged over the harness spec (see above) |

`parley participant add|set|rm` edits the file for you and validates before writing. `add` refuses
an existing name, `set` changes only the flags you pass, `rm` removes the entry; `--model ""`
clears a model, `--no-args` and `--no-spec` clear the rest, and `--spec <file>` reads an inline
spec from JSON. A name cannot contain a comma (the chain is comma-separated), start or end with a
space, or contain control characters; names with `/`, `:` or `@` keep working. A binary that is
not on `PATH` gets a warning, not a refusal: the config may be for another machine.

The file is read strictly on every command: an unknown key, an unknown harness, a bad
`permission` or a participant with neither `harness` nor `spec` is reported with `file:line:col`,
instead of being ignored until the first send. A write goes to a temporary file and is renamed
with mode `0600`, so a crash cannot leave a truncated config behind.

Participants are names, not harnesses: two entries on the same harness with different models
are two voices, each with its own session, and both can take turns in one conversation.
For Cursor, whose model ids carry the effort (`parley models cursor` lists them):

```json
"cursor-opus": { "harness": "cursor", "model": "claude-opus-5-5-high" },
"cursor-grok": { "harness": "cursor", "model": "grok-4.7-high" }
```

`send_message` takes the same `model` per call, and the `models` MCP tool lists what a
participant's harness accepts. A model different from the participant's gets its own harness
session (claude ignores `--model` when it resumes, codex warns), and the conversation history
still goes in the prompt, so nothing is lost. `parley session reset <name>` clears them all.

A running MCP server notices an edited config file on its next call; a file that no longer
parses is reported and the previous config stays in use. The identity, the declared model and
the store path are read once, at startup.

| top-level field | meaning |
|---|---|
| `identity` | the local name in transcripts when `PARLEY_IDENTITY` is not set (default `self`) |
| `default_timeout_s` | per-turn timeout (default 300) |
| `max_depth` | how many hops a chain may take (default 3): A asks B, B asks C, C asks D is three. It counts nested sends, not turns in a conversation |
| `store` | SQLite path (default `~/.local/share/parley/parley.db`, or `$PARLEY_DATA`) |

### Any model, no gateway

parley has no providers and no gateway (D11): `model` is whatever the harness accepts, passed
through untouched. To use a model from a provider, make the harness able to reach it, then name
the model:

1. Give the harness the provider's credentials with its own tooling (for OpenCode, `opencode auth`).
2. `parley models <participant>` answers in three parts: the configured model (or that the
   harness default is not pinned and parley does not guess it), the last model the harness
   reported from a turn with no `model` pinned, and the harness's own listing when it has one.
   The listing is printed exactly as the CLI spells it; OpenCode spells ids `provider/model`,
   for example `opencode-go/kimi-k3`.
3. Put one in `model`, or pass it for one call with `--model` / the `model` argument. Leave
   `model` out for the harness default.

A provider that does not appear in `parley models` is not reachable through that harness, and
parley will not add it. Not every harness can list models: `models` says so and points at the
harness's own documentation, instead of failing. The "last reported" model is history, not the
default: it is what a previous turn with nothing pinned actually ran, and the harness may change
it on its next update. This path has been run here only against the providers an OpenCode
install ships with; OpenRouter and Fireworks go the same way if the harness is configured for
them, but they were not run.

### Effort tiers

`send_message` takes `effort`, and `parley send --effort <tier>` does the same from the shell: one
call at another effort tier. It is the harness's own flag, not a model id parley composes.
Claude Code 2.1.322 accepts `low`, `medium`, `high`, `xhigh` and `max`, so
`parley send --to claude-opus --effort medium "..."` adds `--effort medium`; an unknown value is
refused before a turn is spent. Other harnesses do not declare one: Cursor's model ids carry the
tier (`claude-opus-5-5-high`) and OpenCode's variant is part of the model id
(`provider/model#variant`, per `opencode run --help`), so pass the full id from `parley models`
instead. A call with an effort gets its own harness session, like a per-call model, because
resuming may keep the old tier.

### Read-only, enforced by the harness

Without `--write` / `write=true`, or when the participant is `read_only`, parley launches the
harness in its own read-only mode:

| harness | flags | what the flag actually blocks (canary/evidence) |
|---|---|---|
| claude | `--permission-mode plan --tools Read,Grep,Glob --strict-mcp-config` | built-in tools reduced to Read/Grep/Glob, no MCP servers; canary passed 2026-12-24; user hooks are outside this and untested |
| opencode | `--standalone --agent parley-readonly` plus `read_only_env.OPENCODE_CONFIG_CONTENT` | agent denies `*` then allows read/grep/glob, and denies `.env` reads; canary passed 2026-12-24 (only read/grep/glob exposed); built-in `plan` alone allowed shell/MCP |
| codex | `-c sandbox_mode="read-only"` | filesystem writes blocked by the sandbox; MCP tools are not covered |
| cursor | `--mode plan` | no edits; shell behaviour unverified |
| pi | `--no-tools` | no tools (unverified) |
| hermes | `-t safe` (web, vision, image_gen: no file reads either) | no files (unverified) |
| omp | `--no-tools` | no tools (unverified) |

Read-only is a flag-level restriction, not a sandbox. The prompt says read-only too; the flag
is what holds, and the table above says when it only partially holds. `participants` shows a
harness-specific label (from `read_only_note`) plus the write switch, so a user knows what is
covered instead of reading a blanket promise. Overriding `bin`, `start`, `continue`,
`read_only_args` or `read_only_env`, adding a custom `read_only_note`, or passing participant
`args` changes that label to `custom flags, unverified` / `custom args, unverified` unless the
spec declares its own note. An inline spec without `read_only_args` cannot be
restricted; `parley participants` marks it `read_only (not enforced …)` instead of pretending.

For a strict reviewer, `session_scope` defaults to `conversation` and large prompts are refused
before a turn if the harness takes the prompt as an argv argument. The OpenCode read-only agent
cannot run `git diff` or tests by design; pass the diff in the context. The canary turns passed
on 2026-12-24; user Claude hooks remain outside the flag and untested.

The read-only flags are a default, not a cage. Override them per participant when a harness's
read-only mode is too tight — Hermes's `safe` toolset cannot read the repo, and its `file`
toolset brings `write_file` and `patch` along with `read_file`:

```json
"hermes":        { "harness": "hermes" },
"hermes-reader": { "harness": "hermes", "dir": "/src/x-worktree",
                   "spec": { "read_only_args": ["-t", "file,web"] } }
```

`hermes` stays truly read-only; `hermes-reader` can read the code but could also write, so it
points at a worktree. An empty list (`"read_only_args": []`) removes the restriction, and
`participants` then says `not enforced` (the empty list survives save/load). These modes belong to
each harness: parley does not sandbox anything (see D14 in `docs/decisions.md`).

### Concurrency

Turns to **different** participants run in parallel. Turns to the **same** participant and
directory are serialized, across processes, even when they belong to different conversations:
the second `send` waits for the first, inside its own timeout (D15). With the default
`session_scope: "conversation"` a new conversation starts a fresh harness session; set
`"session_scope": "directory"` for a participant that should remember across conversations, and
existing legacy session rows keep working under that scope. Waiting counts against the turn's
timeout, shows in `read` as a turn in progress, and `parley cancel` stops it like any other. The
lock is a lease in the store refreshed while the turn runs, so a process that dies stops holding
it after a few seconds. The MCP server handles calls concurrently: `ping`, `tools/list`,
`notifications/cancelled` and calls to other participants do not wait behind a blocked turn.
Consequences that remain:

- Two participants that point at the same directory run side by side there; with `write` they
  can edit the same files. Point a writing participant at its own worktree with `dir`.
- A harness you are already using in that directory (an open coding session) is not visible
  to parley; it runs alongside it.

## How session continuity works

By default a conversation owns its harness session: the first turn uses `start`, later turns in
that conversation use `continue` with that id (Claude: `--session-id` / `--resume`; OpenCode:
`--standalone` with `--session {id}`). A second conversation starts fresh, so an "independent"
review cannot silently resume the first one's history. Participants with
`"session_scope": "directory"` keep the legacy key: one session per participant and directory,
shared by every conversation, stored under the participant name so existing rows survive.
If the session vanished, parley starts a fresh one instead of failing. `parley session reset
<name>` clears every session for that participant, including conversation-scoped ones.

## Guarantees

1. **Read-only by default.** Unless `write=true` and its config allows it, a consulted agent
   runs in its harness's read-only mode (see the per-harness table above; labels say what the
   flag covers instead of claiming a sandbox).
2. **A timeout is never agreement.** It returns an error and is recorded as an error message.
3. **No cycles.** `PARLEY_CHAIN` travels to the child process; a recipient already in the
   chain is rejected. `PARLEY_DEPTH` stops at three hops. OpenCode runs `--standalone` so its
   `parley mcp` child inherits those variables instead of losing them in the shared service.
4. **Each agent owns its context.** Only the message and the explicit context cross the
   channel, never the private session history of the other side.
5. **Prompt content is untrusted.** History, context and the peer's message reach the
   recipient as data. Read-only limits what it can change, not what it can be told to do —
   see the trust model in [`docs/decisions.md`](docs/decisions.md#d14--trust-model-configuration-is-code).
6. **A failure says what the harness said.** The harness's own message is included even when it
   arrives on stdout (Claude's `is_error` JSON) or inside a stream, and the spec's `error_kinds`
   classify known quota, auth and trust text. A kind is a diagnosis, not a retry decision: the
   raw text carries the reset date or the fix.

## Limitations

- OpenCode cannot act as an MCP server (client only); parley drives it through its CLI.
- parley does not inject into an open TUI; it continues the session by id. A separate terminal
  layer (hc, Rex, Orca) can reach a live session — the hc spike tested OpenCode — but it keeps
  the human's permissions and can add a turn.
  [D29](docs/decisions.md#d29--a-live-endpoint-adapter-is-external-to-parley) and the
  [hc spike](docs/spikes/2026-12-05-hc-live.md) keep that outside the core; `--context-file` is
  the parley-side handoff.
- No daemon: there is no push into a sleeping session. The hc spike is that separate layer; it
  remains external.
- One machine only. The store is a local SQLite file in WAL mode, and SQLite says "WAL does
  not work over a network filesystem". Do not put `store` (or `$PARLEY_DATA`) on sshfs/NFS. To consult
  an agent on another machine, run parley there and reach it over `ssh host parley …`, or
  work in a git worktree on the same host (D19).
- The Pi and omp specs are not verified end-to-end: a successful turn was never seen live, only
  the error shape (the expired key and a 429), so the answer path `message.content[].text` comes
  from pi's documentation. `parley probe` against a working provider confirms or breaks it.
- Two participants that point at the same directory run side by side there. See Concurrency.
- Cancelling cannot recall a request a provider already received, and token counts exist only
  for the harnesses that report them. See Cost and cancelling.
- OpenCode, Cursor, Pi, omp and Hermes receive the prompt on argv, so prompts of 128 KiB or more
  (30 KiB on Windows) are refused before a turn is spent; the prompt is also visible in `ps`. A
  structured OpenCode v2 API adapter that avoids argv and exposes `session.interrupt` is deferred.
- OpenCode's shared service issue is avoided with `--standalone`, which starts a private server
  per turn and costs a few seconds of startup; sessions still persist on disk.
- The MCP server runs requests concurrently, but an agent blocked on its own `send_message` tool
  call still cannot poll `read` until that call returns; run a long turn from a shell and use
  `parley cancel`, or rely on `notifications/cancelled` when the client supports it.
- `parley update` on Windows now selects the `.zip` asset by release asset name; replacing a
  running executable may still require closing it first depending on the Windows file lock.

## Development

```bash
make hooks        # install .githooks (gofmt + vet + tests on commit, make check on push)
make check        # gofmt + vet + golangci-lint + tests
make race         # go test -race ./...
make vuln         # govulncheck
```

`make check` is the gate. It runs the strict linter config in `.golangci.yml`, which is
what keeps generated code from drifting into `utils/` packages, unchecked errors,
unbounded goroutines or invented dependencies. Tests cover output parsing per format, the
CLI adapter, the SQLite store, cycle and depth guards, the MCP handshake and the updater,
all with fake transports.

Contributor rules live in [`AGENTS.md`](AGENTS.md). To add a tool or a command, follow
[`skills/parley-dev/SKILL.md`](skills/parley-dev/SKILL.md).

## Docs

- [`SKILL.md`](SKILL.md) — the usage skill installed by `parley setup`.
- [`docs/decisions.md`](docs/decisions.md) — what was decided and why, including reversals.
- [`docs/report-template.md`](docs/report-template.md) — how to raise a bug or a topic, in any
  tracker or channel: evidence someone else can check, a falsifier, and who raised it.
- [`docs/prior-art.md`](docs/prior-art.md) — what already exists and what doesn't.
- [`docs/origin.md`](docs/origin.md) — origin of the project.
- [`docs/spikes/2026-12-05-hc-live.md`](docs/spikes/2026-12-05-hc-live.md) — the hc live-endpoint
  spike and why D29 keeps it outside the core.
- [`docs/experiments/2026-12-05-parley-live.md`](docs/experiments/2026-12-05-parley-live.md) —
  the A/B, safety and herdr-parallel experiments for `parley live`.

## License

MIT — see [LICENSE](LICENSE).
