# Fusion plan

> **Status (2026-12-14): M1–M6 complete and verified.** See PROGRESS.md for evidence and HANDOFF.md for next improvements.
>
> Deviations from this plan, as executed:
> - The task store and state machine landed in M2, earlier than planned, because MCP async handles needed durability.
> - Generic write delegation and the usage ledger moved into M4 and M5.
> - Recipes (M6) were **not** implemented. The underlying commands (`review`, `debate`, `handoff`, `integrate --check`) cover the four named workflows directly, and project-supplied recipes would be an untrusted-input surface with no measured need. Descoped, with the rationale in PROGRESS.

Each milestone ships a usable vertical slice. Don't start milestone N+1 while N fails verification.

**Standard verification for every milestone ("the gate"):**

```
gofmt -l .            # must print nothing
go vet ./...
go build ./...
go test ./...
go test -race ./...
staticcheck ./...     # if installed; otherwise go vet only (recorded)
```

Then run the manual CLI checks listed for the milestone. Record commands and output in PROGRESS.md.

Spec stage mapping: M1+M2 = Stage 1, M3 = Stage 2, M4 = Stage 3, M5 = Stage 4, M6 = Stage 5.

---

## M1: Thinnest end-to-end path: `fusion delegate --to claude` streams a real review

**Goal.** One provider (Claude Code worker), one authenticated subscription request, streamed progress, structured findings and tests.

### Tasks

1. **Module layout.**
   - `go mod init github.com/fusion-cli/fusion`
   - `cmd/fusion/main.go`
   - packages `internal/{cli,proc,provider,provider/claude,packet,findings,policy,redact}`
   - `testdata/fakebin/`
2. **`internal/proc`.**
   - `Start(ctx, Spec{Path, Args, Dir, Env []string, Stdin []byte})` starts the child with `SysProcAttr{Setpgid:true}`.
   - `Lines(maxLine)` is a bounded NDJSON line reader (bufio.Reader with a manual cap; oversized line → `ErrLineTooLong`).
   - stderr goes to a 64 KiB ring buffer.
   - `Stop(grace)`: SIGINT on the process group → 3 s → SIGTERM → 2 s → SIGKILL. Then wait.
   - `ChildEnv(parent)` keeps an allowlist only: `HOME PATH USER LOGNAME SHELL TMPDIR LANG LC_* TERM TZ XDG_* __CF_USER_TEXT_ENCODING CLAUDE_CONFIG_DIR CODEX_HOME SSL_CERT_FILE` plus `FUSION_DEPTH=1`.
3. **`internal/policy`.**
   - `DetectOverrides(env)` returns the *names* of set billing variables (`ANTHROPIC_API_KEY ANTHROPIC_AUTH_TOKEN CLAUDE_CODE_USE_BEDROCK CLAUDE_CODE_USE_VERTEX CLAUDE_CODE_USE_FOUNDRY OPENAI_API_KEY CODEX_API_KEY GEMINI_API_KEY GOOGLE_API_KEY DEEPSEEK_API_KEY OPENROUTER_API_KEY`). It never returns values.
   - `Verdict{Allowed bool, Route, Reason, Hint}`.
   - Profile `subscription-only` blocks on any override relevant to the route.
4. **`internal/packet`.**
   - `Build(root, paths, objective)` does the safe path walk (Lstat every component; reject absolute, `..`, symlinks, non-regular files, `.git`, denylisted names, and git-ignored files).
   - Detect git-ignored files with `git check-ignore -q -- <path>` (exit 0 means ignored). Non-git dirs skip that check.
   - Content scanner and caps, as in ARCHITECTURE §8.
   - `Render()` produces the prompt text with explicit "UNTRUSTED DATA" fencing, plus `Preview()`.
5. **`internal/findings`.**
   - `Schema` (JSON Schema string).
   - `Parse(raw) (Result, error)` is strict: it rejects unknown top-level fields, enforces string caps and the severity enum.
   - `Verify(result, packet)` marks references.
   - `redact.Terminal(s)` strips C0/C1/ESC/bidi characters.
