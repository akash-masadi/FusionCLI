# Fusion

Fusion lets the official **Claude Code** and **Codex** CLIs ask each other for bounded work using your existing subscriptions. Either agent can lead. It can:
- get a structured second opinion from the other agent;
- hand off interrupted work without repeating completed edits;
- run a blind debate between the two;
- split a change across Fusion-owned git worktrees, then check that the pieces fit together.

Fusion is local orchestration, not offline inference. Requests still go to Anthropic and OpenAI through their official CLIs. Fusion never handles credentials and adds no paid inference by default.

Status: all six milestones are implemented and verified (see [docs/PROGRESS.md](docs/PROGRESS.md)). It is verified live on macOS arm64 with a claude.ai Team seat and ChatGPT Plus. Linux builds are produced but have not been run.

## Install

```
brew install go                       # Go 1.27+
git clone <this repo> && cd FusionCLI
make build                            # → bin/fusion
cp bin/fusion ~/.local/bin/           # or anywhere on PATH
fusion doctor
```

Release binaries: `make release` produces `dist/fusion-<version>-{darwin-arm64,linux-arm64,linux-amd64}` and `SHA256SUMS`. They are unsigned; a public macOS distribution would need an Apple Developer ID and notarisation.

## Quick start

```
cd your-repo
fusion doctor                                   # clients, logins, Codex plan/limits, overrides (no inference)

# a second opinion from the shell
fusion delegate --to codex --read-only --preview --file src/paginate.js --file test/paginate.test.js "Find the failing boundary"
fusion delegate --to codex --read-only --file src/paginate.js --file test/paginate.test.js "Find the failing boundary"

# in-session delegation (either CLI can lead)
fusion setup --write                            # project-local .mcp.json and .codex/config.toml entries
fusion trust --allow claude,codex               # a human allows MCP-initiated delegation here
claude                                          # "ask codex via fusion_delegate to review src/paginate.js"
codex                                           # "ask claude via fusion_delegate …" (Codex asks before each delegation)
```

The `--preview` output shows:
- the destination and its billing route;
- every file that would be sent, with its hash;
- every withheld file, and why: `.env`, keys, secrets, symlinks, git-ignored files, traversal, size.

## Commands

| Command | What it does |
|---|---|
| `fusion doctor [--offline]` | Installed clients, login state, Codex plan and limits, billing overrides (names only), trust, storage. Never runs inference. |
| `fusion providers --capabilities` | Evidence-graded capability matrix; routes that aren't implemented or are disabled are listed with the reason. |
| `fusion plan --dry-run …` | The route Fusion would choose and why, plus exactly what would be sent. |
| `fusion delegate --to X --read-only --file F… "objective"` | A bounded review on your subscription. Streams progress and returns findings, each with severity, file, symbol, evidence, fix, confidence and test, and with references verified. |
| `fusion review --agent X --base main` | Review of your branch's changes against a base. |
| `fusion debate "question" --file F [--settle CMD]` | Same frozen input, blind answers, one critique round. Disagreements are preserved and no winner is picked. |
| `fusion checkpoint --owns F --next "…"` | Records working-tree state as content hashes (not a backup). |
| `fusion handoff --to X [--exec\|--print]` | Rebuilds a verified handoff from the real working tree: applied edits (do not repeat), your unrelated changes (do not modify), test state, next action. No transcript. |
| `fusion resume <task-id>` / `--agent X <session>` | Re-runs an interrupted read-only task, or prints the native same-provider resume command. |
| `fusion worktree add\|list\|diff\|export\|remove` | Fusion-owned worktrees for writers. Removal refuses to lose unexported work. |
| `fusion delegate --write --worktree W --to X "…"` | A worker edits inside a Fusion worktree only. The real git diff is checked against the declared file ownership. |
| `fusion conflicts A B` / `fusion integrate --check A B…` | Overlapping-edit detection; patches applied in throwaway trees with repo and contract tests. Never merges. |
| `fusion tasks [--watch] [show <id>]`, `fusion cancel <id>` | Durable task history with execution receipts; cancel from any terminal. |
| `fusion usage` | Provider-reported tokens and quota windows. Metered costs are estimates; unknowns are shown as unknown. |
| `fusion data export\|delete` | Local export, and deletion with database compaction. |
| `fusion setup [--write\|--remove]`, `fusion trust [--allow …\|--remove\|--list]` | Project-local registration and human-only trust. |

