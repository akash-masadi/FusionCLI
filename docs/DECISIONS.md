# Architecture decision records

Format: context → options → decision → consequences.
- Debates with GPT-6.3 Astra (`openai/gpt-6.3-astra`, run as an opposing-case subagent) are summarized inline.
- Spec deviations are tagged **[DEVIATION]**.
- This file also serves as the spec's `docs/decision.md`; see ADR-013 for doc consolidation.

---

## ADR-001: Overall approach: symmetric local MCP bridge + standalone CLI, coexisting with the Codex plugin

**Context.** The spec requires bidirectional delegation between the official Claude Code and Codex CLIs on existing subscriptions, and it asks for a comparison of existing tools first. Evidence: [competitors.md](research/competitors.md), [feasibility.md](research/feasibility.md), [architecture-review.md](research/architecture-review.md) and [local-observations.md](research/local-observations.md).

**Options scored** (0–5, spec weights; scores come from documentation and installed source only, and untested features earn no credit):

| Option | Fidelity 25% | Bidirectional 25% | Recovery/isolation 20% | Resources 10% | Setup 10% | Maint/licence 10% | Weighted | Disposition |
|---|---|---|---|---|---|---|---|---|
| Claude Code + OpenAI Codex plugin 1.0.6 (installed) | high | **Claude→Codex only** | no worktree isolation; `transfer` ships full transcript | good | done | Apache-2.0, OpenAI-maintained | 3.50 | **Keep as a coexisting baseline**; it doesn't meet the bidirectional requirement |
| PAL MCP `clink` | med | partial | low | med | med | community | 2.90 | Rejected: API-key tools must be disabled, and it duplicates our controller without policy |
| OpenCode (+ Claude/ChatGPT auth) | **loses CLAUDE.md, hooks, MCP, skills** | yes (within OpenCode) | med | med | med | MIT | 2.60 | Rejected as default: native fidelity loss; ChatGPT login held by a third-party client |
| cc-suite / claude-octopus | med | yes | low | med | low | single maintainer; rewrites CLAUDE.md; unpinned `npx -y` | 2.55 | Rejected: rewrites user instructions; supply-chain risk |
| Agent of Empires | high (native terminals) | **no machine-readable delegation** | worktrees | tmux needed | med | OSS | 2.50 | Rejected: concurrent terminals ≠ delegation |
| Claude Squad | high | no | worktrees | tmux | med | AGPL | 2.30 | Rejected |
| OpenClaw | strips Claude config | via gateway | med | **≥1 GiB per Claude process, always-on gateway** | high effort | OSS | 2.20 | Rejected: resource cost; two routes reuse subscription tokens outside the official client |
| OpenRouter / gateways | n/a | n/a | n/a | — | — | — | — | Rejected as a default: metered billing, separate from subscriptions; optional metered route only |
| `claude mcp serve` for Codex→Claude | exposes Claude's **tools**, not Claude reasoning | no | — | — | — | — | — | Rejected: doesn't delegate to Claude |
| **Fusion: shared stdio MCP bridge + CLI** (this project) | high: leads stay native | **both directions, same policy** | durable tasks, checkpoints | measured 16 MB idle (Go) | small | own code (MIT) | unscored until proven | **Chosen** |

Evidence coverage: about 60% documented, about 15% locally verified (help, status, schema), live behaviour 4 tiny probes. Neither direction was proven live before implementation.

**Decision.** Build a small **standalone Go binary** that is both an MCP stdio server (registered per project in both CLIs) and a CLI. Leads remain the unmodified official interactive CLIs, which keeps their native hooks, skills, instructions and MCP servers. Workers are the official CLIs run headlessly, under Fusion's policy. The installed Codex plugin stays untouched and can still be used. Fusion does not depend on it, because:
- it is one-directional;
- its `rescue` writes into the live checkout;
- its `transfer` sends a full transcript, which violates the minimal-context requirement.

The architecture review warned against maintaining two policy implementations, so both directions go through Fusion.

**Consequences.**
- Fusion cannot control a lead's own edits (the guarantee scope is in ARCHITECTURE §1).
- A reverse-direction implementation (Codex→Claude) is required, and no existing maintained tool offers it.

