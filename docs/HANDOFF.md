# Handoff

Read this file and [PROGRESS.md](PROGRESS.md) first. Design is in [ARCHITECTURE.md](ARCHITECTURE.md), reasons in [DECISIONS.md](DECISIONS.md), milestones in [PLAN.md](PLAN.md).

## Build, test, run

Prerequisites: Go ≥ 1.27 (`brew install go`), git, bash. To exercise real providers you also need the official `claude` and/or `codex` CLIs, logged in.

```
go build -o bin/fusion ./cmd/fusion
go test ./...                     # offline; uses testdata/fakeagent, never real accounts
go test -race ./...
go vet ./...
GOBIN=$PWD/.toolchain/bin go install honnef.co/go/tools/cmd/staticcheck@latest   # once
.toolchain/bin/staticcheck ./...
```

Try it on the synthetic fixture:

```
fixtures/make-pagination-fixture.sh /tmp/fx && cd /tmp/fx
FUSION=/path/to/bin/fusion
$FUSION doctor                       # online: also reads Codex plan/limits (no inference)
$FUSION plan --dry-run --from claude --file src/paginate.js "Review the pagination bug"
$FUSION delegate --to codex --read-only --preview --file src/paginate.js --file test/paginate.test.js "Find the failing boundary"
# drop --preview, add --yes to run it (uses your subscription)

# in-session delegation
$FUSION setup --write && $FUSION trust --allow claude,codex
claude      # approve the project MCP server once; then ask Claude to use fusion_delegate with to=codex
codex       # Codex prompts once per fusion_delegate call (ADR-014)
$FUSION tasks; $FUSION tasks show <id>; $FUSION cancel <id>
```

Tests use isolated dirs via `FUSION_STATE_DIR` and `FUSION_CONFIG_DIR`. Real runs use `~/.local/state/fusion/fusion.db` and `~/.config/fusion/config.toml`.

## Repo layout

```
cmd/fusion/              entrypoint
internal/cli/            cobra commands (no business logic): doctor delegate tasks cancel providers plan trust setup mcp
internal/controller/     Controller (Prepare/Execute) + Service (durable tasks, slots, cancel, shutdown)
internal/mcpserver/      stdio MCP server (go-sdk v1.9.1): fusion_delegate/status/cancel/tasks
internal/provider/       Agent interface, error classes; claude/ and codex/ adapters (+ codex app-server client)
internal/store/          SQLite (modernc), embedded migrations, tasks/events/slots, orphan reconciliation
internal/task/           state machine (pure)
internal/config/         user trust config (TOML) + untrusted fusion.toml manifest (intersect-only)
internal/owner/          pid + start-time + nonce process identity
internal/packet/         safe file selection, secret/canary scan, render, preview
internal/findings/       result schema, strict parse, verification against the packet
internal/policy/         profiles, billing-override detection (names only), verdicts
internal/proc/           process-group supervisor, env allowlist, bounded line reader, interactive stdin
internal/redact/         terminal-control sanitizer
internal/testutil/       builds testdata/fakeagent, wrappers, fixtures (tests only)
testdata/fakeagent/      deterministic fake claude/codex (incl. a minimal app-server) used only by tests
fixtures/                fixture generators
```

## Conventions

- Tests never touch real accounts. Fakes are selected via wrapper scripts (`testutil.FakeAgent`), because production strips unknown env vars from children.
- Every adapter must pass the fake scenario matrix: ok, malformed, partial, out-of-order, quota, auth, billing mismatch, hang/cancel, oversize.
- Never add `--bare` to Claude invocations. Never read credential files. Never run `codex exec --trust`, which persists global trust.
- Every state change goes through `store.Transition`, which commits the event and the state together and is fenced by attempt.
- Live runs on real subscriptions need user approval; track them in PROGRESS.md.
- After any verified behaviour change, update the docs (PROGRESS, HANDOFF, README).

## Recovery workflow (M3)

```
fusion checkpoint --owns src/paginate.js --note "…" --next "run node --test once"   # or MCP fusion_checkpoint
fusion handoff --to codex            # preview: applied / preserve / test state / next action
fusion handoff --to codex --exec     # hand the terminal to codex with the handoff prompt
fusion handoff --to codex --print | codex exec -    # headless
fusion resume t-…                    # re-run an interrupted/rate-limited read-only task (frozen packet)
fusion resume --agent claude <session-id>           # prints the native same-provider resume command
```

## Known issues

- An idempotent duplicate returns the earlier task, completed results included. That is intended, but a user who wants a fresh opinion must change the objective or files. A `--fresh` flag is not implemented.
- `fusion delegate` waits in the foreground. Detaching (`--detach`) is not implemented; MCP leads get async handles instead.
- Claude worker progress shows only final assistant text (no partial streaming); acceptable for short reviews.

## Exact next 3 tasks (M4)

1. **`fusion review --agent claude|codex --base main [--file F]...`:**
   - Build the packet from `gitx.DiffBase(root, base)` (scanned), plus the changed files from `gitx.ChangedFiles`, capped.
   - Submit through `Service` with `Kind: "review"`.
   - `findings.Verify` already accepts diff references.
   - Add CLI and service tests with fakes.
2. **`fusion debate "question" [--file F]...`:**
   - Freeze one packet. Run claude and codex workers in parallel with `max_workers=2` (CLI-only exception, ADR-008), using `Kind: "proposal"` and a proposal schema (`approach`, `assumptions`, `risks`, `complexity`, `evidence`, `test_to_settle`).
   - Neither worker sees the other's proposal until both finish.
   - Then one critique round (`Kind: "critique"`, each gets the other's proposal as a Fact).
   - Report agreements and disagreements. `--settle "cmd"` runs a command and reports its exit code without picking a winner.
3. **Workspaces and worktrees:**
   - `internal/workspace`: `fusion.workspace.toml` loader with repos, `policy=read|write`, test and `depends_on`.
   - `fusion worktree add|list|diff|export|remove`. `remove` refuses when there are unexported changes.
   - `fusion conflicts W1 W2`: overlapping paths/hunks.
   - `fusion integrate --check`.
   - `fixtures/make-multirepo-fixture.sh` (legacy-api read-only, api, web, shared `PinPage` contract, intentional conflict).
   - Write delegation into a worktree (`--write --worktree W`).
