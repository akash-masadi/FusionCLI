// Package findings defines the structured result workers must return, parses it
// strictly and verifies every reference against the frozen packet.
package findings

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"fusion/internal/packet"
	"fusion/internal/redact"
)

// Schema is the JSON Schema given to workers (Claude --json-schema, Codex
// --output-schema). Every property is required and additionalProperties is
// false so it is valid in OpenAI strict mode.
const Schema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["summary", "findings"],
  "properties": {
    "summary": {"type": "string", "description": "One-paragraph overall assessment."},
    "findings": {
      "type": "array",
      "maxItems": 50,
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["severity", "file", "symbol", "line_start", "line_end", "evidence", "impact", "fix", "confidence", "test_suggestion"],
        "properties": {
          "severity": {"type": "string", "enum": ["critical", "high", "medium", "low", "info"]},
          "file": {"type": "string", "description": "Path exactly as given in the FILE fence."},
          "symbol": {"type": "string", "description": "Function, method, class or variable name that appears in the file."},
          "line_start": {"type": "integer", "description": "First relevant line number from the N| prefix, or 0 if unknown."},
          "line_end": {"type": "integer"},
          "evidence": {"type": "string", "description": "Quote or precise description of the offending code."},
          "impact": {"type": "string"},
          "fix": {"type": "string", "description": "Concrete proposed change. Do not apply it."},
          "confidence": {"type": "number", "minimum": 0, "maximum": 1},
          "test_suggestion": {"type": "string", "description": "A test that would fail before and pass after the fix."}
        }
      }
    }
  }
}`

// Limits for untrusted text fields.
const (
	maxField    = 4000
	maxFindings = 50
)

var severities = map[string]int{"critical": 0, "high": 1, "medium": 2, "low": 3, "info": 4}

// Finding is one structured finding. VerifiedReference/VerifyNote are set by
// Fusion, never by the worker.
type Finding struct {
	Severity          string  `json:"severity"`
	File              string  `json:"file"`
	Symbol            string  `json:"symbol"`
	LineStart         int     `json:"line_start"`
	LineEnd           int     `json:"line_end"`
	Evidence          string  `json:"evidence"`
	Impact            string  `json:"impact"`
	Fix               string  `json:"fix"`
	Confidence        float64 `json:"confidence"`
	TestSuggestion    string  `json:"test_suggestion"`
	VerifiedReference bool    `json:"verified_reference"`
	VerifyNote        string  `json:"verify_note,omitempty"`
}

// Result is a parsed worker result.
type Result struct {
	Summary  string    `json:"summary"`
	Findings []Finding `json:"findings"`
}

// wire mirrors the schema exactly so unknown fields are rejected.
type wireFinding struct {
	Severity       string  `json:"severity"`
	File           string  `json:"file"`
	Symbol         string  `json:"symbol"`
	LineStart      int     `json:"line_start"`
	LineEnd        int     `json:"line_end"`
	Evidence       string  `json:"evidence"`
	Impact         string  `json:"impact"`
	Fix            string  `json:"fix"`
	Confidence     float64 `json:"confidence"`
	TestSuggestion string  `json:"test_suggestion"`
}

type wireResult struct {
	Summary  *string       `json:"summary"`
	Findings []wireFinding `json:"findings"`
}

// ErrInvalid wraps every validation failure.
var ErrInvalid = errors.New("invalid structured result")

// Parse strictly decodes and validates a worker result.
func Parse(raw []byte) (Result, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var w wireResult
	if err := dec.Decode(&w); err != nil {
		return Result{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if dec.More() {
		return Result{}, fmt.Errorf("%w: trailing data", ErrInvalid)
	}
	if w.Summary == nil {
		return Result{}, fmt.Errorf("%w: missing summary", ErrInvalid)
	}
	if w.Findings == nil {
		return Result{}, fmt.Errorf("%w: missing findings", ErrInvalid)
	}
	if len(w.Findings) > maxFindings {
		return Result{}, fmt.Errorf("%w: too many findings (%d)", ErrInvalid, len(w.Findings))
	}
	r := Result{Summary: clean(*w.Summary)}
	for i, f := range w.Findings {
		if _, ok := severities[f.Severity]; !ok {
			return Result{}, fmt.Errorf("%w: finding %d: unknown severity %q", ErrInvalid, i, redact.OneLine(f.Severity, 40))
		}
		if f.Confidence < 0 || f.Confidence > 1 {
			return Result{}, fmt.Errorf("%w: finding %d: confidence out of range", ErrInvalid, i)
		}
		if f.LineStart < 0 || f.LineEnd < 0 {
			return Result{}, fmt.Errorf("%w: finding %d: negative line", ErrInvalid, i)
		}
		r.Findings = append(r.Findings, Finding{
			Severity: f.Severity, File: clean(f.File), Symbol: clean(f.Symbol),
			LineStart: f.LineStart, LineEnd: f.LineEnd,
			Evidence: clean(f.Evidence), Impact: clean(f.Impact), Fix: clean(f.Fix),
			Confidence: f.Confidence, TestSuggestion: clean(f.TestSuggestion),
		})
	}
	return r, nil
}

func clean(s string) string { return redact.Truncate(redact.Terminal(s), maxField) }

// Verify checks each finding's file, symbol and lines against the packet.
// A finding is verified only if the file was in the packet, the symbol occurs
// in its content, and the line range lies within the included lines.
func Verify(r *Result, p *packet.Packet) {
	for i := range r.Findings {
		f := &r.Findings[i]
		pf, ok := p.FileByPath(f.File)
		if !ok {
			if p.Diff != "" && f.File != "" && strings.Contains(p.Diff, f.File) {
				f.VerifiedReference = f.Symbol != "" && strings.Contains(p.Diff, f.Symbol)
				f.VerifyNote = "referenced via diff"
				if !f.VerifiedReference {
					f.VerifyNote = "symbol not found in diff"
				}
				continue
			}
			f.VerifyNote = "file not in packet"
			continue
		}
		if f.Symbol == "" || !strings.Contains(pf.Content, f.Symbol) {
			f.VerifyNote = "symbol not found in file"
			continue
		}
		if f.LineStart != 0 && (f.LineStart < pf.StartLine || f.LineStart > pf.EndLine) {
			f.VerifyNote = "line outside included range"
			continue
		}
		f.VerifiedReference = true
	}
}

// Render formats a result for humans.
func Render(r Result) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Summary: %s\n", r.Summary)
	if len(r.Findings) == 0 {
		b.WriteString("No findings.\n")
	}
	for i, f := range r.Findings {
		mark := "unverified"
		if f.VerifiedReference {
			mark = "reference verified"
		} else if f.VerifyNote != "" {
			mark = "unverified: " + f.VerifyNote
		}
		loc := f.File
		if f.LineStart > 0 {
			loc = fmt.Sprintf("%s:%d", f.File, f.LineStart)
			if f.LineEnd > f.LineStart {
				loc += fmt.Sprintf("-%d", f.LineEnd)
			}
		}
		fmt.Fprintf(&b, "\n%d. [%s] %s  %s  (confidence %.2f, %s)\n", i+1, strings.ToUpper(f.Severity), loc, f.Symbol, f.Confidence, mark)
		fmt.Fprintf(&b, "   evidence: %s\n   impact:   %s\n   fix:      %s\n   test:     %s\n", f.Evidence, f.Impact, f.Fix, f.TestSuggestion)
	}
	return b.String()
}
