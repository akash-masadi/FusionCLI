# Handoff

Read this file and [PROGRESS.md](PROGRESS.md) first. Design is in [ARCHITECTURE.md](ARCHITECTURE.md), reasons in [DECISIONS.md](DECISIONS.md), milestones in [PLAN.md](PLAN.md).

## Build, test, run

Prerequisites: Go ≥ 1.27 (`brew install go`), git, bash. To exercise real providers, you also need the official `claude` and/or `codex` CLIs, logged in.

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
/path/to/bin/fusion doctor --offline
/path/to/bin/fusion delegate --to claude --read-only --preview --file src/paginate.js --file test/paginate.test.js "Find the failing boundary"
# add --yes (and drop --preview) to actually run it: this uses your Claude subscription
```

## Repo layout

```
cmd/fusion/              entrypoint
internal/cli/            cobra commands (no business logic)
internal/controller/     the decision point: Prepare (validate, packet, preflight) / Execute
internal/provider/       Agent interface, error classes; claude/ adapter (codex/ next)
internal/packet/         safe file selection, secret/canary scan, render, preview
internal/findings/       result schema, strict parse, verification against the packet
internal/policy/         profiles, billing-override detection (names only), verdicts
internal/proc/           process-group supervisor, env allowlist, bounded line reader
internal/redact/         terminal-control sanitizer
internal/testutil/       builds testdata/fakeagent, creates fixtures (tests only)
testdata/fakeagent/      deterministic fake claude/codex used only by tests
fixtures/                fixture generators
docs/                    research, architecture, decisions, plan, progress, handoff
```

## Conventions

- Tests never touch real accounts. Fakes are selected through wrapper scripts (`testutil.FakeAgent`), because production code strips unknown env vars from children.
- Every adapter must pass the scenario matrix in `testdata/fakeagent`: ok, malformed, partial, out-of-order, quota, auth, billing mismatch, hang/cancel, oversize.
- Never add `--bare` to Claude invocations, and never read credential files.
- Live runs on real subscriptions need user approval. Track them in PROGRESS.md.
- After any verified behaviour change, update docs (PROGRESS, HANDOFF, README).

## Known issues

- `fusion delegate` holds no durable state yet. Tasks are not persisted until M2's store lands.
- Only the Claude worker exists (Codex lands in M2).
- `doctor` does not yet query Codex account or plan (M2 app-server preflight).

## Exact next 3 tasks

1. **`internal/provider/codex`:**
   - `Discover`: `codex --version` and `codex login status`. The status text is on **stderr**: "Logged in using ChatGPT".
   - `Preflight`: spawn `codex app-server`, then JSON-RPC `initialize{clientInfo:{name:"fusion",version}}` → `initialized` notification → `account/read` (require `account.type=="chatgpt"`, `planType` ∈ plus/pro/business/team/enterprise/edu) → `account/rateLimits/read` (block if `rateLimitReachedType != null`; block if `credits.hasCredits` unless allowed).
   - `Run`: `codex exec --json --sandbox read-only --ephemeral --ignore-user-config --ignore-rules --skip-git-repo-check --output-schema <tmpfile> -` with the prompt on stdin. Parse `thread.started`, `item.completed` (`item.type=="agent_message"`, take its `text` as the structured JSON), `turn.completed.usage`, `turn.failed`, `error`.
   - The fake persona `codex` already implements all of these. Register the adapter in `cli.agents()`.
2. **`internal/store`:**
   - modernc SQLite at `$FUSION_STATE_DIR` or `~/.local/state/fusion/fusion.db`, with dir 0700 and file 0600, WAL mode, `busy_timeout=5000`.
   - Embedded SQL migrations with a `schema_migrations` table.
   - `tasks` and `task_events` tables. Persist delegate runs.
   - Add `fusion tasks` / `fusion tasks show <id>`.
3. **`internal/mcpserver`:** go-sdk stdio server (`fusion mcp`) with `fusion_delegate`/`fusion_status`/`fusion_cancel`/`fusion_tasks` (ADR-006 async pattern) and refusal when `FUSION_DEPTH≥1`. Then `fusion setup --print|--write` for project-local `.mcp.json` and `.codex/config.toml`, and trust config (`fusion trust`).
