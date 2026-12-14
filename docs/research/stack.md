# Implementation stack decision: Go vs TypeScript (Node / Bun) vs Rust

Date: 2026-12-14. Machine: Apple M4 (macOS 27.2.1, Darwin 27.2.0, arm64), 16 GiB.
Scope: Fusion CLI as (a) a stdio MCP server spawned by Claude Code and Codex, (b) a standalone CLI, and (c) a supervisor of `claude -p` / `codex exec` / `codex app-server` child processes, with SQLite state and git.
Spec context: §5 prefers Go (single executable, os/exec, pure-Go SQLite, Cobra/Bubble Tea). §11 sets these hypothesis targets: warm startup <150 ms, idle CPU <1 %, idle RSS <50 MB, active RSS <100 MB.

Tags: **[measured]** means it ran on this machine. **[cited]** means it comes from a source listed in "Sources". **[unverified]** means it is a claim or inference I did not check.

## 1. Recommendation

**Use Go** (1.27.x), with the official MCP Go SDK `github.com/modelcontextprotocol/go-sdk` v1.9.1, `modernc.org/sqlite` (pure Go, CGO off), Cobra v1.10.2 and, later, Bubble Tea v2 for the TUI. Ship one static binary per OS/arch.

Evidence, using medians from the quiet-machine runs:
- **Idle footprint matters here.** Each Claude Code or Codex session spawns its own stdio MCP server, so the per-process cost multiplies with every open session. In the Go server, idle RSS was 16.2 MB and idle CPU was 0.0 % [measured]. Every TypeScript MCP-SDK variant missed the 50 MB idle target: Node with node:sqlite used 70.3 MB, Node with better-sqlite3 74.1 MB, the Bun-compiled binary 52.0 MB and the Bun runtime 75.6 MB. Each also used 0.5–0.7 % idle CPU [measured].
- **Startup.** `--version` took 4.1 ms in Go. Node took 70.6 ms with the SDK and SQLite eagerly imported, or 22.4 ms with lazy imports. The Bun-compiled binary took 29.9 ms [measured]. All of these pass the 150 ms target, but the spawn-to-`initialize`-response time also differs: Go 6.3 ms, Node+SDK 97.6 ms [measured].
- **Distribution.** Go cross-compiled to linux/arm64 and linux/amd64 from the Mac with `CGO_ENABLED=0` and no extra tooling. The binaries were about 12 MB each [measured]. The end user needs no extra runtime. Both `claude` and `codex` are installed here as native binaries in `~/.local/bin`, so Node is **not** guaranteed on a user's machine (local-observations.md).
- **Process control.** Go's `SysProcAttr{Setpgid:true}` plus `syscall.Kill(-pgid)` cleaned up a 3-process group to 0 survivors. `Wait` returned in 0.8 ms [measured]. Node and Bun achieve the same result with `detached:true` plus `process.kill(-pid)` [measured], so this criterion does not decide between them.
- **The spec's own preference** (§5) and its "Avoid a second runtime without a concrete benefit" clause both point to Go. Fusion is a standalone controller, not an extension of an existing app. A Node-based Fusion would make Node a second runtime that users must install, beside native `claude` and `codex`.

**Cost of this choice:** the user's primary stack is TypeScript, not Go. Mitigations: keep the Go code plain (std lib, `database/sql`, no generics-heavy frameworks). Keep provider protocol fixtures as language-neutral NDJSON/JSON files. Add `go vet`, `go test -race` and `golangci-lint` in CI so a TypeScript developer gets fast feedback. The toolchain is a self-contained 272 MB directory, so it can live per-project and needs no global install [measured].

