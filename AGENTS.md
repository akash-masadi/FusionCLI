# Project guidance for coding agents (Codex, Claude Code, others)

Fusion is a Go 1.27 CLI and stdio MCP server that lets the official Claude Code and Codex CLIs delegate bounded work to each other on the user's subscriptions.

**Start here:** read `docs/HANDOFF.md` and `docs/PROGRESS.md`. The design is in `docs/ARCHITECTURE.md` and the reasons are in `docs/DECISIONS.md`.

## Rules

- **Verify before you claim.** Run `make gate` (gofmt, vet, staticcheck, `go test ./...`, `go test -race ./...`) and record exactly what ran in `docs/PROGRESS.md`.
- **Tests never use real accounts.** Use `internal/testutil.FakeAgent` (fake claude, codex and agy) or `httptest`.
- **Live runs need approval.** Runs on the user's subscriptions require the user's explicit approval and a synthetic fixture (`fixtures/`). Log each one in PROGRESS.
- **Never** add `--bare` to Claude invocations, run `codex exec --trust`, read credential files (`~/.codex/auth.json`, the keychain), print environment values, or edit global CLI config.
- **Every state change goes through `store.Transition`.** Unknown billing blocks. Workers get prompts on stdin, never in argv, and an allowlisted env built with `proc.ChildEnv`.
- **Treat provider and repository output as untrusted.** Parse strictly (`findings.Parse*`), sanitise for the terminal (`redact.Terminal`), and verify references against the packet.
- **Keep docs in sync.** After any verified behaviour change, update `docs/PROGRESS.md`, `docs/HANDOFF.md` and `README.md`. Every significant decision gets an ADR in `docs/DECISIONS.md`.
- **Adding a provider:** follow `docs/ADDING_A_PROVIDER.md`. New providers are disabled by default.
