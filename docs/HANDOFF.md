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

## Parallel work (M4)

```
cd workspace-with-fusion.workspace.toml
fusion worktree add api-x --repo api --owner claude --owns src/handler.js
fusion delegate --write --worktree api-x --to claude --yes "…"
fusion worktree diff api-x; fusion conflicts api-x api-y
fusion integrate --check api-x web-x      # throwaway trees, repo tests and contract test, never merges
fusion worktree export api-x && fusion worktree remove api-x
fusion review --agent codex --base main
fusion debate "question" --file F --settle "benchmark cmd"
```

## Known issues

- An idempotent duplicate returns the earlier task, completed results included. That is intended, but a user who wants a fresh opinion must change the objective or files. A `--fresh` flag is not implemented.
- `fusion delegate` waits in the foreground. Detaching (`--detach`) is not implemented; MCP leads get async handles instead.
- Claude worker progress shows only final assistant text (no partial streaming); acceptable for short reviews.

## Exact next 3 tasks (M5)

1. **`internal/provider/agy`** (Antigravity CLI `agy` 1.4.7):
   - `Discover`: `agy --version`. Login is unknown and has no documented non-billable status command, so report `logged_in=unknown`.
   - `Run`: `agy -p --output-format stream-json --mode plan --json-schema <inline> --print-timeout <deadline>`, with the prompt on stdin if supported (otherwise as an argument; verify with `agy --help`). Parse `init`, `step_update` and `result{status,structured_output,usage}`.
   - Statuses `SUCCESS|ERROR|CANCELED|INTERRUPTED|WAITING`. Soft-denied approvals arrive as exit 0 plus a stderr notice, so treat stderr denials as `permission_denied`.
   - Add a fake persona `agy` and contract tests. Register it **disabled**: `cfg.Providers.agy.enabled=false`, and `fusion trust --allow agy` requires `--enable-agy` plus the subscription-only check that `GEMINI_API_KEY`/`GOOGLE_API_KEY` are absent.
2. **`internal/provider/deepseek`**, an `Endpoint` (review-only, no tools):
   - OpenAI-compatible `POST /chat/completions` with `response_format` JSON and the findings schema in the prompt.
   - The key is read at call time from the env var named in config, never stored.
   - Metered profile only, with a model allowlist and per-task input/output caps.
   - Contract tests against `httptest` covering 200 streaming and non-streaming, 401, 402 (quota), 429 (throttle) and malformed JSON.
3. **Metered profile and ledger:**
   - Migration `0004_usage.sql` (task_id, route, provider_reported tokens, estimated cost, day).
   - Per-task and daily caps enforced before dispatch.
   - `fusion usage` shows observed vs estimated usage, Codex windows (app-server) and Claude windows (last `rate_limit_event`), with unknowns shown as unknown.
   - Write `docs/ADDING_A_PROVIDER.md`.
