# Benchmarks

Reproduce with `make bench`, which runs `scripts/bench.sh`. No provider inference or network is involved; worker timings use the deterministic fake agent, so these numbers measure **Fusion's own overhead**, not provider latency.

**Machine:** Apple M4 MacBook Air, 16 GiB, macOS 27.2.1, go1.27.5, binary 13 MB (`-trimpath -s -w`). **Date:** 2026-12-14. A single run of the script; the sample counts below are per metric.

| Metric | Result | Spec target (§11, hypothesis) |
|---|---|---|
| Warm startup `fusion --version` | p50 **4.3 ms**, p90 5.5 ms (n=30) | < 150 ms ✅ |
| `fusion mcp` MCP `initialize` | **9.7 ms** | — |
| `fusion mcp` idle RSS (20 s) | **18.4 MB** (p50 = max) | < 50 MB ✅ |
| `fusion mcp` idle CPU (20 s) | **0.0 %** | < 1 % of a core ✅ |
| Cancellation, SIGINT until the process group is gone (hanging worker plus grandchild) | p50 **27 ms**, p90 27 ms, max 3.05 s (n=50). The single 3 s outlier is the documented SIGINT grace escalating to SIGTERM | responsive ✅ |
| Orphan processes after 50 cancellations | **0** | 0 ✅ |
| Controller overhead per delegation (packet build, `auth status` preflight, spawn, parse, verify) vs spawning the same fake directly | p50 **23.1 ms** vs 4.8 ms, i.e. **≈ 18 ms of Fusion overhead** (n=30) | — |
| Store: 10,000 `AppendEvent` calls (WAL, 500/task cap) | 480 ms, **≈ 20.8k events/s** | — |
| `BenchmarkPacketBuild` (3 files, includes `git check-ignore` execs) | 16.2 ms/op | — |
| `BenchmarkSecretScan5MB` | 568 ms per 5 MB (9.5 MB/s) | — |
| `BenchmarkFindingsParseVerify` | 1.4 µs/op | — |

## Observations and actions

- Secret scanning is the slowest step, at about 9.5 MB/s with regexes. Packets are capped at 256 KiB, so a normal scan costs under 30 ms. Fixed after measuring: oversized diffs are now rejected by size *before* scanning, where previously a 5 MB diff cost 0.57 s just to be dropped.
- Packet build time is dominated by `git` subprocesses (`rev-parse`, `check-ignore`). Batching them into a single `git check-ignore --stdin` call is a known optimisation, deferred because 16 ms is well within budget.

## Not measured

- Linux hosts (binaries are cross-built only).
- RSS under real provider workloads. Provider CLIs dominate memory; Fusion adds one 18 MB MCP server per lead session.
- Network or rendering latency of the pagination scenario. The debate's `--settle` command measured only in-memory offset slicing (0.118 ms for 50 pages) and makes no network claim.