**What would change this.**
- An official Anthropic plugin for Codex, or an OpenAI plugin for the reverse direction, with structured results.
- Evidence that host MCP timeouts make delegation unusable even with the async pattern.
- An Anthropic statement against `claude -p` orchestration on subscriptions.

---

## ADR-002: Implementation stack: Go 1.27, official MCP Go SDK, pure-Go SQLite

**Context.** Spec §5 prefers Go. Go wasn't installed; the user approved `brew install go` (now go1.27.5). The user's personal primary stack is TypeScript.

**Measured** ([stack.md](research/stack.md), median of 30 runs, quiet machine):

| | Go | Node 22 + TS MCP SDK | Bun compiled |
|---|---|---|---|
| warm `--version` | 4.1 ms | 70.6 ms (22.4 ms with lazy imports) | 29.9 ms |
| idle RSS, MCP server with SQLite open | **16.2 MB** | 70–74 MB | 52 MB |
| idle CPU | 0.0 % | 0.5–0.7 % | 0.5–0.7 % |
| MCP `initialize` | 6.3 ms | 98 ms | — |
| artifact | 12 MB static, cross-compiles | needs a Node runtime | 64 MB, `allow-jit` signing |

**Debate (GPT-6.3 Astra, opposing case).**
- **Astra's case.** Optimise the product before the runtime. Two Node bridges cost only about 108 MB, roughly 0.7% of 16 GiB. A lazy Node CLI meets the startup target. Node 22's end-of-life and experimental `node:sqlite` can be avoided with Node 24 plus better-sqlite3. Process supervision was a tie, and maintenance in the maintainer's strongest language matters more. It ranked the Node-EOL argument and the eager-import startup comparison as my weakest evidence.
- **It conceded Go from day one if:**
  - (a) standalone, symmetric, per-session MCP is a committed requirement;
  - (b) the 50 MB idle ceiling with an official SDK is a real criterion;
  - (c) runtime-free distribution is near-term;
  - (d) the maintainer accepts owning Go.
- **Resolution on evidence.**
  - (a) Holds. ADR-001 found no alternative for Codex→Claude, and the review itself requires a single policy implementation for both directions, so per-session MCP in both hosts is required.
  - (b) The spec lists 50 MB idle as a target. Only Go met it with the official SDK. Raw Node met it only by dropping the SDK, which adds protocol-maintenance risk.
  - (c) The spec targets macOS arm64 and then Linux arm64/amd64. Go cross-compiles those with no extra tooling.
  - (d) Is an assumption, recorded as a blocker note in PROGRESS. Mitigation: a small codebase, standard library first, and typed boundaries.
- **Points conceded to Astra:** Node EOL is not a deciding argument, and the startup gap is irrelevant to perceived latency.

**Decision.** Go 1.27.5, `github.com/modelcontextprotocol/go-sdk` (v1.x), `modernc.org/sqlite` (CGO off), `github.com/spf13/cobra`. TOML via `github.com/BurntSushi/toml`. Standard library otherwise.

**Consequences.**
- There is a language switch for the user.
- Bubble Tea is deferred (ADR-011).
- `go test -race` needs CGO, which is available on macOS with Xcode CLT.

