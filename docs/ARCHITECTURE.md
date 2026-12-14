# Fusion architecture

Status: **as built** (M1–M6 complete). Milestone tags show where each part landed (see [PLAN.md](PLAN.md)). Evidence lives in `docs/research/`, and the reasons behind each choice are in [DECISIONS.md](DECISIONS.md).

## 1. What Fusion is (and is not)

Fusion is a **local, deterministic controller**. It lets the official **Claude Code** and **Codex** CLIs ask each other for bounded work, using the user's own subscriptions:

- A *lead* is the user's normal interactive `claude` or `codex` session. It keeps its own hooks, skills, instructions, permissions and MCP servers.
- The lead calls Fusion through a **stdio MCP server** (`fusion mcp`). It can also be driven from the shell (`fusion delegate …`).
- Fusion validates the request. It builds a **previewable, bounded context packet**, checks trust, billing and admission, and then runs the *other* official CLI headlessly as a **worker** (`claude -p …` / `codex exec …`).
- The worker returns **structured findings**. Fusion validates them against the packet, records them, and hands them back to the lead. **The lead owns all edits.**

Fusion is **not** an inference proxy, a token broker, a TUI agent, or a daemon. It never reads or stores credentials. It never modifies the CLIs, and it never adds paid inference by default.

**Scope of guarantees (important).** Fusion can enforce policy only on **work it launches**: worker processes, packets and its own state. It cannot stop a native lead from editing files or running other tools outside Fusion. That is the lead CLI's own permission system. Every guarantee below is scoped this way.

## 2. Three separate concepts

| Concept | Fusion type | Example |
|---|---|---|
| Native coding agent (manages tools, sessions, edits) | `provider.Agent` | Claude Code CLI, Codex CLI, Antigravity `agy` |
| Model endpoint (inference only, needs a host) | `provider.Endpoint` | DeepSeek API, a local Ollama model |
| Access route (login, entitlement, billing, data path) | `policy.Route` | `claude-code/claude.ai-subscription`, `codex/chatgpt-plus`, `deepseek/api-key-metered` |

A route ID is always `provider/runtime/account-type`. Fusion never routes by model name alone.

## 3. Components (Go packages, `internal/…`)

```
cmd/fusion            main: wires CLI
internal/cli          cobra commands; human + --json output; no business logic
internal/mcpserver    stdio MCP server (go-sdk); tools map 1:1 onto controller ops
internal/controller   the ONLY place that decides: validation, policy, admission, dispatch, reconciliation
internal/task         task record + explicit state machine (pure, no I/O)
internal/store        SQLite (modernc, pure Go), migrations, typed queries; user-private file
internal/policy       profiles (subscription-only | local-only | metered), trust, env-override detection, billing verdicts
internal/packet       context packet builder: path safety, secret/canary filter, hashing, caps, preview
internal/findings     result schema, parsing, validation against the packet, terminal sanitizing
internal/provider     Agent/Endpoint interfaces + adapters: claude, codex (M1–M2), agy, deepseek (M5)
internal/proc         process-group supervisor, env allowlist, bounded NDJSON reader, graceful kill
internal/gitx         read-only git helpers (status -z, diff --no-ext-diff --no-textconv, worktree)
internal/checkpoint   content-hash checkpoints (no git objects written), drift reconciliation
internal/handoff      handoff packet reconstruction, preview, launch of destination lead
internal/workspace    workspace manifest (repos, read/write policy, tests) and worktree ownership (M4)
fixtures/             fixture generators (pagination, multi-repo)
testdata/fakebin/     deterministic fake `claude`/`codex` executables used only by tests
```

The dependency direction is `cli|mcpserver → controller → {task, store, policy, packet, findings, provider, checkpoint, handoff, workspace} → {proc, gitx}`. Providers never import the controller. The scheduler and the state machine know nothing about any specific provider.

## 4. Data flow: delegate a review (both directions are symmetric)

