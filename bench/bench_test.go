// Package bench holds Fusion's controller benchmarks. Ordinary `go test`
// skips the slow measurements; run them with FUSION_BENCH=1 (see
// scripts/bench.sh, which also measures startup and MCP idle footprint).
package bench

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"fusion/internal/findings"
	"fusion/internal/packet"
	"fusion/internal/policy"
	"fusion/internal/provider"
	"fusion/internal/provider/claude"
	"fusion/internal/store"
	"fusion/internal/task"
	"fusion/internal/testutil"
)

func stats(name string, ds []time.Duration) string {
	sort.Slice(ds, func(i, j int) bool { return ds[i] < ds[j] })
	pct := func(p float64) time.Duration { return ds[int(float64(len(ds)-1)*p)] }
	return fmt.Sprintf("%s: n=%d p50=%s p90=%s max=%s", name, len(ds), pct(0.5).Round(time.Microsecond), pct(0.9).Round(time.Microsecond), ds[len(ds)-1].Round(time.Microsecond))
}

func gate(t *testing.T) {
	if os.Getenv("FUSION_BENCH") != "1" {
		t.Skip("set FUSION_BENCH=1 to run measurements")
	}
}

// TestRepeatedCancellations: 50 cancels of a hanging worker whose child also
// spawns a grandchild. Reports latency and verifies no orphan survives.
func TestRepeatedCancellations(t *testing.T) {
	gate(t)
	a := &claude.Agent{BinOverride: testutil.FakeAgent(t, "claude", "FAKE_SCENARIO=hang")}
	var lat []time.Duration
	orphans := 0
	for i := 0; i < 50; i++ {
		ctx, cancel := context.WithCancel(context.Background())
		started := make(chan int, 1)
		done := make(chan struct{})
		var cancelAt time.Time
		go func() {
			_, _ = a.Run(ctx, provider.RunRequest{Prompt: []byte("p"), Dir: t.TempDir(), Env: testutil.Env()}, func(e provider.Event) {
				if e.Kind == "init" {
					var pid int
					started <- pid
				}
			})
			close(done)
		}()
		<-started
		cancelAt = time.Now()
		cancel()
		<-done
		lat = append(lat, time.Since(cancelAt))
	}
	out, _ := exec.Command("pgrep", "-f", "sleep 300").Output()
	orphans = len(strings.Fields(string(out)))
	t.Log(stats("cancel latency (SIGINT→group gone)", lat))
	t.Logf("orphan processes after 50 cancels: %d", orphans)
	if orphans != 0 {
		t.Fatalf("%d orphans", orphans)
	}
}

// TestControllerOverhead compares a full delegation through Fusion (packet,
// preflight, spawn, parse, verify) with spawning the fake agent directly.
func TestControllerOverhead(t *testing.T) {
	gate(t)
	fake := testutil.FakeAgent(t, "claude")
	fx := testutil.Fixture(t)
	var raw, full []time.Duration
	for i := 0; i < 30; i++ {
		start := time.Now()
		c := exec.Command(fake, "-p")
		c.Stdin = strings.NewReader("p")
		_ = c.Run()
		raw = append(raw, time.Since(start))
	}
	a := &claude.Agent{BinOverride: fake}
	for i := 0; i < 30; i++ {
		start := time.Now()
		pkt, err := packet.Build(packet.Request{Root: fx, Paths: []string{"src/paginate.js", "test/paginate.test.js"}, Objective: "x"})
		if err != nil {
			t.Fatal(err)
		}
		_ = a.Preflight(context.Background(), provider.PreflightRequest{Env: testutil.Env(), Profile: policy.SubscriptionOnly})
		res, err := a.Run(context.Background(), provider.RunRequest{Prompt: []byte(pkt.Render("r")), Schema: json.RawMessage(findings.Schema), Dir: t.TempDir(), Env: testutil.Env()}, nil)
		if err != nil {
			t.Fatal(err)
		}
		r, _ := findings.Parse(res.Structured)
		findings.Verify(&r, pkt)
		full = append(full, time.Since(start))
	}
	t.Log(stats("fake agent spawned directly", raw))
	t.Log(stats("full Fusion delegation with the same fake (incl. auth-status preflight)", full))
}

// TestStoreThroughput writes 10,000 events across tasks and reports rate.
func TestStoreThroughput(t *testing.T) {
	gate(t)
	st, err := store.Open(filepath.Join(t.TempDir(), "b.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	var ids []string
	for i := 0; i < 20; i++ {
		tk, _, _ := st.CreateOrGet(ctx, task.Task{Kind: "review", To: "claude", ProjectRoot: "/p", Objective: "o"})
		_, _ = st.Transition(ctx, tk.ID, store.Update{To: task.Running, NewAttempt: true})
		ids = append(ids, tk.ID)
	}
	start := time.Now()
	for i := 0; i < 10000; i++ {
		_ = st.AppendEvent(ctx, ids[i%len(ids)], 1, "progress", "event text")
	}
	el := time.Since(start)
	t.Logf("10,000 AppendEvent calls (500/task cap applies): %s total, %.0f/s", el.Round(time.Millisecond), 10000/el.Seconds())
}

// The MCP idle-footprint measurement lives in scripts/bench.sh (needs the built binary).

func BenchmarkPacketBuild(b *testing.B) {
	fx := testutil.Fixture(b)
	for i := 0; i < b.N; i++ {
		if _, err := packet.Build(packet.Request{Root: fx, Paths: []string{"src/paginate.js", "test/paginate.test.js", "src/pins.js"}, Objective: "x"}); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSecretScan5MB(b *testing.B) {
	data := []byte(strings.Repeat("+  const start = (page - 1) * pageSize; // harmless diff line\n", 5<<20/60))
	b.SetBytes(int64(len(data)))
	for i := 0; i < b.N; i++ {
		if r := packet.ScanContent(data); r != "" {
			b.Fatal(r)
		}
	}
}

func BenchmarkFindingsParseVerify(b *testing.B) {
	raw := []byte(`{"summary":"s","findings":[{"severity":"high","file":"src/a.js","symbol":"paginate","line_start":3,"line_end":3,"evidence":"e","impact":"i","fix":"f","confidence":0.9,"test_suggestion":"t"}]}`)
	p := &packet.Packet{Files: []packet.File{{Path: "src/a.js", StartLine: 1, EndLine: 9, Content: "export function paginate() {}\n"}}}
	for i := 0; i < b.N; i++ {
		r, err := findings.Parse(raw)
		if err != nil {
			b.Fatal(err)
		}
		findings.Verify(&r, p)
	}
}
