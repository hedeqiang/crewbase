package textutil

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTruncateRunes(t *testing.T) {
	cases := []struct {
		s    string
		n    int
		want string
	}{
		{"", 0, ""},
		{"", 5, ""},
		{"abc", 3, "abc"},
		{"abc", 5, "abc"},
		{"abcdef", 3, "abc…"},
		{"abc", 0, "…"},
		{"abc", -1, "…"},
		{"你好世界", 2, "你好…"},
		{"你好世界", 4, "你好世界"},
		{"a😀b", 2, "a😀…"},
	}
	for _, c := range cases {
		if got := TruncateRunes(c.s, c.n); got != c.want {
			t.Errorf("TruncateRunes(%q, %d) = %q, want %q", c.s, c.n, got, c.want)
		}
	}
	long := strings.Repeat("你好", 150)
	got := TruncateRunes(long, 200)
	if utf8.RuneCountInString(got) != 201 || !utf8.ValidString(got) {
		t.Fatalf("long: %d runes, valid=%v", utf8.RuneCountInString(got), utf8.ValidString(got))
	}
}

func TestFitRunes(t *testing.T) {
	cases := []struct {
		s    string
		n    int
		want string
	}{
		{"abc", 0, ""},
		{"abc", -1, ""},
		{"", 3, ""},
		{"abc", 3, "abc"},
		{"abcd", 3, "ab…"},
		{"abcd", 1, "…"},
		{"你好世界", 3, "你好…"},
	}
	for _, c := range cases {
		if got := FitRunes(c.s, c.n); got != c.want {
			t.Errorf("FitRunes(%q, %d) = %q, want %q", c.s, c.n, got, c.want)
		}
	}
}

func TestTruncateBytes(t *testing.T) {
	cases := []struct {
		s    string
		n    int
		want string
	}{
		{"", 0, ""},
		{"abc", 3, "abc"},
		{"abcdef", 3, "abc…"},
		{"abc", 0, "…"},
		{"abc", -2, "…"},
		// "你" is 3 bytes: a 4- or 5-byte budget keeps only the first rune.
		{"你好", 4, "你…"},
		{"你好", 5, "你…"},
		{"你好", 6, "你好"},
		{"你好", 2, "…"},
	}
	for _, c := range cases {
		got := TruncateBytes(c.s, c.n)
		if got != c.want {
			t.Errorf("TruncateBytes(%q, %d) = %q, want %q", c.s, c.n, got, c.want)
		}
		if !utf8.ValidString(got) {
			t.Errorf("TruncateBytes(%q, %d) produced invalid UTF-8", c.s, c.n)
		}
	}
}