6. **`internal/provider` and `internal/provider/claude`.**
   - Define `Agent`, `RunRequest`, `RunResult`, `Error{Class}`, `EventSink`.
   - `Discover` runs `claude --version` and `claude auth status` (JSON); it never prints email or org.
   - `Preflight` requires `loggedIn && authMethod=="claude.ai" && apiProvider=="firstParty"` and no overrides.
   - `Run` spawns the isolated-profile argv (ARCHITECTURE §4) with the packet on stdin, then parses stream-json:
     - `system/init`: assert `apiKeySource=="none"`, else kill and return `billing_mismatch`.
     - `assistant`: emit progress `text` (first 200 chars, sanitized).
     - `rate_limit_event`: if `isUsingOverage==true`, kill (`billing_mismatch`); if `status!="allowed"`, then `rate_limited`.
     - `result`: success needs `subtype=="success" && !is_error && structured_output != null`, plus exit 0.
     - Errors are classified from `api_retry.error` and the result text patterns in feasibility §4.
   - The binary path comes from `FUSION_CLAUDE_BIN` or `exec.LookPath("claude")`, resolved to an absolute path.
7. **`internal/cli`.**
   - Cobra root with `--json` and `--no-color`.
   - `fusion version`.
   - `fusion doctor --offline` reports the installed clients (version, login state via status commands), billing overrides present (names only), profile, and what Fusion cannot guarantee. It runs no inference.
   - `fusion delegate --to claude --read-only [--file P]... "objective"` prints the packet preview to stderr. It refuses without `--yes` unless stdin is a TTY and the user confirms. It then streams progress lines to stderr and prints the findings (human or `--json`) on stdout. Exit codes: 0 = ok, 2 = usage, 3 = policy blocked, 4 = provider error, 5 = cancelled.
   - Ctrl-C cancels the worker (process-group stop) and exits 5.
8. **Tests.**
   - `testdata/fakebin/claude` is a Go test helper binary built in `TestMain` from `internal/provider/claude/testdata/fakeclaude/main.go`. It replays a scenario chosen by the `FAKE_SCENARIO` env var: `ok`, `api_key_source`, `overage`, `malformed`, `partial`, `quota`, `auth`, `hang`, `oversize`, `no_structured`.
   - Unit tests: proc (bounded reader, group kill of a child that spawns a grandchild, env allowlist), policy, packet (symlink, traversal, ignored file, canary, caps), findings (strict parse, verify, sanitize), and the claude adapter against every scenario.
   - CLI test: run the built `fusion delegate` against the fake binary and the pagination fixture, and assert the findings output and that the canary is absent from the stdin the fake recorded.

### Acceptance criteria

- The gate passes.
- `fusion doctor --offline` lists claude and codex with versions and login state, prints override names only, and returns 0.
- `fusion delegate --to claude --read-only --yes --file src/paginate.js --file test/paginate.test.js "Find the failing boundary"`, run in a fresh pagination fixture:
  - streams progress;
  - returns at least 1 finding with `file=src/paginate.js`, a symbol of `paginate`, and `verified_reference=true`, identifying the 1-based offset bug.
  - Live: 1 run on the subscription. The receipt shows `apiKeySource=none` and `overage=false`.
- Passing `--file .env` or `--file src/env-link` is rejected with a reason, and the canary never appears in the fake's recorded stdin.
- Pressing Ctrl-C during the `hang` scenario returns within 6 s with exit 5, and no child process remains (`pgrep -f fakeclaude` is empty).

---

## M2: Second provider, MCP bridge, both directions (Spec Stage 1 exit)

### Tasks

- **`provider/codex`:**
  - `Discover` runs `codex --version` and `codex login status`.
  - `Preflight` uses an app-server client (initialize → `account/read` → `account/rateLimits/read`; redact `email`, `userId`, `accountId`, `chatgptAccountId`, `workspaceName`).
  - `Run` uses `codex exec --json … -` in a snapshot dir.
  - JSONL parsing: `thread.started`, `item.completed(agent_message, final_answer)`, `turn.completed(usage)`, `turn.failed`, `error`.
  - Fake codex binary with the same scenario set.
