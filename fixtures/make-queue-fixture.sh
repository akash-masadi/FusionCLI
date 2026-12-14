#!/usr/bin/env bash
# Synthetic BullMQ-style synchronization worker with deliberate duplicate-
# execution, retry-safety and race defects (no real Redis/BullMQ dependency).
# Usage: fixtures/make-queue-fixture.sh <target-dir>
set -euo pipefail
target="${1:?usage: make-queue-fixture.sh <target-dir>}"
if [ -e "$target" ] && [ -n "$(ls -A "$target" 2>/dev/null)" ]; then echo "refusing to overwrite $target" >&2; exit 1; fi
mkdir -p "$target"/{src,test}
cd "$target"
export GIT_AUTHOR_NAME="Fusion Fixture" GIT_AUTHOR_EMAIL="fixture@example.invalid" GIT_COMMITTER_NAME="Fusion Fixture" GIT_COMMITTER_EMAIL="fixture@example.invalid"
git init -q -b main && git config commit.gpgsign false && git config core.hooksPath /dev/null
cat > package.json <<'EOF'
{ "name": "sync-worker", "private": true, "type": "module", "scripts": { "test": "node --test" } }
EOF
cat > src/queue.js <<'EOF'
// Minimal in-memory stand-in for a BullMQ queue: at-least-once delivery.
// A job whose handler throws, or whose worker dies before ack(), is redelivered.
export class Queue {
  constructor() { this.jobs = []; this.inflight = new Map(); }
  add(name, data, opts = {}) { const job = { id: opts.jobId ?? String(this.jobs.length + this.inflight.size + 1), name, data, attemptsMade: 0, maxAttempts: opts.attempts ?? 3 }; this.jobs.push(job); return job; }
  take() { const job = this.jobs.shift(); if (job) this.inflight.set(job.id, job); return job; }
  ack(job) { this.inflight.delete(job.id); }
  fail(job) { this.inflight.delete(job.id); job.attemptsMade += 1; if (job.attemptsMade < job.maxAttempts) this.jobs.push(job); }
}
EOF
cat > src/syncWorker.js <<'EOF'
// Syncs a project's pins from the field app into the CRM.
// Each job: { projectId, pins: [{id, lat, lng}] }
export function makeSyncWorker({ crm, store }) {
  return async function process(job) {
    const { projectId, pins } = job.data;
    // 1. push every pin to the CRM (remote side effect, not idempotent)
    for (const pin of pins) {
      await crm.createPin(projectId, pin);
    }
    // 2. bump the local sync counter
    const current = (await store.get(`synced:${projectId}`)) ?? 0;
    await store.set(`synced:${projectId}`, current + pins.length);
    // 3. remember the last job we finished
    await store.set(`lastJob:${projectId}`, job.id);
  };
}

export async function runWorker(queue, process) {
  for (let job = queue.take(); job; job = queue.take()) {
    try {
      await process(job);
      queue.ack(job);
    } catch (err) {
      queue.fail(job);
    }
  }
}
EOF
cat > test/syncWorker.test.js <<'EOF'
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { Queue } from '../src/queue.js';
import { makeSyncWorker, runWorker } from '../src/syncWorker.js';

test('syncs pins once on the happy path', async () => {
  const created = [];
  const kv = new Map();
  const crm = { createPin: async (p, pin) => { created.push(pin.id); } };
  const store = { get: async (k) => kv.get(k), set: async (k, v) => { kv.set(k, v); } };
  const q = new Queue();
  q.add('sync', { projectId: 'p1', pins: [{ id: 'a' }, { id: 'b' }] });
  await runWorker(q, makeSyncWorker({ crm, store }));
  assert.deepEqual(created, ['a', 'b']);
  assert.equal(kv.get('synced:p1'), 2);
});
EOF
git add -A && git commit -q -m "Initial sync worker"
echo "queue fixture ready: $(pwd)"