Every command accepts `--json` and honours `NO_COLOR`. Exit codes: 0 ok, 1 failure, 2 usage, 3 blocked by policy, 4 provider error, 5 cancelled.

## Safety model

- **Subscription-only by default.** Fusion runs the unmodified official CLIs, never `--bare`, and never reads tokens.
  - If `ANTHROPIC_API_KEY`, `CODEX_API_KEY` or a similar variable is set, the run is **blocked** rather than silently billed. Child processes only ever get an allowlisted environment.
  - Every Claude run must report `apiKeySource=none` and no overage in use, or it is killed.
  - Codex runs require a ChatGPT plan and no purchased credits, both checked through the official app-server before launch.
- **Workers see only what you preview.**
  - The Claude worker runs with `--safe-mode` and no tools.
  - The Codex worker runs read-only in a snapshot holding only the packet files. Codex's sandbox does not block reads elsewhere; this is disclosed in every preview.
- **Findings are untrusted.** They are parsed strictly, terminal control sequences are stripped, and references are checked against what was sent. Your lead verifies each finding and makes the edits itself.
- **Two gates for in-session delegation:** your out-of-band `fusion trust`, and the host's own MCP approval.
- **Fusion controls only what it launches.** Your interactive session still follows its own permissions.
- **Writes happen only in Fusion worktrees.** Nothing is merged or pushed. Checkpoints detect drift but are not backups.
- **Optional routes are off by default:** Antigravity CLI (requires your attestation that AI-credit overage is "Never") and a metered DeepSeek review endpoint (requires the metered profile, caps, dated prices and a key env var). See [docs/HANDOFF.md](docs/HANDOFF.md#optional-providers-m5-disabled-by-default).

## Troubleshooting

| Message | Fix |
|---|---|
| `blocked: billing override variables are set: …` | Unset the listed variables in the shell that runs Fusion (Fusion never shows their values). |
| `Claude Code is not logged in` / `Codex is not logged in with ChatGPT` | Run `claude` and `/login`, or run `codex login`. |
| `project … is not trusted for delegation` (from MCP) | Run `fusion trust --allow claude,codex` in that repo yourself. |
| Codex: `MCP tool call requires approval` | Approve the `fusion_delegate` prompt. For headless `codex exec`, pass `-c 'mcp_servers.fusion.tools.fusion_delegate.approval_mode="approve"'`. |
| `your Codex account has purchased credits …` | Fusion can't cap credit use. Use the metered profile with `allow_codex_credits = true` if you accept that. |
| `confirmation required` | Add `--yes` after reviewing the preview (stdin isn't a terminal). |
| exit 4 with `rate_limited` / `quota_exhausted` | The provider refused. Fusion never falls back to another provider; `fusion resume <task>` once the window resets. |
| `worktree has changes that were not exported` | `fusion worktree export <name>` first, or use `--force` to discard. |

## Uninstall

```
fusion setup --remove                              # in each project you set up
rm -rf ~/.config/fusion ~/.local/state/fusion      # trust config, task history, worktrees
rm "$(command -v fusion)"
```

Fusion never edits the global configuration of Claude Code or Codex.

## Development

`make gate` runs lint, vet, staticcheck, tests and race tests. `make fuzz`, `make bench` and `make install-test` run the clean-environment smoke test. Contributor and agent guidance is in [AGENTS.md](AGENTS.md). Design docs: [architecture](docs/ARCHITECTURE.md), [decisions](docs/DECISIONS.md), [plan](docs/PLAN.md), [feasibility](docs/research/feasibility.md), [benchmarks](docs/BENCHMARKS.md), [adding a provider](docs/ADDING_A_PROVIDER.md).