- **`internal/store`:** SQLite (modernc), WAL, file 0600 in a 0700 dir, embedded migrations (`schema_migrations`). Tables `tasks`, `task_events`. Delegations are persisted, and the `fusion tasks` and `fusion tasks show <id>` commands are added.
- **Trust:**
  - `internal/policy` user config (`~/.config/fusion/config.toml`, overridable with `FUSION_CONFIG_DIR`).
  - `fusion trust [--allow claude,codex] [--profile isolated|native-readonly]` for the current repo root.
  - The repo's `fusion.toml` can only narrow it.
  - Delegation is blocked for untrusted projects, with a hint.
- **`internal/mcpserver`:**
  - Tools `fusion_delegate{to, objective, files[], wait_seconds}`, `fusion_status{task_id, wait_seconds}`, `fusion_cancel{task_id}` and `fusion_tasks{}`.
  - The project root is the server's cwd (or `--root`), and `FUSION_DEPTH≥1` causes a refusal.
  - Stdout carries only protocol frames; logs go to stderr.
- **`fusion setup --print|--write`:** writes project-local `.mcp.json` (Claude) and `.codex/config.toml` (Codex, `tool_timeout_sec=120`) entries for `fusion mcp`. `--print` is the default. It never edits global config.
- **`fusion providers --capabilities`:** prints the route matrix from adapters (verified/documented/unknown).
- **`fusion plan --dry-run "objective" [--to X] [--file …]`:** shows the route choice with a reason, plus the packet preview. It runs no inference.
- **Live proof** (budget: 2 runs per direction): headless leads in the fixture.
  - Claude lead: `claude -p … --mcp-config <fusion> --allowedTools mcp__fusion__*` calls `fusion_delegate(to=codex)`.
  - Codex lead: `codex exec` with project `.codex/config.toml` and `--trust` calls `fusion_delegate(to=claude)`.
  - Each lead applies the fix and runs `npm test`.
  - Verify that `docs/notes.md` and `scratch.txt` bytes are unchanged and the canary is absent from all packets.

### Acceptance

- The gate passes.
- MCP integration test: an in-process go-sdk client talks to `fusion mcp` over a pipe, delegates to a fake codex, and gets findings.
- A recursion test: depth=1 → refused.
- Live proof report in PROGRESS: one block per direction, with each step marked automatic, user-assisted, simulated or blocked.

---

## M3: Durable tasks, policy checks, cancellation, recovery, handoff (Spec Stage 2)

### Tasks

- Full state machine (`internal/task`) with a pure transition table and property tests.
- Admission: global slot, `BEGIN IMMEDIATE`, owner identity (pid + start time from `ps -o lstart=` / `/proc`), queue, and startup reconciliation (dead owner → `interrupted`).
- Idempotency keys. A deduplication test covers simultaneous submissions from two processes.
- `fusion cancel <id>` sets a cancel flag that the owner observes (polling every 500 ms); after the grace period it does a process-group stop. Measure cancel latency.
- `fusion checkpoint [--note] [--next "…"] [--verified-test "cmd"]` records hashes, plus the MCP tool `fusion_checkpoint`.
- `fusion handoff --to codex|claude [--preview] [--exec]` builds the reconstructed packet: verified edits, a do-not-repeat list, the next action and the sanitized diff. `--exec` hands the terminal to `codex "<packet>"` or `claude "<packet>"`.
- `fusion resume <task-id|session-ref>`: same provider → native resume command; cross provider → handoff.
- Failure simulations, using fakes plus env-injected conditions: quota exhausted, revoked auth, cancellation, unavailable binary, unknown billing (`apiKeySource` = a key name), and API-key-in-env blocked.

### Acceptance

- Interrupt test: the fake lead edits, Fusion checkpoints, and the process is killed before the test runs. `fusion handoff --to codex` says the edit is present (hash match) and the next action is "run test". The fake codex lead runs the test once, the file hash is unchanged (no repeat edit), and the unrelated dirty file is intact.
- Fallback blocked: when a worker returns `rate_limited`, Fusion does not try the other provider; the state is `rate_limited`, with the reset time.
- Live: 1 interrupted handoff Claude → Codex on the fixture (user-approved budget).

---

## M4: Review, debate, workspaces and parallel work (Spec Stage 3)

