# Adding a provider

Fusion separates three concepts (ARCHITECTURE §2). Decide first which one you are adding:

| You are adding… | Implement | Examples |
|---|---|---|
| A native coding agent CLI (it owns tools, sessions and edits) | `provider.Agent`, profiles `isolated`, `native-readonly` and optionally `write` | `claude`, `codex`, `agy` |
| A model endpoint (inference only) | `provider.Agent` that refuses every profile except `isolated` and gets no tools or file access, plus `provider.Estimator` if it is metered | `deepseek` |

## 1. Feasibility first

Add a row to `docs/research/feasibility.md` that records:
- the official source (URL and access date) and the version;
- account eligibility and region;
- the auth owner, billing unit, allowance, overage, and whether cost can be capped;
- streaming, structured output, cancellation and resume;
- error classes;
- the data path;
- a status per capability: verified, documented, unsupported, blocked or unknown.

**Unknown billing blocks automated use**, so decide now how Preflight will prove the billing route without inference:
- Claude: `auth status` plus the in-run `apiKeySource` and `isUsingOverage` fields.
- Codex: app-server `account/read` and `rateLimits`.
- agy: explicit user attestation.
- DeepSeek: metered profile plus caps plus prices.

## 2. Implement the adapter (`internal/provider/<id>/`)

- `ID()` and `Route()`. The route ID is `provider/runtime/account-type`.
- `Discover(ctx)`: version and login state using **non-billable** commands only. Never print emails, org IDs or tokens.
- `Preflight(ctx, PreflightRequest)`:
  - check the profile with `policy.ProfileAllows`;
  - check `policy.OverridesFor(policy.DetectOverrides(env), id)` and block if any are set (add your provider's variables to `overrideVars` in `internal/policy`);
  - verify login and plan;
  - honour `ExpectPlan`.
- `Run(ctx, RunRequest, sink)`:
  - spawn with `proc.Start` using an absolute binary path from `proc.Resolve(name, os.Getenv("FUSION_<ID>_BIN"))`, child env `proc.ChildEnv(req.Env, "FUSION_DEPTH=1")`, and the **prompt on stdin**, never in argv;
  - read stdout with `p.Lines(maxLine, maxTotal, linger)`;
  - on `ctx.Done()`, call `p.Stop(3s, 2s)` and return `Cancelled` or `Timeout`;
  - always `defer p.Cleanup()` and drain the line channel;
  - succeed **only** on a terminal success event with valid structured output **and** exit 0. Partial output, plausible text or exit 0 on its own is a `Protocol` error;
  - classify failures into `provider.Class`: quota vs throttle vs auth vs context vs billing mismatch vs protocol vs network. Set `RetryAfter` when the provider says when to retry;
  - stop the run immediately (and kill it) if the provider reports a non-subscription billing source.
- `Capabilities()`: report each capability with its evidence status. Never claim "verified" without a live or local check.

## 3. Contract tests (mandatory, offline)

Add a persona to `testdata/fakeagent/main.go` (or use an `httptest` server for HTTP endpoints) with these scenarios:

`ok`, `malformed`, `partial`, out-of-order (if the protocol allows it), `quota`, `auth`, billing mismatch, `hang` (which must spawn a grandchild, to test group cleanup), `oversize` (if it is a line protocol), and a missing structured output.

Tests must assert:
- the prompt is not in argv;
- API-key variables never reach the child env;
- cancellation finishes within a few seconds and leaves no process group behind;
- preflight blocks every unknown-billing case;
- keys and identities never appear in errors, results or Discover output.

## 4. Register it, disabled by default

Add a config section in `internal/config` with `enabled = false` by default, and register the adapter in `cli.(*App).defaultAgents` only when it is enabled. Then update:
- `plannedRoutes` in `internal/cli/providers.go`;
- `docs/research/feasibility.md`;
- `docs/DECISIONS.md` (an ADR for the billing-bound rule);
- `README.md`.

## 5. Live verification (with the user's approval only)

Run one tiny synthetic-fixture run. Record the command, the observed billing fields and the result in `docs/PROGRESS.md`. Only then change the capability status to "verified".
