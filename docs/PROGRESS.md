# Progress

## Current state

**All milestones (M1–M6) are complete and verified.** Fusion meets the definition of done, with the explicit descopes listed below. Work remaining is improvement, not completion (see HANDOFF.md, "Exact next 3 tasks").

## Completed

- **Phase 1 research** (2026-12-14):
  - [competitors](research/competitors.md)
  - [feasibility](research/feasibility.md), including §15 implementation status
  - [stack](research/stack.md) (measured)
  - [architecture review](research/architecture-review.md) (GPT-6.3 Astra, adversarial)
  - [local observations and live probes](research/local-observations.md)
- **Phase 2 design:** [ARCHITECTURE](ARCHITECTURE.md), [DECISIONS](DECISIONS.md) (ADR-001..016; Astra debate in ADR-002), [PLAN](PLAN.md).
- **M1:** `doctor`, `delegate --to claude` (subscription-verified, isolated worker, safe packets, verified findings, process-group cancel).
- **M2:**
  - Codex worker (`exec --json` plus app-server preflight).
  - SQLite store and task state machine.
  - Durable `Service`: idempotency, global worker slot, cross-process cancel, shutdown → interrupted.
  - Trust config plus untrusted `fusion.toml` (intersect-only).
  - MCP server (`fusion_delegate|status|cancel|tasks`).
  - Commands: `setup`, `trust`, `tasks`, `cancel`, `providers`, `plan --dry-run`.
  - Live proof in both directions.
- **M3:**
  - Content-hash checkpoints and verified handoff (`--preview|--print|--exec`); `resume`; MCP `fusion_checkpoint`.
  - Failure simulations through the CLI.
  - Live cross-provider recovery.
- **M4:**
  - `review --base`, `debate` (blind parallel round, one critique round, `--settle`).
  - Workspace manifest and Fusion-owned worktrees; write delegation in worktrees; ownership checks from the real git diff; conflicts; `integrate --check`.
  - Live debate and live cross-repo parallel change.
- **M5:**
  - `agy` adapter and DeepSeek endpoint (both disabled by default, contract-tested).
  - Metered usage ledger with atomic caps; `fusion usage`; ADDING_A_PROVIDER.md.
- **M6:**
  - `tasks --watch` (redraws only on state change).
  - `data export|delete` (VACUUM plus WAL truncate).
  - Benchmarks ([BENCHMARKS.md](BENCHMARKS.md)).
  - `Makefile` (`gate`, `fuzz`, `bench`, `release`, `install-test`); cross-compiled release with checksums; `scripts/clean-install-test.sh`.
  - Queue-worker fixture and live review (scenario 2); AGENTS.md and CLAUDE.md project guidance; final README.
  - Fixed: oversized diffs are rejected before secret scanning (it cost 0.57 s per 5 MB).

## M2 live proof: delegation in both directions (2026-12-14, synthetic fixture, user-approved budget)

| Step | Claude lead → Codex worker | Codex lead → Claude worker |
|---|---|---|
| Lead receives objective, requests second opinion via documented interface (MCP `fusion_delegate`) | **automatic**: `claude -p` (native config, hooks and plugins loaded) called `mcp__fusion__fusion_delegate` | **automatic**: `codex exec` called `fusion.fusion_delegate`, then `fusion_status`. The first attempt was **blocked** by Codex's MCP approval policy; the fix is ADR-014 |
| Worker gets minimal approved input, returns file, symbol, explanation, test | **automatic**: answered from durable task `t-a51cfbf4ea6a`. This was an idempotent replay of the identical CLI delegation run 1 min earlier, so Codex was not re-run. That CLI run: 9.7 s, HIGH `src/paginate.js:14 paginate`, verified, conf 1.0, fix `(page - 1) * pageSize` | **automatic**: fresh Claude worker, 11.4 s, `apiKeySource=none`, overage `rejected`, finding verified |
| Lead verifies, applies one fix, runs test; unrelated files intact | **automatic**: 1-line edit, `node --test` 2/2 pass, `docs/notes.md` and `scratch.txt` sha256 unchanged | **automatic**: same |
| Canary never sent | **verified** for Fusion-supplied bytes (`.env` withheld) | **verified** (isolated Claude worker has no tools) |
| Intervention needed | none (`--allowedTools` for headless mode) | per-invocation `-c …fusion_delegate.approval_mode="approve"` for headless mode |

## M3 live proof: interrupt after edit, restart under the other provider

