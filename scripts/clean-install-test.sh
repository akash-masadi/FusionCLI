#!/usr/bin/env bash
# Reproducible clean-environment install + smoke test. Uses a throwaway GOBIN,
# HOME, state and config, and deterministic fake agents (no accounts, no
# network inference). Exits non-zero on any failure.
set -euo pipefail
REPO="$(cd "$(dirname "$0")/.." && pwd)"
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT
step() { printf '\n== %s\n' "$*"; }

step "install into a clean GOBIN"
GOBIN="$WORK/bin" CGO_ENABLED=0 go -C "$REPO" install -trimpath ./cmd/fusion
FUSION="$WORK/bin/fusion"
"$FUSION" version

step "fake agents (test doubles for claude/codex; production code is unchanged)"
go -C "$REPO" build -o "$WORK/fakeagent" ./testdata/fakeagent
for p in claude codex; do
  printf '#!/bin/sh\nexport FAKE_AGENT=%s\nexec %s "$@"\n' "$p" "$WORK/fakeagent" > "$WORK/fake-$p"
  chmod +x "$WORK/fake-$p"
done

# Clean environment: empty HOME, Fusion state/config in the sandbox, no API keys.
export HOME="$WORK/home" FUSION_STATE_DIR="$WORK/state" FUSION_CONFIG_DIR="$WORK/config"
export FUSION_CLAUDE_BIN="$WORK/fake-claude" FUSION_CODEX_BIN="$WORK/fake-codex"
unset ANTHROPIC_API_KEY OPENAI_API_KEY CODEX_API_KEY XDG_CONFIG_HOME XDG_STATE_HOME || true
mkdir -p "$HOME"

step "fixture"
"$REPO/fixtures/make-pagination-fixture.sh" "$WORK/fx" >/dev/null
cd "$WORK/fx"

step "doctor --offline"
"$FUSION" doctor --offline | head -6

step "plan --dry-run (no inference)"
"$FUSION" plan --dry-run --from claude --file src/paginate.js "Review the pagination bug" | grep -q "claude → codex"

step "delegate (fake codex worker) + canary withheld"
"$FUSION" delegate --from claude --to codex --read-only --yes --file src/paginate.js --file .env "Find the failing boundary" 2>"$WORK/err" | grep -q "reference verified"
grep -q "withheld: environment files" "$WORK/err"

step "trust + setup + MCP server handshake"
"$FUSION" trust --allow claude,codex >/dev/null
"$FUSION" setup --write >/dev/null
# MCP hosts keep stdin open; closing it immediately would cancel in-flight requests.
( printf '%s\n%s\n' '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}' \
  '{"jsonrpc":"2.0","method":"notifications/initialized"}'; sleep 1 ) | "$FUSION" mcp --lead claude 2>/dev/null > "$WORK/mcp.out"
grep -q '"serverInfo"' "$WORK/mcp.out"

step "checkpoint + handoff"
sed -i.bak 's/const start = page \* pageSize;/const start = (page - 1) * pageSize;/' src/paginate.js && rm -f src/paginate.js.bak
"$FUSION" checkpoint --owns src/paginate.js --next "run node --test once" >/dev/null
"$FUSION" handoff --to codex --print | grep -q "do NOT re-apply"
node --test >/dev/null

step "tasks / usage / export / delete"
"$FUSION" tasks | grep -q completed
"$FUSION" usage --offline | grep -q "codex/chatgpt-subscription"
"$FUSION" data export --out "$WORK/export.json" 2>/dev/null
"$FUSION" data delete --all --yes | grep -q "deleted"

step "uninstall"
"$FUSION" setup --remove >/dev/null
"$FUSION" trust --remove >/dev/null
rm -rf "$FUSION_STATE_DIR" "$FUSION_CONFIG_DIR" "$WORK/bin/fusion"
test ! -e .mcp.json && test ! -e .codex/config.toml
git status --porcelain | grep -v -E 'docs/notes.md|scratch.txt|src/env-link|src/paginate.js' && { echo "unexpected leftovers"; exit 1; } || true

printf '\nclean install test: PASS\n'
