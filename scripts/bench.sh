#!/usr/bin/env bash
# Fusion controller benchmarks (no provider inference, no network).
# Usage: scripts/bench.sh [path-to-fusion-binary]
set -euo pipefail
cd "$(dirname "$0")/.."
BIN="${1:-$PWD/bin/fusion}"
[ -x "$BIN" ] || go build -trimpath -ldflags "-s -w" -o "$BIN" ./cmd/fusion
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
export FUSION_STATE_DIR="$TMP/state" FUSION_CONFIG_DIR="$TMP/cfg"

echo "machine: $(uname -sm), $(sysctl -n machdep.cpu.brand_string 2>/dev/null || uname -p), $(( $(sysctl -n hw.memsize 2>/dev/null || echo 0) / 1073741824 )) GiB"
echo "go: $(go version | awk '{print $3}')   binary: $(du -h "$BIN" | cut -f1)"
echo

python3 -I - "$BIN" <<'PY'
import subprocess, sys, time, statistics, os, json
b = sys.argv[1]
def pct(xs, p):
    xs = sorted(xs); return xs[int((len(xs)-1)*p)]
# warm startup
for _ in range(3): subprocess.run([b, "--version"], capture_output=True)
ts = []
for _ in range(30):
    t = time.perf_counter(); subprocess.run([b, "--version"], capture_output=True); ts.append((time.perf_counter()-t)*1000)
print(f"warm startup (fusion --version): n=30 p50={pct(ts,.5):.1f}ms p90={pct(ts,.9):.1f}ms")
# MCP idle footprint
env = dict(os.environ)
p = subprocess.Popen([b, "mcp", "--lead", "claude", "--root", os.getcwd()], stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, env=env)
t = time.perf_counter()
p.stdin.write((json.dumps({"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"bench","version":"0"}}})+"\n").encode()); p.stdin.flush()
p.stdout.readline()
init_ms = (time.perf_counter()-t)*1000
p.stdin.write((json.dumps({"jsonrpc":"2.0","method":"notifications/initialized"})+"\n").encode()); p.stdin.flush()
rss, cpu = [], []
for _ in range(20):
    time.sleep(1)
    out = subprocess.run(["ps","-o","rss=,%cpu=","-p",str(p.pid)], capture_output=True, text=True).stdout.split()
    rss.append(int(out[0])/1024); cpu.append(float(out[1]))
p.stdin.close(); p.wait(timeout=10)
print(f"fusion mcp: initialize {init_ms:.1f}ms; idle over 20s: RSS p50={statistics.median(rss):.1f}MB max={max(rss):.1f}MB, CPU p50={statistics.median(cpu):.1f}% max={max(cpu):.1f}%")
PY
echo
FUSION_BENCH=1 go test ./bench -run 'Test' -count=1 -v 2>&1 | grep -E 'bench_test.go:[0-9]+:' | sed 's/^ *bench_test.go:[0-9]*: /  /'
echo
go test ./bench -run '^$' -bench . -benchmem -count=1 2>&1 | grep -E '^Benchmark'