| Step | Result | Mode |
|---|---|---|
| Claude lead fixes `src/paginate.js` and calls `fusion_checkpoint(owns, next_action)` | checkpoint `cp-8c0cd2020c7b`, `apiKeySource=none` | automatic |
| Lead process group SIGKILLed right after the checkpoint ack, before any test | exit -9 at 10.7 s | simulated crash (harness) |
| `fusion handoff --to codex --print` | drift none; applied `src/paginate.js` (do not re-apply); preserve `docs/notes.md`, `scratch.txt`; next: "run node --test once"; 3,196 B, no transcript | automatic |
| Codex lead receives the handoff on stdin | inspected the diff, re-hashed the file (matched), **no file changes**, ran `node --test` **once**: 2/2 pass | automatic, plus user-assisted piping |
| Verification | edited-file sha256 unchanged, fix present exactly once, unrelated files byte-identical | verified |

The operator ran `node --test` once by hand after the crash to inspect the state. It is read-only and outside Fusion's knowledge.

## M4 live proof

| Scenario | Result |
|---|---|
| `fusion debate "Compare cursor pagination and viewport loading…" --settle "<offset benchmark>"` | 4 subscription calls; blind proposals ran **in parallel** from one frozen packet; 57.9 s. Both found the off-by-one bug and the per-call dataset rebuild. The critique round preserved real disagreements: cursor-for-speed vs parallel offset/bulk, and an unsupported "10×" claim. `--settle` exit 0 (in-memory timing only; no network claim). No winner picked. |
| Typed change across repos: api (Claude) and web (Codex) in separate Fusion worktrees | Actual git changes matched ownership. `integrate --check`: api test ok, web test ok, contract ok, legacy-api unchanged. User checkouts: 0 changes. Writers ran sequentially (`max_workers=1`). |
| Intentional conflict (fake writers) | Detected: overlapping `src/handler.js`, patches don't apply together. A web-only change fails the contract test. |

## M6 live proof: spec scenario 2 (queue-worker review)

`fusion delegate --to codex --read-only` on `fixtures/make-queue-fixture.sh` (a BullMQ-style sync worker), asking for reproducible evidence: 42.9 s. Codex returned 5 findings, all with verified references:
1. a duplicate CRM write on retry;
2. a double-counted counter after a partial commit;
3. a lost update in the read-modify-write;
4. job-ID reuse;
5. no stalled-job recovery.

**Independent verification:** the 4 reviewer-supplied tests for findings 1–4 were run locally against the unchanged code, and **all 4 fail**, confirming the findings (0 false positives among testable findings). Finding 5 was confirmed by inspection; its test needs an API that doesn't exist yet.

## Spec §11 scenario coverage

| # | Scenario | Status |
|---|---|---|
| 1 | Pagination bug in a synthetic 25,000-pin endpoint; first render vs total load kept separate | **live**: delegate (both providers), MCP leads, debate with settle measurement. No network or render latency inferred. |
| 2 | Review a BullMQ-style sync worker; demand failing tests | **live**: 5 findings, 4 confirmed by failing tests |
| 3 | Typed NestJS-style response and Angular-style consumer in separate repos; legacy unchanged; schema agreement | **live** (M4) |
| 4 | Kill a worker after an edit, restart and hand off once; unknown billing, quota, revoked access, unavailable destination | **live** handoff (M3). Failure classes **simulated** with fakes (`TestFailureSimulations`, `TestUnavailableProvider`) |
| 5 | Two agents active, request another: bounded concurrency, responsive cancel, no circular wait | **simulated**: `TestBoundedConcurrencyQueuesSecondTask`, `TestCancelQueuedTask`, recursion refusal tests, 50-cancel benchmark (0 orphans) |
| — | Baseline comparison against the existing Codex plugin | **not run.** It needs interactive `/codex:review` sessions and extra subscription runs; the budget went to Fusion's own proofs. Competitor scores are documentation-based (ADR-001). |

## Definition of done

- [x] Every in-scope requirement is implemented or explicitly descoped with a reason. Descopes:
  - Bubble Tea TUI (ADR-011)
  - Gemini CLI (ADR-012)
  - local models (ADR-012)
  - P2 providers
  - Codex app-server `turn/interrupt` (ADR-010)
  - plugin baseline benchmark (above)
  - named recipes: the existing commands cover PR review (`review`), bug repro (`delegate` + `debate --settle`), architecture comparison (`debate`) and multi-repo migration (`worktree` + `integrate --check`); untrusted project recipes add risk without a measured need
- [x] The full test suite passes (`make gate`: gofmt, vet, staticcheck, test, race; `make fuzz`).
- [x] The CLI installs and runs from a clean environment (`scripts/clean-install-test.sh`: PASS).
- [x] The docs match the code: README, ARCHITECTURE, DECISIONS, PLAN, HANDOFF, BENCHMARKS, ADDING_A_PROVIDER.

## Completion report