### What would change the recommendation
1. **Fusion becomes an extension rather than a standalone tool**, for example a Claude Code plugin like OpenAI's `codex` plugin, which is Node `.mjs` (local-observations.md), or an OpenCode plugin. Then use the host's plugin language (TS/Node), per spec §5. Prefer Node built-ins plus a hand-rolled JSON-RPC loop. The raw Node server measured 42.0 MB idle, 0.0 % CPU and 25 ms to `initialize` [measured], compared with 70 MB for the SDK version.
2. **Only one long-lived MCP process per user** (a daemon shared by all sessions) instead of per-session spawning. The roughly 54 MB RSS gap between Node and Go would then be paid once. TypeScript's maintainability advantage for this user could then win. The spec discourages a mandatory daemon, however.
3. **The user will not maintain Go.** Then choose TypeScript on Node 22/24 LTS with `node:sqlite`, lazy imports and no MCP SDK on the hot path, and accept the ~42–70 MB per-session RSS.
4. **Rust is wanted for the smallest footprint.** It is plausible, but unmeasured here and it has the steepest learning curve (§2.4).

## 2. Options compared

| Criterion | Go 1.27.5 | TS on Node 22.23.3 | TS via `bun build --compile` (1.3.14) | Rust (not measured) |
|---|---|---|---|---|
| Warm `--version` median / p90 | **4.1 / 4.6 ms** | lazy 22.4 / 23.1; eager 70.6 / 72.3 ms | lazy 13.2 / 13.4; eager 29.9 / 30.5 ms | expected ≈Go [unverified] |
| First exec of a fresh binary copy, median / p90 | 120.2 / 211.2 ms | n/a (signed system `node`) | 487.7 / 523.0 ms | expected ≈Go [unverified] |
| MCP server idle RSS (SDK + SQLite) | **16.2 MB** | 70.3 MB (node:sqlite), 74.1 (better-sqlite3); raw no-SDK 42.0 | 52.0 MB (compiled), 75.6 (runtime) | unmeasured |
| Idle CPU, 10 s window | 0.0 % | 0.6 % (SDK), 0.0 % (raw) | 0.5 % | unmeasured |
| RSS after 1,000 `tools/call` | 22.2 MB | 73.5 MB (SDK), 43.7 (raw) | 73.3 MB | unmeasured |
| Artifact size | 11.9 MB (darwin-arm64), 11.9 (linux-arm64), 12.5 (linux-amd64) | ~19 MB node_modules (SDK 8.6 + zod 8.1 + otel 2.6) + user's Node (108 MB binary) | 63.9 MB per target | unmeasured |
| Extra runtime for user | none | Node ≥20 (SDK v2 engines) / ≥22 (better-sqlite3 13) | none | none |
| Cross-compile from the Mac | yes, `GOOS/GOARCH`, CGO off [measured] | n/a (pure JS; native addons need per-platform prebuilds) | yes, `--target=bun-linux-x64` [measured; downloads target runtime ~88 MB to `~/.bun/install/cache`] | yes, with cross toolchains [unverified] |
| SQLite | modernc.org/sqlite v1.64.0 → SQLite 3.54.1, pure Go | `node:sqlite` 3.51.3 built in, **ExperimentalWarning on 22.23.3**; better-sqlite3 13.2.0 → 3.54.1 native addon with bundled prebuilds | `bun:sqlite` → 3.54.0 built in | rusqlite (bundled C) [unverified] |
| Official MCP SDK | go-sdk v1.9.1 (2026-12-07), stable v1 line, supports spec 2026-07-28 [cited] | `@modelcontextprotocol/server` v2.5.0 (stable v2 line, 2026-12-08); v1 `@modelcontextprotocol/sdk` 1.32.2 maintained [cited] | same TS SDK (runs on Bun) [cited] | `rmcp` 3.13.0 (2026-12-09) [cited] |
| Process groups / signals | `Setpgid` + `Kill(-pgid)`, context cancel [measured] | `detached` + `process.kill(-pid)` [measured] | same as Node [measured] | `pre_exec`/`setpgid` via nix/libc [unverified] |
| Fit with user's skills | new language, small | primary stack | primary stack + Bun quirks | steep |