```
lead CLI ──MCP tools/call fusion_delegate{to,objective,files,wait_s}──▶ fusion mcp (per lead session)
   controller.Delegate:
     1. bind: project root = server cwd (trusted launch config), depth = env FUSION_DEPTH (must be 0)
     2. idempotency: key = sha256(project, to, objective, packet digest); duplicate → existing task
     3. policy: project trusted? destination allowed for project? profile allows route? env overrides absent?
     4. packet: resolve paths under root, no symlinks/special files/ignored/denylisted, secret+canary scan,
        caps (64 KiB/file, 256 KiB/packet), sha256 per file, packet digest
     5. billing preflight (non-inference): claude auth status / codex app-server account+rateLimits
     6. admission: claim one global worker slot in SQLite (BEGIN IMMEDIATE); busy → queued
     7. persist task(queued→running, attempt=1) BEFORE spawning; then spawn worker
   provider adapter streams events → task_events (bounded), progress → MCP progress notifications / CLI stderr
   terminal: validate structured output (schema + packet references) → completed | failed(reason)
◀── result returned inline if done within wait_s (≤45 s default), else {task_id, state}; lead polls fusion_status
```

Worker invocation (the default **isolated** profile: only packet bytes are sent, via stdin):

- Claude: `claude -p --output-format stream-json --verbose --safe-mode --tools "" --strict-mcp-config --mcp-config '{"mcpServers":{}}' --permission-mode plan --no-session-persistence --json-schema <findings schema>`. During the run, Fusion requires `system/init.apiKeySource == "none"` and `rate_limit_event.isUsingOverage != true`. Otherwise it kills the run and records `billing_mismatch`.
- Codex: `codex exec --json --sandbox read-only --ephemeral --ignore-user-config --ignore-rules --skip-git-repo-check --output-schema <file> -`. The cwd is a private temp snapshot that contains only the packet files. Preflight is `codex app-server` → `account/read` (type `chatgpt`, plan in the allowlist) plus `account/rateLimits/read` (`rateLimitReachedType == null`, and `credits.hasCredits == false` unless overage is explicitly allowed).
- Disclosure: the Codex read-only sandbox blocks writes and network, **not reads** of other user-readable files. The preview says so. Restricted projects can only use Claude-isolated workers, or must accept this risk.

The **native-readonly** profile (opt-in per project) runs the worker inside the repo with its native instructions, skills and hooks, and a read-only tool set. The preview then warns that the worker may read beyond the packet.

## 5. Interfaces

```go
// provider.Agent: a native coding agent driven headlessly.
type Agent interface {
    ID() string                                          // "claude", "codex"
    Discover(ctx context.Context) Discovery              // version, path, login (non-inference), capabilities
    Preflight(ctx context.Context, p policy.Profile) policy.BillingVerdict // non-inference billing check
    Run(ctx context.Context, req RunRequest, sink EventSink) (RunResult, error)
}
type RunRequest struct {
    TaskID, Kind string          // kind: review | question | proposal | critique
    Prompt []byte                // rendered packet (sent on stdin, never argv)
    Schema json.RawMessage       // JSON Schema for the final structured output
    Profile WorkerProfile        // isolated | native-readonly | write (M4)
    Dir string                   // cwd (snapshot dir or worktree)
    Deadline time.Time
}
type RunResult struct {
    Structured json.RawMessage; SessionRef string; Usage Usage; Billing ObservedBilling
}
// Errors are *provider.Error{Class, Retryable, RetryAfter, Msg}, where Class is one of
// quota_exhausted | rate_limited | context_overflow | permission_denied | auth_failed |
// network | billing_mismatch | protocol | cancelled | timeout | unavailable | unknown

// provider.Endpoint (M5): inference-only, review-only, no tools, no file access.
type Endpoint interface {
    ID() string
    Review(ctx context.Context, req RunRequest) (RunResult, error)
}
```

**As built:** model endpoints such as DeepSeek implement the same `Agent` interface and refuse every profile except `isolated`. Metered endpoints also implement `provider.Estimator`, so the controller can reserve budget in the usage ledger before dispatch (ADR-016).

**Adding a provider:** see [ADDING_A_PROVIDER.md](ADDING_A_PROVIDER.md). In short:
- implement the interface;
- add fake-agent or `httptest` contract scenarios;
- block unknown billing in Preflight;
- register the provider only when it is enabled in config.

**Plugins:** Fusion's extension surface is the compiled-in provider interface. There is no dynamic code loading. Named recipes were descoped (PLAN status note): the existing commands cover the named workflows, and project-supplied recipes would add an untrusted-input surface.

