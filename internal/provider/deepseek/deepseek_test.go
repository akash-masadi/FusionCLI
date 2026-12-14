package deepseek

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"fusion/internal/findings"
	"fusion/internal/policy"
	"fusion/internal/provider"
)

const goodFindings = `{"summary":"s","findings":[{"severity":"high","file":"src/paginate.js","symbol":"paginate","line_start":14,"line_end":14,"evidence":"e","impact":"i","fix":"f","confidence":0.9,"test_suggestion":"t"}]}`

type captured struct {
	auth string
	body map[string]any
}

func server(t *testing.T, status int, body string, cap *captured) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" || r.Method != http.MethodPost {
			http.Error(w, "bad path", 404)
			return
		}
		if cap != nil {
			cap.auth = r.Header.Get("Authorization")
			b, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(b, &cap.body)
		}
		if status == 429 {
			w.Header().Set("Retry-After", "7")
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func endpoint(url string) *Endpoint {
	e := New(Config{Enabled: true, BaseURL: url, APIKeyEnv: "DS_TEST_KEY", Model: "deepseek-v4-flash", Models: []string{"deepseek-v4-flash"},
		MaxOutputTokens: 2000, MaxInputBytes: 100000, PriceInPerMTok: 0.3, PriceOutPerMTok: 1.2, PriceDate: "2026-12-14"})
	e.Env = func(k string) string {
		if k == "DS_TEST_KEY" {
			return "sk-test-secret-value"
		}
		return ""
	}
	return e
}

func chat(content, finish string) string {
	b, _ := json.Marshal(map[string]any{"model": "deepseek-v4-flash", "choices": []any{map[string]any{"message": map[string]any{"content": content}, "finish_reason": finish}},
		"usage": map[string]any{"prompt_tokens": 1000, "completion_tokens": 200, "prompt_cache_hit_tokens": 100}})
	return string(b)
}

func req() provider.RunRequest {
	return provider.RunRequest{Prompt: []byte("PACKET"), Schema: json.RawMessage(findings.Schema)}
}

func TestReviewOK(t *testing.T) {
	var c captured
	srv := server(t, 200, chat(goodFindings, "stop"), &c)
	res, err := endpoint(srv.URL).Run(context.Background(), req(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := findings.Parse(res.Structured); err != nil {
		t.Fatal(err)
	}
	if res.Usage.InputTokens != 1000 || res.Usage.OutputTokens != 200 {
		t.Fatalf("%+v", res.Usage)
	}
	want := 1000.0/1e6*0.3 + 200.0/1e6*1.2
	if d := res.Usage.CostUSDEstimate - want; d > 1e-12 || d < -1e-12 {
		t.Fatalf("cost %v want %v", res.Usage.CostUSDEstimate, want)
	}
	if c.auth != "Bearer sk-test-secret-value" || c.body["max_tokens"].(float64) != 2000 || c.body["response_format"] == nil {
		t.Fatalf("%+v", c)
	}
	if b, _ := json.Marshal(res); strings.Contains(string(b), "sk-test-secret-value") {
		t.Fatal("key leaked into result")
	}
}

func TestErrorClasses(t *testing.T) {
	cases := []struct {
		status int
		body   string
		want   provider.Class
	}{
		{401, `{"error":{"message":"Authentication Fails"}}`, provider.AuthFailed},
		{402, `{"error":{"message":"Insufficient Balance"}}`, provider.QuotaExhausted},
		{429, `{"error":{"message":"Rate Limit Reached"}}`, provider.RateLimited},
		{500, `oops`, provider.Network},
		{200, `{not json`, provider.Protocol},
		{200, chat("not json", "stop"), provider.Protocol},
		{200, chat(goodFindings, "length"), provider.ContextOverflow},
	}
	for _, c := range cases {
		srv := server(t, c.status, c.body, nil)
		_, err := endpoint(srv.URL).Run(context.Background(), req(), nil)
		if got := provider.ClassOf(err); got != c.want {
			t.Errorf("%d %q: class %s want %s (%v)", c.status, c.body, got, c.want, err)
		}
		if err != nil && strings.Contains(err.Error(), "sk-test-secret-value") {
			t.Fatal("key leaked into error")
		}
	}
	srv := server(t, 429, `{}`, nil)
	_, err := endpoint(srv.URL).Run(context.Background(), req(), nil)
	if pe, ok := err.(*provider.Error); !ok || pe.RetryAfter.IsZero() {
		t.Fatalf("retry-after not honoured: %#v", err)
	}
}

func TestLimitsAndProfiles(t *testing.T) {
	e := endpoint("http://127.0.0.1:1")
	big := provider.RunRequest{Prompt: []byte(strings.Repeat("x", 100001)), Schema: json.RawMessage(findings.Schema)}
	if _, err := e.Run(context.Background(), big, nil); provider.ClassOf(err) != provider.ContextOverflow {
		t.Fatalf("input cap: %v", err)
	}
	if _, err := e.Run(context.Background(), provider.RunRequest{Profile: provider.Write}, nil); provider.ClassOf(err) != provider.PermissionDenied {
		t.Fatalf("write: %v", err)
	}
	if est := e.Estimate(make([]byte, 4000)); est <= 0 {
		t.Fatalf("estimate %v", est)
	}
}

func TestPreflight(t *testing.T) {
	pre := func(e *Endpoint, p policy.Profile) policy.Verdict {
		return e.Preflight(context.Background(), provider.PreflightRequest{Profile: p})
	}
	e := endpoint("https://x")
	if v := pre(e, policy.SubscriptionOnly); v.Allowed {
		t.Fatalf("subscription profile must block metered: %+v", v)
	}
	if v := pre(e, policy.Metered); !v.Allowed || v.Billing != policy.BillingMetered {
		t.Fatalf("%+v", v)
	}
	bad := []func(*Endpoint){
		func(e *Endpoint) { e.Cfg.Enabled = false },
		func(e *Endpoint) { e.Cfg.Model = "other" },
		func(e *Endpoint) { e.Cfg.PriceInPerMTok = 0 },
		func(e *Endpoint) { e.Cfg.MaxOutputTokens = 0 },
		func(e *Endpoint) { e.Env = func(string) string { return "" } },
	}
	for i, mut := range bad {
		e := endpoint("https://x")
		mut(e)
		if v := pre(e, policy.Metered); v.Allowed {
			t.Errorf("case %d allowed: %+v", i, v)
		}
	}
	d := endpoint("https://x").Discover(context.Background())
	if b, _ := json.Marshal(d); strings.Contains(string(b), "sk-test") {
		t.Fatal("discover leaked key")
	}
}
