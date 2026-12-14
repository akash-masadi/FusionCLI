# Fusion CLI: adversarial architecture review

2026-12-14 · Decision: **reject the proposed control guarantees; keep stdio as an adapter.**

The smallest useful product is a second opinion on bytes the user has approved.
The proposal instead gives a native lead direct workspace access, then promises a
separate tool can control that lead's writes, spending and recovery. It cannot.
The lead can edit without calling Fusion, start another CLI, or skip a checkpoint.
Scope guarantees to **Fusion-launched work** and distinguish observations from enforcement.

Evidence: [master prompt](../../Fusion-CLI-Master-Prompt.md) §§1–12,
[machine inspection](local-observations.md), local Claude help, installed plugin source
and vendor pages linked below (checked 2026-12-14). Versions: Claude Code 2.1.346,
Codex 0.177.3, Codex plugin 1.0.6. Docs are rolling, not pinned to these builds.
**UNVERIFIED:** live behavior in both directions, effective tenant policies, entitlements,
timeout overrides, resource use and isolation. No inference or credential-file inspection.
The controls and targets below are proposals, not test results.

## Top ten risks, in order

Blocker means stop the affected feature, not offline fixture work. Acceptable means
the stated degraded outcome is tolerable **after** the mitigation.

| # | Failure | Disposition | Minimum mitigation |
|---|---|---|---|
| 1 | Valid login silently consumes paid usage or violates a Team sharing rule | **Block live** | Verify effective plan, organization permission, destination and overage controls in the actual launch context; deny unknowns. |
| 2 | A preview omits files, instructions or secrets the worker can still upload | **Block private input** | Freeze approved excerpts outside the repo; deny other reads and validate against a synthetic canary. |
| 3 | Startup hooks, plugins or MCP run code, including another Fusion | **Block automated launch** | Verify effective customization suppression before real use; fail closed on uncontrolled execution surfaces. |
| 4 | Injected review persuades the privileged lead to run a command or disclose more data | **Block unattended action** | Return bounded evidence references; independently inspect and require trusted approval for side effects. |
| 5 | The model supplies its own scope, identity or approval via MCP | **Block sharing** | Bind one user-authorized packet to a trusted launch, destination and expiry; consume once transactionally. |
| 6 | A stale recovery overwrites a dirty file or repeats an edit | **Block automatic recovery** | Record preimages, reconcile current bytes, stop on ambiguity; never reapply automatically. |
| 7 | Two stdio servers both admit a worker; retries double-submit | **Block parallel use** | One machine-local admission slot and durable deduplication across hosts; reject busy work. |
| 8 | An orphan keeps reading or spending after cancel | **Block unattended runs** | Supervise the process group, bound lifetime, verify exit, quarantine uncertain ownership. |
| 9 | Host times out or closes before a review completes | **Accept interrupted review** | Return a durable handle immediately, bound waits, cancel on disconnect and expose last known status. |
| 10 | Upgrade, partial output or quota error looks like successful review | **Accept failed review** | Require a compatible terminal success, valid payload and clean exit; retain failure reason, never auto-fallback. |

## Cut the product before choosing a language

- Start with one synthetic Git repo, one fixed review objective, one worker, no worker
  writes, no queue. Explicit target only. Reject busy requests rather than building a
  dependency graph, fairness policy, approval queue or retry scheduler.
- Keep offline discovery, exact packet preview, `review`, `status` (includes bounded
  result), `cancel` and handoff preview. Defer generic delegation, separate providers,
  plan, result, usage and resume commands, automatic repair loops, debate and recipes.
  Do not expose empty commands. Preserve the requested feasibility research separately.
- Drop multi-repo writes, worktree pools, stash engine, TUI, PTY, daemon, search index,
  API budgets, local models and P1/P2 adapters from the proof. Installed `agy` is not
  evidence of entitlement. No model downloads. Keep hooks and skills on the lead only.