**Revisit if** Fusion becomes a host plugin (then use the host's language), or if the user declines to maintain Go.

---

## ADR-003: Subscription-only by default; billing verified per run, not assumed

**Context.**
- Spec §7 says to keep auth inside the official clients and that unknown billing blocks.
- `--bare` silently switches Claude to API-key auth.
- `ANTHROPIC_API_KEY` and `CODEX_API_KEY` override subscriptions.

Live probes (local-observations P1–P4) found machine-readable billing signals:
- Claude `system/init.apiKeySource` (`"none"` on OAuth) and `rate_limit_event` (`isUsingOverage`, `overageStatus:"rejected"`, `overageDisabledReason:"org_level_disabled"`).
- Codex `account/read.planType=plus` and `account/rateLimits/read.credits.hasCredits=false`.

**Options.**
1. Trust the login status.
2. Strip keys silently.
3. **Block on key presence, use an allowlisted child env, verify before the run and during the run, and abort on mismatch.**

**Decision.** Option 3. Never use `--bare` or the Agent SDK on subscription routes. Claude: preflight with `claude auth status` (`authMethod=claude.ai`, `apiProvider=firstParty`); during the run require `apiKeySource=="none"`, and kill the worker if `isUsingOverage==true`. Codex: preflight via app-server with `type==chatgpt` and the plan in the allowlist, and block on `rateLimitReachedType!=null` or `credits.hasCredits==true`. To allow credits, set `allow_codex_credits=true` explicitly in the metered profile.

**Consequences.**
- One extra non-inference app-server round trip (about 2 s) per Codex delegation. A 60 s cache keyed by process is acceptable.
- What Fusion can't guarantee is documented in `fusion doctor`: org-level overage toggles, and credit purchases made in UIs.

---

## ADR-004: Claude account is a Team seat, not Pro [DEVIATION from the spec's assumption]

**Context.** `claude auth status` reports `subscriptionType:"team"`. Team falls under Anthropic's Commercial Terms, and Claude Code is included in Team seats. Org-level overage is disabled (`org_level_disabled`), so no paid spillover is possible on this seat, as observed in the probe.

**Decision.** Treat `claude-code/claude.ai-team` as an eligible subscription route. Record the residual risk that the organization's acceptable-use policy for automation is unverified; it's listed in the PROGRESS blockers as user-confirmable. Fusion re-checks `subscriptionType` and blocks if it changes from the value recorded at `fusion trust` time.

---

## ADR-005: Workers are isolated by default; only previewed bytes are sent

**Context.** The architecture review's risk #2 is that a preview can omit what a worker can still read. Feasibility B4 notes that non-bare `claude -p` runs project hooks and `.mcp.json`. Probe P3 shows `--safe-mode --tools "" --strict-mcp-config` keeps OAuth and suppresses hooks, CLAUDE.md and MCP servers. Codex has no tool-disable switch, and its read-only sandbox does not restrict reads.

**Decision.**
- Default `isolated` profile. For Claude, the packet goes in on stdin and the worker has zero tools. For Codex, it runs in a temp snapshot cwd with only the packet files, `--sandbox read-only --ignore-user-config --ignore-rules --ephemeral`. A residual read capability remains for Codex and is disclosed in every preview.
- `native-readonly` is opt-in per trusted project. The worker reads the repo with its native instructions and skills, and the preview warns that reads go beyond the packet.

**Consequences.**
- Isolated workers lose native skills and hooks (disclosed as "behavior lost").
- Leads keep full native behavior.

---

## ADR-006: Async MCP delegation (delegate returns fast; status waits are bounded)

**Context.** Codex's default stdio `tool_timeout_sec=60` (review §MCP). Claude's tool timeout is long, but idle timeouts exist.

**Decision.**
- `fusion_delegate` accepts `wait_seconds` (default 40, max 50) and returns the result inline if the work finishes within that time. Otherwise it returns `{task_id, state}`. `fusion_status(task_id, wait_seconds≤50)` long-polls.
- `fusion setup` writes `tool_timeout_sec = 120` for the Fusion server in project Codex config, with headroom.
- The worker is owned by the MCP server process. If the host disconnects (stdin EOF), Fusion cancels the owned work and marks the task `interrupted`.

---

## ADR-007: Checkpoints use content hashes in SQLite, not git objects

**Context.** The spec suggests checkpoints. The review notes that private refs and stashes can retain secrets and miss state.

**Decision.** A checkpoint records HEAD, branch, porcelain status, and a sha256 per changed, untracked or staged path. Denylisted secret paths get size+mtime only. It also records the task objective, decisions, the next action, and the last verified test. It never writes git objects. Reversible patch export is a separate, explicit command (M4).

**Consequences.** A checkpoint detects drift; it is **not a backup**. The README says so.

---

## ADR-008: One Fusion-owned worker by default (two agents total including the lead)

**Context.** Spec §6 sets two active agents by default. Fusion cannot count unrelated terminals.

**Decision.** A global slot table in SQLite allows `max_workers=1`. Extra requests queue, owned by the requesting process. The `debate` exception is that two workers may run when no lead session is bound (CLI invocation). There is no recursion (FUSION_DEPTH plus no worker MCP).

---

## ADR-009: Findings are untrusted; validated against the frozen packet

**Decision.** The schema is: severity enum, file, symbol, line range, evidence, impact, fix, confidence (0–1), test_suggestion. Each finding is marked `verified_reference=true` only if its file is in the packet, the symbol occurs in that file's content, and the lines are in range. Text is sanitized (C0/C1 controls, ESC/OSC, bidi controls) before display. Findings are never interpolated into shell commands. Automatic fix/review cycles are capped at 2 (spec §9).

---

## ADR-010: Codex worker uses `codex exec --json`, with app-server for non-inference account/quota reads [DEVIATION, partial]

**Context.** The spec asks Fusion to verify app-server over stdio. app-server is `[experimental]` (B5), and its full lifecycle includes server→client approval requests that a read-only worker doesn't need. `exec --json` gives a simple, verified JSONL contract (P4).

**Decision.**
- M1–M3 use `exec --json` for runs, and app-server only for `initialize`/`account/read`/`account/rateLimits/read`/`model/list`.
- Cancellation is a process-group signal. `turn/interrupt` via app-server is evaluated in M6 if cancellation latency through signals is poor.
- The app-server schema is diffed at `fusion doctor --schema` time.

---

## ADR-011: No full TUI; dashboard is `fusion tasks --watch` with plain/JSON output [DEVIATION]

**Context.** Spec §2 says to avoid a full TUI until the core path is proven. §9 asks for a dashboard.

**Decision.** M6 delivers `fusion tasks [--watch] [--json]`. It redraws only on change, supports `NO_COLOR` and narrow terminals, and shows provider, runtime, model, branch, state, elapsed time, observed vs estimated usage and unknowns. A Bubble Tea TUI is descoped until the user asks for it.

---

## ADR-012: Gemini CLI dropped; Antigravity CLI is the Google route; local models deferred [DEVIATION / scope cut]

**Context.**
- Gemini CLI no longer serves consumer and AI Pro accounts (feasibility B10).
- `agy` 1.4.7 is installed, but its login is unknown (B9).
- No local runtime is installed, and model downloads are not authorized (B11).

**Decision.**
- M5 implements an `agy` Agent adapter, contract-tested on fixtures and disabled until `fusion trust --enable agy`.
- M5 implements a DeepSeek review-only Endpoint, disabled by default and metered-profile only, contract-tested against a local fake HTTP server.
- Local models: no adapter until a runtime is approved. `codex --oss` is the preferred future path.

---

## ADR-013: Documentation consolidation [DEVIATION]

The spec's §12 file names collide with this brief's names on macOS's case-insensitive filesystem (`docs/plan.md` vs `docs/PLAN.md`). The mapping is:

| Spec name | Lives in |
|---|---|
| `docs/plan.md` | `docs/PLAN.md` |
| `docs/decision.md` | `docs/DECISIONS.md` |
| `docs/feasibility.md` | `docs/research/feasibility.md` |

---

## ADR-014: MCP approvals stay native; trust is out-of-band; Codex read-only tools are pre-approved

**Context.** In the M2 live proof:
- Codex 0.177.3 requires approval for every MCP tool call. Under `approval_policy="never"` the call fails ("MCP tool call requires approval, but approval policy is never").
- Codex's per-server and per-tool `approval_mode` accepts `auto | prompt | writes | approve`. This was verified locally from the config-parse error message.
- `codex exec --trust` would persist project trust into `~/.codex/config.toml`, which is a global config edit.
- Claude Code loads project `.mcp.json` in `-p` mode, and its tool permissions decide MCP calls.

**Options.**
1. Auto-approve all Fusion tools.
2. Leave everything on prompt.
3. Pre-approve only the read-only tools (`fusion_status`, `fusion_tasks`, `fusion_cancel`), and keep `fusion_delegate`, which sends code to another provider, on the host's native approval. Trust is granted out-of-band by `fusion trust`.

**Decision.** Option 3.
- `fusion setup --write` writes `[mcp_servers.fusion.tools.<tool>] approval_mode = "approve"` for the three read-only tools only.
- Headless automation that needs unattended delegation must opt in per invocation (`-c 'mcp_servers.fusion.tools.fusion_delegate.approval_mode="approve"'`) or via Claude's `--allowedTools mcp__fusion__fusion_delegate`. That is the user's explicit choice.
- Fusion never runs `codex exec --trust`.

**Consequences.**
- Interactive users see one native approval per delegation in Codex, and in Claude Code unless the tool is allowed. That approval is the "preview before sharing" moment; the tool result also carries the packet manifest.
- Two independent gates must both pass: the user's out-of-band `fusion trust`, and the host's approval.

---

## ADR-015: Writes happen only in Fusion-owned worktrees; integration is check-only; debate never picks a winner

**Context.** Spec §8–9 calls for one writer per workspace, worktrees for concurrent writers, explicit file ownership, conflict reporting, reversible patch export, and "never blindly merge". The architecture review (risk #6) adds: never replay uncertain writes.

**Decision.**
- `fusion delegate --write` requires `--worktree NAME`. The worktree lives under Fusion's state dir on a `fusion/<name>` branch, so the user's checkout is never a write target. It is CLI-only (explicit human), not exposed through MCP. Read-only workspace repos are refused.
- The Claude write worker gets `Read,Edit,Write,Grep,Glob` with **no Bash**. The Codex write worker uses `--sandbox workspace-write` with the worktree as its cwd.
- After a write, Fusion reads the **actual** changed files from git and compares them with the worktree's `--owns`. The worker's self-report is shown as untrusted.
- `fusion worktree remove` refuses while the current patch differs from the last export (`--force` discards). `export` writes a `git apply`-able patch, which makes the work reversible.
- `fusion integrate --check` applies patches onto their base in throwaway detached worktrees, in dependency order, then runs each repo's test and the workspace contract test with `FUSION_REPO_<NAME>` pointing at the integrated trees. It fingerprints read-only repos before and after. Nothing is merged into real branches. There is no `integrate` without `--check`.
- `fusion conflicts A B` reports overlapping files plus a real `git apply --check` of B on top of A.
- `fusion debate` freezes one packet (digest asserted equal for both agents), runs one blind round in parallel (two worker slots, CLI-only, ADR-008), then one critique round. `--settle` runs a user command and reports its exit code. Fusion never chooses a winner.

**Consequences.**
- Writes need an explicit worktree step. Worktrees share git metadata and are not sandboxes; this is disclosed on `worktree add`.
- The default `max_workers=1` serialises writers: "parallel" means isolated, independent changes rather than simultaneous runs, unless `max_workers` is raised.
- Codex `workspace-write` allows reads anywhere (ADR-005 disclosure applies).

---

## ADR-016: Optional providers are disabled by default and must bound billing before they run

**Context.** Spec Stage 4 asks for the most useful verified Gemini route and a disabled-by-default DeepSeek review adapter, with contracts proven by fixtures when credentials are absent. Evidence:
- `agy` 1.4.7 is installed, but its login is unknown, it has no non-billable status command, and its AI-credit overage setting is unreadable (B9).
- Gemini CLI is unsupported for consumer accounts (B10).
- There is no DeepSeek key (B12).

**Decision.**
- **agy**: an Agent adapter using the documented stdin stream-json protocol (`--input-format stream-json --output-format stream-json --mode plan --sandbox --json-schema`). It is registered only when `[agy] enabled = true`. Preflight blocks until the user sets `overage_disabled_attested = true` (meaning they set AI credits to "Never"). It also blocks on `GEMINI_API_KEY`/`GOOGLE_API_KEY`. It is review-only.
- **DeepSeek**: a tool-free endpoint that implements `Agent` plus `Estimator` and refuses non-isolated profiles. It is registered only when `[deepseek] enabled = true`, and it requires all of:
  - `profile = "metered"`;
  - a model allowlist;
  - `max_output_tokens` and `max_input_bytes`;
  - dated prices;
  - the key in a named env var, read at call time.
- **Ledger** (`usage` table): before a metered dispatch, Fusion atomically reserves the worst-case cost (input bytes/4 × input price, plus max output tokens × output price) against `[metered] per_task_usd_cap` and `daily_usd_cap`. Concurrent reservations count against the caps. Reservations are settled from provider-reported tokens and released on failure. If either cap is missing, metered routes are refused. Subscription usage is recorded as tokens only and is never priced or counted against metered caps.

**Consequences.**
- Both adapters are contract-tested only. Live status stays "documented" or "blocked" until the user approves a run.
- The caps are Fusion-side estimates, and the README and `fusion usage` say the provider cannot enforce them.
- Cost uses configured prices, never invented ones.