### 2.1 Go
- The full build (cobra + MCP SDK + modernc sqlite, `-trimpath -ldflags="-s -w"`) took 34 s the first time, including the dependency download. Incremental builds are fast. The linker adds an ad-hoc signature automatically (`flags=0x20002(adhoc,linker-signed)`) [measured].
- `modernc.org/sqlite` is a C-to-Go transpile of SQLite. It keeps CGO off, so cross-compilation is trivial [measured]. Its throughput is generally reported as slower than C SQLite [unverified]. That is irrelevant at Fusion's write rates (a few state transitions per task).
- Concurrency (goroutines, `context`, `os/exec`, `signal.NotifyContext`) maps directly onto the spec: bounded workers, cancellation and NDJSON pipe readers with backpressure.
- The MCP Go SDK is "maintained in collaboration with Google". Since v1.7.0 it supports spec versions 2026-07-28, 2025-11-25, 2025-06-18, 2025-03-26 and 2024-11-05 [cited]. The repository had 44 open issues on 2026-12-14 [cited].

### 2.2 TypeScript on Node 22
- **`node:sqlite`** is available without a flag on 22.23.3, but it prints `ExperimentalWarning: SQLite is an experimental feature` to stderr on first use [measured]. The current Node 26 docs mark it "Stability: 1.2 – Release candidate" and rename `DatabaseSync` to `Database`, keeping `DatabaseSync` as a deprecated alias [cited]. So the API is still moving. Node 22 reaches end of life on 2027-04-30; Node 24 LTS runs until 2028-04-30 [cited].
- **better-sqlite3 13.2.0** now ships prebuilds for 8 platforms inside the package. Install needed no compiler and no install script [measured], but the package is 27 MB on disk because it carries every platform (darwin-arm64 alone is 1.9 MB). It requires Node ≥22.
- **MCP SDK v2** (`@modelcontextprotocol/server` 2.5.0) is now the stable line. v1 (`@modelcontextprotocol/sdk`) gets fixes for at least six months after the v2 release on 2026-07-27 [cited]. Importing SDK + zod accounts for most of the Node cost: 22 → 71 ms startup and 42 → 70 MB idle RSS compared with a raw JSON-RPC loop [measured].
- `NODE_COMPILE_CACHE` cut eager startup from 70.6 to 62.6 ms median [measured].
- Distribution means npm (`npm i -g`), which requires Node. A Node SEA (single executable application) is possible but would embed the ~108 MB Node binary [unverified for size of a SEA build].

### 2.3 TypeScript via `bun build --compile`
- A single 63.9 MB binary embeds the Bun runtime. Warm startup was good (29.9 ms eager). But the first exec of each fresh copy took a median 487.7 ms, compared with 120.2 ms for Go [measured]. This penalty appears after every install or update, while macOS validates the much larger signed image (cause inferred [unverified]).
- On macOS, notarization requires Hardened Runtime, and Bun's codesign guide adds a `com.apple.security.cs.allow-jit` entitlement [cited]. Go needs no JIT entitlement because it is compiled ahead of time.
- The idle RSS of 52.0 MB was the best of the TypeScript options but still above the target [measured]. Bun's latest release is 1.4.5 versus 1.3.14 installed here [cited]. Bun is now part of Anthropic [cited], which is useful context but not a technical criterion.

### 2.4 Rust (not measured: no toolchain installed, and I did not install one)
- The official SDK `rmcp` is at 3.13.0 [cited]. Expected footprint is ≤ Go's, with no GC [unverified]. Its async model (tokio) plus process-group handling is more code than Go for the same supervisor, and it is the furthest from the user's skills. Without a measured advantage that Go cannot meet (Go already clears every §11 target by 3× or more), it is not worth the maintenance cost.

