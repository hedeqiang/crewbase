// Package textutil holds small string helpers shared across packages.
//
// There are deliberately three truncation flavours, because callers budget
// differently:
//
//   - TruncateRunes counts characters (runes). Use it for text shown to people
//     or models where the visible length matters.
//   - TruncateBytes counts bytes but never splits a multi-byte rune. Use it for
//     storage or wire budgets measured in bytes.
//   - FitRunes counts runes and keeps the ellipsis inside the budget, for hard
//     limits such as chat-platform field sizes.
//
// TruncateRunes and TruncateBytes append "…" after the kept prefix (so the
// result may exceed the budget by the ellipsis). All three return s unchanged
// when it already fits. A helper that truncates without an ellipsis, uses a
// different marker, or normalises whitespace first has different semantics and
// should keep its own name in its package.
package textutil

import "unicode/utf8"

// Ellipsis is appended by the Truncate helpers when they cut text.
const Ellipsis = "…"

// TruncateRunes returns s cut to its first n runes followed by Ellipsis, or s
// itself when it has at most n runes. A negative n is treated as 0.
func TruncateRunes(s string, n int) string {
	n = max(n, 0)
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	i := 0
	for k := range s {
		if n == 0 {
			i = k
			break
		}
		n--
	}
	return s[:i] + Ellipsis
}

// FitRunes returns s if it has at most n runes; otherwise its first n-1 runes
// followed by Ellipsis, so the result is exactly n runes. n <= 0 yields "".
func FitRunes(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return TruncateRunes(s, n-1)
}

// TruncateBytes returns s cut to at most n bytes, backed off to a rune
// boundary so no UTF-8 sequence is split, followed by Ellipsis; or s itself
// when len(s) <= n. A negative n is treated as 0.
func TruncateBytes(s string, n int) string {
	n = max(n, 0)
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + Ellipsis
}
