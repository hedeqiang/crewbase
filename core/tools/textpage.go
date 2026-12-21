package tools

import (
	"fmt"
	"unicode/utf8"
)

// TextPage returns one 1-based page, never splitting a UTF-8 rune. It uses
// the same estimate as llm.EstimateTokens (4 ASCII bytes or 1 other rune
// per token). Advancing from the start avoids byte offsets guessed by models.
func TextPage(s string, page, tokens int) (string, bool, error) {
	if page < 1 || tokens < 1 {
		return "", false, fmt.Errorf("page and token budget must be positive")
	}
	for i := 1; ; i++ {
		cut, ascii, other := 0, 0, 0
		for cut < len(s) {
			r, size := utf8.DecodeRuneInString(s[cut:])
			if r < utf8.RuneSelf {
				ascii++
			} else {
				other++
			}
			if (ascii+3)/4+other > tokens {
				break
			}
			cut += size
		}
		if i == page {
			return s[:cut], cut < len(s), nil
		}
		if cut == len(s) {
			return "", false, fmt.Errorf("no page %d (last page %d)", page, i)
		}
		s = s[cut:]
	}
}
