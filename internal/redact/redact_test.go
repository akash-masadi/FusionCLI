package redact

import "testing"

func TestTerminal(t *testing.T) {
	cases := map[string]string{
		"plain text\n":                     "plain text\n",
		"\x1b[31mred\x1b[0m":               "red",
		"osc\x1b]52;c;ZXZpbA==\x07after":   "oscafter",
		"osc-st\x1b]8;;http://x\x1b\\link": "osc-stlink",
		"bell\x07 null\x00 del\x7f":        "bell null del",
		"c1\u009bcsi":                      "c1csi",
		"bidi\u202eevil\u2066x":                      "bidievilx",
		"tab\tok":                          "tab\tok",
		"bad\xffutf8":                      "bad�utf8",
		"trailing esc\x1b":                 "trailing esc",
		"unterminated osc \x1b]0;title":    "unterminated osc ",
	}
	for in, want := range cases {
		if got := Terminal(in); got != want {
			t.Errorf("Terminal(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestOneLineTruncate(t *testing.T) {
	if got := OneLine("a\n b\t\tc", 10); got != "a b c" {
		t.Fatalf("got %q", got)
	}
	if got := Truncate("héllo wörld", 5); got != "héllo…" {
		t.Fatalf("got %q", got)
	}
}

func FuzzTerminal(f *testing.F) {
	f.Add("\x1b[1m\x1b]0;x\x07ok\u202e")
	f.Fuzz(func(t *testing.T, s string) {
		out := Terminal(s)
		for _, r := range out {
			if r == 0x1b || (r < 0x20 && r != '\n' && r != '\t') || (r >= 0x80 && r <= 0x9f) || (r >= 0x202a && r <= 0x202e) {
				t.Fatalf("dangerous rune %U survived in %q", r, out)
			}
		}
	})
}