- `fusion review --agent X --base main` reviews the diff against the base, validating findings against the diff packet.
- `fusion debate "question" [--file …]`: a frozen packet goes to both workers in parallel (two slots in CLI mode). Proposals are hidden from each other until both finish. One critique round follows. The comparison report shows agreements, disagreements, assumptions and evidence, with an optional `--settle "test cmd"`.
- `fusion.workspace.toml` loader (repos, policy, test, depends_on).
- Worktree ops: `fusion worktree add|list|diff|export|remove`, which refuse to remove anything with unexported changes.
- Write delegation: `fusion delegate --write --worktree W`. Claude uses `--tools Read,Edit,Write,Glob,Grep --permission-mode acceptEdits`; Codex uses `--sandbox workspace-write`.
- Conflict detection: `fusion conflicts W1 W2`.
- Integration check: `fusion integrate --check W1 W2` applies both patches in a temp worktree and runs each repo's test plus the contract test.
- Multi-repo fixture generator: `fixtures/make-multirepo-fixture.sh` creates `legacy-api` (read-only), `api` (NestJS-like TS types plus a test) and `web` (Angular-like consumer plus a test), with a shared `PinPage` contract and an intentional conflict scenario.

**Acceptance:**
- A parallel backend/web change against a common interface passes the contract test.
- The intentional conflict is detected.
- Legacy files are unchanged, verified by hashes.

---

## M5: Provider expansion (Spec Stage 4)

- Feasibility matrix refresh (`docs/research/feasibility.md`), plus `docs/ADDING_A_PROVIDER.md`.
- `provider/agy` Agent adapter (`agy -p --output-format stream-json --mode plan --json-schema`): fixture contract tests; disabled by default; live only if the user confirms `agy` login.
- `provider/deepseek` Endpoint (OpenAI-compatible chat completions, review-only, metered profile, key from a named env var at call time): disabled by default; contract tests against an `httptest` server (stream, 401, 402, 429, malformed).
- Metered profile enforcement: allowlists, a per-task cap on input bytes and output tokens, and a daily ledger in SQLite (estimates vs provider-reported usage).

**Acceptance:** contract tests pass, both new routes are absent from the default routes, and a metered route without configuration is blocked with an explanation.

---

## M6: UX, performance, packaging, docs (Spec Stage 5)

- `fusion tasks --watch`, `fusion usage` (Codex rate limits from app-server, Claude utilization from the last `rate_limit_event`, unknowns shown as unknown), and execution receipts (`fusion tasks show <id>`).
- `fusion data export|delete`.
- Benchmarks (`bench/`):
  - startup;
  - idle RSS and CPU of `fusion mcp`;
  - large diffs (5 MB);
  - 10,000 task events;
  - 50 repeated cancellations (latency p50/p90);
  - orphan count.
- Fuzz tests: NDJSON reader, findings parser, packet path validation.
- Packaging:
  - `make release` produces darwin-arm64, linux-arm64 and linux-amd64 binaries with checksums.
  - Clean-environment install test: `GOBIN=$(mktemp -d) go install ./cmd/fusion`, run with an empty `HOME` copy for config, then smoke test.
  - Uninstall steps.
- Recipes (`fusion recipe run pr-review|bug-repro|arch-compare|multi-repo-migration`) are added only on top of working commands.

**Acceptance:** the reproduced install and smoke test pass on macOS arm64; Linux is cross-built and marked unverified unless it is run.

---

## Backlog / deferred (with reasons)

- Bubble Tea TUI (ADR-011).
- Local-model adapters (no runtime approved).
- Copilot, Vibe, Qwen and Kimi adapters (P2, not installed).
- Gateways: OpenRouter and similar (metered, P2).
- Enterprise clouds (no accounts).
- Codex app-server `turn/interrupt` path (only if signal cancel latency proves poor).
- PTY handling (not needed: Fusion hands the terminal to native clients via exec).

## Rollback plan

Fusion writes only:
- its own config and state (`~/.config/fusion`, `~/.local/state/fusion`);
- project-local `.mcp.json` / `.codex/config.toml` entries, and only via `fusion setup --write`.

Rollback = `fusion setup --remove` (or delete those entries), then `rm -rf ~/.config/fusion ~/.local/state/fusion`, then remove the binary. Fusion never edits the CLIs' global configs, so nothing else needs restoring.
