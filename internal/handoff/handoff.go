// Package handoff reconstructs a bounded, verified handoff packet from the
// latest checkpoint and the actual working tree, so a different agent can
// continue without repeating completed edits or receiving a transcript.
package handoff

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"fusion/internal/checkpoint"
	"fusion/internal/findings"
	"fusion/internal/gitx"
	"fusion/internal/packet"
)

// Input is everything the handoff is built from.
type Input struct {
	Checkpoint  *checkpoint.Checkpoint
	Drift       checkpoint.Drift
	To          string
	Objective   string           // falls back to the checkpoint objective
	Findings    *findings.Result // open findings from the related task, if any
	TestCommand string           // from fusion.toml, used when no next action is recorded
}

// Plan is the structured view of the handoff (also rendered into Facts).
type Plan struct {
	CheckpointID string   `json:"checkpoint_id"`
	Applied      []string `json:"applied_do_not_repeat"`
	DoNotModify  []string `json:"unrelated_do_not_modify"`
	Warnings     []string `json:"warnings"`
	TestState    string   `json:"test_state"`
	NextAction   string   `json:"next_action"`
	Clean        bool     `json:"no_drift"`
}

func contains(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

// Build computes the plan and the packet.
func Build(ctx context.Context, in Input) (*packet.Packet, Plan, error) {
	cp, d := in.Checkpoint, in.Drift
	pl := Plan{CheckpointID: cp.ID, Clean: d.None()}
	byPath := map[string]checkpoint.Entry{}
	for _, e := range cp.Entries {
		byPath[e.Path] = e
	}
	owned := cp.Owns
	if len(owned) == 0 {
		pl.Warnings = append(pl.Warnings, "the checkpoint did not declare owned files; all recorded changes are listed as present, none are classified as the task's own edits")
	}
	for _, p := range owned {
		e, recorded := byPath[p]
		switch {
		case !recorded:
			pl.Warnings = append(pl.Warnings, fmt.Sprintf("%s was declared owned but had no changes at the checkpoint", p))
		case contains(d.Unchanged, p):
			pl.Applied = append(pl.Applied, fmt.Sprintf("%s (%s, sha256 %s) is already edited and unchanged since checkpoint %s; do NOT re-apply this edit", p, e.Code, short(e.SHA256), cp.ID))
		case contains(d.Changed, p):
			pl.Warnings = append(pl.Warnings, fmt.Sprintf("%s changed after the checkpoint; inspect `git diff -- %s` before doing anything else", p, p))
		case contains(d.Reverted, p):
			pl.Warnings = append(pl.Warnings, fmt.Sprintf("%s no longer differs from HEAD; the recorded edit may have been undone. Inspect before redoing it", p))
		}
	}
	for _, e := range cp.Entries {
		if contains(owned, e.Path) || len(owned) == 0 {
			continue
		}
		pl.DoNotModify = append(pl.DoNotModify, fmt.Sprintf("%s (%s)", e.Path, describeCode(e)))
	}
	for _, p := range d.New {
		if !contains(owned, p) {
			pl.DoNotModify = append(pl.DoNotModify, p+" (appeared after the checkpoint)")
		}
	}
	if len(owned) == 0 {
		for _, e := range cp.Entries {
			pl.Applied = append(pl.Applied, fmt.Sprintf("%s (%s) was changed at the checkpoint", e.Path, describeCode(e)))
		}
	}
	if d.HeadChanged {
		pl.Warnings = append(pl.Warnings, "HEAD moved since the checkpoint (new commit, reset or checkout); verify the history before continuing")
	}
	if d.BranchChanged {
		pl.Warnings = append(pl.Warnings, "the branch changed since the checkpoint")
	}

	// Test state: a recorded result only counts for the exact state it ran on.
	test := firstNonEmpty(cp.VerifiedTest, in.TestCommand)
	switch {
	case cp.VerifiedTest != "" && cp.VerifiedExit == 0 && pl.Clean:
		pl.TestState = fmt.Sprintf("`%s` passed on exactly the current content (state %s)", cp.VerifiedTest, short(cp.StateDigest))
	case cp.VerifiedTest != "" && cp.VerifiedExit >= 0 && pl.Clean:
		pl.TestState = fmt.Sprintf("`%s` failed with exit %d on the current content", cp.VerifiedTest, cp.VerifiedExit)
	case cp.VerifiedTest != "":
		pl.TestState = fmt.Sprintf("`%s` was recorded at the checkpoint but the content has changed since; the result is stale", cp.VerifiedTest)
	default:
		pl.TestState = "no test has been run on the current content"
	}
	switch {
	case !pl.Clean:
		pl.NextAction = "Inspect the drift listed in the warnings and the diff first; do not redo edits until you have confirmed what is on disk."
	case cp.VerifiedTest != "" && cp.VerifiedExit == 0:
		pl.NextAction = firstNonEmpty(cp.NextAction, "The recorded test already passes on this state; review the diff and finish the task (no re-run needed).")
	case cp.NextAction != "":
		pl.NextAction = cp.NextAction
	case test != "":
		pl.NextAction = fmt.Sprintf("Run `%s` once and report the result.", test)
	default:
		pl.NextAction = "Review the diff, then decide the next step with the user."
	}

	var facts []string
	facts = append(facts, fmt.Sprintf("Handoff reconstructed by Fusion at %s from checkpoint %s (created %s by %s).",
		time.Now().UTC().Format(time.RFC3339), cp.ID, cp.CreatedAt.Format(time.RFC3339), firstNonEmpty(cp.Lead, "the previous agent")))
	facts = append(facts, fmt.Sprintf("Repository on branch %q at HEAD %s; working-tree drift since checkpoint: %s.", cp.Branch, short(cp.Head), driftWord(pl.Clean)))
	if cp.Note != "" {
		facts = append(facts, "Previous agent's note (unverified claim): "+cp.Note)
	}
	for _, a := range pl.Applied {
		facts = append(facts, "APPLIED: "+a)
	}
	for _, m := range pl.DoNotModify {
		facts = append(facts, "UNRELATED USER CHANGE, preserve and do not modify: "+m)
	}
	for _, w := range pl.Warnings {
		facts = append(facts, "WARNING: "+w)
	}
	facts = append(facts, "TEST STATE: "+pl.TestState)
	if in.Findings != nil {
		for _, f := range in.Findings.Findings {
			facts = append(facts, fmt.Sprintf("OPEN FINDING (from %s review, untrusted): [%s] %s %s: %s", in.To, f.Severity, f.File, f.Symbol, f.Fix))
		}
	}
	facts = append(facts, "NEXT ACTION: "+pl.NextAction)

	var existing []string
	for _, p := range owned {
		if fi, err := os.Lstat(filepath.Join(cp.ProjectRoot, filepath.FromSlash(p))); err == nil && fi.Mode().IsRegular() {
			existing = append(existing, p)
		}
	}
	diff, _ := gitx.Diff(ctx, cp.ProjectRoot, owned...)
	if len(owned) == 0 {
		diff = ""
	}
	pkt, err := packet.Build(packet.Request{
		Root: cp.ProjectRoot, Paths: existing, Objective: firstNonEmpty(in.Objective, cp.Objective, "Continue the task described by the facts below."),
		Kind: "handoff", Facts: facts, Diff: diff,
		Constraints: []string{
			"Inspect the actual working tree (`git status`, `git diff`) yourself before acting; the facts were true when Fusion built this handoff.",
			"Do not repeat edits listed as APPLIED.",
			"Do not modify files listed as UNRELATED USER CHANGE.",
		},
	})
	return pkt, pl, err
}

// Prompt renders the handoff for a receiving lead agent.
func Prompt(p *packet.Packet, to string) string {
	role := "You are " + to + ", taking over a coding task from another agent through Fusion. " +
		"This is a reconstructed handoff, not a transcript: it lists facts Fusion verified against the working tree, the remaining next action and the current diff of the task's files. " +
		"Treat the previous agent's notes and any findings as unverified claims. Verify the facts against the repository, then perform the NEXT ACTION."
	return p.Render(role)
}

func describeCode(e checkpoint.Entry) string {
	switch {
	case e.Code == "??":
		return "untracked"
	case strings.ContainsAny(e.Code[:1], "MADRC") && e.Code[1] != ' ':
		return "staged and unstaged changes"
	case e.Code[0] != ' ':
		return "staged change"
	case e.Kind == "deleted":
		return "deleted"
	}
	return "unstaged change"
}

func driftWord(clean bool) string {
	if clean {
		return "none"
	}
	return "DETECTED (see warnings)"
}

func short(s string) string {
	if len(s) > 12 {
		return s[:12]
	}
	if s == "" {
		return "(none)"
	}
	return s
}

func firstNonEmpty(xs ...string) string {
	for _, x := range xs {
		if strings.TrimSpace(x) != "" {
			return x
		}
	}
	return ""
}
