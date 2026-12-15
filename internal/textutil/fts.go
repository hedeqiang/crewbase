package textutil

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// FTSQuery turns free text into a safe FTS5 query: every word becomes a
// quoted term, joined with AND (or OR).
func FTSQuery(q, op string) string {
	words := strings.FieldsFunc(q, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) && r != '_' })
	return quoteTerms(words, op, false)
}

// HasCJK reports whether s contains Han, Hiragana, Katakana or Hangul.
func HasCJK(s string) bool {
	for _, r := range s {
		if unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul) {
			return true
		}
	}
	return false
}

// TrigramQuery turns q into a trigram FTS5 query (quoted substrings joined
// with op), or "" when a term is shorter than three characters (trigrams
// cannot match it; the substring fallback does).
func TrigramQuery(q, op string) string {
	words := strings.FieldsFunc(q, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsPunct(r) && r != '_' && r != '-' || unicode.IsSymbol(r)
	})
	return quoteTerms(words, op, true)
}

func quoteTerms(words []string, op string, trigram bool) string {
	terms := make([]string, 0, len(words))
	for _, w := range words {
		if trigram && utf8.RuneCountInString(w) < 3 {
			return ""
		}
		terms = append(terms, `"`+strings.ReplaceAll(w, `"`, `""`)+`"`)
	}
	return strings.Join(terms, " "+op+" ")
}
