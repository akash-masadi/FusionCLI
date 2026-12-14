// Package redact sanitizes untrusted text before it reaches a terminal or a log.
package redact

import (
	"strings"
	"unicode/utf8"
)

// Terminal removes control sequences that could manipulate a terminal:
// C0 controls (except \n and \t), DEL, C1 controls, ESC-initiated sequences
// (CSI/OSC/DCS...), and Unicode bidirectional overrides. Invalid UTF-8 bytes are
// replaced with U+FFFD.
func Terminal(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			b.WriteRune('�')
			i++
			continue
		}
		if r == 0x1b { // ESC: skip the whole escape sequence
			i += size
			i = skipEscape(s, i)
			continue
		}
		if isDangerous(r) {
			i += size
			continue
		}
		b.WriteRune(r)
		i += size
	}
	return b.String()
}

// skipEscape advances past an escape sequence body starting at i (just after ESC).
func skipEscape(s string, i int) int {
	if i >= len(s) {
		return i
	}
	switch s[i] {
	case '[': // CSI: parameters then a final byte in 0x40-0x7e
		i++
		for i < len(s) && (s[i] < 0x40 || s[i] > 0x7e) {
			i++
		}
		if i < len(s) {
			i++
		}
	case ']', 'P', '^', '_', 'X': // OSC/DCS/PM/APC/SOS: until BEL or ST (ESC \)
		i++
		for i < len(s) {
			if s[i] == 0x07 {
				return i + 1
			}
			if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '\\' {
				return i + 2
			}
			i++
		}
	default:
		i++ // two-character sequence
	}
	return i
}

func isDangerous(r rune) bool {
	switch {
	case r == '\n' || r == '\t':
		return false
	case r < 0x20 || r == 0x7f:
		return true
	case r >= 0x80 && r <= 0x9f:
		return true
	case r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069, r == 0x200e, r == 0x200f, r == 0x061c:
		return true
	}
	return false
}

// Truncate shortens s to at most n runes, appending an ellipsis when cut.
func Truncate(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	runes := []rune(s)
	return string(runes[:n]) + "…"
}

// OneLine sanitizes s for single-line display and truncates it.
func OneLine(s string, n int) string {
	s = Terminal(s)
	s = strings.Join(strings.Fields(s), " ")
	return Truncate(s, n)
}
