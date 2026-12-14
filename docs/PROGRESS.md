# Progress

## Current milestone

**M2: second provider (Codex), MCP bridge, both directions.** M1 is complete and verified.

## Completed

- **Phase 1 research** (2026-12-14):
  - [competitors](research/competitors.md)
  - [feasibility](research/feasibility.md)
  - [stack](research/stack.md) (measured)
  - [architecture review](research/architecture-review.md) (GPT-6.3 Astra, adversarial)
  - [local observations + live probes](research/local-observations.md)
- **Phase 2 design:** [ARCHITECTURE](ARCHITECTURE.md), [DECISIONS](DECISIONS.md) (ADR-001..013, Astra stack debate in ADR-002), [PLAN](PLAN.md).
- **M1: thin end-to-end path** (`fusion delegate --to claude`):
  - `internal/{proc,policy,packet,findings,redact,provider,provider/claude,controller,cli}`
  - fake agent (`testdata/fakeagent`), fixture generator (`fixtures/make-pagination-fixture.sh`)
  - commands: `fusion version`, `fusion doctor [--offline]`, `fusion delegate --to claude --read-only [--preview] [--yes] [--file …]`

## In progress

- M2 (see PLAN.md).

## Next

1. M2: `provider/codex` (exec --json worker, app-server preflight), `internal/store` (SQLite), trust config, `fusion mcp` server, `fusion setup`, `fusion providers`, `fusion plan --dry-run`.
2. M2 live proof in both directions (headless leads calling `fusion_delegate`).
3. M3: durable state machine, checkpoint, handoff, recovery.

## Live-run budget (user-approved: ~10 short runs per CLI, synthetic fixture only)

| CLI | Used | Runs |
|---|---|---|
| Claude | 3 | P2 and P3 probes; M1 live delegate |
| Codex | 1 inference + 1 non-inference | P4 exec probe; P1 app-server account/limits read |

## Blockers / assumptions

| # | Item | Assumption made / path chosen |
|---|---|---|
| B1 | Claude account is a **Team** seat, not Pro (ADR-004). Org acceptable-use policy for automating a Team seat is unverified. | Proceeding: Claude Code is included in Team seats; org overage is disabled (`org_level_disabled`), so no paid spillover was observed. **User should confirm the org permits this.** |
| B6 | OpenAI ToU "programmatic extraction" clause vs Codex docs listing `codex exec` for Plus. | Treated as permitted with residual risk for local, personal, private-repo use of the official binary (feasibility §3). **User accepts the residual risk.** |
| B9 | `agy` login and eligibility unknown; docs describe newer subcommands than installed 1.4.7. | M5 builds a fixture-contract adapter, disabled by default; no `agy update` without approval. |
| B11 | No local model runtime; downloads not authorized. | Local route descoped (ADR-012). |
| A1 | The user will maintain Go code (ADR-002 condition d). | Assumed. The codebase is kept small and standard-library first. |

## Last verified state

- Commit: see `git log -1` (M1 commit, "M1: thin end-to-end Claude delegation").
- Commands (2026-12-14, go1.27.5 darwin/arm64), all passing:
  ```
  gofmt -l .                       # (no output)
  go vet ./...                     # ok
  go build ./...                   # ok
  go test -count=1 ./...           # ok: cli, findings, packet, policy, proc, provider/claude, redact
  go test -race -count=1 ./...     # ok (same packages)
  .toolchain/bin/staticcheck ./... # ok (staticcheck 2026.2.2)
  go test <pkg> -fuzz <F> -fuzztime 10s  # FuzzTerminal, FuzzParse, FuzzParseSelector, FuzzLines: ok
  ```
- Manual:
  - `fusion doctor --offline` → claude 2.1.346, logged-in, `auth=claude.ai`, `plan=team`; no overrides.
  - `fusion delegate --to claude --read-only --preview` on the fixture: 2 files included. Withheld, each with a reason: `.env`, `src/env-link` (symlink), `keys/id_ed25519`, `../outside.txt`, `/etc/passwd`.
  - **Live**: `fusion delegate --to claude --read-only --yes --file src/paginate.js --file test/paginate.test.js "Find the failing boundary"` → exit 0, 14.4 s. HIGH finding at `src/paginate.js:14-16`, `paginate`, reference verified, fix `(page - 1) * pageSize`. Receipt: `apiKeySource=none`, `overage=rejected`, `five_hour` 42%, `seven_day` 14% (provider-reported).
  - Ctrl-C (SIGINT to fusion) during a hanging fake worker → exit 5, cancel latency 0.05 s, 0 orphan processes.
