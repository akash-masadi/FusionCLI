# Progress

## Current milestone

**M6: UX, performance, packaging, docs.** M1–M5 are complete and verified.

## Completed

- **Phase 1 research** (2026-12-14):
  - [competitors](research/competitors.md)
  - [feasibility](research/feasibility.md)
  - [stack](research/stack.md) (measured)
  - [architecture review](research/architecture-review.md) (GPT-6.3 Astra, adversarial)
  - [local observations and live probes](research/local-observations.md)
- **Phase 2 design:** [ARCHITECTURE](ARCHITECTURE.md), [DECISIONS](DECISIONS.md) (ADR-001..014), [PLAN](PLAN.md).
- **M1:** `fusion doctor`, `fusion delegate --to claude` (subscription-verified, isolated worker, safe packets, verified findings, process-group cancel).
- **M2:**
  - Codex worker (`exec --json` plus app-server preflight).
  - SQLite task store (WAL, 0600, migrations, events, slots, orphan reconciliation).
  - Task state machine.
  - Durable `Service`: idempotency, global worker slot, cross-process cancel, shutdown → interrupted.
  - Trust config plus untrusted `fusion.toml` (intersect-only).
  - MCP server `fusion mcp` (`fusion_delegate|status|cancel|tasks`, async ≤50 s waits, project-bound, recursion refused).
  - Commands: `fusion setup`, `trust`, `tasks [show]`, `cancel`, `providers --capabilities`, `plan --dry-run`.
  - **Live proof in both directions** (below).
- **M3:**
  - `internal/gitx` (read-only git: external diff, textconv and hooks disabled).
  - `internal/checkpoint` (content hashes only, sensitive paths size/mtime only, drift reconciliation; migration 0002).
  - `internal/handoff` (verified facts, do-not-repeat, do-not-modify, test-state validity, next action, scanned diff).
  - Commands: `fusion checkpoint [--owns --note --next --verified-test --exit --list]`, `fusion handoff --to X [--preview|--print|--exec]`, `fusion resume <task|session>`.
  - MCP `fusion_checkpoint`; `Service.Resume` (frozen read-only packet, fresh preflight).
  - Failure simulations through the CLI: quota, revoked auth, unknown billing, overage, context overflow, codex credits, API key in env, unavailable binary. Each checks the exit code, the task state, and that no fallback happened.

## M2 live proof (2026-12-14, synthetic fixture, user-approved budget)

| Step | Claude lead → Codex worker | Codex lead → Claude worker |
|---|---|---|
| Lead receives objective, requests second opinion via documented interface (MCP `fusion_delegate`) | **automatic**: `claude -p` (native config, hooks and plugins loaded) called `mcp__fusion__fusion_delegate` | **automatic**: `codex exec` called `fusion.fusion_delegate`, then `fusion_status`. The first attempt was **blocked** by Codex's MCP approval policy; the fix is ADR-014 |
| Worker gets minimal approved input, returns file, symbol, explanation, test | **automatic**: answered from durable task `t-a51cfbf4ea6a`. This was an idempotent replay of the identical CLI delegation run 1 min earlier, so Codex was not re-run. That CLI run: 9.7 s, HIGH `src/paginate.js:14 paginate`, verified, conf 1.0, fix `(page - 1) * pageSize`, test suggestion | **automatic**: fresh Claude worker, 11.4 s, `apiKeySource=none`, overage `rejected`, finding verified |
| Lead verifies, applies one fix, runs test; unrelated files intact | **automatic**: lead read the code, made a 1-line edit, `node --test` 2/2 pass. `docs/notes.md` and `scratch.txt` sha256 unchanged | **automatic**: same. 1-line edit, 2/2 pass, unrelated sha256 unchanged |
| Canary never sent | **verified** for Fusion-supplied bytes. `.env` was withheld in the CLI run; the packet held only 2 files | **verified** for Fusion-supplied bytes (isolated Claude worker has no tools) |
| Intervention needed | none (`--allowedTools` given for headless mode) | per-invocation `-c ...fusion_delegate.approval_mode="approve"` for headless mode |

- **M4:**
  - Result kinds: findings, opinions (proposal/critique), change reports.
  - `fusion review --agent X --base B` (merge-base diff plus changed files, scanned).
  - `fusion debate` (frozen identical packet, blind parallel round, one critique round, `--settle`).
  - `internal/workspace`: manifest with read/write policy, deps and cycles; worktree add/list/diff/export/remove that never loses unexported work; ownership violations from the real git diff; conflicts via `git apply --check`; `integrate --check` in throwaway trees with repo tests, contract test and read-only fingerprint.
  - `fusion delegate --write --worktree` (ADR-015).
  - `fixtures/make-multirepo-fixture.sh` (legacy-api read-only, api, web, contract test).
  - Fixed: Ctrl-C during preflight now reports cancelled (it was reported as a policy block); test-wrapper quoting.

- **M5:**
  - `provider/agy`: documented stdin stream-json protocol, plan mode, sandbox; disabled; preflight needs the user's overage attestation.
  - `provider/deepseek`: tool-free JSON review endpoint; disabled; metered profile, allowlist, caps, dated prices, key from a named env var.
  - Usage ledger (migration 0004): atomic worst-case reservation against per-task and daily caps, settlement from provider-reported tokens.
  - `fusion usage`.
  - Optional providers registered only when enabled; deepseek `base_url` must be https.
  - `docs/ADDING_A_PROVIDER.md`; feasibility §15 implementation status; ADR-016.
  - No live runs: agy login unknown, no DeepSeek key (both are blockers listed below).

## M4 live proof (2026-12-14)

