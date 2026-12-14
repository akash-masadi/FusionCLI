# Progress

## Current milestone

**M3: durable recovery (checkpoint, handoff, resume) plus failure simulations.** M1 and M2 are complete and verified.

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

## M2 live proof (2026-12-14, synthetic fixture, user-approved budget)

| Step | Claude lead → Codex worker | Codex lead → Claude worker |
|---|---|---|
| Lead receives objective, requests second opinion via documented interface (MCP `fusion_delegate`) | **automatic**: `claude -p` (native config, hooks and plugins loaded) called `mcp__fusion__fusion_delegate` | **automatic**: `codex exec` called `fusion.fusion_delegate`, then `fusion_status`. The first attempt was **blocked** by Codex's MCP approval policy; the fix is ADR-014 |
| Worker gets minimal approved input, returns file, symbol, explanation, test | **automatic**: answered from durable task `t-a51cfbf4ea6a`. This was an idempotent replay of the identical CLI delegation run 1 min earlier, so Codex was not re-run. That CLI run: 9.7 s, HIGH `src/paginate.js:14 paginate`, verified, conf 1.0, fix `(page - 1) * pageSize`, test suggestion | **automatic**: fresh Claude worker, 11.4 s, `apiKeySource=none`, overage `rejected`, finding verified |
| Lead verifies, applies one fix, runs test; unrelated files intact | **automatic**: lead read the code, made a 1-line edit, `node --test` 2/2 pass. `docs/notes.md` and `scratch.txt` sha256 unchanged | **automatic**: same. 1-line edit, 2/2 pass, unrelated sha256 unchanged |
| Canary never sent | **verified** for Fusion-supplied bytes. `.env` was withheld in the CLI run; the packet held only 2 files | **verified** for Fusion-supplied bytes (isolated Claude worker has no tools) |
| Intervention needed | none (`--allowedTools` given for headless mode) | per-invocation `-c ...fusion_delegate.approval_mode="approve"` for headless mode |

Native features retained by **leads**: CLAUDE.md, user hooks, plugins and MCP servers (Claude init listed them); Codex user config, AGENTS.md lookup and sandbox. **Isolated workers** lose skills, hooks and CLAUDE.md by design (ADR-005).

## Next

1. M3: checkpoint (content hashes), handoff packet, resume, interrupt-after-edit recovery (fake + 1 live), failure simulations through the CLI.
2. M4: review `--base`, debate, worktrees, parallel/conflict detection, multi-repo fixture.
3. M5: agy adapter and DeepSeek endpoint (disabled, contract tests). M6: UX, benchmarks, packaging.

## Live-run budget (user-approved: ~10 short runs per CLI, synthetic fixture only)

| CLI | Used | Runs |
|---|---|---|
| Claude | 5 | P2, P3 probes; M1 delegate; M2 headless lead; M2 worker (from Codex lead) |
| Codex | 4 inference + 2 non-inference | P4 probe; M2 CLI delegate; M2 lead (blocked by approval); M2 lead (success); P1 and `doctor` account reads |

Observed quota (provider-reported, 2026-12-14 ~17:10 local): Claude five_hour 59%. Codex 5h 28% before the M2 runs.

## Blockers / assumptions

| # | Item | Assumption made / path chosen |
|---|---|---|
| B1 | Claude account is a **Team** seat (ADR-004). The org's acceptable-use policy on automation is unverified. | Proceeding. Org overage is disabled. **User should confirm the org permits this.** |
| B6 | OpenAI ToU "programmatic extraction" clause vs Codex docs that list `codex exec` for Plus. | Permitted with residual risk for local, personal, private-repo use (feasibility §3). **User accepts the residual risk.** |
| B9 | `agy` login and eligibility unknown. | M5 builds a fixture-contract adapter, disabled by default. |
| B11 | No local model runtime. | Descoped (ADR-012). |
| A1 | The user will maintain Go. | Assumed (ADR-002). |
| A2 | Fusion writes `~/.config/fusion` and `~/.local/state/fusion` (its own dirs). The M2 live proof trusted 3 scratchpad fixture dirs there. | Removable with `fusion trust --remove` or by deleting the dirs. |

## Last verified state

- Commit: `git log -1` ("M2: Codex worker, durable tasks, MCP bridge, both directions").
- Commands (go1.27.5 darwin/arm64), all passing:
  ```
  gofmt -l .                       # no output
  go vet ./...                     # ok
  go test -count=1 ./...           # ok: cli config controller findings mcpserver packet policy proc provider/claude provider/codex redact store task
  go test -race -count=1 ./...     # ok (same); found and fixed 2 real bugs: stderr write race, queued-cancel state
  .toolchain/bin/staticcheck ./... # ok
  ```
- Manual: `fusion doctor` (online) → codex `plan=plus credits=false 5h=28%`; `fusion setup --write`; `fusion trust --allow claude,codex`; the live runs in the table above.
