# Local observations (machine inspection)

Date: 2026-12-14. All checks are non-billable (version, help and status commands only).
No credential stores were read, and no environment values were printed. API-key variables were checked for presence only.

## Host
- macOS 27.2.1 (build 26B131), Darwin 27.2.0, arm64 (Apple M4-class, `T8132`), 16 GiB RAM.
- Node v22.23.3, npm 10.9.9, pnpm present, Bun 1.3.14, git 2.55.0, sqlite3 (system), ripgrep 16.0.0 (bundled with OpenCode).
- **Not installed:** Go, Rust/cargo, tmux, gemini (Gemini CLI), opencode CLI binary on PATH, openclaw, aoe (Agent of Empires), ollama, llama.cpp, LM Studio `lms`, copilot, vibe, qwen, kimi.
- Homebrew present at /opt/homebrew.
- The project dir initially contained only `Fusion-CLI-Master-Prompt.md` (it was not a git repo; `git init` done by Fusion work).

## Billing-relevant environment (presence only)
`ANTHROPIC_API_KEY`, `ANTHROPIC_AUTH_TOKEN`, `OPENAI_API_KEY`, `CODEX_API_KEY`, `GEMINI_API_KEY`, `GOOGLE_API_KEY`, `DEEPSEEK_API_KEY`, `OPENROUTER_API_KEY`, `CLAUDE_CODE_USE_BEDROCK`, `CLAUDE_CODE_USE_VERTEX`: all **unset** in the inspecting shell.

## Claude Code
- `claude --version` → `2.1.346 (Claude Code)`, at `~/.local/bin/claude` (native install).
- `claude auth status` (JSON): `loggedIn: true`, `authMethod: "claude.ai"`, `apiProvider: "firstParty"`, `subscriptionType: "team"`, `planTier: "other"`.
  - **Deviation from spec:** the spec assumes Claude **Pro**; the logged-in account is a claude.ai **Team** plan seat. Eligibility conclusions below are for subscription OAuth via the official client, which covers both.
