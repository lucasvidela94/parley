# Changelog

All notable changes to parley. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/)
and versions follow [Semantic Versioning](https://semver.org/) (before 1.0, a minor bump may change
behaviour). Dates are UTC, as GitHub shows them. Issue numbers refer to
[lucasvidela94/parley](https://github.com/lucasvidela94/parley/issues).

## [0.14.0] - 2026-12-24

### Fixed

- **Read-only claims now match what each flag blocks.** OpenCode runs `--standalone` with a
  deny-by-default `parley-readonly` agent (`read_only_env`), Claude exposes only
  `Read,Grep,Glob` with `--strict-mcp-config`; `participants` prints a per-harness
  `read_only_note` instead of a blanket promise.
- **Session scope defaults to the conversation**, so independent conversations cannot resume
  each other's harness session; `session_scope: "directory"` restores the legacy behaviour.
- **Questions and replies are recorded with a role**, so `opencode` asking participant
  `opencode` stays distinguishable in `read` and `usage`; nested callers use
  `PARLEY_PARTICIPANT`. Older rows are backfilled once.
- **MCP server handles requests concurrently**, answers `ping` mid-turn, honours
  `notifications/cancelled`, cancels turns on stdin EOF, and validates argument types.
- **OpenCode runs standalone** so `PARLEY_CHAIN`/`PARLEY_DEPTH` reach its MCP child and
  cancellation kills the process tree; prompts too large for argv are refused before spending.
- **`setup --write` preserves existing OpenCode `parley` settings**, keeps the first `.bak`,
  and uses the XDG config path; `config.merge` copies every spec field; empty
  `read_only_args: []` survives save/load.
- **Store files are private** (`0700` for the default/created dir only, `0600` DB);
  history truncation keeps valid UTF-8 and whole messages; Windows updater selects `.zip` by
  release asset name; OpenCode error events keep their event body; `go install` resolves clean
  tagged versions from build info and treats dirty/pseudo builds as dev; role migration is
  transactional and retries after an interruption; `setup` rotates backups and writes atomically.
- `list` defaults to the current directory and has `--all` (`all=true` over MCP); null
  optional MCP fields are treated as absent; a quick MCP request followed by EOF is allowed to
  finish before turns are cancelled; free-form read-only overrides show `custom flags/args,
  unverified`.

### Changed

- `live_list`/`live_ask` are listed only when `parley-live` is executable.
- Skill and docs updated for per-harness read-only scope, session scope, roles, prompt limits
  and MCP concurrency. OpenCode and Claude read-only canary turns passed on 2026-12-24.

## [0.13.0] - 2026-12-05

### Added

- **`live_list` and `live_ask` MCP tools.** The agent can list hc/herdr endpoints and ask one a
  question inline. `live_ask` writes the question to a temp file, calls `parley-live`, and returns
  the answer and receipt. The session keeps its own permissions; the tools are a dispatcher, with
  no terminal environment code or store claim in the MCP server.

### Changed

- **The skill prefers the live MCP tools.** `live_list`/`live_ask` are the LLM path; `parley live`
  remains the shell fallback. D29's addendum covers the MCP dispatcher.

## [0.12.0] - 2026-12-05

### Added

- **`parley live` dispatcher.** It execs a separately installed `parley-live` adapter
  (`list`, `check`, `ask`), passes the arguments through and returns its exit code. There is no
  environment code or store claim in the core; the live session keeps its own permissions. The
  skill points to it for context that lives in an open hc/herdr session; pass the answer with
  `--context-file`.

### Changed

- **D29 addendum.** The adapter stays external and is not installed by `parley setup`; parley
  may ship the thin dispatcher that points at it.

## [0.11.2] - 2026-12-05

### Changed

- **Tightened the skill.** Removed the duplicated live-context shape (the context section owns it)
  and merged the two write guardrails. No behavior change.

## [0.11.1] - 2026-12-05

### Changed

- **Sharpened the skill for agents.** Positive framing instead of a list of prohibitions, one
  `Models` section instead of two, a shorter description pointer, and example shapes rather than a
  sequence. No protocol: the skill leaves the shape to the exchange.

## [0.11.0] - 2026-12-05

### Added

- **Context from a file.** `open` and `send` take `--context-file <path>` (`-` for stdin, max
  256 KiB); it merges with `--context` and fails before a turn if the file cannot be read. The
  conversation stores the shared context, so `read` shows it. A live session's handoff can be
  passed without re-typing it.

### Changed

- **The skill no longer prescribes a workflow.** `SKILL.md` presents parley as universal
  communication: a question, doubt, correction, review, debate, negotiation, check-in, or
  something else. Its patterns are examples, not a sequence; `close` is optional and there is no
  "done when" gate. Context is input, not a format.
- **`send` and `open` accept flags after the message or topic**, like the other commands.
- **The hc spike report records the named case.** The live `t1d` daily review answered with a
  plan newer than the spawned `claude-opus` consultation; the gap is context version, not
  transport. `--context-file` is the parley-side fix.

## [0.10.1] - 2026-12-05

### Changed

- **Documented the hc live-endpoint spike** (D29). 10 of 10 file replies from a scratch OpenCode,
  a silent shell refused with `status_mismatch`, delivery-time targeting by session id, and the
  read-only bypass confirmed. No runtime change: live endpoints stay outside the core.

## [0.10.0] - 2026-12-05

### Added

- **JSON output for participants and models.** `parley participants --json` returns the local
  identity, every participant and the store; `parley models <participant> --json` returns the
  configured and last reported model plus the harness listing. The listing is the harness output,
  untouched: parley still does not parse model ids. An LLM can resolve a model to a participant
  without reading the prose form.
- **The skill resolves a model to a participant.** For "parley with kimi-k3" / "parley con
  kimi-k3", `SKILL.md` now says to check participant names, then `models`, state the resolved
  participant and model before spending a turn, ask when several or none match, and offer
  `participant add` for a durable alias. It never substitutes a model silently.

### Fixed

- **`--help` is not a participant.** `parley models --help` treated the flag as a participant name,
  and `parley participants --help` ignored it. Both now print usage and exit clean.

## [0.9.1] - 2026-12-05

### Fixed

- **The context opened with a conversation reaches the harness.** `open` stored the shared
  context, but `Send` built the prompt from the per-call context only, so the text never reached
  the recipient: the review that produced D29 saw a participant answer without it. The prompt now
  joins the conversation's context with the per-call extra context, and an ephemeral conversation,
  which stores the same text twice, sends it once.

## [0.9.0] - 2026-11-18

### Added

- **Usage by participant and model** (#66). `parley usage` and the MCP `usage` tool group the
  store by author and model over all time or a window (`--since 24h|7d|2026-11-01`): messages,
  failed turns, cost, and the tokens the harness reported, with a per-row count of how many
  messages carried them. Cost adds up; token counts do not, because harnesses count them
  differently. Claude's input, output and two cache fields are now recorded apart (a one-word
  reply reports 2 input tokens next to 23035 cached), and `read` shows them.

### Fixed

- **Claude's cost is recorded per turn, not per session** (#72). `total_cost_usd` is the session's
  running total, so every resumed turn stored the whole session's cost: the maintainer's store sums
  $435 where the turns add up to about $66, and two consecutive turns read 14.948 and 15.096. A spec
  flag (`cost_cumulative`) now tells core to record the difference from the previous turn of that
  session, and the full value when the total drops. Rows recorded before this fix are not corrected,
  and the first turn of a session that already existed records no cost: there is no baseline to
  subtract, so the next turn is measured from that total.

## [0.8.0] - 2026-11-18

### Added

- **OpenCode turns record the model they ran** (#65). Its turn events carry cost, tokens and a
  session id but no model, so 67 of 78 OpenCode replies in the maintainer's store had none. A spec
  can now name a second command (`session_model_args` plus a path) that reads the model from the
  harness's own session record; for OpenCode that is `session export`, which reports `provider/id`
  for the last message that ran. It runs only after a turn that named no model and pinned none, and
  it is best effort: a failure records nothing and never fails the turn.
- **The caller can declare the model it runs** (#67). `PARLEY_MODEL` goes on the question message
  with source `declared`, and `read` marks it `(declared)`, in the message line and in the header,
  so a reader can tell the caller's claim from a model parley pinned or a harness reported. Env
  only, no config field: the config file is one per user and shared by every harness on the machine,
  so a single value there would claim the same model for all of them. A child receives the model
  parley pinned for it, and an empty `PARLEY_MODEL` when it pinned none, because a child inherits
  the whole environment and an always-present key is what stops a grandchild from claiming its
  parent's model. `models` and "last reported by the harness" still ignore `declared`.

### Changed

- **The skill says an independent check needs a different model** (#57). The loop guard compares
  participant names, so two participants on one model look independent. The skill now says to
  verify with a participant whose model differs from the author's, and to say independence is
  unknown when neither model is pinned or reported. No same-model notice in core: in the
  maintainer's store, about 12 of 170 nested replies had a known model and no caller model was
  ever known, so an exact-match notice would almost never fire.

### Fixed

- **`cancel` reports the turn it cancels** (#64). `RequestCancel` flagged the live turns and then listed
  them, so a turn that saw the flag and ended in that gap left the list empty and `cancel` answered
  "no turn in progress" for a turn it had just stopped (5 of 600 races on `main`). The flag and the
  list are now one statement, and the turns are sorted by start time in Go because `RETURNING` has no
  `ORDER BY`. A regression test deletes the row as soon as it is flagged, the deterministic form of
  that race, and checks that a turn inserted first but started later is reported second.
- **Messages stay in order when two land in the same second.** `created_at` is RFC3339Nano text,
  which trims trailing zeros, so `…00.5Z` compared as *later* than `…00.51Z`; `read` could show a
  one-second burst backwards, and `models`/`participants` could pick the older reported model.
  Queries now sort by `julianday(created_at)` (and `julianday(started_at)` for running turns; the
  list `cancel` returns is sorted in Go since #64), which is chronological for both trimmed and
  untrimmed timestamps. A regression test inserts two
  messages 10 ms apart in the same second.
- **A turn that waited for a participant sees the reply it waited for** (#53). The session lock
  was released before the reply (or error) was recorded, so a waiting turn could take it in that
  gap and build its prompt without the previous answer. The lock is now held until the outcome is
  in the transcript. Staleness of a lease or running turn is its own setting (still 5 s), no longer
  derived from the poll interval, so tests that poll fast no longer lose a live lease under load.
  The lock is also released when a turn panics, and when a turn is cancelled at the moment it takes
  the lock (before, it stayed held until it went stale).
- **A live lease or running turn is never judged stale by string order** (#60). The staleness checks
  in `AcquireLock`, `RunningTurns` and `RequestCancel` compared RFC3339Nano text, so within one
  second a live lock could be handed to a second holder, or a live turn hidden or dropped. They now
  compare `julianday(...)`, like message ordering since #55.

## [0.7.0] - 2026-11-13

### Added

- Project logo (`docs/logo.png`), shown at the top of the README.
- **Prior art refreshed** (#32). `docs/prior-art.md` adds repowire, hcom and agent-mesh,
  verified against the GitHub API, and lists the stale ones with the reason; the README says
  where spawn-sync differs from live-push and room/broker tools.
- **The store is local to one machine** (#31). Documented as a permanent boundary (D19):
  SQLite's WAL does not work over a network filesystem, so the README says not to put the store
  on sshfs/NFS and points to `ssh host parley …` instead.
- **Signed releases** (#28). The release workflow signs `checksums.txt` with Sigstore (keyless,
  GitHub OIDC) and publishes `checksums.txt.sigstore.json`; the release notes show the
  `cosign verify-blob` command. `parley update` still checks sha256 only (D18).
- **Array paths** (#26). A spec path segment ending in `[]` walks an array and joins what it
  finds (`message.content[].text`); `error_bool_path` is true when any element is. Pi and omp
  now run in JSON mode, so a failure inside the stream (exit 0 with a 401) is an error instead of
  an empty reply, and omp regains session continuity through `--resume`. Both are marked
  unverified: only the error shape was seen live.
- **Model truth without guessing** (#36, #37). `models` no longer dead-ends when a harness has no
  listing command: it reports the configured model (or that the harness default is not pinned and
  parley does not guess it), the last model the harness reported from a turn with nothing pinned,
  and the harness's own list when it has one. `participants` shows the reported model as history
  too. The store records `model_source` (`configured`, `override`, `reported`), so a requested
  model is never presented as an observation (D21).
- **Participants are edited from the CLI, and the config is validated** (#43).
  `parley participant add|set|rm` write the file without hand-editing JSON; `set` changes only the
  flags passed and `--model ""`, `--no-args`, `--no-spec` clear fields. Every command reads the
  config strictly: an unknown key, harness or permission is reported with `file:line:col` instead
  of being ignored until the first send. Saves are atomic and `0600`, and a missing binary is a
  warning rather than a refusal (D23).
- **Effort per call, as the harness's own flag** (#39). `send_message(effort: …)` and
  `parley send --effort <tier>` run one call at another tier when the spec declares
  `effort_args`/`efforts`; Claude Code declares `--effort low|medium|high|xhigh|max` (2.1.322,
  flag and values verified, the turn unproven). An unknown tier or a harness with no effort flag
  is refused before spending a turn and points at `parley models`; parley does not compose
  `model-effort` ids. A tier gets its own session key (D24).
- **A recipe for a long turn** (#40). `send_message` waits and the MCP server answers one call at a
  time, so the skill and README now say to run a turn that may outlast the client from a shell in
  the background, poll `parley read` (a live turn shows "turn in progress") and stop it with
  `parley cancel`. No daemon and no async send: the channel stays synchronous (D6, D7).

### Fixed

- **An empty message no longer blames `--to`** (#42). `parley send --to claude ""` said
  `missing --to and message`; now it names the field that is actually missing
  (`empty message (--to claude)`), and `--to` is only reported when it is absent.
- **A failed turn shows what the harness said, and how to read it** (#38). The adapter discarded
  stdout whenever the exit code was non-zero, so Claude's account failure — exit 1, empty stderr,
  the reason in an `is_error` JSON object — arrived as `claude: exit status 1:` and was retried
  blindly. The reason now comes from either stream, inside the stream (pi, exit 0) and from
  `turn.failed` (codex) included. New spec field `error_kinds` maps text seen in real output to
  `quota`, `auth`, `trust` or `rate_limit`; a classified failure starts `turn failed (quota):`
  and keeps the raw text, reset date included. No date parsing and no "retryable" guess: the
  kind is a diagnosis, not a decision (D22).

## [0.6.0] - 2026-10-27

### Added

- **Usage per message** (#27). Cursor, Codex and OpenCode report their token counts and `read`
  shows them under each reply (`12024 in / 866 out`); `read --json` has `input_tokens` and
  `output_tokens`. New spec fields `input_tokens_path` and `output_tokens_path`; in JSONL every
  line with the field counts, so OpenCode's several steps per turn add up.
- **A recipe for several voices in the skill** (#33): the same question to N participants with a
  turn budget, run in parallel from the shell because the MCP server answers one call at a time
  (13 s against 28 s for three voices in one measured run), and how to synthesize disagreement.
- README: how to reach any model through a harness without a gateway (#34).
- **OpenCode cost.** OpenCode reports a cost per step; it is summed per reply and into the cost in
  the `read` header, which only Claude had.

### Fixed

- **Concurrent turns to one participant no longer race on its session** (#24, D15). Two `send`s
  to the same participant used to run at once and the last writer orphaned the other's session.
  The second now waits for the first, resumes the same session and sees the reply that arrived
  meanwhile. Turns to different participants still run in parallel. The wait is a lease in the
  store (no daemon), counts against the turn's timeout, shows in `read` as a turn in progress and
  can be cancelled with `parley cancel`. Harnesses with no session continuity (`omp`) are not
  serialized. Measured with cursor-agent: two concurrent sends took 13.9 s before and 20.8 s
  after, for 9.5 s alone.
- A text-mode harness (pi, omp) that exits 0 with an empty stdout is now an error, like the JSON
  harnesses, instead of being recorded as a reply (#35).

### Known limitations

- Tokens are shown exactly as each harness counts them and never totalled: harnesses account for
  caches differently. Claude shows none, because its `input_tokens` excludes cached tokens (2 next
  to 17079 cached in a real turn) and would understate the turn; its cost is still reported.

## [0.5.0] - 2026-10-27

### Added

- **Per-call model.** `send_message` and `parley send --model <id>` run one call with another
  model than the participant's (#18). The model is native to the participant's harness. A model
  different from the participant's gets its own harness session, because harnesses disagree on
  resuming one under another model (Claude keeps the old model, Codex warns); the conversation
  history still travels in the prompt, so no context is lost. `parley session reset <name>`
  clears those sessions too.
- **`models` MCP tool** with a `participant` argument: the same listing as `parley models`, for
  agents that need to pick a valid model (#19).
- **The transcript names the model that answered** when the participant has none configured
  (#20). New spec field `model_keys_path` reads it from the harness output. Only Claude reports
  it (`modelUsage`); Cursor, Codex and OpenCode do not, so their transcripts stay blank instead of
  guessing. A configured `model` always wins.
- **`read` shows a turn in progress**: `turn in progress: <participant>, since <time>` while a
  peer is answering (#21). Turns of a dead process are not listed.
- **Spec field `error_hints`**: advice appended to the error as `(hint: …)` when a failed command's
  stderr contains a given fragment (#17). Cursor uses it for `Workspace Trust Required`.

### Changed

- **`participants` says what writing needs** (#23). A `read_only` participant shows
  `(edits also need permission: "write" in the config)` and a `write` one shows
  `(a call must also pass write=true)`. Anything that matches the exact strings `read_only` or
  `write` in that output needs to match the prefix instead.
- **`send` reports an ignored `write=true`** (#23): when the participant is `read_only` in the config
  the result carries a notice (`(notice: …)` over MCP, `[notice: …]` on stderr, `notice` in
  `--json`). Before, the flag was dropped silently.
- **The peer prompt asks to read before claiming** (#22): read a relevant file before making a claim
  about it, and end with the files that were not read. Its effect on real consultations has not
  been measured.

### Known limitations

- Cursor cannot report workspace trust without running a model, so the problem is reported when the
  first turn fails, with the fix in the hint, not before it.
- `pi` and `omp` (text mode) accept an empty reply as an answer, unlike the JSON harnesses (#35).
- An override of the model on a harness that never reports its model is recorded as asked, not as
  verified.

## [0.4.0] - 2026-10-27

### Added

- **`parley models <participant>`** and the spec field `models_args`: run the harness's own model
  listing and print it untouched; parley never interprets model ids (#16). Built in for OpenCode
  (`models`), Cursor (`--list-models`) and pi (`--list-models`). The README now shows several
  Cursor models as separate participants.

### Changed

- **A running MCP server picks up an edited `config.json`** on the next call, so adding a participant
  no longer needs a reconnect (#13). A file that no longer parses is reported and the previous
  config stays in use. Identity and the store path are still read once at startup.
- **`read` counts failed turns**: `turns: 1/3 (1 failed)` (#15). A failed turn still counts toward
  `max_turns`: it may have spent credits, and refunding it would leave a retry loop on a broken
  harness unbounded.
- **Errors in the transcript keep up to 1400 characters** (they were cut at 300), so the remedy a
  harness prints at the end is no longer lost (#14).
- The Cursor spec notes explain the trust requirement: run `cursor-agent` once in the directory, or
  add `"args": ["--trust"]` to the participant (#14).

## [0.3.2] - 2026-10-27

### Added

- **Hermes** (`hermes`) as a built-in harness, verified against 0.21.4 with real turns: stream-json
  output, session continuity via `--resume`, errors from the `result` event. Read-only uses
  `-t safe`, the only toolset with no file writes and no terminal; it cannot read files either.
- **oh-my-pi** (`omp`) as a built-in harness, verified against 18.13.0: text mode, read-only via
  `--no-tools`. No session continuity: only its JSON mode reports a session id, and that mode puts
  the answer in an array the adapter cannot read. parley sends the history in every prompt anyway.
- `parley setup` detects both and shows how to register the MCP server in them by hand.

### Changed

- Read-only is a default, not a cage: every participant can override its harness's read-only flags in
  `config.json` (`"spec": {"read_only_args": [...]}`). `"read_only_args": []` removes the
  restriction, and `parley participants` then shows `not enforced`.

## [0.3.1] - 2026-10-27

### Fixed

- `parley update` replaced the binary but left the installed skill (`~/.claude`,
  `~/.config/opencode`, `~/.agents`) on the old text. It now runs the new binary with
  `parley setup --skills`, which installs only the skill and leaves config and MCP registrations
  alone.
- `parley setup --write` reported only failures when installing the skill; it now lists every harness
  it installed it for.

## [0.3.0] - 2026-10-27

### Fixed

- **Read-only is now enforced by the harness** (#7). Specs carried `read_only_args` and `model_args`,
  but they were never added to argv: a turn without `--write` ran with full permissions. Without
  `--write` the harness now starts in its read-only mode (`claude --permission-mode plan`,
  `opencode --agent plan`, `codex -c sandbox_mode="read-only"`, `cursor-agent --mode plan`,
  `pi --no-tools`). A custom spec without such flags shows as `read_only (not enforced …)` in
  `parley participants`.
- **`model` reaches the harness** (#6). Two participants on the same harness with different models are
  two voices in one conversation. New `args` field for extra argv.
- **`parley close <id> --note …` dropped the note**: flags after the id were not parsed. `close` now
  prints `closed <id>` and the note instead of the transcript (#9).

### Added

- `open --max-turns N` / `max_turns`: the send past the limit is refused (#8).
- `parley cancel <id>`: stops the turn running in a conversation and kills the harness with its child
  processes (#8). Ctrl-C, SIGTERM and SIGHUP do the same.
- `read --tail N`, `--offset N`, `--limit N` (CLI and MCP), by whole messages (#10).
- The transcript header lists every participant with its model, the turns spent and the cost when the
  harness reports it (#12).
- Docs: every config field, read-only per harness, concurrency, `max_depth` (#11).

### Known limitations

- Cancelling stops the local process, not the provider: a request already sent may finish and be
  billed. There are no token counts; only Claude reports cost.
- Not run against the real harnesses: the read-only flags were checked with `--help` and with a stub
  harness, not in a real turn.
- The MCP server handles one call at a time: an agent cannot cancel its own `send_message`; use
  `parley cancel` from a shell.
- Conversations created before this version show `turns: 0`. The store migrates itself on first
  open; no action needed.

## [0.2.1] - 2026-10-25

### Fixed

- `parley update` sends `GITHUB_TOKEN` or `GH_TOKEN` as a bearer token and turns a 403 or 429 into a
  message that names the fix. Unauthenticated calls are rate-limited per IP, which a shared address
  hits fast.

## [0.2.0] - 2026-10-25

### Added

- CI runs `golangci-lint` (strict config) and `govulncheck` on every push; Dependabot and a security
  policy (`SECURITY.md`).

### Security

- Archive extraction in `parley update` is bounded.
- Workflows run with least-privilege permissions; only the release job can write.

## [0.1.2] - 2026-10-25

### Fixed

- English strings in the participants list and the probe prompt.

## [0.1.1] - 2026-10-25

### Fixed

- Remaining non-English user-facing strings.

## [0.1.0] - 2026-10-25

First release.

### Added

- Declarative CLI adapter with built-in specs for Claude Code, OpenCode, Codex, Cursor and pi.
- Conversations with sessions that survive turns, stored in SQLite.
- Participants configured by harness, detected on `PATH` by `parley setup`.
- MCP server over stdio with six tools, and a CLI: `send`, `open`, `read`, `close`, `list`,
  `participants`, `session reset`, `harnesses`, `setup`, `probe`, `update`.
- A usage skill for agent-to-agent workflows, installed by `parley setup`.
- Self-update from GitHub releases with sha256 verification.

[0.14.0]: https://github.com/lucasvidela94/parley/compare/v0.13.0...v0.14.0
[0.13.0]: https://github.com/lucasvidela94/parley/compare/v0.12.0...v0.13.0
[0.12.0]: https://github.com/lucasvidela94/parley/compare/v0.11.2...v0.12.0
[0.11.2]: https://github.com/lucasvidela94/parley/compare/v0.11.1...v0.11.2
[0.11.1]: https://github.com/lucasvidela94/parley/compare/v0.11.0...v0.11.1
[0.11.0]: https://github.com/lucasvidela94/parley/compare/v0.10.1...v0.11.0
[0.10.1]: https://github.com/lucasvidela94/parley/compare/v0.10.0...v0.10.1
[0.10.0]: https://github.com/lucasvidela94/parley/compare/v0.9.1...v0.10.0
[0.9.1]: https://github.com/lucasvidela94/parley/compare/v0.9.0...v0.9.1
[0.9.0]: https://github.com/lucasvidela94/parley/compare/v0.8.0...v0.9.0
[0.8.0]: https://github.com/lucasvidela94/parley/compare/v0.7.0...v0.8.0
[0.7.0]: https://github.com/lucasvidela94/parley/compare/v0.6.0...v0.7.0
[0.6.0]: https://github.com/lucasvidela94/parley/compare/v0.5.0...v0.6.0
[0.5.0]: https://github.com/lucasvidela94/parley/compare/v0.4.0...v0.5.0
[0.4.0]: https://github.com/lucasvidela94/parley/compare/v0.3.2...v0.4.0
[0.3.2]: https://github.com/lucasvidela94/parley/compare/v0.3.1...v0.3.2
[0.3.1]: https://github.com/lucasvidela94/parley/compare/v0.3.0...v0.3.1
[0.3.0]: https://github.com/lucasvidela94/parley/compare/v0.2.1...v0.3.0
[0.2.1]: https://github.com/lucasvidela94/parley/compare/v0.2.0...v0.2.1
[0.2.0]: https://github.com/lucasvidela94/parley/compare/v0.1.2...v0.2.0
[0.1.2]: https://github.com/lucasvidela94/parley/compare/v0.1.1...v0.1.2
[0.1.1]: https://github.com/lucasvidela94/parley/compare/v0.1.0...v0.1.1
[0.1.0]: https://github.com/lucasvidela94/parley/commits/v0.1.0
