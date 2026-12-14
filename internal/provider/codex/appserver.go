package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"fusion/internal/proc"
)

// appClient is a minimal JSON-RPC client for `codex app-server` over stdio.
// It is used only for non-inference account, limit and config reads.
type appClient struct {
	p       *proc.Process
	mu      sync.Mutex
	nextID  int
	pending map[int]chan rpcResponse
	done    chan struct{}
}

type rpcResponse struct {
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func startAppServer(bin string, env []string) (*appClient, error) {
	p, err := proc.Start(proc.Spec{Path: bin, Args: []string{"app-server"}, Env: env, Interactive: true})
	if err != nil {
		return nil, err
	}
	c := &appClient{p: p, pending: map[int]chan rpcResponse{}, done: make(chan struct{})}
	lines := p.Lines(8<<20, 64<<20, time.Second)
	go func() {
		defer close(c.done)
		for l := range lines {
			if l.Err != nil {
				continue
			}
			var m struct {
				ID *int `json:"id"`
				rpcResponse
				Method string `json:"method"`
			}
			if json.Unmarshal(l.Data, &m) != nil || m.ID == nil || m.Method != "" {
				continue // notifications and server requests are ignored
			}
			c.mu.Lock()
			ch := c.pending[*m.ID]
			delete(c.pending, *m.ID)
			c.mu.Unlock()
			if ch != nil {
				ch <- m.rpcResponse
			}
		}
	}()
	return c, nil
}

func (c *appClient) send(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = c.p.Stdin().Write(append(b, '\n'))
	return err
}

func (c *appClient) call(ctx context.Context, method string, params any, out any) error {
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	ch := make(chan rpcResponse, 1)
	c.pending[id] = ch
	c.mu.Unlock()
	if err := c.send(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}); err != nil {
		return fmt.Errorf("%s: %w", method, err)
	}
	select {
	case r := <-ch:
		if r.Error != nil {
			return fmt.Errorf("%s: rpc error %d: %s", method, r.Error.Code, r.Error.Message)
		}
		if out != nil {
			return json.Unmarshal(r.Result, out)
		}
		return nil
	case <-c.done:
		return fmt.Errorf("%s: app-server exited", method)
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *appClient) close() {
	_ = c.p.Stdin().Close()
	select {
	case <-c.p.Exited():
	case <-time.After(2 * time.Second):
		c.p.Stop(time.Second, time.Second)
	}
	c.p.Cleanup()
}

// accountInfo holds only non-identifying account facts.
type accountInfo struct {
	Type     string
	PlanType string
}

// limitsInfo holds provider-reported limit state.
type limitsInfo struct {
	ReachedType   string
	HasCredits    bool
	SpendReached  bool
	PrimaryPct    float64
	PrimaryReset  time.Time
	PrimaryMins   int
	SecondaryPct  float64
	SecondaryRst  time.Time
	SecondaryMins int
	PlanType      string
}

type probeResult struct {
	Account       accountInfo
	Limits        limitsInfo
	ModelProvider string
}

var errNoAccount = errors.New("codex reports no logged-in account")

// probe performs initialize → account/read → account/rateLimits/read → config/read.
func probe(ctx context.Context, bin string, env []string, version, cwd string) (probeResult, error) {
	var pr probeResult
	c, err := startAppServer(bin, env)
	if err != nil {
		return pr, err
	}
	defer c.close()
	if err := c.call(ctx, "initialize", map[string]any{"clientInfo": map[string]any{"name": "fusion", "title": "Fusion CLI", "version": version}}, nil); err != nil {
		return pr, err
	}
	if err := c.send(map[string]any{"jsonrpc": "2.0", "method": "initialized"}); err != nil {
		return pr, err
	}
	var acct struct {
		Account *struct {
			Type     string `json:"type"`
			PlanType string `json:"planType"`
		} `json:"account"`
	}
	if err := c.call(ctx, "account/read", map[string]any{}, &acct); err != nil {
		return pr, err
	}
	if acct.Account == nil {
		return pr, errNoAccount
	}
	pr.Account = accountInfo{Type: acct.Account.Type, PlanType: acct.Account.PlanType}
	var lim struct {
		RateLimits struct {
			Primary *struct {
				UsedPercent        float64 `json:"usedPercent"`
				WindowDurationMins int     `json:"windowDurationMins"`
				ResetsAt           int64   `json:"resetsAt"`
			} `json:"primary"`
			Secondary *struct {
				UsedPercent        float64 `json:"usedPercent"`
				WindowDurationMins int     `json:"windowDurationMins"`
				ResetsAt           int64   `json:"resetsAt"`
			} `json:"secondary"`
			Credits *struct {
				HasCredits bool `json:"hasCredits"`
			} `json:"credits"`
			SpendControlReached  bool    `json:"spendControlReached"`
			PlanType             string  `json:"planType"`
			RateLimitReachedType *string `json:"rateLimitReachedType"`
		} `json:"rateLimits"`
	}
	if err := c.call(ctx, "account/rateLimits/read", map[string]any{}, &lim); err != nil {
		return pr, err
	}
	rl := lim.RateLimits
	if rl.RateLimitReachedType != nil {
		pr.Limits.ReachedType = *rl.RateLimitReachedType
	}
	if rl.Credits != nil {
		pr.Limits.HasCredits = rl.Credits.HasCredits
	}
	pr.Limits.SpendReached = rl.SpendControlReached
	pr.Limits.PlanType = rl.PlanType
	if rl.Primary != nil {
		pr.Limits.PrimaryPct, pr.Limits.PrimaryMins, pr.Limits.PrimaryReset = rl.Primary.UsedPercent, rl.Primary.WindowDurationMins, unix(rl.Primary.ResetsAt)
	}
	if rl.Secondary != nil {
		pr.Limits.SecondaryPct, pr.Limits.SecondaryMins, pr.Limits.SecondaryRst = rl.Secondary.UsedPercent, rl.Secondary.WindowDurationMins, unix(rl.Secondary.ResetsAt)
	}
	var cfg struct {
		Config struct {
			ModelProvider *string `json:"model_provider"`
		} `json:"config"`
	}
	params := map[string]any{}
	if cwd != "" {
		params["cwd"] = cwd
	}
	if err := c.call(ctx, "config/read", params, &cfg); err == nil && cfg.Config.ModelProvider != nil {
		pr.ModelProvider = *cfg.Config.ModelProvider
	}
	return pr, nil
}

func unix(sec int64) time.Time {
	if sec <= 0 {
		return time.Time{}
	}
	return time.Unix(sec, 0).UTC()
}
