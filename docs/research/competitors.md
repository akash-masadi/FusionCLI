# Competitor and prior-art analysis

Date: 2026-12-14. All URLs below were accessed on 2026-12-14 unless stated otherwise.
Scope: the tools closest to Fusion's goal, which is to let the official Claude Code CLI and the official Codex CLI delegate bounded tasks to each other, hand off work and resume it, with no extra paid inference.
Local checks were non-billable only: `--help` and `--version`, and reading plugin source. No inference was run. No credential files were read.

## 0. Evidence legend and scoring rules

| Tag | Meaning |
|---|---|
| **L-src** | Verified locally by reading installed source or `--help` output on this machine |
| **Doc** | Documented by the vendor or maintainer at the cited URL. Not tested here |
| **UNVERIFIED** | Claimed by a secondary source or inferred. Not confirmed from a primary source |
| **Unknown** | No evidence found |

The scoring follows spec §2. Weights: fidelity 25%, bidirectional 25%, recovery/isolation 20%, resource 10%, setup 10%, maintenance/license 10%.
To avoid rewarding untested features:
- A capability that is **Doc** only is capped at **3** in its dimension.
- A capability that is **L-src** is capped at **4**.
- A **5** requires a live test. No live tests were run in this pass, so only setup or maintenance facts that were directly observed can reach 5.

**Rejection rule.** An option is rejected if its *default* route needs any of the following:
- credentials reused outside the official client;
- unapproved metered billing;
- unsafe repository access.

## 1. Claude Code + OpenAI Codex plugin (`codex-plugin-cc`)

Sources:
- https://github.com/openai/codex-plugin-cc (README, Apache-2.0, ~35.9k stars, 303 open issues)
- the installed copy at `~/.claude/plugins/marketplaces/openai-codex/plugins/codex` (v1.0.6, L-src)

### Features

| Command / part | Behaviour | Evidence |
|---|---|---|
| `/codex:review` | Native Codex review through app-server `review/start`, `sandbox: read-only`, `ephemeral: true`. Not steerable. The output is rendered verbatim | L-src `scripts/lib/codex.mjs` ~L1010-1030 |
| `/codex:adversarial-review` | A steerable review turn with `sandbox: read-only` and `outputSchema = schemas/review-output.schema.json`. The schema has verdict, summary, findings with severity, file, line_start/end, confidence and recommendation, plus next_steps | L-src `codex-companion.mjs` ~L409-416 |
| `/codex:rescue` → `codex:codex-rescue` subagent | A thin forwarder (`model: sonnet`, tool `Bash` only) that calls `codex-companion.mjs task`. **It defaults to `--write`, which means `sandbox: workspace-write`.** It runs with `approvalPolicy: "never"` by default and uses a persistent thread. `--resume-last` continues the thread | L-src `agents/codex-rescue.md`, `codex-companion.mjs` ~L484-495, `lib/codex.mjs` L67-81 |
| `/codex:transfer` | Imports the **whole Claude JSONL transcript** (it must be under `~/.claude/projects`) into a persistent Codex thread through Codex's external-agent session importer. It prints `codex resume <id>` | L-src `lib/claude-session-transfer.mjs`; README |
| `/codex:status`, `/codex:result`, `/codex:cancel` | Job table kept in `$CLAUDE_PLUGIN_DATA/state/state.json` (fallback: `$TMPDIR/codex-companion`). Cancel uses `turn/interrupt` | L-src `lib/state.mjs`, `lib/codex.mjs` L983 |
| Hooks | `SessionStart` and `SessionEnd` handle lifecycle and transcript-path capture. `Stop` runs an optional review gate (900 s timeout) that can block Claude's stop. The README warns it "may drain usage limits quickly" | L-src `hooks/hooks.json`; README |
| Transport | A per-session Unix-socket broker (`app-server-broker.mjs`) multiplexes one `codex app-server` over stdio | L-src `lib/broker-endpoint.mjs` |

