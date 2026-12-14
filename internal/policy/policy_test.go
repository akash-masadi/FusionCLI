package policy

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDetectOverridesNamesOnly(t *testing.T) {
	env := []string{"ANTHROPIC_API_KEY=sk-ant-SECRETVALUE", "OPENAI_API_KEY=", "CODEX_API_KEY=abc", "HOME=/h"}
	got := DetectOverrides(env)
	if len(got) != 2 || got[0].Name != "ANTHROPIC_API_KEY" || got[1].Name != "CODEX_API_KEY" {
		t.Fatalf("got %+v", got)
	}
	b, _ := json.Marshal(got)
	if strings.Contains(string(b), "SECRETVALUE") || strings.Contains(string(b), "abc") {
		t.Fatalf("value leaked: %s", b)
	}
	if n := OverridesFor(got, "claude"); len(n) != 1 || n[0] != "ANTHROPIC_API_KEY" {
		t.Fatalf("claude overrides %v", n)
	}
	if n := OverridesFor(got, "codex"); len(n) != 1 || n[0] != "CODEX_API_KEY" {
		t.Fatalf("codex overrides %v", n)
	}
}

func TestProfileAllows(t *testing.T) {
	cases := []struct {
		p    Profile
		b    BillingClass
		want bool
	}{
		{SubscriptionOnly, BillingSubscription, true},
		{SubscriptionOnly, BillingMetered, false},
		{SubscriptionOnly, BillingUnknown, false},
		{LocalOnly, BillingLocal, true},
		{LocalOnly, BillingSubscription, false},
		{Metered, BillingMetered, true},
		{Metered, BillingUnknown, false},
		{Profile("bogus"), BillingSubscription, false},
	}
	for _, c := range cases {
		if got := ProfileAllows(c.p, c.b); got != c.want {
			t.Errorf("%s/%s = %v", c.p, c.b, got)
		}
	}
}
