# Provider feasibility study (Stage 0)

- Date: **2026-12-14**. All URLs were accessed on 2026-12-14 unless another date is given.
- Machine evidence comes from `docs/research/local-observations.md` and the locally generated Codex app-server JSON schema (codex-cli 0.177.3, 39 files). No inference ran. No credentials were read.
- Status legend: **LV** = locally verified (help, status or schema only, no inference) · **DOC** = documented only · **UNS** = unsupported · **BLK** = blocked · **UNK** = unknown. **UNVERIFIED** marks a claim that no fetched source confirmed.
- Prices are dated 2026-12-14 and may change. This document never states remaining quota.

---

## 1. Summary matrix

| # | Route (provider · runtime · account) | Role | Auth owner / billing unit | Automating the subscription | Structured output | Cancel | Resume | Quota / limit signal | Status | Recommendation |
|---|---|---|---|---|---|---|---|---|---|---|
| 1 | Anthropic · Claude Code 2.1.346 · claude.ai **Team** seat | native CLI (`-p`, stream-json) | Anthropic org (Team) / seat allowance + optional org usage credits | Allowed only through the unmodified `claude` binary. Not allowed through the Agent SDK with OAuth (see §3) | `--json-schema` → `structured_output` (DOC) | SIGINT / SIGTERM (143) (DOC) | `--resume <id>` (DOC) | `system/api_retry.error` and limit messages. Remaining quota: UNK | CLI flags LV. Runs: not tested | **P0: implement** (subprocess, subscription-guarded) |
| 2 | OpenAI · Codex CLI 0.177.3 · ChatGPT login (plan UNK) | app-server (stdio JSON-RPC). Fallback: `codex exec --json` | OpenAI ChatGPT account / plan allowance + optional credits | Official client and documented SDK / `exec`. ToU has a generic "programmatic extraction" clause (see §3) | `outputSchema` / `--output-schema` (LV schema) | `turn/interrupt` (LV schema) | `thread/resume`, `exec resume` (LV) | `account/rateLimits/*`, `CodexErrorInfo` (LV schema) | schema LV. Runs: not tested | **P0: implement** (app-server first) |
| 3 | Google · Antigravity CLI `agy` 1.4.7 · personal Google account (UNK) | native CLI (`-p`, stream-json). ACP is DOC but missing locally | Google account / plan quota + optional AI credits (cap: setting "Never") | No restriction found. Not checked against the Antigravity ToS (UNK) | `--json-schema` (LV flag) | `INTERRUPTED` status, `--print-timeout` (DOC) | `--conversation <id>` (LV flag) | `/usage`, credits panel (DOC). No headless quota event found | flags LV. Login: UNK | P1: adapter after P0, behind a login check |
| 4 | Google · Gemini CLI · consumer / AI Pro | native CLI | — | — | — | — | — | — | **UNS** for consumer accounts since 2026-06-18 | Drop (enterprise Code Assist only) |
| 5 | Google · Gemini Developer API · API key | REST | Google AI Studio key / tokens (free tier + paid) | Not a subscription | JSON mode / schema (DOC) | HTTP abort | stateless | HTTP 429 (DOC) | not configured | P1: optional review-only adapter, disabled |
| 6 | Google · Vertex AI / Gemini Enterprise · GCP project | REST / ADC | GCP billing / tokens | — | DOC | HTTP abort | stateless | GCP quota errors | no project | P2 enterprise, out of scope |
| 7 | DeepSeek · API · API key | REST (OpenAI- and Anthropic-compatible) | DeepSeek account / prepaid balance | — | JSON / tools (DOC) | HTTP abort | stateless | 401 / 402 / 429 (DOC) | no key | P1: disabled-by-default review adapter (fixtures only) |
| 8 | Local · Ollama / llama.cpp / LM Studio | local REST. Also `codex --oss` | none / local compute | n/a | tools + JSON schema (DOC) | HTTP abort | stateless | local OOM / timeouts | **not installed** | P1: after the user approves install and download |
| 9 | GitHub Copilot CLI | native CLI (`-p`), ACP (`--acp`, preview) | GitHub / premium requests (billing changed 2026-06-01, UNVERIFIED) | DOC: programmatic `-p` is documented | UNK | UNK | UNK | UNK | not installed, no plan | P2: defer |
| 10 | Mistral Vibe | native CLI + `vibe-acp` | Mistral plan or API key | DOC | UNK | UNK | UNK | UNK | not installed | P2: defer |
| 11 | Qwen Code 1.0 preview | native CLI (`qwen -p`), `qwen serve` (ACP over HTTP+SSE) | Qwen account Plus/Pro or API key | DOC | UNK | UNK | UNK | UNK | not installed | P2: defer |
| 12 | Kimi Code CLI | native CLI, ACP (old `kimi acp`) | Moonshot account / API key | UNK | UNK | UNK | UNK | UNK | not installed. `kimi-cli` deprecated | P2: defer |
| 13 | Direct APIs: OpenAI, Anthropic, xAI, Mistral, Qwen, Kimi, GLM, Cohere | REST | per-provider key / tokens | Not a subscription | mostly DOC | HTTP abort | stateless | HTTP errors | no keys (env unset, LV) | P2: metered profile only, disabled |
| 14 | Gateways: OpenRouter, Groq, Together, Fireworks | REST (OpenAI-compatible) | gateway credits | — | provider-dependent | HTTP abort | stateless | 429 / 402 | no keys | P2: optional, fallbacks off |
| 15 | Enterprise: Bedrock, Azure AI Foundry, Vertex | REST + cloud IAM | cloud account | — | DOC | — | — | cloud quotas | no accounts | out of scope; detect env overrides only |