## 3. Distribution and signing notes
- **macOS arm64 first.** Go and Bun binaries come out ad-hoc linker-signed [measured]. A tarball fetched with `curl` carried only `com.apple.provenance` and **no** `com.apple.quarantine` xattr [measured], so `curl | tar` or Homebrew-style installs are not blocked by Gatekeeper. Browser downloads get quarantined [unverified on this machine]. Gatekeeper-clean public distribution needs a Developer ID certificate plus notarization; ad-hoc signatures are explicitly not accepted [cited]. Plan: Homebrew tap / `curl` installer for early users, and add Developer ID signing and notarization (Hardened Runtime) before any browser-download channel.
- **Linux arm64/amd64.** The Go binaries are static ELF files with CGO off [measured] and have no glibc coupling. Bun Linux binaries are dynamically linked against glibc (`interpreter /lib64/ld-linux-x86-64.so.2`) [measured], so musl/Alpine needs a separate target.
- **npm channel (optional).** A Go binary can still be published on npm with per-platform optional dependencies (the pattern esbuild uses) if `npx` installation is wanted [unverified for Fusion].

## 4. Method (reproducible)
All work happened in the scratchpad `stack-bench/` directory. There were no global installs and no shell-rc edits. Go was run via its absolute path with `HOME`, `GOPATH` and `GOCACHE` redirected into the scratchpad and `GOTOOLCHAIN=local`. npm packages were installed only in `stack-bench/ts`. Bun's cross-compile download (88 MB in `~/.bun/install/cache/bun-linux-x64-v1.3.14`, created by this run) was deleted afterwards. npm's normal download cache (`~/.npm`) was used. hyperfine was not present, so I wrote a Go harness (`src/harness/main.go`) that times `exec.Command(...).Run()` wall clock and reads RSS/CPU from `ps -o rss=,time=`.

Versions: go1.27.5 darwin/arm64 (tarball sha256 `fc3e42ad…d19d2b0` matched go.dev JSON), node v22.23.3, bun 1.3.14, @modelcontextprotocol/server 2.5.0, zod 4.6.7, better-sqlite3 13.2.0, go-sdk v1.9.1, cobra v1.10.2, modernc.org/sqlite v1.64.0.

Programs, each identical in behaviour: `fusion --version`, and `mcp` mode, which opens a WAL SQLite file, creates a `tasks` table and exposes one `ping` tool that inserts a row and returns a count.
- Go: cobra root plus `mcp.NewServer` / `mcp.AddTool` / `StdioTransport`, built with `go build -trimpath -ldflags="-s -w"`.
- Node: `McpServer` + `serveStdio` from the v2 SDK with `node:sqlite` or `better-sqlite3`, plus a raw no-SDK NDJSON JSON-RPC variant. "Lazy" means a file that prints the version without importing anything.
- Bun: the same SDK code with `bun:sqlite`, built with `bun build --compile --minify`.

Commands (the harness is `harness <mode> <n> [ENV=..] cmd...`):
- Warm startup: 5 warm-up runs, then **n=30** timed runs, e.g. `harness startup 30 bin/fusion-go --version`.
- Cold: **n=20**. Each run writes a fresh copy of the binary to a new path and executes it once (first-exec cost, including macOS code-signature validation).
- Server: **n=5** spawns per variant. Each spawn sends `initialize` (protocol 2025-06-18), `notifications/initialized`, `tools/list` and one `tools/call`. The harness sleeps 2 s, samples RSS, measures CPU-time delta over 10 s (ps resolution 10 ms, so 0.1 % granularity), sends 1,000 `tools/call`, samples RSS, then closes stdin.
- Process group: spawn `sh -c 'sleep & sleep & exec sleep'` in a new group, `SIGTERM` to `-pgid`, count group members with `ps -g` before and after.