### Architecture, auth and license

- **Auth:** it uses the local `codex` binary and its own login. ChatGPT subscription and API key are both possible. The plugin never touches tokens: "uses the same local authentication state". This is the **official client and is acceptable**. (README FAQ)
- **Native fidelity:**
  - Claude side: fully native, because it runs inside Claude Code.
  - Codex side: uses the user's `~/.codex/config.toml` and trusted project config (README "Will it use the same Codex config"). Whether Codex hooks, skills and MCP are active inside app-server turns is Unknown. The app-server schema does expose `hooks/list` and `skills/list` (see local-observations).
- **License:** Apache-2.0 (L-src `LICENSE`). The vendor is OpenAI.

### Gaps (L-src unless noted)

1. **One direction only.** There is nothing for Codex → Claude, and `transfer` only goes Claude → Codex.
2. **No worktree isolation.** `grep worktree` finds nothing. A write-mode rescue edits the same checkout Claude is working in, so there is no concurrent-writer protection.
3. **`transfer` sends the full transcript** to OpenAI. This conflicts with the spec's goals of "without sending entire transcripts" and a context preview.
4. Rescue output is free text. Only the adversarial review has a JSON schema.
5. There is no checkpoint or edit ledger. Recovery means resuming the thread, not reconciling against the worktree.
6. `approvalPolicy: never` with `workspace-write` means **no per-action approval** for delegated writes.

### Reverse direction: can Codex call Claude Code?

| Path | Finding | Evidence |
|---|---|---|
| `claude mcp serve` | It exists locally (`--help` shows only `-d`, `--verbose`). The docs say it "only exposes Claude Code's tools to your MCP client". It provides Read, Edit, Bash and similar, **but no Claude agent or model turn**. Using it does not delegate to Claude | L-src `claude mcp serve --help`; Doc https://code.claude.com/docs/en/mcp §"Use Claude Code as an MCP server" |
| An official Anthropic plugin for Codex | **None found.** A GitHub search on 2026-12-14 found only community repos. This does not prove that none exists | https://api.github.com/search/repositories?q=codex+plugin+claude+code+delegate+in:description |
| `codex mcp-server` (the old way to expose Codex as MCP) | **Not present** in `codex --help` 0.177.3. The cc-suite README independently says it "no longer exists" | L-src; https://github.com/xiaolai/cc-suite |
| Codex skill or exec that shells to `claude -p --output-format json --json-schema` | The headless flags exist in the local Claude Code (2.1.346). Anthropic says `claude -p` and the Agent SDK draw from subscription limits when signed in with a plan | L-src `claude --help`; Doc https://support.claude.com/en/articles/15036540 (updated Oct 30, 2026) |
| Community: cc-suite + claude-octopus (Agent SDK MCP) | Documented both ways (see §7) | Doc |

**Conclusion:** Claude → Codex is mature and official. **Codex → Claude has no official or maintained first-party path.** This is the primary gap Fusion can fill.

## 2. OpenCode (opencode.ai)

