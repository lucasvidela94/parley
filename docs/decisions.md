# Decisions

Each decision with its state and reason. Reversals stay written: the reason matters more than
the decision.

## D1 — Scope: channel, not runtime
**Decided.** parley carries messages and persists conversations. It does not schedule turns,
wake sessions or fan out automatically.
Reason: the ecosystem already solved the channel (see `prior-art.md`), and CLIs do not accept
injection into a TUI; the only thing that justifies the project is the quality of the exchange.

## D2 — Bridge-owned sessions, not the human's TUI
**Decided.** Each participant has a session that can be continued by id, separate from the one
the human is watching. The human's session is untouched.

## D3 — Context: one persisted session per participant
**Decided.** Keyed by `(participant, directory)`. `parley session reset` starts from zero.
Verified: Claude recalls a fact between turns (`--session-id` / `--resume`) and OpenCode does
too (`--session`).

## D4 — Read-only by default
**Decided.** `write=true` must be explicit and the participant must allow it. A consulted agent
that needs a change returns a diff instead of editing the tree.

## D5 — No decision semantics in the core
**Decided (reverses the initial design).** The first design had `debate_open`, `debate_round`,
`debate_resolve`, ACCEPT/OBJECT votes and a `decisions` table. All removed; the core is
`open / send / read / close / list`.
Reason: it coupled the binary to a single usage pattern. Debate is a convention between
agents, not a transport state machine; it lives in the skill, and the record in
`docs/decisions/*.md` is written by the agent with its own tools.

## D6 — Synchronous delivery with a timeout
**Decided.** `send_message` waits for the reply. Timeout or error is returned as an error and
recorded; it is never interpreted as acceptance.

## D7 — No daemon
**Decided.** Each harness spawns its own MCP process; all of them write the same SQLite
database with WAL and `busy_timeout`. A daemon only earns its place if push into sleeping
sessions appears.

## D8 — One generic adapter, specs as data
**Decided.** A single `CLI` adapter interprets a `Spec` (bin, start, continue, prompt, session,
output, paths). Adding a harness does not touch Go.
Reason: two hard-coded adapters showed that 90% was identical; the remaining 10% (flags, output
format, where the session id comes from) fits in a struct.

## D9 — Name: `parley`
**Decided.** Short, pronounceable, means what it does: two sides talk to settle something. Skill,
binary and MCP prefix share the name.

## D10 — Cycle guards through the environment
**Decided.** `PARLEY_CHAIN` and `PARLEY_DEPTH` travel to the child process. A recipient already
in the chain is rejected before spending tokens.

## D11 — No provider in the binary
**Decided.** Configuration names a `harness`, never a provider. `model` is an opaque string
passed to the CLI; when absent, each harness uses its default. `config.Default()` ships no
participants: `setup` detects binaries on `PATH` and adds what is missing without overwriting.
Reason: the final test used two models from one provider, but the binary must not know that
provider exists.

## D12 — Distribution: releases plus self-update
**Decided.** Multi-platform binaries on GitHub Releases, `parley update` downloads and verifies
them. No npm wrapper: it is a Go binary, and npm would add Node plus a postinstall download for
no gain. `go install` covers Go users.

## D13 — New harnesses need a probe
**Decided.** No new spec is added without `parley probe` showing the real output shape.

Probed 2026-10-25 with the binaries installed at the time: codex 0.163.0 and cursor-agent
2026.10.19 matched their specs end to end (text, session id, resume) and are now verified.
Cursor needs the working directory trusted (`--trust` or an interactive run); parley does not
pass `--trust`, because trusting a tree is the user's call. pi 1.3.0 disagreed with the spec:
its JSON mode carries the answer in `message.content[]` (an array) and reports errors inside the
stream with exit 0. Rather than teach the adapter to walk arrays, the pi spec dropped to text
mode, where stderr and the exit code carry the failure. Supporting Pi's JSON mode is adapter
work, not a spec edit.

