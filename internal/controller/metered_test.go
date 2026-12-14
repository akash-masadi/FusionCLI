package controller

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"fusion/internal/policy"
	"fusion/internal/provider/deepseek"
	"fusion/internal/store"
	"fusion/internal/task"
	"fusion/internal/testutil"
)

const dsFindings = `{"summary":"s","findings":[{"severity":"high","file":"src/paginate.js","symbol":"paginate","line_start":14,"line_end":14,"evidence":"e","impact":"i","fix":"f","confidence":0.9,"test_suggestion":"t"}]}`

func meteredSetup(t *testing.T, profile policy.Profile, perTask, daily float64) (*Service, *store.Store, string, *int) {
	t.Helper()
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		_, _ = io.ReadAll(r.Body)
		b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": dsFindings}, "finish_reason": "stop"}},
			"usage": map[string]any{"prompt_tokens": 800, "completion_tokens": 150}})
		_, _ = w.Write(b)
	}))
	t.Cleanup(srv.Close)
	ds := deepseek.New(deepseek.Config{Enabled: true, BaseURL: srv.URL, APIKeyEnv: "DS_K", Model: "m", Models: []string{"m"},
		MaxOutputTokens: 1000, MaxInputBytes: 200000, PriceInPerMTok: 0.3, PriceOutPerMTok: 1.2, PriceDate: "2026-12-14"})
	ds.Env = func(k string) string {
		if k == "DS_K" {
			return "sk-x"
		}
		return ""
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "f.db"))
	if err != nil {
		t.Fatal(err)
	}
	svc, _, _ := NewService(New(testutil.Env(), profile, ds), st, 1)
	svc.poll = 30 * time.Millisecond
	svc.PerTaskUSDCap, svc.DailyUSDCap = perTask, daily
	t.Cleanup(func() { svc.Shutdown(3 * time.Second); _ = st.Close() })
	return svc, st, testutil.Fixture(t), &calls
}

func TestMeteredRunRecordsUsageWithinCaps(t *testing.T) {
	svc, st, fx, calls := meteredSetup(t, policy.Metered, 0.01, 0.05)
	res, err := svc.Submit(context.Background(), DelegateRequest{To: "deepseek", Root: fx, Paths: []string{"src/paginate.js"}, Objective: "find bug"}, "")
	if err != nil {
		t.Fatal(err)
	}
	tk, _ := svc.Wait(context.Background(), res.Task.ID, 10*time.Second)
	if tk.State != task.Completed || *calls != 1 {
		t.Fatalf("%+v calls=%d", tk, *calls)
	}
	sums, _ := st.Usage(context.Background(), "2000-01-01")
	if len(sums) != 1 || sums[0].Billing != "metered" || sums[0].Input != 800 || sums[0].EstimatedUSD <= 0 {
		t.Fatalf("%+v", sums)
	}
}

func TestMeteredBlockedWithoutCapsOrOverCap(t *testing.T) {
	for name, caps := range map[string][2]float64{"no caps": {0, 0}, "per-task cap too low": {0.0000001, 1}} {
		t.Run(name, func(t *testing.T) {
			svc, _, fx, calls := meteredSetup(t, policy.Metered, caps[0], caps[1])
			res, err := svc.Submit(context.Background(), DelegateRequest{To: "deepseek", Root: fx, Paths: []string{"src/paginate.js"}, Objective: "x"}, "")
			if err != nil {
				t.Fatal(err)
			}
			tk, _ := svc.Wait(context.Background(), res.Task.ID, 10*time.Second)
			if tk.State != task.Failed || tk.ErrorClass != "budget_blocked" || *calls != 0 {
				t.Fatalf("%+v calls=%d", tk, *calls)
			}
		})
	}
}

func TestMeteredRouteBlockedUnderSubscriptionProfile(t *testing.T) {
	svc, _, fx, calls := meteredSetup(t, policy.SubscriptionOnly, 1, 1)
	_, err := svc.Submit(context.Background(), DelegateRequest{To: "deepseek", Root: fx, Paths: []string{"src/paginate.js"}, Objective: "x"}, "")
	var be *BlockedError
	if !errors.As(err, &be) || *calls != 0 {
		t.Fatalf("err %v calls %d", err, *calls)
	}
}
