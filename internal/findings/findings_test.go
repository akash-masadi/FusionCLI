package findings

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"fusion/internal/packet"
)

const good = `{"summary":"s","findings":[{"severity":"high","file":"src/a.js","symbol":"paginate","line_start":3,"line_end":3,"evidence":"e","impact":"i","fix":"f","confidence":0.9,"test_suggestion":"t"}]}`

func pkt() *packet.Packet {
	return &packet.Packet{Files: []packet.File{{Path: "src/a.js", StartLine: 1, EndLine: 5, Content: "export function paginate() {}\n"}}}
}

func TestSchemaIsValidJSON(t *testing.T) {
	var v map[string]any
	if err := json.Unmarshal([]byte(Schema), &v); err != nil {
		t.Fatal(err)
	}
}

func TestParseAndVerify(t *testing.T) {
	r, err := Parse([]byte(good))
	if err != nil {
		t.Fatal(err)
	}
	Verify(&r, pkt())
	if !r.Findings[0].VerifiedReference {
		t.Fatalf("expected verified: %+v", r.Findings[0])
	}
	out := Render(r)
	if !strings.Contains(out, "reference verified") || !strings.Contains(out, "src/a.js:3") {
		t.Fatalf("render:\n%s", out)
	}
}

func TestVerifyRejectsBadReferences(t *testing.T) {
	cases := map[string]string{
		`"file":"src/other.js"`: "file not in packet",
		`"symbol":"missingFn"`:  "symbol not found",
		`"line_start":99`:       "line outside",
	}
	for patch, note := range cases {
		raw := good
		switch {
		case strings.HasPrefix(patch, `"file"`):
			raw = strings.Replace(raw, `"file":"src/a.js"`, patch, 1)
		case strings.HasPrefix(patch, `"symbol"`):
			raw = strings.Replace(raw, `"symbol":"paginate"`, patch, 1)
		default:
			raw = strings.Replace(raw, `"line_start":3`, patch, 1)
		}
		r, err := Parse([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		Verify(&r, pkt())
		if r.Findings[0].VerifiedReference || !strings.Contains(r.Findings[0].VerifyNote, note) {
			t.Errorf("%s: %+v", patch, r.Findings[0])
		}
	}
}

func TestParseRejects(t *testing.T) {
	bad := []string{
		`{"summary":"s"}`,
		`{"findings":[]}`,
		`{"summary":"s","findings":[],"extra":1}`,
		strings.Replace(good, `"high"`, `"catastrophic"`, 1),
		strings.Replace(good, `0.9`, `1.5`, 1),
		strings.Replace(good, `"line_start":3`, `"line_start":-1`, 1),
		strings.Replace(good, `"test_suggestion":"t"`, `"test_suggestion":"t","verified_reference":true`, 1),
		`not json`,
		good + `{}`,
	}
	for _, b := range bad {
		if _, err := Parse([]byte(b)); !errors.Is(err, ErrInvalid) {
			t.Errorf("accepted: %s (%v)", b, err)
		}
	}
}

func TestParseSanitizesHostileText(t *testing.T) {
	raw := `{"summary":"\u001b]52;c;ZXZpbA==\u0007hi","findings":[{"severity":"low","file":"src/a.js","symbol":"paginate","line_start":0,"line_end":0,"evidence":"\u202eevil","impact":"i","fix":"f","confidence":0,"test_suggestion":"t"}]}`
	r, err := Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if r.Summary != "hi" || r.Findings[0].Evidence != "evil" {
		t.Fatalf("not sanitized: %q %q", r.Summary, r.Findings[0].Evidence)
	}
}

func TestTooManyFindings(t *testing.T) {
	var items []string
	one := `{"severity":"low","file":"a","symbol":"b","line_start":0,"line_end":0,"evidence":"","impact":"","fix":"","confidence":0,"test_suggestion":""}`
	for i := 0; i < 51; i++ {
		items = append(items, one)
	}
	if _, err := Parse([]byte(`{"summary":"s","findings":[` + strings.Join(items, ",") + `]}`)); err == nil {
		t.Fatal("expected rejection")
	}
}

func FuzzParse(f *testing.F) {
	f.Add([]byte(good))
	f.Add([]byte(`{"summary":"","findings":[]}`))
	f.Fuzz(func(t *testing.T, b []byte) {
		r, err := Parse(b)
		if err != nil {
			return
		}
		for _, x := range r.Findings {
			if _, ok := severities[x.Severity]; !ok {
				t.Fatalf("bad severity accepted %q", x.Severity)
			}
			if strings.ContainsRune(x.Evidence+x.Fix+r.Summary, 0x1b) {
				t.Fatal("ESC survived")
			}
		}
	})
}