### Raw results (quiet run, load avg ≈2; times in ms, RSS in MB)
```
startup (n=30)                          median   p90    min    max
go --version                              4.1    4.6    3.8    5.8
node lazy --version                      22.4   23.1   20.8   28.7
node eager (SDK+zod+node:sqlite)         70.6   72.3   69.1   81.2
node eager + NODE_COMPILE_CACHE          62.6   64.0   61.6   75.8
node eager (better-sqlite3)              73.7   76.1   71.5   81.2
bun runtime eager                        45.4   46.0   44.7   46.3
bun compiled eager                       29.9   30.5   29.5   32.4
bun compiled lazy                        13.2   13.4   12.3   13.6
cold first exec (n=20) go               120.2  211.2  112.4  790.8
cold first exec (n=20) bun compiled     487.7  523.0  431.2  709.6

server (n=5)               init_ms(med/p90)  idleRSS(med/p90)  idleCPU%(med/p90)  RSS@1000(med/p90)
go sdk+modernc               6.3 / 40.0        16.2 / 16.3        0.0 / 0.0          22.2 / 22.4
node sdk+node:sqlite        97.6 / 100.5       70.3 / 70.5        0.6 / 0.7          73.5 / 76.2
node sdk+better-sqlite3    102.8 / 106.9       74.1 / 74.2        0.7 / 0.8          68.3 / 74.9
node raw+node:sqlite        25.3 / 28.5        42.0 / 42.0        0.0 / 0.0          43.7 / 48.5
bun compiled sdk+bun:sqlite 53.0 / 134.3       52.0 / 52.3        0.5 / 0.6          73.3 / 78.2
bun runtime sdk+bun:sqlite  54.2 / 165.8       75.6 / 76.6        0.6 / 0.7          101.0 / 103.8

process-group SIGTERM: go 3→0 members (Wait 0.8 ms); node 3→0; bun 3→0
```
A first full run under heavy background load (load avg 9–14) gave higher, noisier numbers, but the same ranking. For example, Go warm 11.5 ms, Node eager 178.9 ms, Bun compiled 79.6 ms, and Go cold 169.0 ms vs Bun cold 803.6 ms. Raw logs: `stack-bench/results/bench.txt` (loaded), `bench-startup-rerun.txt` and `bench-server-rerun.txt` (quiet).

Caveats: n=5 for the servers means the "p90" figures are effectively the maximum. The source of the TS SDK's 0.5–0.7 % idle CPU was not investigated; the raw Node loop shows 0.0 %, so the cost is attributable to the SDK/zod stack [measured], but the exact mechanism is [unverified]. The tests did not measure active RSS during real provider streaming, large diffs, 10,000 messages or Linux runtime behaviour.

## Sources (accessed 2026-12-14)
- MCP Go SDK README (version table, "maintained in collaboration with Google"): https://github.com/modelcontextprotocol/go-sdk ; latest version via https://proxy.golang.org/github.com/modelcontextprotocol/go-sdk/@latest (v1.9.1, 2026-12-07)
- MCP TypeScript SDK README (v2 stable line, v1.x support window): https://github.com/modelcontextprotocol/typescript-sdk ; npm `@modelcontextprotocol/server` 2.5.0 and `@modelcontextprotocol/sdk` 1.32.2 via `npm view`
- Rust SDK `rmcp` 3.13.0: https://crates.io/api/v1/crates/rmcp
- Node `node:sqlite` docs (Stability 1.2, `Database` rename): https://nodejs.org/api/sqlite.html
- Node release schedule (v22 EOL 2027-04-30, v24 EOL 2028-04-30): https://raw.githubusercontent.com/nodejs/Release/main/schedule.json
- Go releases (go1.27.5, 2026-12-08): https://go.dev/doc/devel/release ; download JSON with sha256: https://go.dev/dl/?mode=json
- Apple, Notarizing macOS software before distribution (Developer ID required, ad-hoc not accepted): https://developer.apple.com/documentation/security/notarizing-macos-software-before-distribution
- Bun, Codesign a single-file JavaScript executable on macOS (`allow-jit` entitlement): https://bun.com/docs/guides/runtime/codesign-macos-executable.md ; Bun site (v1.4.5 latest, part of Anthropic): https://bun.com/
- Cobra v1.10.2, Bubble Tea v2.3.0, modernc.org/sqlite v1.64.0 via https://proxy.golang.org/<module>/@latest