- Use the installed Node 22 runtime, small typed adapters and fixtures for the spike.
  No Go toolchain here. Reconsider Go for distribution or measured idle/cleanup problems.
  Use a single private SQLite file if two hosts share state; no DB server or ORM.
  One-shot mock proof can start with a single owner and atomic receipt files.
- Measure combined peak memory, process count, swap pressure, elapsed time and cleanup
  with a normal dev stack. Two leads plus two bridges already defeat a per-process
  “two agents” cap. Fusion cannot count unrelated terminals reliably. Enforce one
  owned worker; ask the user to run one lead. Performance on 16 GiB is **UNVERIFIED**.

## Strongest alternative: extend the existing workflow asymmetrically

1. Benchmark [OpenAI's plugin](https://github.com/openai/codex-plugin-cc) in a
   disposable, sanitized fixture first. Installed `commands/review.md` delegates
   backgrounding to Claude's Bash tool; `/codex:status`, `result` and `cancel` already
   exist. `rescue` is a broader subagent path. `commands/transfer.md` accepts a Claude
   JSONL source and creates a resumable Codex thread. Exclude transfer from minimal
   disclosure; do not confuse import with approved reconstruction. Plugin enforcement
   of Fusion's scope, billing, cancellation and automatic invocation is **UNVERIFIED**.
2. For Codex → Claude, test a single fixed `review` wrapper on the same frozen packet,
   first with mocks. A user-launched wrapper is a baseline, not automatic delegation.
   [Claude's MCP server](https://code.claude.com/docs/en/mcp) exposes **tools** and
   leaves confirmation to the client. It gives Codex another shell/file interface,
   not Claude reasoning. Reject that shortcut.
3. In parallel design terms, the shared-MCP experiment in §4 needs only a thin mock
   adapter over the same wrapper. Adopt it for both directions **only if** the plugin
   cannot satisfy the same disclosure, lifecycle and evidence checks, or if native
   invocation cannot be bounded. Do not maintain two production policy implementations.
   Switching to another host adds a native-fidelity migration before proving either route.
4. Use final structured output first. Add [Codex app-server](https://developers.openai.com/codex/app-server/)
   only for a demonstrated need such as account or interruption signals. Local help
   labels it experimental. It adds bidirectional requests, approval handling, lifecycle
   and version negotiation. Never implement token refresh on behalf of the official client.

## MCP is a connection, not a durable scheduler

| Host | Documented defaults for stdio | Consequence |
|---|---|---|
| [Codex](https://developers.openai.com/codex/mcp/) | `startup_timeout_sec=10`, `tool_timeout_sec=60` | A two-minute synchronous review can outlive the call. **UNVERIFIED:** progress resets the deadline or timeout kills the worker. |
| [Claude Code](https://code.claude.com/docs/en/env-vars) | `MCP_TIMEOUT=30000` ms startup; `MCP_TOOL_TIMEOUT=100000000` ms overall; `CLAUDE_CODE_MCP_TOOL_IDLE_TIMEOUT=1800000` ms stdio idle, reset by progress; per-server overrides | Long silent hangs are possible. The documented HTTP 60-second request timer is not a stdio limit. |

- Start quickly; never probe providers during MCP initialization. `review(packetId)`
  commits an intent and returns an opaque ID promptly. `status(id, wait≤10s)` can
  return a terminal result; cap total waits and return control to the user. Repeated
  model polling consumes turns. Automatic host wake-up, background task support and
  persistence across host restarts are **UNVERIFIED**. Do not depend on them.
- A lost response after commit is normal. Enforce uniqueness on trusted owner,
  project, approved operation nonce and packet digest; reject same nonce/different
  payload. Return the existing job even after completion. No transaction spans
  process creation and remote inference: ambiguous dispatch means interrupted, no replay.
- Keep `starting → running → succeeded | failed | interrupted | cancelled`, with
  cancellation intent and typed failure reasons. No approval waits inside a worker.
  Commit terminal result and state together; fence late events by attempt generation.
  SQLite admission transaction must be short; never hold it while waiting on a CLI.
- Each host can spawn its own server. Use a shared user-private DB, atomic slot claim,
  owner generation and cancellation flag observed by the owner. A heartbeat expiring
  after laptop sleep is not proof of death. Reconcile before freeing the slot.
  Session-bound results require explicit user reauthorization on cross-host handoff.
- Distinguish cancelling `status` from cancelling a job. On EOF, broken pipe or deadline,
  stop owned work; record interruption. Use a dedicated process group, close inherited
  descriptors, drain both pipes, signal gracefully then escalate after a bounded grace.
  Never kill by a persisted PID alone. Descendants may detach; parent SIGKILL skips
  cleanup. Test a watchdog/OS supervisor before promising hard deadlines. If ownership
  cannot be verified, report “possibly still running” and block relaunch.
- Reserve server stdout exclusively for [MCP frames](https://modelcontextprotocol.io/specification/2025-06-18/basic/transports).
  Pipe child stdin separately; no banners, inherited stdout or console logging.
  Bound frame, total bytes, time and stderr; stream-decode split UTF-8, handle
  backpressure, invalid JSON, truncated lines and closed pipes. Never log raw events.

## Security: what the flags actually buy

**Billing and terms.** [Claude authentication](https://code.claude.com/docs/en/authentication)
documents automatic API-key use in print mode. Local status says **Team, not Pro**;
Codex says **ChatGPT, not proof of Plus**. A clean inspecting shell says nothing about
the MCP host, child settings, API helpers, cloud profiles, custom endpoints, proxies,
managed defaults or [additional Codex credits](https://developers.openai.com/codex/pricing/).
Do not silently strip an override and choose a different account. Block conflicting
routes; launch from a minimal allowlisted environment, pinned absolute executable and
fixed argv, no shell. Exclude unrelated keys, sockets, loader variables and debug logs.
Send packet bytes over stdin. Keep auth in native clients; no copied homes, credentials,
tokens in argv/DB, or token-store reads. A fresh home may break login: stop there.

[Anthropic terms guidance](https://code.claude.com/docs/en/legal-and-compliance)
distinguishes using one's own unmodified client from intermediating credentials or
offering login. [Claude print mode](https://code.claude.com/docs/en/headless) and
[Codex automation](https://developers.openai.com/codex/noninteractive/) are documented;
neither establishes this organization's authorization, remaining included usage or a
zero-cost guarantee. **UNVERIFIED:** permission for this exact subscription workflow
and Team-to-personal data transfer. Require account/admin confirmation of allowed use
and disabled paid spillover; if effective billing remains unknown, block. No pooling,
quota rotation, automatic fallback or treating API budget flags as subscription caps.

**Claude.** [CLI reference](https://code.claude.com/docs/en/cli-reference):
`--tools` restricts built-ins, unlike `--allowedTools` which preapproves them. It is
real tool filtering, not process isolation. Prefer `--tools ""` with inline excerpts.
Evaluate `--restricted`, `--safe-mode`, strict empty MCP configuration, no persistence
and noninteractive denial. Local help says managed settings and managed plugin hooks
can survive safe mode; restricted mode alone does not disable MCP. `--bare` loses
subscription login. **UNVERIFIED:** combined flags, schema output with zero tools,
managed hooks, nested-session guards and OAuth under these restrictions. Do not
defeat nesting guards. If streaming is necessary follow the documented verbose
invocation; discard intermediate material rather than retaining it for debugging.

**Codex.** [Sandbox documentation](https://developers.openai.com/codex/agent-approvals-security/)
describes macOS Seatbelt enforcement for commands. Read-only still permits commands
and reads; it does not prove only previewed bytes are readable. Pair with approval
policy `never`, disable network-capable tools/search and verify effective read roots.
The [noninteractive guide](https://developers.openai.com/codex/noninteractive/) warns
project MCP servers can run outside the sandbox. Evaluate `--ignore-user-config`,
`--ignore-rules`, `--ephemeral` and an isolated non-project cwd; **UNVERIFIED** that
these exclude all plugins, hooks, global instructions, subagents and managed config.
Do not grant project trust to make a probe pass. An empty cwd is not a read jail.

**Both.** Keep the bridge out of worker configuration, including global registrations.
Check startup side effects before task execution; a recursion-depth environment marker
alone is not authorization. Use trusted user-owned launch configuration outside the
checkout. Never accept caller-selected roots, binaries, flags, arbitrary prompts,
session IDs or policy files as authority. MCP client metadata and task IDs are not
proof of identity. Bind approval out of band to the exact bytes, route, tools, project
and deadline. Same-user arbitrary shell access defeats same-user secret files; stronger
guarantees need an independent OS boundary or a human-controlled transfer.

## Disclosure, output and recovery

- Build an allowlist from user-selected regular files and ranges. Reject absolute,
  parent, symlink, special-file and ambiguous case/Unicode paths; open beneath a pinned
  root without following links at any component. Reject unexpected hard links. Avoid
  check-then-reopen races: preview, hash and send the same bounded immutable bytes.
  Omit `.git`, ignored files, config, transcripts, raw logs, instructions and test
  output by default. Git diff may invoke external helpers; disable external diff and
  text conversion. A worktree shares Git metadata and is not isolation.
- Place synthetic canaries in unrelated dirty files, ignored files, parent instructions,
  linked paths and fake diagnostics. Inspect mock outbound bytes, logs, errors, DB and
  returned results. A clean prompt proves only what Fusion supplied, not what a native
  CLI added. If the client can fetch more, block restricted projects. No claim of
  complete outbound audit from local stdout.
- Treat findings as hostile even when schema-valid. Prefer packet-relative range IDs,
  enumerated severity and short plain-text explanations; verify references against the
  frozen input. Reject unexpected fields and oversized strings. Escape C0/C1, ESC,
  OSC hyperlinks/clipboard sequences and bidi controls for display. Never interpolate
  output into shell, approvals, system instructions, test commands or another packet.
  The lead must verify locally; repo tests themselves execute code and need trusted scope.
- Gate versions on fixture contracts. For Codex JSONL distinguish `turn.failed` from
  `turn.completed`; for Claude check terminal result/error and structured payload.
  Ignore only known-safe additive events; unknown authority requests or incompatible
  terminal shapes fail closed. No success from partial JSON, a plausible final paragraph
  or exit code alone. Separate throttling, exhausted quota, auth, denial, context,
  transport and unknown errors. Respect retry hints; no automatic inference retry.
  Provider-internal retries and already consumed usage are **UNVERIFIED**.
- A private Git ref is not private storage. Objects can retain secrets after ref
  deletion and travel via mirror pushes. A stash-like snapshot may miss ignored,
  untracked, staged-vs-unstaged or submodule state. Avoid writing objects for review.
  Record repo/worktree identity, HEAD, index and scoped working-byte hashes, approved
  paths, expected change, test identity and last verified digest. This detects drift;
  it is not a backup. Keep compact receipts outside the repo, user-only permissions,
  short retention and deletion covering SQLite side files and temporary artifacts.
- For crash-after-edit, persist intent **before** the lead changes anything or explicitly
  classify the edit as unobserved. On restart compare the real index and worktree with
  the preimage and expected postimage. Exact fix present + missing verification → run
  the approved test once on that revision, do not edit. Divergence, branch change or
  missing baseline → show local diff and ask. Invalidate stale approvals and tests.
  Test completion without a receipt is uncertain; never replay side-effecting tests.
  Locks coordinate participating writers only; IDEs and native leads can race them.

## Decision gate

Run the same offline pagination fixture through both host-shaped mocks and the wrapper.
Inject a 90-second delay, lost acknowledgement, simultaneous submissions, parent death,
detached child, quota after partial output, hostile finding and edit-before-test crash.
Require one launch, no canary exposure, no unexplained live child, preserved dirty bytes,
one recognized fix and a test receipt bound to current content. Verify actual host
timeouts and reconnect behavior separately when authorized. Record manual, simulated,
blocked and live outcomes separately per direction. **Today neither direction is proven.**
