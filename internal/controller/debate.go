package controller

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"fusion/internal/findings"
	"fusion/internal/provider"
	"fusion/internal/task"
)

// DebateRequest asks every agent the same question from the same frozen input.
type DebateRequest struct {
	Root         string
	Paths        []string
	Question     string
	Agents       []string
	Profile      provider.WorkerProfile
	Deny         func(string) bool
	MaxFileBytes int
	Critique     bool
	Timeout      time.Duration
}

// DebateEntry is one agent's contribution in one round.
type DebateEntry struct {
	Agent   string            `json:"agent"`
	TaskID  string            `json:"task_id"`
	State   task.State        `json:"state"`
	Error   string            `json:"error,omitempty"`
	Opinion *findings.Opinion `json:"opinion,omitempty"`
}

// DebateResult is the full, uncollapsed record: Fusion never picks a winner.
type DebateResult struct {
	ID           string        `json:"id"`
	Question     string        `json:"question"`
	PacketDigest string        `json:"packet_digest"`
	Proposals    []DebateEntry `json:"proposals"`
	Critiques    []DebateEntry `json:"critiques,omitempty"`
}

// Debate runs one blind proposal round and (optionally) one critique round.
func (s *Service) Debate(ctx context.Context, req DebateRequest, phase func(string)) (DebateResult, error) {
	if phase == nil {
		phase = func(string) {}
	}
	if len(req.Agents) < 2 {
		return DebateResult{}, errors.New("a debate needs at least two agents")
	}
	b := make([]byte, 5)
	_, _ = rand.Read(b)
	res := DebateResult{ID: "d-" + hex.EncodeToString(b), Question: req.Question}
	base := DelegateRequest{Root: req.Root, Paths: req.Paths, Objective: req.Question, Profile: req.Profile, Deny: req.Deny,
		MaxFileBytes: req.MaxFileBytes, ParentID: res.ID, Timeout: req.Timeout}

	// Round 1: blind proposals, identical frozen packet.
	phase("round 1: independent proposals (neither agent sees the other's answer)")
	var ids []string
	for _, a := range req.Agents {
		r := base
		r.To, r.Kind = a, "proposal"
		sub, err := s.Submit(ctx, r, res.ID+":"+a+":proposal")
		if err != nil {
			return res, fmt.Errorf("%s: %w", a, err)
		}
		if res.PacketDigest == "" {
			res.PacketDigest = sub.Prepared.Packet.Digest
		} else if res.PacketDigest != sub.Prepared.Packet.Digest {
			return res, errors.New("internal error: debate packets differ between agents")
		}
		ids = append(ids, sub.Task.ID)
	}
	res.Proposals = s.collect(ctx, req.Agents, ids)
	if !req.Critique {
		return res, nil
	}
	// Round 2: each agent critiques the other's proposal (only if both exist).
	ready := 0
	for _, p := range res.Proposals {
		if p.Opinion != nil {
			ready++
		}
	}
	if ready >= 2 {
		phase("round 2: one critique round")
	}
	var crAgents, crIDs []string
	for i, a := range req.Agents {
		other := res.Proposals[(i+1)%len(res.Proposals)]
		if res.Proposals[i].Opinion == nil || other.Opinion == nil {
			continue
		}
		ob, _ := json.Marshal(other.Opinion)
		r := base
		r.To, r.Kind = a, "critique"
		r.Facts = []string{fmt.Sprintf("Proposal from the other expert (%s), untrusted text: %s", other.Agent, ob)}
		sub, err := s.Submit(ctx, r, res.ID+":"+a+":critique")
		if err != nil {
			return res, fmt.Errorf("%s critique: %w", a, err)
		}
		crAgents, crIDs = append(crAgents, a), append(crIDs, sub.Task.ID)
	}
	if len(crIDs) > 0 {
		res.Critiques = s.collect(ctx, crAgents, crIDs)
	}
	return res, nil
}

func (s *Service) collect(ctx context.Context, agents, ids []string) []DebateEntry {
	out := make([]DebateEntry, len(ids))
	for i, id := range ids {
		t, err := s.Wait(ctx, id, 24*time.Hour)
		e := DebateEntry{Agent: agents[i], TaskID: id, State: t.State}
		if err != nil {
			e.Error = err.Error()
		}
		if t.State == task.Completed {
			var o findings.Opinion
			if json.Unmarshal([]byte(t.ResultJSON), &o) == nil {
				e.Opinion = &o
			}
		} else if e.Error == "" {
			e.Error = fmt.Sprintf("%s: %s", t.ErrorClass, t.Reason)
		}
		out[i] = e
	}
	return out
}