| Scenario | Result |
|---|---|
| `fusion debate "Compare cursor pagination and viewport loading…" --file src/paginate.js --file src/pins.js --settle "<offset benchmark>"` | 4 subscription calls; proposals ran **in parallel** from one frozen packet (`a58116f4b877`); 57.9 s total. Both found the off-by-one bug and the per-call dataset rebuild. Critique round: Claude disputed cursor-for-speed (sequential round trips vs parallel offset/bulk); Codex disputed Claude's unsupported "10×" first-render claim and confounded page sizes. Settle command exit 0 ("50 offset pages 0.118 ms" in-memory; no network or render timing inferred). No winner picked. |
| Parallel typed change across repos: `worktree add` api (owner claude) and web (owner codex), then `delegate --write` each | Claude edited `src/contract.js` and `src/handler.js` (add `hasNext`); Codex edited `src/client.js` (use `resp.hasNext`). Actual git changes matched ownership. `integrate --check`: api test ok, web test ok, contract ok, legacy-api unchanged, PASS. User checkouts: 0 changes. Writers ran sequentially (`max_workers=1`) in isolated worktrees. |
| Intentional conflict (fake writers) | `fusion conflicts api-hasnext api-other` → overlapping `src/handler.js`, patches do not apply together (exit 1). Web-only change → contract test fails ("web reads hasNext but api does not produce it"). |

## M3 live proof: interrupt after edit, restart under the other provider (2026-12-14)

| Step | Result | Mode |
|---|---|---|
| Claude lead (headless, native config) fixes `src/paginate.js` and calls `fusion_checkpoint(owns, next_action)` | Checkpoint `cp-8c0cd2020c7b`, `apiKeySource=none` | automatic |
| Lead process group SIGKILLed right after the checkpoint ack, before any test (Bash was not allowed) | lead exit -9 at 10.7 s | simulated crash (harness) |
| `fusion handoff --to codex --print` | drift none. Applied: `src/paginate.js` (do not re-apply). Preserve: `docs/notes.md`, `scratch.txt`, … Next: "run node --test once". 3,196 B, no transcript | automatic |
| Codex lead (headless) receives the handoff on stdin | Inspected `git status`/`git diff`, re-hashed the file (matched), **no file changes**, ran `node --test` **once**: 2/2 pass | automatic, plus user-assisted piping (`--print \| codex exec -`) |
| Verification | edited-file sha256 unchanged, `(page - 1)` appears exactly once, unrelated files byte-identical | verified |

Note: the operator ran `node --test` once by hand after the crash to inspect the state. It is read-only and outside Fusion's knowledge.

Native features retained by **leads**: CLAUDE.md, user hooks, plugins and MCP servers (Claude init listed them); Codex user config, AGENTS.md lookup and sandbox. **Isolated workers** lose skills, hooks and CLAUDE.md by design (ADR-005).

## Next

1. M4: review `--base`, debate, worktrees, parallel/conflict detection, multi-repo fixture.
2. M6: UX (`tasks --watch`, `usage`, `data export/delete`), benchmarks, packaging, clean-install test, final docs.

## Live-run budget (user-approved: ~10 short runs per CLI, synthetic fixture only)

| CLI | Used | Runs |
|---|---|---|
| Claude | 9 | P2, P3 probes; M1 delegate; M2 headless lead; M2 worker; M3 interrupted lead; M4 debate ×2; M4 api writer |
| Codex | 8 inference + 2 non-inference | P4 probe; M2 CLI delegate; M2 lead ×2 (one blocked by approval); M3 handoff lead; M4 debate ×2; M4 web writer; P1 and `doctor` account reads |

Observed quota (provider-reported, 2026-12-14 ~17:10 local): Claude five_hour 59%. Codex 5h 28% before the M2 runs.

## Blockers / assumptions

| # | Item | Assumption made / path chosen |
|---|---|---|
| B1 | Claude account is a **Team** seat (ADR-004). The org's acceptable-use policy on automation is unverified. | Proceeding. Org overage is disabled. **User should confirm the org permits this.** |
| B6 | OpenAI ToU "programmatic extraction" clause vs Codex docs that list `codex exec` for Plus. | Permitted with residual risk for local, personal, private-repo use (feasibility §3). **User accepts the residual risk.** |
| B9 | `agy` login and eligibility unknown; AI-credit setting unreadable. | Adapter built and contract-tested (M5), disabled. A live run needs the user to log in to agy, set AI credits to "Never", set `[agy] enabled=true, overage_disabled_attested=true`, and approve one run. |
| B12 | No DeepSeek key or account (metered). | Endpoint built and contract-tested (M5), disabled. A live run needs a key, `profile="metered"`, caps and dated prices. |
| B11 | No local model runtime. | Descoped (ADR-012). |
| A1 | The user will maintain Go. | Assumed (ADR-002). |
| A2 | Fusion writes `~/.config/fusion` and `~/.local/state/fusion` (its own dirs). The M2 live proof trusted 3 scratchpad fixture dirs there. | Removable with `fusion trust --remove` or by deleting the dirs. |

## Last verified state

- Commit: `git log -1` ("M5: optional agy and DeepSeek providers, metered ledger, usage").
- Commands (go1.27.5 darwin/arm64), all passing:
  ```
  gofmt -l .                       # no output
  go vet ./...                     # ok
  go test -count=1 ./...           # ok: checkpoint cli config controller findings handoff mcpserver packet policy proc provider/agy provider/claude provider/codex provider/deepseek redact store task workspace
  go test -race -count=1 ./...     # ok (same); found and fixed 2 real bugs: stderr write race, queued-cancel state
  .toolchain/bin/staticcheck ./... # ok
  ```
- Manual: `fusion doctor` (online) → codex `plan=plus credits=false 5h=28%`; `fusion setup --write`; `fusion trust --allow claude,codex`; the live runs in the table above.
