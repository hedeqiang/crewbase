package redact

import (
	"strings"
	"testing"
)

func TestHoldbackEverySplit(t *testing.T) {
	secrets := []string{"aaaaab", "aabababa", "prefix-shared", "prefix-shared-longer", "测试密钥", strings.Repeat("x", 300)}
	for _, v := range secrets {
		for i := 0; i <= len(v); i++ {
			s := "ordinary text " + v[:i]
			want := 0
			if loc := streamTailRe.FindStringIndex(s); loc != nil {
				want = loc[1] - loc[0]
			}
			for _, candidate := range secrets {
				for n := 1; n < len(candidate) && n <= maxStreamHold; n++ {
					if strings.HasSuffix(s, candidate[:n]) {
						want = max(want, n)
					}
				}
			}
			if got := holdbackLen(s, secrets); got != want {
				t.Fatalf("split at byte %d: held %d bytes, want %d", i, got, want)
			}
		}
	}
}