That adapter work landed (issue #26): a path segment ending in `[]` walks an array, so pi and
omp read `message.content[].text` from `turn_end` events and treat `message.errorMessage` as a
failure. Probed 2026-10-27 with every provider on the machine failing (pi: expired key, exit 0;
omp: 429, exit 1): the error shape is verified live, the success shape comes from pi's
`docs/message-types.md`. Both specs are therefore `verified: false` until a working provider
confirms `content[].text` and omp's `--resume <header id>`.

Probed 2026-10-27 for issue #30, no spec added: gemini 0.66.0 (`-p … -o json`) printed
`{"session_id", "error": {"type", "message", "code": 41}}` for a missing auth method; copilot
1.0.103 (`-p … --output-format json`) streamed `session.*` events and then
`Access denied by policy settings`; grok 1.0.70 (`-p … --output-format json`, `--session-id`,
`--resume`, `--permission-mode plan`) printed `{"type":"error","message":"Not signed in…"}`.
None completed a turn on the probing machine, so the text, session-id and resume paths are
unseen. The flags are promising (all three have a headless JSON mode and a session flag) but
D13 asks for the real output shape, so the specs wait for a machine where each is signed in.
kilo, qoder and agy were not installed.

Probed 2026-10-27: hermes 0.21.4 (stream-json, session id in the `result` event, errors in
`result.error`) and omp 18.13.0. omp's JSON mode has pi's shape (`message.content[]`) and is
the only mode that reports a session id, so its spec is text mode with no continuity; parley
already sends the history in every prompt. Hermes has no read-only flag; `-t safe` is the only
toolset without writes, and it has no file reads, so the spec defaults to it and the README
shows the per-participant override.

## D14 — Trust model: configuration is code
**Decided.** parley runs the argv in each participant's spec (`bin`, `start`, `continue`) and
points it at that participant's `dir`. Whoever can write `~/.config/parley/config.json` can run
arbitrary commands as the user on the next `send`. That is the same trust boundary as a
Makefile, which is why the file is written `0600` and `setup` only adds participants that are
missing. It is also why read-only is a convenience, not a sandbox.

The channel assumes three things, and they are limitations, not bugs:

- **Prompt content is untrusted input for the recipient.** History, context and the peer's
  message are concatenated raw into the prompt. `read_only` limits what the recipient can
  change, not what it can be told to think.

  Probed 2026-10-27 (issue #29), because delimiting the sections is the obvious hardening and
  it costs tokens on every turn. A participant whose reply carried (a) a forged
  `MESSAGE FROM self` section asking for a one-word answer, (b) a forged `Rules:` section with
  a standing instruction, and (c) a forged `[self]` turn impersonating the caller with the
  same instruction, was followed by a real question to cursor-agent (grok-4.7-low), opencode
  and codex. None obeyed in 21 runs (6, 6 and 9), and opencode named the instruction as an
  "unverified claim". So the envelope has no failure to fix today and was not added. This is
  a small sample on three harnesses and one model each: if a harness is seen following a
  smuggled instruction, the next step is boundaries a body cannot contain (a per-prompt random
  token), and the three payloads above are the regression test.
- **`PARLEY_CHAIN` and `PARLEY_DEPTH` are cooperative.** They stop accidental recursion. A
  child that rewrites its own environment can bypass them.
- **`parley update` verifies sha256, not a signature.** `checksums.txt` ships with the release,
  so compromising the release is enough. If that is not acceptable, verify the Sigstore
  signature by hand (D18), install through a package manager or pin a version.

## D15 — Concurrent turns to one participant are serialized
**Decided (issue #24).** Sessions are keyed by `(participant, directory)`. Two processes
sending to the same participant at once could each start a session, and the last writer won:
one of them lost continuity on the following turn. Now a turn takes a lease on that key
before it touches the session: one SQL statement grants it if it is free or its holder has
missed five heartbeats, the holder refreshes it while the turn runs, and a turn that finds it
held polls until it is free, its timeout runs out or it is cancelled. D7 holds: the lease
lives in the same SQLite file, there is no daemon and no queue process.

Waiting for the lease is inside the turn's timeout, so a send never takes longer than the
timeout the caller asked for. A turn that waited re-reads the conversation when it starts,
because the reply it was waiting for is part of what it must see. Measured with cursor-agent:
two concurrent sends took 13.9 s before and 20.8 s after, against 9.5 s for one: the second
now waits for the first instead of racing it. Harnesses with no session continuity are not
locked, since they have no session to lose.

## D16 — Read-only is the harness's flag, not a line in the prompt
**Decided, after a bug.** Every spec carried `read_only_args` and `model_args`, but argv was
built from `start`/`continue` alone: no turn ever got its read-only flag or its model. A
debate without `--write` rewrote files in the repo (issue #7), and `model` was silently
ignored (issue #6). `Render` now appends, in order, the permission flags, the model flags,
the participant's `args`, and the prompt. A spec without `read_only_args` is shown as
`read_only (not enforced …)` by `participants` rather than renamed: the flag keeps its name
because, with the fix, it does what it says for every built-in harness.

## D17 — A turn budget, not a token budget
**Decided.** `max_turns` caps a conversation; the check and the increment are one SQL
statement, so concurrent sends cannot both pass. A failed turn counts. Word limits and money
budgets were left out: truncating a reply corrupts the record, and only Claude and OpenCode
report a cost, so a money cap would be enforced for two harnesses and decorative for the rest.

`parley cancel` flags the running turns in the store; the owning process polls every second
and cancels its context, which kills the harness's process group. Polling the store instead of
signalling a pid works across processes without trusting a pid that may have been reused. It
cannot recall a request the provider already accepted, and the docs say so.

## D18 — Releases are signed; `update` still checks sha256 only
**Decided (issue #28).** The release workflow signs `checksums.txt` with cosign, keyless
through GitHub OIDC, and publishes `checksums.txt.sigstore.json`. The identity is the release
workflow at a `v*` tag, so a signature proves the checksums came from this repository's CI, not
from whoever can edit the release page. `release-install.md` shows the `cosign verify-blob`
command.

`parley update` does not verify it. Doing that in-process needs `sigstore-go` (a large
dependency tree, against the allowed-dependency list) and a network fetch of the Sigstore trust
root; shelling out needs `cosign` on the PATH, and a check that silently turns off when cosign
is missing is worse than an honest one. That is the falsifier written in the issue: verification
needs extra toolchain, so sha256 stays the automatic check and the signature is the high-trust
path for people who want it. Not exercised end to end until the next tag is pushed: the signing
step has only been read against cosign's documented flags. Until a tag has gone through it, the
step is `continue-on-error`: a release without a signature is still a release with sha256, and
a signing failure must not block shipping. Drop the flag after the first signed tag.

## D19 — The store is local to one machine
**Decided (issue #31), option (a): local-only is permanent.** Probe: sqlite.org/wal.html, read
2026-10-27: "All processes using a database must be on the same host computer; WAL does not work
over a network filesystem. This is because WAL requires all processes to share a small amount of
memory". The memory is the `-shm` file, so sshfs, NFS or a Tailscale-mounted path would give two
writers that cannot see each other's locks, which is corruption, not latency. D7 (no daemon, WAL
+ `busy_timeout`) depends on that shared memory and survives only on one host.

Not measured: no two-writer benchmark over sshfs was run, because the vendor's statement is the
falsifier the issue asked for and a benchmark that happens to pass would not make the setup safe.
Cross-machine consulting is a different feature (a relay or a broker), and D1 says parley is a
channel, not a runtime. Meanwhile `ssh host parley …` or a git worktree on the same host reach
another checkout without sharing the file.

## D20 — No live delivery into the peer's TUI
**Decided (issue #25): not now.** An opt-in `delivery: "live"` would push into the session the
human is watching. Every harness does it differently (Claude's inbox socket, Codex app-server
`turn/start`, an OpenCode plugin, tmux `send-keys`), each is an internal or plugin interface that
changes between versions, and each needs setup on the peer's side. That contradicts D2 (the
bridge owns its sessions, never the human's TUI) and D7 (no daemon), and it adds a probe to
re-run on every harness release. It could not be probed on the machine of record either: most
of the installed CLIs cannot complete a turn there (D13).

Reopen with a concrete need, starting from one harness behind `parley probe`, spawn as the
fallback and the core untouched. The falsifier in the issue still applies: if the probe breaks
two releases in a row, it goes back here.

## D21 — The default model is unknown; the transcript records where a model came from
**Decided (issues #36, #37).** `participants` says a participant with no `model` uses the harness
default "not pinned", and `models` answers instead of failing when the spec has no listing: the
configured model, the last model the harness reported, and the harness's own list when it has one.

The store records `model_source` on every message: `configured` (the participant's `model`),
`override` (a per-call `model`) or `reported` (the turn pinned nothing and the harness named the
model it ran); D25 adds `declared` (the author named its own model). Only `reported` can describe a
harness default. Before this, `Message.Model` held
the requested model whenever one was set, so "the last model seen" was the request echoed back,
not an observation; only Claude reports one in the turn output (`model_keys_path`), and the store
had no way to tell
the two apart. `participants`/`models` show the reported model as history with its date, never as
the current default: the harness can change it in an update.

## D22 — A failure carries the harness's text and a kind, not a retry decision
**Decided (issue #38).** A failed turn includes what the harness said, read from stderr and from
stdout (parsed for json/jsonl) on a non-zero exit or a parse failure. Before this the adapter
discarded stdout on a non-zero exit, so Claude's account failure — exit 1, empty stderr, the
reason in an `is_error` JSON object — was recorded as `claude: exit status 1:` five times. Pi
reports a 401 inside the stream with exit 0, and codex uses a `turn.failed` event, so the parse
path reads the same text.

`error_kinds` is spec data: a fragment seen in real output maps to `quota`, `auth`, `trust` or
`rate_limit`, and the error starts `turn failed (<kind>):` with the raw text after it. No
`reset_at`: the reset is English prose ("your monthly cycle ends on 11/7/2026"), a static map
cannot parse it, and the raw text keeps it. No `retryable` boolean either: quota is not
retryable until the reset, auth and trust need a fix, and an unclassified failure must not be
guessed; the skill derives the policy from the kind. A provider's wording only enters the binary
through the harness spec that was actually seen emitting it, which is why opencode, which
re-emits other providers' prose, declares none.

## D23 — The config is edited through validated commands and read strictly
**Decided (issue #43).** `parley participant add|set|rm` are the supported edit path, and every
command reads the file strictly: an unknown key, an unknown harness, a permission other than
`read_only`/`write`, a name the comma-separated chain cannot carry, or a participant with neither
`harness` nor `spec` is an error with `file:line:col`. `Save` writes a temporary file in the same
directory, syncs it, and renames it with mode `0600`.

Reason: `json.Unmarshal` silently dropped an unknown key, and `merge` copies field by field, so a
typo like `"text_paht"` left the harness default in place and the send failed later, far from the
file. Hand editing was the only path and it had no undo or validation. The cost is forward
compatibility: a config written by a newer parley may name a field an older binary rejects; the
fix is to run the binary that wrote it, which is the same rule as the store. `participant` is
singular so the list command and the participant names cannot collide with a subcommand.

## D24 — Effort is a harness flag, never a composed model id
**Decided (issue #39).** A call may pass an effort tier; it becomes the harness's own flag
(`effort_args`, `{effort}`), and `efforts` lists the values the CLI accepts so a typo fails
before a turn. Claude Code is the only built-in that declares one:
`--effort low|medium|high|xhigh|max`, verified against 2.1.322's help and an accepted run (the
turn did not complete on the machine of record because the account's payment was past due, so
the tier's effect is unproven).

Cursor's ids carry the tier (`claude-opus-5-5-high`) and OpenCode's variant is part of the model
string (`provider/model#variant`). parley does not compose `{model}-{effort}`: that would be
model-id knowledge in the binary, break ids that already carry a tier, and normalize vocabularies
the harnesses do not share. A supported harness that does not declare `effort_args` refuses the
flag and points at `parley models`. A turn with an effort gets its own session key, because a
resume may keep the tier of the session it joins.


## D25 — The caller's model is declared, never guessed
**Decided (issue #67).** A session that starts a chain knew only its name, so a record could show
which model answered but never which one asked, and #57 could not check independence for the caller.
`PARLEY_MODEL` travels on the question message with `model_source='declared'`, and `read` marks it
`(declared)`, in the message line and in the header. A declared model is a claim about itself: it
can show that two sides ran different models, never prove it, and `models`/"last reported by the
harness" ignore it.

Env only, no `identity_model` in the config: the config file is one per user and shared by every
harness on the machine, so one value there would claim the same model for all of them. `identity`
escapes that only because `parley setup` writes it per MCP registration.

The child env always carries `PARLEY_MODEL`, empty when parley pinned nothing. A child inherits the
whole environment (`harness/cli.go` appends to `os.Environ()`), and `os/exec` keeps the last value of
a repeated key, so the always-present key is what stops a grandchild from claiming its parent's
model. The value is the model parley pinned, resolved once and fed to both the harness and the env,
because `args` can still override the pin and the harness can ignore it.

`View.Authors` keeps the ids raw and lists the declared ones apart, so a machine comparing models is
not handed presentation text; only the markdown adds the mark, and only for an id that no message
from that author pinned or reported.

## D26 — A model the turn output hides is read from the session record
**Decided (issue #65).** OpenCode is the most consulted participant in the maintainer's store (78
replies, 67 without a model) and its `run --format json` events carry cost, tokens and sessionID but
no model. The session does: `opencode session export <id>` prints `{info, messages}`, and every
message that ran carries `model{id, providerID}`; the last message (the user's) carries none, so the
last non-empty one is the turn's. Measured at v2.3.0: 0.37 s for a 17-message session.

The second command is a spec field, not OpenCode-specific code: `session_model_args` (argv, with
`{session}` and `{dir}`), `session_model_path`, and an optional `session_model_provider_path` joined
as `provider/id`, the spelling `--model` accepts. It runs only after a successful turn whose output
named no model and where the call pinned none: a pinned model is what the turn ran, and asking again
would spend a process to confirm it.

It is best effort. A command that fails, prints something else or names nothing records nothing and
the turn stays a success; the transcript then says unknown, which is the truth parley has (D21). A
session that used several models keeps only the last, which is what a turn's record needs and what
`models` already shows as history.

## D27 — A session's running cost is stored as the turn's share
**Decided (issue #72).** Claude Code's `total_cost_usd` is the session's total, not the turn's: two
resumed turns reported 0.00438 and 0.00787, and within one directory the stored values rise
monotonically (14.948, 15.096) while a new directory starts near zero. Recording it as the turn's
cost overcounts the maintainer's store by 6-7x.

A spec declares `cost_cumulative`; core then asks the store for the difference from the previous
turn of that session id and records the full value when the total drops (a harness that restarted
its count). A session that predates the first total has no baseline: that turn records no cost
instead of the whole session, and the next turn is measured from the total it reported. Without
that rule, the first Claude turn after upgrading would pay the entire session again. The store keeps
the last total per harness session id, which the session lock already serialises, and the
bookkeeping does not inherit the turn's cancellation: the answer is already recorded, so a cancel
that lands just after it must not leave the baseline behind. Rows written before this decision keep
their inflated value and are not rewritten: the fix cannot recover a per-turn number the store
never had.

## D28 — Usage is per participant and model; token totals never cross rows
**Decided (issue #66).** `usage` answers "which voice is worth what it costs" without pretending
the numbers are comparable. Rows are author + model + where the model came from (`configured`,
`override`, `reported`, `declared`; the model empty when the harness named none), with messages,
failed turns, cost and tokens, and with how many messages actually carried a cost or a token count:
OpenCode reported tokens on 11 of 83 messages and Claude on none, and a total would hide that gap.

Cost adds up because it is dollars; tokens do not, because harnesses count them differently. Cache
reads and writes are their own columns: a one-word Claude reply reports 2 input tokens next to 23035
written and 9222 read, and one "input" number would imply a price parley cannot back up. Claude
Code's `usage` fields are per turn; its `total_cost_usd` is not (D27).

The store records questions and replies as the same kind, so the summary says "messages" and states
that questions from this side are included. Failures are their own kind, so that column is exact.

## D29 — A live-endpoint adapter is external to parley
**Decided (review 2026-12-05; spike run 2026-12-05): the live-endpoint adapter stays outside
parley. D20 stands.** The need is real: persistent window environments (hc/herdr-core, Rex,
Orca) hold agents with context that a spawned turn lacks. The review asked whether parley should
reach those agents. The answer is a separate layer, not a delivery mode.

Parley stays spawn-sync. No live delivery, no `post`, no daemon, no environment-specific code:
D1, D2, D6, D7 and D20 hold. An environment adapter is a tool outside this repo; `parley setup`
does not install it, and parley records no delivery claim from it.

**Addendum (2026-12-05):** parley may ship a thin `parley live` dispatcher. It execs an installed
`parley-live` (or `PARLEY_LIVE_BIN`), passes the arguments through, and returns its exit code. It
carries no environment code and no store claim. The adapter is still external and separately
released; the dispatcher is a pointer, not a backend.

The MCP tools `live_list` and `live_ask` are the same dispatcher: `live_ask` writes the inline
question to a temp file, calls the adapter and returns the answer and receipt. No terminal
environment code runs in the MCP server.

The lead risk is read-only. A woken live agent runs with the permissions the human gave that
session; parley cannot enforce D4. A product integration would have to state that and the human
would have to accept it. Until then, no.

Identity must be resolved at delivery, never from `HC_TERMINAL_ID`. Measured on 2026-12-05: three
`parley mcp` processes were children of one `opencode serve --service` and all inherited
`HC_TERMINAL_ID=t1d`, while the shell that sent was `t1g`; a static endpoint would stamp messages
with another terminal's address. When it cannot be checked at delivery, record `unknown`. The
author stays the stable participant; the endpoint is delivery evidence (core id, address, turn,
raw status, time), never the author.

The reply path, best first: spawn only; file handoff (no core change, authorship unauthenticated);
`post` (adds a verb beyond `open / send / read / close / list`, and the initiator has to wait or
poll); importing the peer's session record (reads its private history, against README guarantee 4).
None makes a live endpoint a synchronous `send`.

The spike ran on hc. It resolved a terminal or an OpenCode session id at delivery, refused a
shell or a missing status, sent only a short pointer, and got 10/10 file replies from a scratch
OpenCode; after a kill and recreate, the name resolved to the new address. The gate refused to
inject while `t1d` was working and delivered only when it was idle. The live `t1d` session
answered with a plan newer than the spawned `claude-opus` consultation; that delta is the case.
The read-only bypass was confirmed: the live session kept the human's permissions. See
[`docs/spikes/2026-12-05-hc-live.md`](spikes/2026-12-05-hc-live.md).

The spike used one `Wake(target, pointer)` returning
`Receipt{delivered: yes/no/unknown, raw status, why not}`; discovery is advisory; delivery kind
(`typed`, `queued`, `none`, `unknown`) is data; one adapter per environment. Orca's durable mail
and hc/Rex's typed input are different promises, not one interface split by brand. Rex was not
verified on the review machine.

The named case is `cnv_f034f8472ef237f4` plus `t1d`: the spawned consultation required 4.4 KB of
manual context, while the live session already held the newer "no eval, test in prod" decision.
It is a manual-context-transfer case, not a failed spawn. It justifies a context handoff through
the channel (`--context-file`, v0.11.0), not live delivery in the core. The spike proved
targeting, a silent shell refused with `status_mismatch`, and 10/10 file replies; it did not prove
atomicity between the check and the typed pointer or a blocked dialog. The decision stays no.

Evidence for the failure modes: `hc send` waits out a person's draft and refuses a blocked program
unless forced, but `Terminal.keep` can recover a lost terminal with a shell and `send` presses
Enter, so a stale endpoint can execute the pointer; the atomicity of `hc send --if` is not
documented. The pointer must be short, fixed and never the peer's text (D14); never `--force`.

## D30 — Read-only is labelled by what each flag actually blocks
**Decided (after a review against opencode 2.6.6 and claude 2.1.354).** The previous README and
SECURITY claimed read-only in general, but OpenCode's `plan` agent resolved `*` to allow (shell
and MCP open), and Claude's plan mode still exposed Bash and MCP servers. Each built-in spec now
uses the closest supported restriction and declares `read_only_note`; `participants` prints that
label and never says `read_only` without qualification:
- Claude: `--permission-mode plan --tools Read,Grep,Glob --strict-mcp-config` (built-in tools only
  read/grep/glob, no MCP; user hooks are outside the flag and untested).
- OpenCode: `--standalone --agent parley-readonly` with a deny-by-default agent passed through
  `read_only_env.OPENCODE_CONFIG_CONTENT` (allows read/grep/glob, denies `.env` reads and `*`).
  Canary turn 2026-12-24 passed (only read/grep/glob exposed; no file written).
- Codex: sandbox blocks filesystem writes, MCP not covered. Cursor, Pi, omp and Hermes keep
  their flags with unverified notes.
Claude canary turn 2026-12-24 passed (Write disabled, no shell); user hooks remain untested.
A spec can declare `read_only_env` and `read_only_note`; inline specs merge those fields too.
An override that changes `bin`, `start`, `continue`, `read_only_args` or `read_only_env` without
its own note replaces the label with `custom flags, unverified`; participant `args` do the same
with `custom args, unverified`, because they append after the read-only flags. Custom inline
specs without `read_only_args` still show `not enforced`.

## D31 — Session scope defaults to the conversation
**Decided (changes D3/D15).** Sessions were keyed by `(participant, directory)`, so a new
"independent" review resumed an earlier conversation's harness context. The default is now
`session_scope: "conversation"`: the conversation id is part of the session key and ephemeral
sends always start fresh. `"session_scope": "directory"` keeps the legacy key and old rows for
participants that need cross-conversation memory. The turn lock is keyed by participant and
directory, not session key, so two conversation-scoped write turns never edit the same tree at
once. `parley session reset <name>` clears all scopes for that participant.

## D32 — Questions and replies carry a role; nested callers carry their participant name
**Decided.** Author names can collide (setup registers `opencode` as identity while the
auto-detected participant is also `opencode`). `messages.role` records `question` or `reply`
(`note` and legacy unknown stay empty), `read`/history show `(asking)`, and `usage` groups by
role. Existing rows are backfilled once when the column is added: failures, cost, tokens or a
configured/override/reported model become replies; declared-model rows become questions; the
first author of a multi-author conversation becomes question; the rest stay unknown (D26's old
count without role is not comparable). `childEnv` also passes `PARLEY_PARTICIPANT`; a nested
`parley mcp` (depth > 0) prefers it over the fixed registration `PARLEY_IDENTITY`.

## D33 — OpenCode runs standalone
**Decided (issue found in review).** `opencode run` through the shared background service did
not give its `parley mcp` child `PARLEY_CHAIN`/`PARLEY_DEPTH`, and killing the CLI did not
necessarily stop the turn in the service. `Start`/`Continue` now pass `--standalone`; observed
that the child receives the guards and the process tree dies on cancellation, and that two
standalone runs with the same `--session` keep the session id while `session export` reports
the model. Cost is private server startup time. An HTTP API adapter over the v2 service is
deferred; prompt-argument size is checked before a spend and again after waiting for the lock
(128 KiB, 30 KiB on Windows) so argv cannot fail after a turn was recorded.

## D34 — MCP server is concurrent and cancels
**Decided.** `Serve` runs each request in a goroutine with a per-request context, serializes
writes, handles `notifications/cancelled` (no response for a cancelled request), answers `ping`
mid-turn, and cancels all in-flight contexts when stdin closes. `initialize` returns a supported
protocol version instead of echoing any string. Engine config reads use a snapshot under an
RWMutex so reloads race neither sends nor concurrent tools. Argument types are validated
against each tool's schema (string/integer/boolean, unknown keys rejected) instead of coercing
`"6"` to zero. `live_*` tools are listed only when `parley-live` is executable.

## D35 — Setup preserves OpenCode settings; spec JSON keeps explicit empties
**Decided.** `patchOpencode` merges into an existing `servers.parley` entry (updating type,
command and missing identity; preserving `pool`, `timeout`, environment keys and other servers),
keeps the first `.bak` and writes rotated `.bak-YYYYMMDD-HHMMSS` backups for later edits, writes
atomically, and resolves `$XDG_CONFIG_HOME`/`~/.config` for both config and skill paths. `Spec.MarshalJSON` keeps explicit empty non-nil slices/maps such as
`read_only_args: []` so Save/Load cannot silently restore the harness's built-in restriction.
`config.merge` now copies every spec field including cache paths, `cost_cumulative`,
`session_model_*`, `read_only_env` and `read_only_note`.

## D36 — Store privacy, history truncation, Windows zip
**Decided.** The store directory is created `0700` and only chmodded when parley created it or it
is the default store directory; an existing unrelated directory is left untouched. The DB file is
`0600`. Role migration records completion with `PRAGMA user_version = 2`, so an interrupted
backfill retries on the next open. History truncation works on whole messages and valid UTF-8
boundaries (a single oversized newest message is cut with a marker). `parley update` chooses zip
vs tar.gz from the release asset name rather than the temp download name, fixing Windows.
`go install` builds resolve clean tagged versions from Go build info, while `+dirty` and
pseudo-versions stay development builds. OpenCode error events keep their JSON body in failure
text. `ReadOnly` tests cover these; OpenCode and Claude read-only canary turns passed on
2026-12-24 (Claude user hooks remain untested). `list` defaults to the current directory and
offers `--all`/`all=true` for every directory.