---

## 2. BLOCKERS (each has a mitigation or an explicit scope cut)

| ID | Blocker | Impact | Mitigation / scope cut |
|---|---|---|---|
| B1 | **The Claude account is a Team seat, not Pro** (`claude auth status`: `subscriptionType: "team"`, LV). Team is governed by the **Commercial** Terms, not the Consumer Terms. The seat belongs to an organization. The org owner controls usage credits, plugins and policy. | P0 eligibility differs from the spec's assumption. Org-level extra usage may be billed to the org, and Fusion cannot cap it. | (a) Ask the user to confirm that the org allows this use of its seat. (b) The default profile is subscription-only. Fusion reports org usage credits as "outside Fusion control". (c) Re-check `subscriptionType` before each automated run. If it changes, block the run. Scope cut: if the org disallows this use, P0-Claude waits for a personal Pro/Max login. |
| B2 | **Agent SDK with claude.ai OAuth is not permitted for third-party developers** (quote Q3/Q4). | Fusion cannot embed the Agent SDK on the subscription route. | **Scope cut:** Fusion only spawns the user's installed, unmodified `claude` binary (`-p` / `--input-format stream-json`). It never handles OAuth, never reads tokens, and never ships a claude.ai login. Agent SDK use is allowed only in a metered API-key profile. |
| B3 | **`--bare` ignores OAuth and uses an API key.** Docs say bare "will become the default for `-p` in a future release" (Q6). | A future CLI update could silently move headless runs off the subscription. With no key set, runs fail. With a key in env, usage is billed per token. | Pre-flight on every run: `claude auth status` must report `authMethod: claude.ai`. Strip `ANTHROPIC_API_KEY`, `ANTHROPIC_AUTH_TOKEN`, `CLAUDE_CODE_USE_BEDROCK/VERTEX` from the child env. Fail closed if the run reports a non-subscription source (the exact `system/init` field is UNK; next test). Pin the tested CLI version in doctor and re-run contract tests on upgrade. |
| B4 | **Non-bare `claude -p` loads project hooks (`.claude/settings.json`) and `.mcp.json` servers without a trust dialog** (Q7). | A read-only or legacy repo could execute code during a "review". | Workers use `--strict-mcp-config` with an explicit (possibly empty) MCP config, `--setting-sources` restricted to user scope, and `--permission-mode plan` or `dontAsk` with a read-only `--tools` list. Untrusted repos get a sanitized worktree snapshot. Trade-off: project hooks are lost on those runs, which is disclosed as a fidelity loss. |
| B5 | **Codex `app-server` is labelled `[experimental]`** in `codex app-server --help` (LV). The protocol is versioned per CLI build. | Breaking protocol changes are possible. | Generate the schema at `fusion doctor` time and diff it against the pinned schema. Use only stable methods (do not set `experimentalApi`). Keep a `codex exec --json` fallback. Contract tests run on recorded fixtures. The OpenAI-authored `codex-plugin-cc` 1.0.6 uses the same app-server, which is a precedent but not a guarantee. |
| B6 | **OpenAI Terms of Use** prohibit "Automatically or programmatically extract data or Output" and circumventing rate limits (Q9). Codex docs say "API keys are the right default for automation" (Q11). | Possible conflict with automating a ChatGPT-plan login. | Product docs list "Codex SDK, `codex exec`, and scriptable workflows" for Plus (Q10), and app-server exists for custom clients (Q12). Run only the official `codex` binary, locally, user-initiated, on private repos, with an honest `clientInfo.name`. Never copy `auth.json`. Never use CI or shared runners on the ChatGPT route. Never retry around limits. **Residual risk must be accepted by the user.** |
| B7 | **Remaining Claude subscription quota is not exposed in `-p` output** (UNK). `total_cost_usd` is a client-side estimate. | No pre-emptive budget check on the Claude route. | Classify reactively from limit messages and `system/api_retry`. Show "unknown" rather than an estimate. Codex has `account/rateLimits/read` (LV schema) with `usedPercent` and `resetsAt`. |
| B8 | **Codex plan type is unknown.** `codex login status` only says "Logged in using ChatGPT". | Plus vs Business changes allowances and data policy. | Smallest test: app-server `initialize` → `account/read` (makes a network call, no inference; needs user OK). Read `planType`; do not log the email. |
| B9 | **agy login and eligibility are unknown.** Docs describe `agy login --status` and `agy acp`, but neither subcommand exists in local 1.4.7 (LV `agy --help`). Upgrading is a global install change. | P1 Google route not ready. | Ask the user before running `agy update`. Until then, treat agy as P1-deferred and support only the `-p --output-format json` contract against fixtures. |
| B10 | **Gemini CLI no longer serves free or Google AI Pro/Ultra accounts** (Q14). | Gemini CLI route unavailable for consumers. | **Scope cut:** drop Gemini CLI. Use agy for the consumer Google route. |
| B11 | **No local model runtime installed.** Model downloads are not authorized. A 16 GB machine is already running Nx, Mongo, Redis and Expo. | Local route cannot be tested. | **Scope cut** until the user approves installing one runtime and one model. Then prefer `codex --oss --local-provider ollama|lmstudio` (flag LV) to reuse Codex's harness. Ollama "cloud models" must be blocked by the local-only profile. |
| B12 | **Every metered route (DeepSeek, OpenRouter, the P2 APIs, enterprise clouds) needs new accounts or billing.** | Not allowed under spec §1. | Disabled by default. Build adapters only against fixtures. A metered profile requires explicit config, allowlists and budgets (§7 of spec). |
| B13 | **Environment API keys silently switch billing** in Claude Code (Q5), Codex (`CODEX_API_KEY`) and agy (`GEMINI_API_KEY` + `modelProvider`). | Unapproved paid inference. | Check each key for presence only (all currently unset, LV). Scrub keys from the child env on subscription routes. Block the run if a key is set and the profile is subscription-only. |