- Headless surface (from `claude --help`): `-p/--print`, `--output-format text|json|stream-json`, `--input-format stream-json`, `--include-partial-messages`, `--include-hook-events`, `--json-schema`, `-r/--resume`, `-c/--continue`, `--fork-session`, `--session-id <uuid>`, `--no-session-persistence`, `--tools`, `--allowedTools`, `--disallowedTools`, `--permission-mode`, `--permission-prompts host|none`, `--mcp-config`, `--strict-mcp-config`, `--settings`, `--setting-sources`, `--max-budget-usd` (API usage), `--bare` (**forces API-key auth, OAuth never read**: must NOT be used for subscription routes), `--safe-mode`, `--restricted`, `--add-dir`, `--agents`, `-w/--worktree`, `--bg`.
- Subcommands: `auth`, `mcp`, `plugin`, `doctor`, `agents`, `attach`, `logs`, `stop`, `rm`, `setup-token`, `purge`, `ultrareview`.
- Installed plugins include `codex@openai-codex` (OpenAI's Codex plugin for Claude Code), version **1.0.6**, Apache-2.0. Commands: `review`, `adversarial-review`, `rescue`, `status`, `result`, `cancel`, `transfer`, `setup`. Agent: `codex-rescue`. Hooks: session lifecycle + stop review gate. Implementation: Node `.mjs` scripts (`codex-companion.mjs`, `app-server-broker.mjs`), so it talks to `codex app-server`.

## Codex CLI
- `codex --version` → `codex-cli 0.177.3`, at `~/.local/bin/codex`.
- `codex login status` → `Logged in using ChatGPT`.
- Headless surface: `codex exec` with `--json`, `--output-schema <FILE>`, `-o/--output-last-message`, `-s/--sandbox read-only|workspace-write|danger-full-access`, `--ephemeral`, `--ignore-user-config`, `--ignore-rules`, `--skip-git-repo-check`, `-m`, `--oss --local-provider lmstudio|ollama`, `-p` profile, `exec resume <id>|--last`, `exec fork`, `exec review`, `--worktree`, `--add-dir`.
- `codex review` (non-interactive code review), `codex mcp`, `codex plugin`, `codex doctor`, `codex resume`, `codex fork`, `codex queue`, `codex features`.
- `codex app-server` is labelled **[experimental]**. Protocol schema was generated locally with `codex app-server generate-json-schema` (39 files, v1+v2).
  - 110 client request methods, including: `initialize`, `thread/start|resume|fork|read|list|compact/start|revert`, `turn/start|steer|interrupt`, `review/start`, `model/list`, `account/read`, `account/rateLimits/read`, `account/usage/read`, `config/read`, `mcpServerStatus/list`, `hooks/list`, `skills/list`, `permissionProfile/list`.
  - 88 server notifications, including: `turn/started|completed`, `item/started|completed`, `item/agentMessage/delta`, `turn/diff/updated`, `thread/tokenUsage/updated`, `account/rateLimits/updated`, `hook/started|completed`, `serverRequest/resolved`, `error`, `warning`, `model/rerouted`.
  - Server→client requests: command execution / file change / permissions approvals, `ToolRequestUserInput`, MCP elicitation, `ChatgptAuthTokensRefresh`.
- Installed Codex plugins: bundled OpenAI ones (browser, computer-use, visualize, codex-app-tools); Codex can also read the `claude-plugins-official` marketplace.

## Google Antigravity CLI
- `agy --version` → `1.4.7`. Print mode: `-p`, `--output-format text|json|stream-json`, `--input-format stream-json`, `--json-schema`, `--print-timeout`, `--mode accept-edits|auto|plan`, `--sandbox`, `--conversation <id>`, `--continue`, `mcp`, `models`, `plugin`.
- Login state and account eligibility: **not checked** (no documented non-billable status command was found in `--help`; `agy models` may contact the network). Status: unknown.

## Not verified locally
- No live inference was run during inspection.
- Rate-limit / quota values: unknown (not queried).

## Live probes (user-approved small budget; 2026-12-14)
The user approved roughly 10 short runs per CLI on synthetic input only. Probes ran in an empty scratch directory, with API-key variables unset in the child env. Identifying fields were redacted before printing.

| # | Command (abridged) | Inference? | Result |
|---|---|---|---|
| P1 | `codex app-server`: `initialize` → `account/read` → `account/rateLimits/read` → `model/list` | No | `initialize` 256 ms; total 1.9 s. `account.type=chatgpt`, **`planType=plus`** (resolves "plan unknown"). Rate limits: primary 300-min window `usedPercent=27`, secondary 10080-min `usedPercent=4`; **`credits.hasCredits=false`, balance 0**, `spendControlReached=false`, `rateLimitReachedType=null`. Models: gpt-6.3-astra, gpt-6.2-sol, gpt-6.2-astra, gpt-6.1-terra, gpt-6.1-sol, gpt-6-astra, gpt-6-sol, gpt-6-luna, gpt-5.6-luna. No stderr output. NOTE: `account/read` also returns `workspaceRouting.chatgptAccountId`, which must be redacted too. |
| P2 | `claude -p "Reply with exactly: OK" --output-format stream-json --verbose --permission-mode plan --tools "" --strict-mcp-config --mcp-config '{"mcpServers":{}}' --no-session-persistence --json-schema {...}` | Yes (tiny) | exit 0, 2.05 s. `system/init`: **`apiKeySource:"none"`** (subscription OAuth), model `claude-opus-5-5`, `tools:["StructuredOutput"]` (`--tools ""` removes all built-ins), `mcp_servers:[]`, `capabilities` includes `interrupt_receipt_v1`. **3 user/plugin `SessionStart` hooks still ran.** User plugins, skills and agents are loaded. `result.structured_output={"answer":"OK"}`. **`rate_limit_event`**: `five_hour.utilization=0.28`, `seven_day.utilization=0.12`, **`overageStatus:"rejected"`, `overageDisabledReason:"org_level_disabled"`, `isUsingOverage:false`**. `total_cost_usd` is a list-price estimate (`costBasis:"list"`), not a bill. |
| P3 | Same as P2 plus `--safe-mode` | Yes (tiny) | exit 0, 1.99 s. `apiKeySource:"none"` (OAuth still works). **No hook events.** 10 plugins / 21 skills still listed (managed/builtin), `memory_paths` null (no CLAUDE.md). Structured output OK. |
| P4 | `codex exec --json --sandbox read-only --ephemeral --ignore-user-config --skip-git-repo-check --output-schema schema.json "Reply with exactly: OK" </dev/null` | Yes (tiny) | exit 0. JSONL: `thread.started{thread_id}` → `turn.started` → `item.completed{item:{type:"agent_message",text:"{\"answer\":\"OK\"}",phase:"final_answer"}}` → `turn.completed{usage:{input_tokens:12225,cached_input_tokens,output_tokens:15,reasoning_output_tokens}}`. stderr: "Reading additional input from stdin..." plus a warning that `codex exec` immediately rejects approval requests. `--ignore-user-config` keeps ChatGPT auth. `codex exec` emits no rate-limit event, so use the P1 app-server read for quota. |

Consequences:
- Claude billing can be verified per run from `system/init.apiKeySource` plus `rate_limit_event.isUsingOverage`/`overageStatus`.
- Codex billing can be verified before the run via `account/rateLimits/read` (`credits.hasCredits=false`, `planType`).
- The isolated worker profile for Claude is `--safe-mode --tools "" --strict-mcp-config`. User hooks are suppressed and the subscription is retained.