- **Works now:**
  - Claude↔Codex delegation in **both directions**, both from the shell and in-session via MCP, with automatic, verified, structured findings.
  - Checkpoint and handoff across providers without repeating edits.
  - Blind debate.
  - Review against a base.
  - Worktree-isolated parallel writes with conflict and contract checks.
  - Durable tasks with cancel and resume.
  - Usage and quota visibility; data export and delete.
- **Needs manual interaction:**
  - `fusion trust` (human-only, by design).
  - Claude's one-time project MCP approval.
  - Codex's per-call `fusion_delegate` approval (or an explicit per-invocation opt-in for headless use).
  - Piping or `--exec` for a cross-provider handoff.
- **Simulated (not live):** quota exhaustion, revoked auth, unknown billing, paid overage, context overflow, unavailable binary, bounded-concurrency contention, and the agy and DeepSeek routes.
- **Separate billing required:** DeepSeek (metered API), and any OpenAI/Anthropic API-key route. Purchased Codex credits are blocked by default.
- **Unresolved risks:**
  - B1: org policy for automating a Team seat.
  - B6: OpenAI ToU interpretation.
  - Codex app-server is experimental (schema drift).
  - Claude's announced `--bare` default for `-p` (preflight would block rather than silently bill).
  - Codex's read-only sandbox allows reads elsewhere (disclosed).
- **Delegation result:** Claude→Codex worked live and automatically (via MCP and the CLI). Codex→Claude worked live and automatically after ADR-014; its first attempt was blocked by Codex's MCP approval policy. Leads kept their native CLAUDE.md, hooks, plugins, MCP servers, AGENTS.md and sandbox. Isolated workers deliberately drop skills, hooks and instructions.
- **Single highest-value next improvement:** a `fusion` skill or slash command, generated per CLI by `fusion setup`. It would let the user say "/fusion review" in either lead, and remove the need to name `fusion_delegate` in prompts.

## Live-run budget (user-approved: ~10 short runs per CLI, synthetic fixture only)

| CLI | Used | Runs |
|---|---|---|
| Claude | 9 | P2, P3 probes; M1 delegate; M2 headless lead; M2 worker; M3 interrupted lead; M4 debate ×2; M4 api writer |
| Codex | 9 inference + 2 non-inference | P4 probe; M2 CLI delegate; M2 lead ×2 (one blocked by approval); M3 handoff lead; M4 debate ×2; M4 web writer; M6 queue review; P1 and `doctor` account reads |

Last observed quota (provider-reported): Claude five_hour 59% (~17:10); Codex 5h 33% / weekly 5% (17:40).

## Blockers / assumptions

| # | Item | Assumption made / path chosen |
|---|---|---|
| B1 | Claude account is a **Team** seat (ADR-004). The org's acceptable-use policy on automation is unverified. | Proceeding. Org overage is disabled (`org_level_disabled`). **User should confirm the org permits this.** |
| B6 | OpenAI ToU "programmatic extraction" clause vs Codex docs that list `codex exec` for Plus. | Permitted with residual risk for local, personal, private-repo use (feasibility §3). **User accepts the residual risk.** |
| B9 | `agy` login unknown; AI-credit setting unreadable. | Adapter built and contract-tested, disabled. A live run needs agy login, AI credits set to "Never", `[agy] enabled=true, overage_disabled_attested=true`, and approval. |
| B12 | No DeepSeek key (metered). | Endpoint built and contract-tested, disabled. A live run needs a key, `profile="metered"`, caps and dated prices. |
| B11 | No local model runtime. | Descoped (ADR-012). |
| A1 | The user will maintain Go. | Assumed (ADR-002). |
| A2 | Fusion writes only its own dirs (`~/.config/fusion`, `~/.local/state/fusion`). The live proofs trusted several scratchpad fixture dirs there. | Removable with `fusion trust --remove` or by deleting the dirs. |
| L1 | Linux binaries are cross-built (static ELF, arm64 and amd64) but not executed. | Documented as unverified. |

## Last verified state

- Commit: `git log -1` ("M6: UX, benchmarks, packaging, clean install, final docs").
- Commands (go1.27.5 darwin/arm64, 2026-12-14), all passing:
  ```
  make gate          # gofmt clean; go vet ok; staticcheck ok; go test ./... ok (19 pkgs); go test -race ./... ok (19 pkgs)
  make fuzz          # FuzzTerminal, FuzzParse, FuzzParseSelector, FuzzLines: 10s each, ok
  make release       # dist/fusion-*-{darwin-arm64,linux-arm64,linux-amd64} + SHA256SUMS
  make install-test  # scripts/clean-install-test.sh: PASS
  make bench         # see docs/BENCHMARKS.md
  ```
- Race detector history: found and fixed 2 real bugs (a stderr write race, and the queued-cancel state).