---

## 3. Terms of service and automation (P0, quoted)

**Anthropic.** Source: https://code.claude.com/docs/en/legal-and-compliance

- **Q1:** "Commercial Terms of Service – for Team, Enterprise, and Claude API users · Consumer Terms of Service – for Free, Pro, Max, and Ultra users". → The local Team seat falls under the **Commercial Terms**.
- **Q2:** "**OAuth authentication** is intended exclusively for purchasers of Claude Free, Pro, Max, Ultra, Team, and Enterprise subscription plans and is designed to support ordinary use of Claude Code and other native Anthropic applications."
- **Q3:** "Developers building products or services that interact with Claude's capabilities, including those using the Agent SDK, should use API key authentication … Anthropic does not permit third-party developers to offer Claude.ai login into their own applications, or to route requests through Free, Pro, Max, or Ultra plan credentials on behalf of their users. Moreover, developers may not collect, store, or intermediate Claude.ai credentials or session tokens — sign-in to a Claude account must complete through Anthropic's own flow."
- Same page, also Q3: "Nor does it prevent an end user from signing in to the unmodified Claude Code binary with their own Claude subscription". Also: "Advertised usage limits for Pro, Max, and Ultra plans assume ordinary, individual usage of Claude Code and the Agent SDK."
- **Q4** (https://code.claude.com/docs/en/agent-sdk/overview.md): "Unless previously approved, Anthropic does not allow third party developers to offer claude.ai login or rate limits for their products, including agents built on the Claude Agent SDK."
- **Q5** (https://support.claude.com/en/articles/11145838): "If you have an ANTHROPIC_API_KEY environment variable set … Claude Code will use this API key … instead of your Claude subscription (Pro, Max, Ultra, Team, or Enterprise plans)".
- **Q6** (https://code.claude.com/docs/en/headless): "`--bare` is the recommended mode for scripted and SDK calls … and will become the default for `-p` in a future release". Also: "In this mode, Claude Code doesn't use your claude.ai login".
- **Q7** (same page): "If you omit `--bare`, `claude -p` runs the hooks in a project's `.claude/settings.json` and connects the MCP servers in its `.mcp.json`, even in a folder you've never trusted."
- **Q8** Consumer Terms (https://www.anthropic.com/legal/consumer-terms, applies to Pro, *not* this Team seat): you may not "access the Services through automated or non-human means, whether through a bot, script, or otherwise", "Except when you are accessing our Services via an Anthropic API Key or where we otherwise explicitly permit it".
- **Assessment:**
  - Anthropic's own headless docs document `claude -p` with subscription login. Non-bare `-p` uses the login. Bare `-p` does not.
  - For a Pro user, that documentation is the "explicitly permit" exception in Q8. That reading is an **interpretation (UNVERIFIED)**: no page states "local orchestration of `claude -p` on a subscription is permitted".
  - For Team, the Commercial Terms apply. No automation clause equivalent to Q8 was found in the fetched text.
  - **Allowed design:** spawn the unmodified binary, for the user's own use, with the user's own login. **Prohibited:** token handling, a custom login, Agent SDK over OAuth, or distributing Fusion as a product that routes others' subscriptions.

**OpenAI.**

- **Q9** (https://openai.com/policies/terms-of-use/, effective 2026-01-01): you may not "Automatically or programmatically extract data or Output" or "circumvent any rate limits or restrictions or bypass any protective measures". Also: "You may not share your account credentials".
- **Q10** (https://developers.openai.com/codex/pricing): the feature table lists "Codex SDK, `codex exec`, and scriptable workflows" with Plus/Pro/Business/Enterprise/API-key cells filled. By contrast, "Codex access tokens for trusted automation" is "—" for Plus and Pro. The checkmark cells are icon-rendered, so this reading is inferred from the page markup.
- **Q11** (https://developers.openai.com/codex/non-interactive-mode.md): "API keys are the right default for automation because they are simpler to provision and rotate. Use this path only if you specifically need to run as your Codex account. … Do not use this workflow for public or open-source repositories." (This sits in the CI section.)
- **Q12** (https://developers.openai.com/codex/app-server/): "Codex app-server is the interface Codex uses to power rich clients … Use it when you want a deep integration inside your own product: authentication, conversation history, approvals, and streamed agent events." Also: "If you are automating jobs or running Codex in CI, use the Codex SDK instead." Also: "Use `clientInfo.name` to identify your client for the OpenAI Compliance Logs Platform."
- **Q13** (https://developers.openai.com/codex/auth.md): "When you sign in with an API key, Codex uses standard API pricing instead of included ChatGPT plan credits."
- **Assessment / CONFLICT (flagged):**
  - The generic ToU clause (Q9) conflicts on its face with product docs that offer scripted Codex use on Plus (Q10, Q12).
  - A local, interactive-adjacent orchestrator that spawns the official binary for its owner is the closest fit: app-server as a "rich client".
  - Treat this as **permitted with residual risk**, confined to personal, local, private-repo use. No CI or shared runners on ChatGPT auth.

**Google (agy).** https://antigravity.google/docs/plans/: "Usage limits for this service are subject to modification." The Antigravity/Google terms were **not reviewed** for automation clauses (UNK). Headless mode is documented for CI.

---

## 4. P0: Claude Code with Claude subscription (Team seat)

| Item | Value | Status |
|---|---|---|
| Sources | https://code.claude.com/docs/en/headless, …/legal-and-compliance, …/errors.md, …/data-usage.md, https://support.claude.com/en/articles/11845131 | 2026-12-14 |
| Version / install | 2.1.346 native at `~/.local/bin/claude` | LV |
| Prerequisites | Claude Code is "included with every Team plan seat" (support article 11845131). Login via `/login`, then choose "Claude account with subscription". | DOC; login LV |
| Account eligibility | Team: yes. Pro/Max/Ultra: yes (consumer terms). Org-synced skills and plugins load automatically (v2.1.273+). | DOC |
| Region | Anthropic Supported Regions Policy (referenced in the Commercial Terms) | DOC |
| Auth owner | Anthropic org account (Team). The token sits in the OS keychain, never read by Fusion. | LV (status) |
| Billing unit / allowance | Seat allowance (session and weekly limits are documented for consumer plans; Team per-seat limits UNVERIFIED). Optional **org usage credits** set by the owner. "Monthly API credits included with Team plans can't be used in Claude Code". | DOC |
| Can costs be capped | Plan allowance is a hard stop unless the org enabled usage credits, which is outside Fusion's control. `--max-budget-usd` exists, but whether it applies to subscription runs is UNK. | partial |
| Integration role | Native CLI subprocess: `claude -p` with `--output-format json` or `stream-json`, and `--input-format stream-json` for multi-turn. **Not** the Agent SDK (B2). MCP: `claude mcp serve` / `--mcp-config` for tool exposure only. | flags LV |
| Streaming | `stream-json --verbose --include-partial-messages`. `system/init` carries model, tools, MCP status, plugins and a `capabilities` array (e.g. `interrupt_receipt_v1`). | DOC |
| Tool calls / restriction | `--tools`, `--allowedTools`, `--disallowedTools`, `--permission-mode plan|dontAsk|acceptEdits|auto`, `--permission-prompts none`. A read-only review = `plan`/`dontAsk` + `--tools "Read,Grep,Glob"`. Manual mode has been the default for `-p` since v2.1.302. | flags LV, semantics DOC |
| Hooks / approvals in `-p` | Hooks and MCP run unless `--bare`. `--include-hook-events`. `PermissionRequest` hooks or `--permission-prompt-tool` can approve. Denials are listed in `permission_denials`. | DOC |
| Structured output | `--json-schema` → `structured_output`. The field is absent on refusal (must be checked). | DOC |
| Cancellation | SIGINT ends the turn cleanly. SIGTERM → exit 143, Bash process tree killed, `SessionEnd` hooks run. Stream-json input supports interrupt control (capability-gated). | DOC |
| Resume | `--resume <session_id>` or the transcript path, `--continue`, `--fork-session`, `--session-id <uuid>`. An interrupted turn is left as-is unless `CLAUDE_CODE_RESUME_INTERRUPTED_TURN=1`. | flags LV |
| Context limits | Auto-compact window "auto" per model. Piped stdin capped at 10 MB. "Prompt is too long" error. | DOC |
| Usage reporting | `total_cost_usd` plus a per-model breakdown in JSON, described as a "client-side estimate". Remaining subscription quota: UNK in `-p` (interactive `/status`). | DOC / UNK |
| Error classes | `system/api_retry.error` ∈ {`authentication_failed`, `oauth_org_not_allowed`, `account_on_hold`, `billing_error`, `rate_limit`, `overloaded`, `invalid_request`, `model_not_found`, `server_error`, `max_output_tokens`, `cloud_credential_error`, `unknown`}. **Quota:** "You've hit your session/weekly/Opus/Sonnet limit · resets …". **Throttle:** "Server is temporarily limiting requests", 529 overloaded. **Auth:** "OAuth token revoked", 401. **Context:** "Prompt is too long". Failures print as the result on stdout with a non-zero exit. | DOC |
| Data leaving machine | Prompts, file excerpts the agent reads, and tool results go to Anthropic. Commercial (Team): "Anthropic does not train generative models using code or prompts sent to Claude Code under commercial terms". **Retention: 30 days standard.** ZDR only for qualified Enterprise. `/feedback` transcripts are kept 5 years (avoid). | DOC |
| Private repo restriction | Only via the tool allowlist + sanitized worktree. The agent can read anything in its cwd / `--add-dir` scope when Read is allowed. | DOC |
| **Smallest next test** | (1) No inference: `claude -p --help`-level flag compatibility matrix (done). (2) With approval, one tiny run on the synthetic fixture: `claude -p "Reply OK" --output-format stream-json --verbose --permission-mode plan --tools "Read" --strict-mcp-config --mcp-config '{"mcpServers":{}}'`. Capture `system/init` (auth source field, `capabilities`) and `result` fields. (3) SIGINT mid-run. | — |
| Complexity / recommendation | Low–medium. **Implement first** as the "claude worker" adapter. Keep the native interactive session as lead. Native fidelity is high (hooks, skills, CLAUDE.md) except when B4 isolation applies. | — |

---

## 5. P0: Codex CLI with ChatGPT login

| Item | Value | Status |
|---|---|---|
| Sources | https://developers.openai.com/codex/app-server/, …/non-interactive-mode.md, …/auth.md, …/pricing, …/codex-sdk.md, https://github.com/openai/codex (app-server is open source) | 2026-12-14 |
| Version | codex-cli 0.177.3. `app-server` labelled `[experimental]`. Subcommands `daemon`, `proxy`, `generate-ts`, `generate-json-schema`. | LV |
| Prerequisites / login | `codex login` (browser) or `--device-auth` (beta). `codex login status` → "Logged in using ChatGPT". | LV |
| Account eligibility | Codex CLI, IDE, SDK and `exec` are listed for Plus, Pro, Business, Enterprise/Edu and API key. Free and Go: desktop app only, "subject to rollout". Local plan type is **UNK** (B8). The schema `PlanType` enum includes `plus`, `team`, `business`, … | DOC / UNK |
| Region | Some features are region-limited (Computer Use, Memories). Core CLI region limits not stated. | DOC |
| Auth owner | OpenAI ChatGPT account/workspace. Tokens cached in `~/.codex/auth.json` or the keyring (never read by Fusion). The server→client request `account/chatgptAuthTokens/refresh` exists. Fusion must **not** opt into externally managed tokens. | LV schema |
| Billing unit / allowance (2026-12-14) | Plus $20/mo. Local messages per 5 h are estimates (e.g., GPT-6.2 Sol 17–180, GPT-6 Luna 350–3,000), and "Weekly limits may also apply". Overage: purchased **credits** (e.g., GPT-6.2 Sol 50/2.5/250 credits per 1M in/cached/out). API-key sessions are billed at API rates instead. | DOC |
| Can costs be capped | Plan limit is a hard stop unless the user buys credits. `RateLimitSnapshot.credits`, `spendControlReached` and `individualLimit` are exposed (LV schema). Fusion can refuse to continue when `rateLimitReachedType` is set, but it cannot block a credit purchase made in the UI. | partial |
| Integration role | **app-server over stdio** (JSONL JSON-RPC, `initialize`/`initialized` handshake). Fallback: `codex exec --json` (JSONL events `thread.started`, `turn.*`, `item.*`, `error`). MCP: `codex mcp-server` for tool exposure (DOC, not verified here). | LV schema / DOC |
| Thread/turn lifecycle | `thread/start|resume|fork|read|list|turns/list|items/list|compact/start|revert` → `turn/start|steer|interrupt` → notifications `turn/started`, `item/started|completed`, `item/agentMessage/delta`, `turn/diff/updated`, `thread/tokenUsage/updated`, `turn/completed` (`status`: completed / interrupted / failed). `review/start` gives a native reviewer (target + delivery). | LV schema + DOC |
| Approvals | Server requests: `item/commandExecution/requestApproval`, `item/fileChange/requestApproval`, `item/permissions/requestApproval`, `item/tool/requestUserInput`, `mcpServer/elicitation/request`, legacy `applyPatchApproval`/`execCommandApproval`. Decisions: `accept`, `acceptForSession`, `acceptWithExecpolicyAmendment`, `applyNetworkPolicyAmendment`, `decline`, `cancel`. `approvalPolicy` and `sandboxPolicy` are set per thread/turn (`read-only` possible). | LV schema |
| Structured output | `turn/start.outputSchema`. `exec --output-schema FILE`, `-o` last message. | LV |
| Cancellation | `turn/interrupt {threadId, turnId}` → `{}` and the turn ends `interrupted`. Process-group kill as fallback. | LV schema + DOC |
| Resume | `thread/resume` (`excludeTurns` supported). `exec resume <id>|--last` reuses cwd and sandbox. A provider switch requires `thread/fork`. | LV + DOC |
| Model list / login | `model/list` (`includeHidden`). `account/read` → `{type: chatgpt, planType, email, workspaceName}`. `account/login/*`, `account/logout`. | LV schema |
| Limit events / usage | `account/rateLimits/read` and the `account/rateLimits/updated` notification (`primary`/`secondary` windows with `usedPercent`, `windowDurationMins`, `resetsAt`; `rateLimitReachedType` ∈ {`rate_limit_reached`, `workspace_owner/member_credits_depleted`, `workspace_owner/member_usage_limit_reached`}). `account/usage/read`, `thread/tokenUsage/updated`. | LV schema |
| Error classes | `ErrorNotification {error: TurnError{message, codexErrorInfo}, willRetry}`. **Quota:** `usageLimitExceeded`, `sessionBudgetExceeded`, `*SpendLimitExceeded`. **Throttle:** `rateLimitExceeded`, `serverOverloaded`, JSON-RPC `-32001` (ws ingress). **Auth:** `unauthorized`. **Context:** `contextWindowExceeded`. **Transport:** `httpConnectionFailed`, `responseStreamDisconnected`, `responseTooManyFailedAttempts`. **Policy:** `cyberPolicy`, `bioPolicy`, `misalignmentPolicyViolation`, `tooManyDenials`, `sandboxError`, `inferenceHookDenied`. | LV schema |
| Data leaving machine | Prompts, file contents read by tools and command output go to OpenAI. With ChatGPT sign-in, "usage follows your ChatGPT workspace permissions … retention and residency settings". On Plus/Pro, "No training on API or business data by default" is "—", so consumer training opt-out applies (ToU: opt-out available). Retention for Plus: UNVERIFIED. | DOC |
| Private repo restriction | `sandbox: read-only`, `approvalPolicy`, permission profiles. `codex exec` loads project MCP servers only for trusted projects (DOC). `thread/shellCommand` runs **unsandboxed**, so Fusion must never call it. | DOC |
| Hooks / skills / plugins | `hooks/list`, `skills/list`, `hook/started|completed` notifications. Codex can read the `claude-plugins-official` marketplace (LV). | LV schema |
| **Smallest next test** | No inference (network, needs user OK): spawn `codex app-server` → `initialize` (clientInfo `fusion-dev`) → `account/read` → `account/rateLimits/read` → `model/list` → exit. Then, with approval: one `thread/start {sandbox: read-only, approvalPolicy: never, ephemeral: true}` + `turn/start` on the fixture, plus `turn/interrupt`. | — |
| Complexity / recommendation | Medium (JSON-RPC client, approval handling, schema pinning). **Implement as the "codex worker" adapter** using stable methods only, with an `exec --json` fallback. Also evaluate reusing `codex-plugin-cc` 1.0.6 (Apache-2.0) for the Claude→Codex direction. | — |

**Reverse direction (Codex → Claude):** Codex can call a local MCP tool (Fusion bridge) that spawns `claude -p`. The same ToS constraints as §4 apply. Status: DOC only.

---

## 6. P1: Google

| Route | Source | Version / prereq | Eligibility / billing (2026-12-14) | Capabilities | Data | Status / next test / rec |
|---|---|---|---|---|---|---|
| **Antigravity CLI `agy`** | https://antigravity.google/docs/cli/headless/, …/docs/plans/, …/docs/install/, …/docs/cli/acp/, …/docs/cli/credits/ | 1.4.7 local. Docs reference v1.5.7+ behaviour (`agy login --status`, `agy acp`) **absent locally** (CONFLICT: docs ahead of the installed build). Headless "uses your cached credentials. Authenticate once with an interactive `agy` session first." | Personal Google account (Free, AI Plus, AI Pro, Ultra). Quota "refreshed every five hours" plus a weekly limit (Pro). Free tier is capacity-based. Pro/Ultra may spend **AI credits** for overage, with the setting `Never`/`Always` (Never = cap). BYO `GEMINI_API_KEY` + `modelProvider: "gemini"` switches to API billing (B13). Workspace and enterprise accounts follow different routes. | `-p`; `--output-format json` (`status`, `conversation_id`, `usage`, `structured_output`) or `stream-json` (`init`, `step_update`, `result`); `--input-format stream-json` multi-turn; `--json-schema`; `--mode plan|accept-edits|auto`; `--sandbox`; `--print-timeout`. Status values: `SUCCESS`, `ERROR`, `CANCELED`, `INTERRUPTED`, `WAITING`. Headless approvals are **soft-denied** (exit 0 plus a stderr notice), so callers must parse stderr or the denial. MCP, plugins and hooks are DOC. | Goes to Google. Consumer retention and training: **UNK** (terms not reviewed). | flags LV. Login UNK. **Next:** user runs interactive `agy` once (their choice), then with approval one `agy -p "Reply OK" --output-format json --mode plan` on the fixture. Rec: P1 adapter after P0. Pin `--mode plan` for reviews. Quota-vs-throttle error strings are UNK. |
| **Gemini CLI** | https://github.com/google-gemini/gemini-cli | not installed | **Q14:** "No free tier or Google AI plans: Free individual access and Google AI Pro / Ultra (Google One) moved to Antigravity CLI on June 18, 2026". Supported only for Gemini Code Assist Standard/Enterprise, plus legacy paid API/Vertex keys. | `-p`, json / stream-json (DOC) | — | **UNS** for this user. Drop. |
| **Gemini Developer API** | https://ai.google.dev/gemini-api/docs/pricing | API key from AI Studio | Free tier with limits (some models, e.g. "Gemini 4 Neon is not available on the Free tier"). Paid per 1M tokens (thinking tokens billed). Prices not transcribed here; see URL. | REST, streaming, function calling, JSON schema (DOC). Also `gemini-api` CLI (stateless, not a harness). | Free-tier data-use terms differ from paid (UNVERIFIED). | No key. Rec: optional review-only adapter, disabled by default. |
| **Vertex AI / Gemini Enterprise Agent Platform** | https://antigravity.google/docs/install/ (ADC) | GCP project, `aiplatform.googleapis.com`, ADC (`AGY_ADC_AUTH=true`) | GCP billing (pay-as-you-go or Enterprise licence). Region global/us/eu. | REST / ADC | Enterprise data terms | No project. Out of scope (P2 enterprise). |

---

## 7. P1: DeepSeek (direct API)

| Item | Value | Status |
|---|---|---|
| Source | https://api-docs.deepseek.com/ (pricing, rate_limit, error_codes pages) | DOC |
| Auth / billing | API key, **prepaid top-up balance** ("granted balance first"). "Expense = number of tokens × price". Per-1M prices are on the pricing page (not transcribed). Search and fetch tool calls were no longer separately billed from 2026-11-18. | DOC |
| Cap | Natural hard cap = prepaid balance (top-up is manual unless configured; auto top-up UNVERIFIED). Errors: **402 Insufficient Balance** (quota), **429** concurrency/QPS (throttle), **401** auth. | DOC |
| Models | Legacy `deepseek-v4-flash` names are now served by DeepSeek-V4.1-Flash-1017. Model discovery endpoint: UNVERIFIED (OpenAI-compatible `/models` assumed, needs test). | DOC / UNVERIFIED |
| Protocol | OpenAI-compatible and Anthropic-compatible endpoints (the pricing page references the Anthropic-API and Responses-API `web_search` tool). Streaming sends SSE keep-alive comments. Reasoning output handling: UNVERIFIED. | DOC |
| Data | Leaves the machine for DeepSeek servers. Jurisdiction and retention: **UNVERIFIED** (privacy policy not reviewed). Treat as a restricted destination needing per-project opt-in. | UNK |
| Status / rec | No key, no account. Do **not** infer API access from a chat account. Build a disabled-by-default "bounded review" adapter against recorded fixtures. Gateway route (OpenRouter) and local DeepSeek-distill route are separate rows. | — |

---

## 8. P1: Local models

| Runtime | Source | Local state | Protocol / features | Notes |
|---|---|---|---|---|
| Ollama | https://docs.ollama.com/ | not installed (LV) | REST `localhost:11434`, `/api/chat`, tool calling (single and parallel), `think` flag (DOC) | **Ollama also offers "Cloud models"**. These are not local and must be blocked in the local-only profile. |
| llama.cpp `llama-server` | https://github.com/ggml-org/llama.cpp/blob/master/tools/server/README.md | not installed | OpenAI-compatible server, "Function calling / tool use for ~any model", JSON-schema / grammar constraints, `--ctx-size`, JSONL logs (DOC) | Most control over memory (KV cache quantization). |
| LM Studio / `lms` / `llmster` | https://lmstudio.ai/docs/developer | not installed | REST + OpenAI- and Anthropic-compatible endpoints, tool calling, JSON schema, headless daemon `llmster` (DOC) | Server can require `LM_API_TOKEN`. |
| Codex `--oss` | `codex exec --help` | flag LV | `--oss --local-provider lmstudio|ollama` reuses Codex's agent harness | Best first local test once a runtime exists. |

- **Memory:** 16 GB unified memory, shared with the dev stack. A realistic ceiling is a ~7–14B model at 4-bit with ≤32k context (UNVERIFIED estimate; measure peak RSS before adopting).
- **Licences:** model licences vary; record per model at download time.
- **Next test:** user approves one runtime install + one small model. Then `ollama list` (no inference), then one tool-call fixture.

---

## 9. P2: coding-agent CLIs (light)

| CLI | Source | Eligibility / billing | Automation surface | ACP | Status |
|---|---|---|---|---|---|
| GitHub Copilot CLI | https://docs.github.com/en/copilot/concepts/agents/about-copilot-cli, …/run-cli-programmatically, …/acp-server, …/copilot-requests | "available with all Copilot plans". Legacy: "Each prompt to Copilot CLI uses one premium request". Billing changed for most users after 2026-06-01 (new model UNVERIFIED). | `copilot -p … -s --allow-tool=… --no-ask-user`, `--assisted-approval`, local sandboxing | `copilot --acp [--stdio|--port]` (public preview). BYOK runs without GitHub login. | not installed. Defer. |
| Mistral Vibe | https://docs.mistral.ai/vibe/code/cli | Mistral plan sign-in ("usage and rate limits based on your plan and pay-as-you-go settings") or API key. Works offline with local models. | `vibe` (non-interactive flags UNVERIFIED) | `vibe-acp` binary | not installed. Defer. |
| Qwen Code 1.0 preview | https://github.com/QwenLM/qwen-code | "Qwen Account with Subscription" (Plus/Pro) or any provider key / Ollama / vLLM | `qwen -p`, hooks, subagents, sandbox, worktrees | `qwen serve` (HTTP + SSE ACP). **Listens unauthenticated on loopback by default** (set `QWEN_SERVER_TOKEN` + `--require-auth`). | not installed. Defer. |
| Kimi Code CLI | https://github.com/MoonshotAI/kimi-cli → kimi-code | `kimi-cli`: "There will be no further releases". Successor is Kimi Code CLI (plan/billing UNK). | UNK | old CLI: `kimi acp`. New: UNK. | not installed. Defer. |

---

## 10. P2: direct APIs (light; none configured; all metered, so default disabled)

| API | Protocol | Tools / structured | Billing / cap | Data / region | Note |
|---|---|---|---|---|---|
| OpenAI API | Responses / Chat Completions | yes / JSON schema (DOC) | per-token; project budgets (cap behaviour UNVERIFIED) | API org retention settings; Codex with API key uses them (auth.md) | Codex `CODEX_API_KEY` switches billing (B13). |
| Anthropic API | Messages | yes / JSON schema (DOC) | per-token; Console spend limits; auto-reload is opt-in (support 11145838) | Commercial: no training; 30-day retention | `ANTHROPIC_API_KEY` overrides the subscription (Q5). |
| xAI, Mistral, Alibaba Qwen (DashScope), Moonshot Kimi, Z.ai GLM, Cohere | mostly OpenAI-compatible REST (UNVERIFIED per vendor) | UNVERIFIED | per-token. **Coding plans** (e.g., Qwen, Kimi, GLM subscriptions) are separate from API credits (UNVERIFIED per vendor) | region and residency vary; PRC-hosted providers need explicit opt-in | Not researched in depth (P2). Pricing not captured. |

---

## 11. P2: gateways (light)

| Gateway | Source | Billing / cap | Routing / data controls | Note |
|---|---|---|---|---|
| OpenRouter | https://openrouter.ai/pricing, https://openrouter.ai/docs/guides/routing/provider-selection | "Inference is billed at the provider's list price". Prepaid credits with optional auto top-up. **Per-API-key credit cap** (cappable). BYOK: 5% fee above the $25,000/month allowance. Free models: 20 rpm, 50/day (1,000/day after a $10 purchase). | `provider` object: `sort`, `max_price`, `data_collection: "deny"`, `zdr: true`, order/only/ignore. **"fallback routing retries other providers automatically"**, so Fusion must disable it (param name `allow_fallbacks` UNVERIFIED in this fetch). In-region EU/US routing only on Business/Enterprise. | Best-documented gateway. Default off. |
| Groq, Together AI, Fireworks AI | vendor docs (not fetched) | per-token prepaid/postpaid (UNVERIFIED) | provider-hosted open models; data policies UNVERIFIED | Not researched (P2). |

---

## 12. P2: enterprise clouds (light)

| Platform | Relevance | Status |
|---|---|---|
| AWS Bedrock | Claude Code reads `CLAUDE_CODE_USE_BEDROCK`. Codex schema has an `amazonBedrock` account type (LV). IAM identity, regional model access, cost allocation via tags. | No account. Env override detection only (unset, LV). |
| Azure AI Foundry | Claude Code lists "Microsoft Foundry" as a 3P provider (headless doc). Entra ID identity. | No account. Out of scope. |
| Google Vertex AI | Claude Code `CLAUDE_CODE_USE_VERTEX`. agy ADC route. Org policy and region pinning. | No project. Out of scope. |

---

## 13. Capability status, P0 pair

| Capability | Claude Code (Team) | Codex (ChatGPT) |
|---|---|---|
| Login / status check | LV (`claude auth status`) | LV (`codex login status`). Plan UNK. |
| Non-interactive run | DOC (flags LV) | DOC (flags LV) |
| Streaming events | DOC | LV schema |
| Structured result | DOC | LV schema |
| Read-only constraint | DOC (`plan`/`dontAsk` + `--tools`) | LV schema (`sandbox read-only`) |
| Native hooks run | DOC (non-bare) | LV schema (`hooks/list`, hook notifications) |
| Approval round-trip to Fusion | DOC (`--permission-prompt-tool` MCP / hook) | LV schema (server requests) |
| Cancellation | DOC (SIGINT) | LV schema (`turn/interrupt`) |
| Resume same provider | DOC | LV schema |
| Model list | UNK (no list command seen in `-p`) | LV schema (`model/list`) |
| Remaining-quota read | **UNK** | LV schema (`account/rateLimits/read`) |
| Error classification | DOC (strings + `api_retry` enum) | LV schema (`CodexErrorInfo`) |
| Usage reporting | DOC (estimate) | LV schema (`tokenUsage`, `account/usage/read`) |
| Live run on fixture | not run (needs approval) | not run (needs approval) |

## 14. Conflicts and open questions

1. **Spec says Claude Pro; the machine has Team** (B1). Different terms (Commercial vs Consumer). The user must confirm that org use is acceptable.
2. **OpenAI ToU vs Codex automation docs** (B6). Resolved as "permitted with residual risk" for local, private, personal use. Not legally verified.
3. **agy docs (v1.5.x features) vs local 1.4.7** (B9).
4. **Claude `--bare` default flip** is announced without a date (B3).
5. UNVERIFIED and worth checking next:
   - Team per-seat limit specifics.
   - Whether `--max-budget-usd` applies to subscription runs.
   - The Claude `system/init` auth-source field.
   - Plus retention for Codex.
   - DeepSeek data jurisdiction.
   - OpenRouter `allow_fallbacks`.
   - The Copilot post-June-2026 billing model.

---

## 15. Implementation status (updated 2026-12-14, after M5)

| Route | Fusion adapter | Default | Evidence status | What would change it |
|---|---|---|---|---|
| Claude Code · claude.ai Team | `provider/claude` worker + MCP lead | enabled | **verified live**: worker (M1, M2), lead (M2, M3), debate (M4), write worker (M4) | an org policy change; `--bare` becoming the `-p` default (preflight would then block) |
| Codex · ChatGPT Plus | `provider/codex` worker + MCP lead | enabled | **verified live**: worker (M2, M4), lead (M2, M3), debate (M4), write worker (M4); MCP approval requirement discovered (ADR-014) | app-server protocol changes (schema diff); Plus allowance |
| Antigravity CLI `agy` 1.4.7 | `provider/agy` (stdin stream-json, plan mode, sandbox) | **disabled** | documented and contract-tested; login unknown; billing bound requires user attestation (ADR-016) | the user logs in, sets AI credits to "Never" and approves one live run |
| Gemini CLI | none | — | unsupported for consumer accounts (B10) | a Code Assist Standard/Enterprise seat |
| DeepSeek API | `provider/deepseek` (JSON-mode review endpoint, ledger caps) | **disabled** | contract-tested against a local fake server (200/401/402/429/malformed/truncated) | the user creates a key, sets prices and caps, and approves one run |
| Local models | none | — | no runtime installed (B11) | the user approves one runtime and model |
| P2 CLIs, APIs, gateways, clouds | none | — | deferred (see §9–12) | a measured need |
