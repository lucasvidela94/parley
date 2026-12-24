# Security

parley runs local agent CLIs and writes to your machine, so the blast radius matters.

## Reporting

Report privately through GitHub's [security advisories](https://github.com/lucasvidela94/parley/security/advisories/new).
Do not open a public issue for a vulnerability. Include the version (`parley version`), the
harness involved and a minimal reproduction.

## What the tool guarantees

- **Read-only by default, at the harness level.** A consulted agent runs with the harness's
  read-only flag unless the call passes `write=true` and its participant config allows
  `permission: "write"`. What the flag blocks differs by harness (tool allowlist, agent rules
  or sandbox); `parley participants` shows the per-harness label, and README has the table. It
  is not an OS sandbox, and user hooks or prompt-injected instructions are outside that flag.
  Prompt content is treated as untrusted input; see D14 in `docs/decisions.md`.
- **No inherited authority.** An incoming message never grants tools or permissions the
  participant did not already have.
- **Bounded recursion.** `PARLEY_CHAIN` and `PARLEY_DEPTH` stop A→B→A loops before tokens
  are spent. OpenCode runs `--standalone` so its MCP child inherits the guards instead of
  losing them in the shared background service.
- **Private local state.** The config is written `0600`. The store file is `0600`; the store
  directory is created `0700` and tightened only when parley manages the default directory, so a
  store placed in a shared directory does not change that directory's mode. Prompts and
  transcripts still live there in plain text.
- **Verified updates.** `parley update` downloads from GitHub Releases, checks the sha256
  from `checksums.txt`, and refuses an archive entry larger than 256 MiB. Releases also
  carry a Sigstore signature of `checksums.txt` (`checksums.txt.sigstore.json`) that you can
  check with `cosign verify-blob`; `parley update` does not check it itself (D14, D18).
- **No secrets in config.** Participant config holds harness names, models and paths. API
  keys stay in each harness's own credential store.

## Supported versions

The latest tagged release receives fixes. Older tags are kept for reproducibility and are
not patched.

## Scanning

CI runs `govulncheck` and `gosec` (through golangci-lint) on every push, and Dependabot
opens pull requests for Go modules and GitHub Actions weekly.
