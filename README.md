# Fusion

Fusion lets the official **Claude Code** and **Codex** CLIs ask each other for bounded, read-only work using your existing subscriptions. A worker returns structured findings with severity, file, symbol, evidence and fix, and Fusion checks every reference against exactly what was sent before handing the findings back.

Fusion is local orchestration, not offline inference. Requests still go to Anthropic and OpenAI through their official CLIs.

## Status

Early development (see [docs/PROGRESS.md](docs/PROGRESS.md)). Working now:

- `fusion doctor [--offline]`: shows installed clients, login state and billing overrides (names only). It never runs inference.
- `fusion delegate --to claude --read-only …`: runs a Claude review on your subscription, streams progress, and returns verified findings.

Codex as a worker, the MCP bridge for in-session delegation, durable tasks and handoff are next.

## Install (from source)

```
brew install go          # Go 1.27+
git clone <this repo> && cd FusionCLI
go build -o ~/.local/bin/fusion ./cmd/fusion
fusion doctor --offline
```

## Quick start

```
cd your-repo
fusion delegate --to claude --read-only --preview \
  --file src/paginate.js --file test/paginate.test.js "Find the failing boundary"
```

The preview shows:
- the destination and its billing route;
- every file that would be sent, with its hash;
- every file that was withheld, and why (secrets, `.env`, keys, symlinks, ignored files, traversal).

Drop `--preview` to send the packet. You'll be asked to confirm, or you can pass `--yes`.

## Safety model (short)

- **Subscription only by default.** Fusion runs the unmodified official CLIs and never handles credentials.
  - If `ANTHROPIC_API_KEY`, `CODEX_API_KEY` or a similar variable is set, the run is blocked rather than silently billed.
  - Each run must report a subscription route. Claude must report `apiKeySource=none` and no overage, or the run is killed.
- **Workers are isolated.** By default, the Claude worker runs with `--safe-mode` and no tools, so it sees only the previewed bytes.
- **Fusion owns only what it launches.** Your interactive Claude or Codex session still follows its own permission settings.
- **Not a backup.** Checkpoints (coming) detect drift; they don't store file contents.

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
rm -rf ~/.config/fusion ~/.local/state/fusion   # once later milestones create them
```

Fusion never edits the global configuration of Claude Code or Codex.