## 6. Task state machine

States: `queued, blocked, running, waiting_approval, interrupted, rate_limited, completed, failed, cancelled`. The last three are terminal.

```
queued ─admit→ running ─ok→ completed
queued ─deps unmet→ blocked ─deps met→ queued
running ─schema/proc error→ failed        running ─cancel→ cancelled
running ─quota/throttle→ rate_limited ─user retry→ queued
running ─owner died / host gone / uncertain→ interrupted ─user resume→ queued (new attempt, never replays writes)
running ─needs approval (write tasks)→ waiting_approval ─approve→ running | ─deny→ cancelled
queued|blocked|waiting_approval|interrupted|rate_limited ─cancel→ cancelled
```

- Every transition is a row in `task_events`. It is committed in the same transaction as the task row **before** Fusion acknowledges anything to a caller.
- Late events carry `attempt`. An event from an older attempt is dropped.
- Ownership is `owner_pid + owner_start_time + owner_nonce`. On startup, any `running` task whose owner isn't verifiably alive becomes `interrupted`. A reused PID fails the start-time check.
- Fusion never auto-retries inference. Transient spawn and network errors before any worker output are retried at most twice, with jittered backoff. Everything else surfaces to the user.

## 7. Concurrency and admission

- Default: **one Fusion-owned worker at a time**. Together with the user's one lead, that makes two active agents. The slot is a row in `slots`, claimed in a `BEGIN IMMEDIATE` transaction that is shared across all `fusion` processes through the same SQLite file (WAL mode, busy timeout).
- Extra requests are `queued`. The queue is drained by the process that owns them. If that owner dies, they become `interrupted`, never silently orphaned. `fusion debate` from a plain shell (no lead) may use two worker slots (`max_workers=2`, the debate exception).
- No recursion: workers get `FUSION_DEPTH=1` and no Fusion MCP registration (`--strict-mcp-config` for Claude, `--ignore-user-config` for Codex). The MCP server refuses `delegate` when `FUSION_DEPTH ≥ 1`. A parent never waits on a slot that its own child needs, because waits are bounded and status calls never hold the slot.

## 8. Context packet

`packet.Build(root, selection)` gives a `Packet{Digest, Objective, Constraints, Facts, Questions, Files[]{Path, Range, SHA256, Content}, Omitted[]{Path, Reason}}`.

- Paths must be relative, clean and under the root. Fusion `Lstat`s every component and rejects symlinks, special files, `.git/**`, git-ignored files, and denylisted names (`.env*`, `*.pem`, `*.key`, `id_*`, `keys/`, `secrets/`, `*.p12`, credentials files). Each rejected path appears in `Omitted` with a reason.
- The content scan rejects any file that contains a private-key header, a known token prefix (`sk-`, `ghp_`, `AKIA`, `xox`), a high-risk assignment (`password=`, `secret=`), or the canary marker `FUSION-CANARY`. Fusion never redacts in place. Matching files are excluded entirely, so the preview stays honest.
- Diffs come from `git diff --no-ext-diff --no-textconv` and pass through the same scanner.
- Size caps: 64 KiB per file and 256 KiB per packet. Over-cap files are truncated to the selected ranges or omitted with a reason.
- Preview: `fusion plan --dry-run` / `--preview` shows the destination, route, billing class, file list with hashes and sizes, omitted files, tool profile and disclosure notes. Nothing is sent before trust exists.

## 9. Policy, trust and billing

- User config: `~/.config/fusion/config.toml` (0600), written only by `fusion trust` / `fusion config`, never by an agent. It holds the profile (default `subscription-only`), enabled routes, and per-project trust entries (`root`, `allowed_destinations`, `worker_profile`, `allow_native_read`, `restricted`).
- Project manifest: `fusion.toml` in the repo is **untrusted** and can only narrow policy (deny paths, fewer providers, a test command, smaller caps). Fusion intersects it with user config and never unions them.
- Profiles:
  - `subscription-only` (default): only `claude-code/claude.ai` and `codex/chatgpt` routes. It blocks if an API-key variable for that route is present in Fusion's environment (keys are detected by presence and never printed). Child envs are built from an allowlist, so keys never reach a worker. Unknown billing → block, with an explanation.
  - `local-only`: local endpoints only. Ollama cloud models are blocked.
  - `metered`: requires explicit route and model allowlists plus input, output, per-task and daily caps. Usage is reported as provider-reported vs estimated. Keys come from a named env var at call time and are never stored.
