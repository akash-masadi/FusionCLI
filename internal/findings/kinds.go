package findings

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"fusion/internal/redact"
)

// OpinionSchema is used for debate proposals and critiques: both agents get
// the same frozen input and answer in the same shape so positions compare.
const OpinionSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["position", "assumptions", "risks", "complexity", "evidence", "disagreements", "test_to_settle", "confidence"],
  "properties": {
    "position": {"type": "string", "description": "Your recommended approach or answer, in a short paragraph."},
    "assumptions": {"type": "array", "maxItems": 12, "items": {"type": "string"}},
    "risks": {"type": "array", "maxItems": 12, "items": {"type": "string"}},
    "complexity": {"type": "string", "enum": ["low", "medium", "high"]},
    "evidence": {"type": "array", "maxItems": 12, "items": {"type": "string"}, "description": "Concrete references to the provided excerpts (file:line) or well-known facts."},
    "disagreements": {"type": "array", "maxItems": 12, "items": {"type": "string"}, "description": "Points where you disagree with the other proposal (critique round only; empty otherwise)."},
    "test_to_settle": {"type": "string", "description": "A reproducible test or measurement that would settle the main uncertainty."},
    "confidence": {"type": "number", "minimum": 0, "maximum": 1}
  }
}`

// Opinion is a parsed proposal or critique.
type Opinion struct {
	Position      string   `json:"position"`
	Assumptions   []string `json:"assumptions"`
	Risks         []string `json:"risks"`
	Complexity    string   `json:"complexity"`
	Evidence      []string `json:"evidence"`
	Disagreements []string `json:"disagreements"`
	TestToSettle  string   `json:"test_to_settle"`
	Confidence    float64  `json:"confidence"`
}

// ParseOpinion strictly decodes and sanitizes an opinion.
func ParseOpinion(raw []byte) (Opinion, error) {
	var o Opinion
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&o); err != nil {
		return o, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	switch o.Complexity {
	case "low", "medium", "high":
	default:
		return o, fmt.Errorf("%w: complexity %q", ErrInvalid, redact.OneLine(o.Complexity, 20))
	}
	if o.Confidence < 0 || o.Confidence > 1 {
		return o, fmt.Errorf("%w: confidence out of range", ErrInvalid)
	}
	o.Position, o.TestToSettle = clean(o.Position), clean(o.TestToSettle)
	for _, l := range []*[]string{&o.Assumptions, &o.Risks, &o.Evidence, &o.Disagreements} {
		if len(*l) > 12 {
			*l = (*l)[:12]
		}
		for i := range *l {
			(*l)[i] = redact.Truncate(redact.Terminal((*l)[i]), 600)
		}
	}
	return o, nil
}

// ChangeSchema is the report a write worker returns after editing a worktree.
// Fusion never trusts it: the actual changes are read from git.
const ChangeSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["summary", "files_changed", "notes", "tests_to_run"],
  "properties": {
    "summary": {"type": "string"},
    "files_changed": {"type": "array", "maxItems": 50, "items": {"type": "string"}},
    "notes": {"type": "string", "description": "Assumptions, open questions or anything the reviewer must check."},
    "tests_to_run": {"type": "array", "maxItems": 10, "items": {"type": "string"}}
  }
}`

// ChangeReport is a write worker's (untrusted) self-report.
type ChangeReport struct {
	Summary      string   `json:"summary"`
	FilesChanged []string `json:"files_changed"`
	Notes        string   `json:"notes"`
	TestsToRun   []string `json:"tests_to_run"`
}

// ParseChange strictly decodes a change report.
func ParseChange(raw []byte) (ChangeReport, error) {
	var c ChangeReport
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return c, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	c.Summary, c.Notes = clean(c.Summary), clean(c.Notes)
	for i := range c.FilesChanged {
		c.FilesChanged[i] = redact.OneLine(c.FilesChanged[i], 300)
	}
	for i := range c.TestsToRun {
		c.TestsToRun[i] = redact.OneLine(c.TestsToRun[i], 300)
	}
	return c, nil
}

// SchemaFor returns the result schema for a task kind.
func SchemaFor(kind string) string {
	switch kind {
	case "proposal", "critique":
		return OpinionSchema
	case "change":
		return ChangeSchema
	}
	return Schema
}

// RenderOpinion formats an opinion for humans.
func RenderOpinion(agent string, o Opinion) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[%s] (complexity %s, confidence %.2f)\n  position: %s\n", agent, o.Complexity, o.Confidence, o.Position)
	list := func(name string, xs []string) {
		if len(xs) == 0 {
			return
		}
		fmt.Fprintf(&b, "  %s:\n", name)
		for _, x := range xs {
			fmt.Fprintf(&b, "    - %s\n", x)
		}
	}
	list("assumptions", o.Assumptions)
	list("risks", o.Risks)
	list("evidence", o.Evidence)
	list("disagreements", o.Disagreements)
	if o.TestToSettle != "" {
		fmt.Fprintf(&b, "  test to settle: %s\n", o.TestToSettle)
	}
	return b.String()
}
