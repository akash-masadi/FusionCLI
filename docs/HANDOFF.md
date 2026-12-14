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

## Optional providers (M5, disabled by default)

```toml
# ~/.config/fusion/config.toml
[agy]
enabled = true
overage_disabled_attested = true   # only after setting AI credits to "Never" in agy

profile = "metered"                # required for deepseek
[deepseek]
enabled = true
api_key_env = "DEEPSEEK_API_KEY"
model = "deepseek-v4-flash"
models = ["deepseek-v4-flash"]
max_output_tokens = 4000
max_input_bytes = 200000
price_in_per_mtok = 0.0            # fill from the pricing page
price_out_per_mtok = 0.0
price_date = "YYYY-MM-DD"
[metered]
per_task_usd_cap = 0.05
daily_usd_cap = 0.50
```

## Known issues

- `fusion mcp` drops in-flight replies when its stdin closes immediately after a request (go-sdk behaviour). Real MCP hosts keep stdin open; one-shot piping must hold stdin open (see `scripts/clean-install-test.sh`).
- One cancellation in 50 escalated to SIGTERM after the 3 s SIGINT grace (max 3.05 s, p90 27 ms). This is bounded and by design.
- `max_workers=1` by default, so worktree writers run one after another unless you raise it.
- An idempotent duplicate returns the earlier task, completed results included. That is intended, but a user who wants a fresh opinion must change the objective or files. A `--fresh` flag is not implemented.
- `fusion delegate` waits in the foreground. Detaching (`--detach`) is not implemented; MCP leads get async handles instead.
- Claude worker progress shows only final assistant text (no partial streaming); acceptable for short reviews.

## Exact next 3 tasks (improvements; the project is complete)

1. **Per-CLI `fusion` skill / slash command (the highest-value next improvement).**
   - `fusion setup --write --skills` writes project-local `.claude/skills/fusion-review/SKILL.md` and an equivalent Codex skill under `.agents/skills/` (check Codex's current skill path with `codex debug` or the docs first).
   - The skill tells the lead when and how to call `fusion_delegate`, `fusion_status` and `fusion_checkpoint`, and to verify findings.
   - Keep it project-local, removable with `--remove`, and never global.
   - Test: setup writes the files idempotently, remove deletes only Fusion's files.
2. **Baseline and drift guards.**
   - (a) Run the same fixture review through OpenAI's installed Codex plugin (`/codex:review`, interactive, needs user approval) and record time, findings and disclosure next to Fusion's numbers in BENCHMARKS.md.
   - (b) `fusion doctor --schema`: run `codex app-server generate-json-schema` into a temp dir and diff the methods and notifications Fusion uses (`initialize`, `account/read`, `account/rateLimits/read`, `config/read`) against `testdata/codex-schema-pins.json`. Warn on drift.
3. **Linux verification and the `packet` perf nit.**
   - Run `scripts/clean-install-test.sh` on Linux arm64/amd64. Owner identity uses `ps -o lstart=`, which works on procps; confirm it.
   - Replace per-file `git check-ignore` calls with a single `git check-ignore --stdin -z` (packet build is 16 ms/op today).
