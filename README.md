# Fusion

Fusion lets the official **Claude Code** and **Codex** CLIs ask each other for bounded, read-only work using your existing subscriptions. A worker returns structured findings with severity, file, symbol, evidence and fix, and Fusion checks every reference against exactly what was sent before handing the findings back.

Fusion is local orchestration, not offline inference. Requests still go to Anthropic and OpenAI through their official CLIs.

## Status

Early development (see [docs/PROGRESS.md](docs/PROGRESS.md)). Working and verified live in both directions:

| Command | What it does |
|---|---|
| `fusion doctor [--offline]` | Installed clients, login state, Codex plan and limits, billing overrides (names only), trust. Never runs inference. |
| `fusion delegate --to claude\|codex --read-only --file F… "objective"` | Runs one bounded review on your subscription, streams progress and returns verified findings. |
| `fusion setup [--write\|--remove]` | Registers `fusion mcp` in this project's `.mcp.json` and `.codex/config.toml` (never global config). |
| `fusion trust --allow claude,codex` | Lets agents in this project delegate through MCP. Only a human can run this. |
| `fusion plan --dry-run …` | Shows the route Fusion would choose, why, and exactly what would be sent. |
| `fusion tasks [show <id>]`, `fusion cancel <id>` | Durable task history with execution receipts; cancel from any terminal. |
| `fusion checkpoint --owns F --next "…"` | Records the working-tree state as content hashes (not a backup) and the task's next step. |
| `fusion handoff --to claude\|codex [--exec\|--print]` | Rebuilds a verified handoff from the actual working tree: edits already applied (do not repeat), your unrelated changes (do not modify), test state, next action. No transcript. |
| `fusion resume <task-id>` | Re-runs an interrupted or rate-limited read-only task from its frozen packet. |
| `fusion review --agent codex --base main` | Read-only review of your branch's changes. |
| `fusion debate "question" --file F [--settle CMD]` | Both agents answer the same frozen input blind, then critique each other once. No winner is picked; `--settle` runs your test or benchmark as evidence. |
| `fusion worktree add\|list\|diff\|export\|remove` | Fusion-owned git worktrees for writers (outside your repo). Removal refuses to lose unexported work. |
| `fusion delegate --write --worktree W --to X "…"` | Lets a worker edit inside a Fusion worktree only. Fusion checks the real git diff against the declared file ownership. |
| `fusion conflicts A B`, `fusion integrate --check A B…` | Detects overlapping edits; applies patches in throwaway trees and runs repo and contract tests. Never merges. |
| `fusion usage` | Provider-reported tokens and quota windows; metered estimates against your caps. Unknowns are shown as unknown. |
| `fusion providers --capabilities` | Evidence-graded capability matrix; lists routes that aren't implemented, with the reason. |

Inside Claude Code or Codex, the lead calls the `fusion_delegate` tool, gets findings back, verifies them and makes the edit itself.

Optional, **disabled-by-default** routes are also included: Antigravity CLI (`agy`) and a metered DeepSeek review endpoint. Both are contract-tested only; see [docs/HANDOFF.md](docs/HANDOFF.md#optional-providers-m5-disabled-by-default) for how to enable them deliberately. Packaging and benchmarks are next.

## Install (from source)

```
brew install go          # Go 1.27+
git clone <this repo> && cd FusionCLI
go build -o ~/.local/bin/fusion ./cmd/fusion
fusion doctor --offline
```

## Quick start

From the shell:

```
cd your-repo
fusion delegate --to codex --read-only --preview \
  --file src/paginate.js --file test/paginate.test.js "Find the failing boundary"
```

The preview shows:
- the destination and its billing route;
- every file that would be sent, with its hash;
- every file that was withheld, and why (secrets, `.env`, keys, symlinks, ignored files, traversal).

Drop `--preview` to send the packet. You'll be asked to confirm, or you can pass `--yes`.

From inside your agent session:

```
fusion setup --write                 # project-local MCP registration for both CLIs
fusion trust --allow claude,codex    # allow MCP-initiated delegation in this project
claude                               # then: "ask codex via fusion_delegate to review src/paginate.js"
```

Claude Code asks you to approve the project MCP server once. Codex asks before each `fusion_delegate` call, because that call sends code to another provider. Status, task and cancel calls are pre-approved.

## Safety model (short)

- **Subscription only by default.** Fusion runs the unmodified official CLIs and never handles credentials.
  - If `ANTHROPIC_API_KEY`, `CODEX_API_KEY` or a similar variable is set, the run is blocked rather than silently billed.
  - Each run must report a subscription route. Claude must report `apiKeySource=none` and no overage, or the run is killed.
- **Workers are isolated.** By default, the Claude worker runs with `--safe-mode` and no tools, so it sees only the previewed bytes.
- **Fusion owns only what it launches.** Your interactive Claude or Codex session still follows its own permission settings.
- **Not a backup.** Checkpoints detect drift; they don't store file contents.

## Troubleshooting

| Message | Fix |
|---|---|
| `blocked: billing override variables are set: …` | Unset the listed variables in the shell that runs Fusion. |
| `Claude Code is not logged in` | Run `claude`, then `/login` with your subscription. |
| `confirmation required` | Add `--yes` after reviewing the preview (stdin isn't a terminal). |
| exit 4 (`quota_exhausted`, `rate_limited` …) | The provider refused. Fusion never falls back to another provider automatically. |

Exit codes: 0 ok, 1 failure, 2 usage, 3 blocked by policy, 4 provider error, 5 cancelled.

## Uninstall

```
rm ~/.local/bin/fusion
fusion setup --remove                            # in each project you set up
rm -rf ~/.config/fusion ~/.local/state/fusion    # trust config and task history
```

Fusion never edits the global configuration of Claude Code or Codex.