- What Fusion **can't** guarantee is stated in `fusion doctor`: account-level overage settings (Claude org usage credits, purchased Codex credits) are outside Fusion. Fusion detects them when the provider reports them (`overageStatus`, `credits.hasCredits`) and refuses to run. It cannot prevent a purchase made outside Fusion.

## 10. Checkpoints, handoff, recovery (M3)

- `checkpoint`: Fusion records repo identity, HEAD and branch, plus a status entry for every changed, staged, untracked or ignored path. Each entry has a sha256 of the content, except denylisted secret paths, which get **size+mtime only**. It also stores the task's objective, decisions, the next action, and the last verified test (command, digest of tree state, exit). It never writes git objects or copies secrets.
- `resume`/`handoff`: Fusion reconciles the current bytes against the latest checkpoint and builds a handoff packet with:
  - facts: applied edits verified by hash, tests run, open findings;
  - the next action;
  - a "do not repeat" list;
  - the current sanitized diff, which the receiver must inspect first.

  If the hashes match the expected postimage and verification is missing, the next action becomes "run the approved test once". If anything has diverged, Fusion shows the diff and asks.
- Same-provider resume uses the native session ref (`claude --resume <id>`, `codex resume <id>`). Cross-provider work always goes through a reconstructed packet and never a transcript import.

## 11. Workspaces and parallel work (M4)

- `fusion.workspace.toml` lists repos by logical name, with path, `policy = read|write`, `providers`, `test`, `depends_on` and resource limits.
- Concurrent writers each get their own git worktree on a fusion-owned branch, and file ownership is recorded per task. Fusion detects conflicts from overlapping paths and hunks across worktree diffs. Integration happens in a temporary worktree: apply patches, then run the contract tests. Patch export (`git format-patch`) is reversible.
- Fusion never force-pushes, never discards changes, and never removes a worktree that has unexported changes.

## 12. Error-handling strategy

- Typed `provider.Error` classes (§5) map into task states: quota/throttle → `rate_limited` (with reset time when known), auth → `failed:auth_failed` (with re-login hint), billing → `failed:billing_mismatch`, cancel → `cancelled`, host gone → `interrupted`.
- Stream parsing is strict on terminal frames and lenient on unknown non-terminal events. A run succeeds only with a schema-valid terminal success **and** exit 0. Partial JSON, plausible text or an exit code alone never count as success.
- Bounded everything: line ≤ 4 MiB, stdout ≤ 32 MiB, stderr ring 64 KiB, deadlines (default 10 min), grace periods (SIGINT, then 3 s, then SIGTERM, then 2 s, then SIGKILL on the process group).
- Messages say what happened, what Fusion did, and the next command to run. Diagnostics go to stderr or `--debug-file`. The MCP stdout carries only protocol frames.

## 13. Data retention and privacy

- State lives in `~/.local/state/fusion/` (0700): `fusion.db` and its WAL. Fusion stores packets (already sanitized), findings, events (bounded summaries, no raw provider streams), checkpoints (hashes) and receipts. It never stores credentials, hidden reasoning, or raw transcripts.
- `fusion data export|delete [--task|--older-than]` deletes the database rows and VACUUMs.
- Telemetry: none.

## 14. Trust boundaries (summary)

| Boundary | Trusted side | Untrusted inputs | Control |
|---|---|---|---|
| User ↔ Fusion config | user via `fusion trust` | repo `fusion.toml`, MCP arguments | intersect-only policy; trust never set from MCP |
| Fusion ↔ worker | Fusion | worker output, findings | schema + reference validation, sanitize, never execute |
| Fusion ↔ repo | pinned root | file content, symlinks, names | Lstat walk, denylist, scanner, caps |
| Fusion ↔ provider network | n/a (official CLI) | — | only packet bytes for isolated Claude; disclosed for Codex |
| Lead ↔ Fusion | lead's own approval UI | lead-supplied objective/paths | treated as untrusted request, validated by controller |
