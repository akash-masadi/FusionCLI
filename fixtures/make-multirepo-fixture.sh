#!/usr/bin/env bash
# Build the synthetic multi-repository workspace used for parallel-work tests.
# Usage: fixtures/make-multirepo-fixture.sh <target-dir>
#
#   <dir>/fusion.workspace.toml   manifest (legacy-api read-only; api and web writable)
#   <dir>/legacy-api/             read-only legacy reference (must never change)
#   <dir>/api/                    "NestJS-like" backend: PinPage response + test
#   <dir>/web/                    "Angular-like" consumer of PinPage + test
#   <dir>/contract-test.mjs       checks web consumes exactly what api produces
#
# Shared contract: api exports PIN_PAGE_FIELDS; web exports FIELDS_READ; the
# contract test fails if web reads a field api does not produce.
set -euo pipefail
target="${1:?usage: make-multirepo-fixture.sh <target-dir>}"
if [ -e "$target" ] && [ -n "$(ls -A "$target" 2>/dev/null)" ]; then
  echo "refusing to overwrite non-empty $target" >&2
  exit 1
fi
mkdir -p "$target"
cd "$target"
export GIT_AUTHOR_NAME="Fusion Fixture" GIT_AUTHOR_EMAIL="fixture@example.invalid"
export GIT_COMMITTER_NAME="Fusion Fixture" GIT_COMMITTER_EMAIL="fixture@example.invalid"
export GIT_AUTHOR_DATE="2026-01-01T00:00:00Z" GIT_COMMITTER_DATE="2026-01-01T00:00:00Z"

init_repo() {
  git -C "$1" init -q -b main
  git -C "$1" config commit.gpgsign false
  git -C "$1" config core.hooksPath /dev/null
  git -C "$1" add -A
  git -C "$1" commit -q -m "Initial $1"
}

# --- legacy-api (read-only reference) ---
mkdir -p legacy-api
cat > legacy-api/legacy.js <<'EOF'
// Legacy PinPage shape (reference only; never edit).
export function legacyPinPage(items, page) {
  return { items, page };
}
EOF
init_repo legacy-api

# --- api (writable backend) ---
mkdir -p api/src api/test
cat > api/package.json <<'EOF'
{ "name": "api", "private": true, "type": "module", "scripts": { "test": "node --test" } }
EOF
cat > api/src/contract.js <<'EOF'
/** Fields of the PinPage response, the contract shared with web. */
export const PIN_PAGE_FIELDS = ['items', 'page', 'totalPages'];
EOF
cat > api/src/handler.js <<'EOF'
export { PIN_PAGE_FIELDS } from './contract.js';

/** GET /pins handler: returns a PinPage. `page` is 1-based. */
export function pinPage(all, page, pageSize) {
  const start = (page - 1) * pageSize;
  const totalPages = Math.ceil(all.length / pageSize);
  return { items: all.slice(start, start + pageSize), page, totalPages };
}
EOF
cat > api/test/handler.test.js <<'EOF'
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { pinPage, PIN_PAGE_FIELDS } from '../src/handler.js';

test('response has exactly the contract fields', () => {
  const r = pinPage([1, 2, 3], 1, 2);
  assert.deepEqual(Object.keys(r).sort(), [...PIN_PAGE_FIELDS].sort());
});
EOF
init_repo api

# --- web (writable consumer) ---
mkdir -p web/src web/test
cat > web/package.json <<'EOF'
{ "name": "web", "private": true, "type": "module", "scripts": { "test": "node --test" } }
EOF
cat > web/src/client.js <<'EOF'
/** Fields of PinPage this client reads (checked by the contract test). */
export const FIELDS_READ = ['items', 'page', 'totalPages'];

/** Whether the map view should offer a "load more" control. */
export function hasMore(resp) {
  return resp.page < resp.totalPages;
}
EOF
cat > web/test/client.test.js <<'EOF'
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { hasMore } from '../src/client.js';

test('hasMore on a middle page', () => {
  assert.equal(hasMore({ items: [], page: 1, totalPages: 2, hasNext: true }), true);
});
EOF
init_repo web

cat > contract-test.mjs <<'EOF'
// Contract test: web must only read fields that api actually produces, and
// hasMore must agree with the api response. Repo paths come from Fusion
// (FUSION_REPO_<NAME>) so integrated throwaway trees can be checked.
import assert from 'node:assert/strict';
import path from 'node:path';
const apiDir = process.env.FUSION_REPO_API ?? path.resolve('api');
const webDir = process.env.FUSION_REPO_WEB ?? path.resolve('web');
const api = await import(path.join(apiDir, 'src/handler.js'));
const web = await import(path.join(webDir, 'src/client.js'));
const resp = api.pinPage(Array.from({ length: 5 }, (_, i) => i), 2, 2);
for (const f of web.FIELDS_READ) {
  assert.ok(api.PIN_PAGE_FIELDS.includes(f), `web reads "${f}" but api does not produce it`);
  assert.ok(f in resp, `api response lacks "${f}"`);
}
assert.equal(web.hasMore(resp), true, 'hasMore must be true on page 2 of 3');
console.log('contract ok');
EOF

cat > fusion.workspace.toml <<'EOF'
[[repos]]
name = "legacy-api"
path = "legacy-api"
policy = "read"

[[repos]]
name = "api"
path = "api"
policy = "write"
test = "node --test"
providers = ["claude", "codex"]

[[repos]]
name = "web"
path = "web"
policy = "write"
test = "node --test"
providers = ["claude", "codex"]
depends_on = ["api"]

[contract]
test = "node contract-test.mjs"
EOF
echo "workspace ready: $(pwd)"