Sources:
- https://opencode.ai/docs/providers/
- https://opencode.ai/docs/claude-agent
- https://opencode.ai/docs/agents/
- License: MIT (https://raw.githubusercontent.com/anomalyco/opencode/dev/LICENSE; repo path UNVERIFIED as canonical)

| Aspect | Finding | Evidence |
|---|---|---|
| Claude access | The "Claude Agent" provider **runs the installed Claude Code (≥2.1.248) as the model caller**. Login is `claude auth login`, so OAuth stays inside the official binary. Subscription usage shows as cost "None". Account rotation across `CLAUDE_CONFIG_DIR`s is supported | Doc /claude-agent |
| What survives from Claude Code | Kept: Claude Code's system prompt, plus OpenCode agent prompt, `AGENTS.md`, skills and MCP instructions. **Lost: "Your Claude Code settings, `CLAUDE.md` files, hooks, MCP servers, skills, and memory are not loaded."** Claude uses **OpenCode's tools and permissions** instead of its own. `/usage`, `/loop`, auto mode and agent teams are unavailable | Doc /claude-agent "How it works", "Limitations" |
| ChatGPT access | "Sign in with ChatGPT" (or legacy Codex sign-in) inside OpenCode. Usage counts against the plan. Context is capped to Codex defaults (272k, or 500k for newer models). **OpenCode itself holds the ChatGPT OAuth session.** It does not run the Codex CLI, so Codex config, skills, hooks, sandbox and AGENTS semantics are not native | Doc /providers §ChatGPT |
| Model-specific subagents | Markdown/JSONC agents with `mode: subagent`, a per-agent `model` (for example `claude-agent/opus#high` or `openai/...`) and ordered permission rules. Subagents run in background child sessions and report on idle. The parent's `subagent` permission controls spawning | Doc /agents |
| Plugins | Provider and runtime packages and plugin hooks. `http.request` and `http.response` hooks do not run for Claude Agent | Doc /claude-agent |
| Local install | The `opencode` binary is **not on PATH** (local-observations). Whether a desktop or app copy is installed is Unknown |  |

**Policy flag (conflict).** OpenAI's position on third-party apps holding ChatGPT OAuth is quoted only by third parties. OpenClaw's docs say "OpenAI explicitly supports subscription OAuth usage in external tools" (https://docs.openclaw.ai/providers/openai). No primary OpenAI page was fetched this pass, so this is **UNVERIFIED**. Until it is confirmed, OpenCode's ChatGPT route counts as *credential handling outside the official Codex client*, and Fusion's default should avoid it.

**Fusion relevance:** OpenCode delivers model-per-subagent inside one harness, but it gives up both native harnesses. That defeats spec priority 3 (keep native hooks, skills, CLAUDE.md and MCP).

## 3. OpenClaw (docs.openclaw.ai)

Sources:
- https://docs.openclaw.ai/providers/anthropic
- https://docs.openclaw.ai/providers/openai
- https://docs.openclaw.ai/providers/openai/runtimes
- https://docs.openclaw.ai/tools/acp-agents
- https://docs.openclaw.ai/gateway/cli-backends
- License: MIT (https://raw.githubusercontent.com/openclaw/openclaw/main/LICENSE)

| Aspect | Finding | Evidence |
|---|---|---|
| Architecture | An always-on **Gateway** (a multi-channel assistant platform covering chat channels, Control UI and nodes). Agents run on an embedded runtime, CLI backends, the native Codex app-server harness, or ACP sessions (`acpx` plugin) | Doc /tools/acp-agents, /gateway/cli-backends |
| Claude route A: `claude-cli` | Drives the installed Claude Code over stdio. OpenClaw says it "never reads, persists, refreshes… or forwards the native login tokens". Acceptable | Doc /providers/anthropic |
| Claude route B: setup-token | `claude setup-token` → paste `sk-ant-oat01-…` → **OpenClaw sends direct Messages API requests advertising a Claude Code client version**. **Reject:** this is subscription-token use outside the official client, contrary to Anthropic's policy that developers may not "route requests through… plan credentials" or "intermediate Claude.ai credentials" (https://code.claude.com/docs/en/legal-and-compliance) | Doc /providers/anthropic §"Get a setup token" |
| Opt-in `historyRecovery.attestNativeLogin` | **Reads the Claude OAuth access token from Keychain or `.credentials.json`** and sends it to Anthropic's oauth/profile endpoint. Reject; it is off by default | Doc /gateway/cli-backends §History account boundaries |
| Fidelity on managed Claude turns | "Managed turns also exclude Claude's user settings, instruction files, auto-memory, user hooks, plugins… and MCP servers configured only in Claude". OpenClaw supplies the prompt and tools. Claude-native file and shell tools are replaced by OpenClaw MCP tools. **OpenClaw exec approvals do not gate Claude's own tools** | Doc /gateway/cli-backends |
| Codex route | A native Codex app-server harness. **By default it uses an isolated per-agent Codex home with OpenClaw-held OpenAI auth profiles.** Using the user's native Codex login requires `appServer.homeScope: "user"`. Usage-limit blocks rotate to the next profile | Doc /providers/openai/runtimes |
| Delegation | `sessions_spawn({runtime:"acp"})`, `/acp spawn`, native subagents, and `openclaw mcp serve` (Codex or Claude as an MCP client to OpenClaw conversations). Orchestrator-mediated, so both agents can be spawned | Doc /tools/acp-agents |
| Recovery | Persisted native session IDs, warm-process reuse, fork with `--fork-session` pinned to checkpoints, and account-boundary rules for history replay. Strong but complex | Doc /gateway/cli-backends §Sessions |
| Resource cost | Gateway daemon. Each warm CLI process requires **≥1024 MiB free host memory**. Up to 16 live sessions. 48 h default turn timeout | Doc /gateway/cli-backends |
| Local install | Not installed (local-observations) |  |

**Verdict:** OpenClaw is viable *only* with the `claude-cli` route plus `homeScope:"user"` for Codex. Its defaults hold the OpenAI OAuth itself and strip Claude-native configuration. It is too heavy for a 16 GB laptop that already runs Nx, Mongo, Redis and Expo.

## 4. Session managers with git worktrees

| Tool | Model | Delegation with machine-readable results? | Auth | License / health | Evidence |
|---|---|---|---|---|---|
| **Agent of Empires (aoe)** | Rust daemon plus tmux. It runs native CLIs (Claude Code, Codex, OpenCode, agy and others) in persistent sessions. Per-session worktree and branch, optional Docker, Podman or Apple Container sandbox. It has a web dashboard, HTTP API, plugins, "Structured view" (turns and approvals), "Session Resume & Forking" and "Controlling AoE over MCP" | **No agent-to-agent result contract found.** It provides concurrent terminals plus a dashboard. "Controlling AoE over MCP" may let one agent start sessions; the page content is **UNVERIFIED** (404 on the guessed URL) | Native CLIs with their own logins | MIT, 5.5k stars, 3,857 commits, 470 open issues | https://github.com/agent-of-empires/agent-of-empires ; https://www.agent-of-empires.com/docs/ |
| **Claude Squad (`cs`)** | Go TUI, tmux plus git worktrees per session. Commit, push and pause/resume. `-y` auto-accept | **No.** Concurrent terminals only | Native CLIs. The README tells Codex users to `export OPENAI_API_KEY`, which is metered. The native `codex` ChatGPT login should also work because it just runs `codex` (UNVERIFIED) | **AGPL-3.0** plus CLA, 9k stars | https://github.com/smtg-ai/claude-squad |

Both tools need **tmux, which is not installed** (local-observations). They solve isolation and visibility, not delegation. Fusion could interoperate with them, for example by placing worktrees where AoE or `cs` can attach.

## 5. OpenRouter and comparable gateways (optional inference routes only)

Source: https://openrouter.ai/pricing (markdown twin).

- **Billing is separate from both subscriptions.** You buy credits, with a 5.5% fee on Standard and 8% on Business. Inference is charged at provider list price. BYOK is free up to $25k/month of list-price usage, then 5%.
- It offers budgets and spend controls, per-key credit caps, ZDR routing on every plan, data-policy routing and provider pinning. EU/US in-region routing is Business-only.
- An OpenRouter model is a bare **model endpoint**. It needs a host harness (OpenCode, PAL, or a Fusion API adapter) to get tools and sessions.
- OpenCode also lists LiteLLM, Portkey and Kong as gateways (https://opencode.ai/docs/providers/).

**Verdict:** this is not a default route, because it is metered and needs a new account. It is a candidate for an explicitly enabled *metered profile* used only for bounded, tool-less review (spec §5, §7). Not scored.

## 6. ACP ecosystem (adapters)

| Adapter | Status | Auth | Notes | Evidence |
|---|---|---|---|---|
| `claude-agent-acp` (agentclientprotocol, formerly Zed's claude-code-acp) | Active, Apache-2.0, 2.9k stars | **Official Claude Agent SDK.** Standalone builds bundle a `claude` binary; `CLAUDE_CODE_EXECUTABLE` selects your own (≥2.1.328) | ACP v1 and v2 preview: session new, list, resume, fork, cancel. `idempotencyKey` on prompt. Client MCP servers. `/plugin` and `/mcp` pass-through. Permission requests | https://github.com/agentclientprotocol/claude-agent-acp |
| `codex-acp` | **Moved.** `zed-industries/codex-acp` was archived on 2026-07-22. The new home is `agentclientprotocol/codex-acp`, built on **Codex App Server** | ChatGPT login, `CODEX_API_KEY` or `OPENAI_API_KEY`, or a custom gateway | Approval and sandbox modes, subagent child sessions, `session/fork`, steering, quota and spend reporting, `/review`. It bundles its own `@openai/codex` unless `CODEX_PATH` is set | https://github.com/zed-industries/codex-acp ; https://github.com/agentclientprotocol/codex-acp |

- **Fidelity caveat:** both adapters run the official engines. Whether user `CLAUDE.md`, hooks and settings load under the Agent SDK in `claude-agent-acp` is **Unknown**, because it depends on SDK `settingSources`, which was not verified.
- **Pinning:** both default to a *bundled* engine version. Fusion should pin them to the user's installed binaries.
- **Role:** ACP is client → agent. It gives Fusion a uniform, structured control protocol for *both* agents (cancel, resume, fork, permissions), but **ACP alone provides no peer delegation**. A controller is still required.
- **Policy:** Anthropic says developers *building products* on the Agent SDK should use API keys. Signed-in plan usage of the SDK is still billed to the plan for the user's own use (support article above). Personal local use is permitted by the support article. Redistributing a tool that defaults to plan OAuth through the SDK is a **grey area to confirm** (https://code.claude.com/docs/en/legal-and-compliance).

## 7. Other close tools

| Tool | What it does | Auth model | License / health | Evidence |
|---|---|---|---|---|
| **cc-suite** (+ **claude-octopus** MCP) | A Claude Code plugin. Claude → Codex goes through a `codex exec` runner (jobs, background, stop gate). **Codex → Claude goes through the `claude-octopus` MCP server**, with skills `$claude-review`, `$claude-plan`, `$claude-implement` and `$claude-debug` that return structured results. It also mirrors hooks and MCP into `.codex/` and **rewrites `CLAUDE.md` to an `@AGENTS.md` import** | claude-octopus depends on `@anthropic-ai/claude-agent-sdk ^0.2.109` and is fetched with **`npx -y` at runtime** (unpinned supply chain) | ISC, 60 stars, single maintainer, last push 2026-10-19 | https://github.com/xiaolai/cc-suite ; https://registry.npmjs.org/claude-octopus/latest |
| **PAL MCP** (formerly Zen MCP), `clink` tool | An MCP server for Claude Code and Codex. `clink` spawns external CLIs (Codex, Claude, Gemini) as isolated subagents that return final results. Other tools (chat, consensus, codereview) call **API-key providers** | clink uses native CLIs. Every other tool needs API keys, which are metered, so they must be disabled | Apache-2.0, 11.9k stars, Python 3.10+ with uv | https://github.com/BeehiveInnovations/pal-mcp-server |
| **cc-multi-cli-plugin** | A Claude Code plugin that delegates to Codex, Cursor and others as "named native workers" that "keep each provider's own login" | Doc only | Apache-2.0, 200 stars, pushed 2026-12-13 | GitHub search result above (README not read: **UNVERIFIED** detail) |
| Goose, Crush, Aider | General multi-provider agents, mostly API-key driven. They do not drive the official Claude or Codex CLIs as peers | **Not researched in depth this pass** (UNVERIFIED) | n/a | n/a |

## 8. Rejections (default route)

| Option / route | Reason |
|---|---|
| OpenClaw Anthropic **setup-token** route | Subscription token used for direct API calls outside the official client. Violates Anthropic's credential policy (legal-and-compliance page) |
| OpenClaw `attestNativeLogin` | Reads and transmits the native OAuth token. Opt-in, but disallowed for Fusion |
| OpenClaw default Codex route (OpenClaw-held OpenAI profiles) | Credentials held outside the Codex CLI. The policy basis is UNVERIFIED. Acceptable only with `homeScope:"user"` |
| OpenCode ChatGPT sign-in as the *Codex* route | Same as above: OpenCode holds the OAuth and the Codex CLI is not used. Kept as a conditional option, not as Fusion's default |
| OpenRouter and other gateways as default | Metered billing and a new account. Allowed only as an explicit metered profile |
| PAL non-clink tools; Claude Squad's `OPENAI_API_KEY` advice | Metered API keys |
| `claude --bare` in any subscription route | Forces API-key auth (local-observations) |

## 9. Scores (viable options)

Each cell shows the score and the evidence tag. Coverage = the share of the six dimensions backed by L-src or better.

| Option | Fidelity 25% | Bidir 25% | Recovery/iso 20% | Resource 10% | Setup 10% | Maint/lic 10% | **Weighted** | Coverage |
|---|---|---|---|---|---|---|---|---|
| **A. Claude Code + codex-plugin-cc (as installed)** | 4 L-src (Claude native; Codex uses user config) | 2 L-src (Claude→Codex only) | 3 L-src (jobs, resume-last, cancel; no worktree, same checkout) | 4 L-src (on-demand broker, Node present) | 5 L (installed, Codex logged in) | 5 L-src (Apache-2.0, OpenAI) | **3.50** | 6/6 |
| B. AoE (native CLIs + worktrees) | 3 Doc | 1 Doc (no result contract) | 3 Doc | 3 Doc (daemon + tmux) | 2 L (tmux and aoe missing) | 4 Doc (MIT, active) | **2.50** | 1/6 |
| C. PAL MCP, clink only | 3 Doc | 3 Doc | 2 Doc (in-memory threads; cancel Unknown) | 3 Doc (Python/uv) | 3 Doc | 4 Doc (Apache-2.0) | **2.90** | 0/6 |
| D. OpenCode (Claude Agent + ChatGPT) | 1 Doc (CLAUDE.md, hooks, MCP, skills lost; Codex not used) | 3 Doc (model-per-subagent) | 3 Doc | 3 Doc | 3 L (not on PATH) | 4 Doc (MIT) | **2.60** ⚠ policy-conditional | 1/6 |
| E. cc-suite + claude-octopus | 2 Doc (rewrites CLAUDE.md, mirrors hooks) | 3 Doc (both directions) | 3 Doc | 2 Doc (npx -y at runtime) | 3 Doc | 2 Doc (ISC, single maintainer) | **2.55** ⚠ SDK-OAuth grey area | 0/6 |
| F. Claude Squad | 3 Doc | 1 Doc | 3 Doc | 3 Doc | 2 L (tmux and gh) | 2 Doc (AGPL+CLA) | **2.30** | 1/6 |
| G. OpenClaw (claude-cli + `homeScope:user`) | 1 Doc (managed turns strip Claude config) | 3 Doc | 3 Doc | 1 Doc (gateway, ≥1 GiB per warm CLI) | 1 L (not installed; heavy onboarding) | 4 Doc (MIT) | **2.20** | 1/6 |
| ACP adapters (building block) | n/a | n/a | n/a | n/a | n/a | Apache-2.0 | not ranked: component, not an end-to-end option | — |

**Top-ranked: A.** It is the only option verified from installed source, and the only one that keeps both native harnesses and both logins untouched.
Its weakness is structural: it is **one-way**, it has no worktree isolation, and `transfer` ships the whole transcript.

## 10. Gaps Fusion can exploit

1. **Codex → Claude delegation with an official client.** No first-party path exists.
   - `claude mcp serve` exposes tools, not the agent.
   - `codex mcp-server` is gone.
   - A small, shared, local MCP (or Codex skill) that runs the user's installed `claude -p --output-format stream-json --json-schema …` closes the loop. It keeps the user's own Claude login and must never use `--bare`.
2. **Symmetric structured result contract.** Only codex-plugin-cc's adversarial review has a schema. Fusion can use one findings schema (severity, file, symbol, evidence, fix, confidence) for both directions.
3. **Worktree isolation for write-mode delegation.** codex-plugin-cc rescue writes into the lead's checkout with `approvalPolicy: never`. AoE and Claude Squad isolate sessions but do not delegate.
4. **Bounded, previewed handoff instead of a full transcript import.**
   - Today, `/codex:transfer` sends the entire JSONL to OpenAI.
   - There is no Codex → Claude handoff at all.
   - A compact, hashed context packet with a preview meets spec §8.
5. **Edit-aware recovery.** All the tools above resume *conversations*. None reconciles actual worktree state, so none can avoid repeating an edit after an interruption (spec §4 step 4).
6. **Native-fidelity preservation.** OpenCode, OpenClaw and cc-suite each drop or rewrite CLAUDE.md, hooks, skills or MCP. Fusion can leave both CLIs' configuration untouched and report what was lost.
7. **Billing-route guardrails.** Detect API-key env overrides, block `--bare`, and keep cross-provider fallback off by default. Every tool reviewed either leaves this to the user or rotates accounts automatically (OpenCode, OpenClaw).
8. **Low footprint.** No daemon, no tmux, no gateway. Contrast OpenClaw's ≥1 GiB per warm CLI and the tmux dependency of AoE and Claude Squad.

**Practical implication:** the smallest viable Fusion is likely to **extend option A rather than replace it**:
- reuse codex-plugin-cc for Claude → Codex;
- add a reverse Codex → Claude lane, a shared task record, worktree ownership and a handoff packet.
The ACP adapters are a fallback transport if app-server or `claude -p` prove insufficient.

## 11. Missing evidence that could change the ranking

| Unknown | Effect if resolved |
|---|---|
| Live run of codex-plugin-cc review, rescue and cancel on a fixture (billable; needs approval) | Would confirm or downgrade A's 4s. A failure in cancel or resume would lower recovery |
| Whether Codex app-server turns started by the plugin load user hooks, skills and MCP | Would move A's fidelity to 5 or down to 3 |
| A primary OpenAI statement on third-party apps holding ChatGPT OAuth | If it is permitted, OpenCode and OpenClaw's default Codex routes become acceptable. Their fidelity scores stay low |
| Anthropic's position on *redistributed* tools driving the Agent SDK or `claude -p` with plan OAuth | If restricted, cc-suite/claude-octopus and the ACP Claude adapter fall out. A Fusion reverse lane must stay "user runs their own `claude` binary" |
| Agent SDK `settingSources` defaults (CLAUDE.md and hooks under SDK) | Decides whether claude-agent-acp or claude-octopus preserve native Claude behaviour |
| PAL clink's cancellation, timeout and structured-output details | Could raise C above 3.0. It would still be untested |
| AoE "Controlling AoE over MCP" contents | If it returns machine-readable results, B's bidirectional score rises to about 3 |
| cc-multi-cli-plugin README | Unread. It might be a closer competitor than cc-suite |
| Resource benchmarks (RSS and idle CPU) for every option on this M4/16 GB machine | Resource scores are currently Doc-level estimates |
