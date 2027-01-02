package redact

import (
	"strings"
	"testing"
)

func TestHoldbackEverySplit(t *testing.T) {
	secrets := []string{"aaaaab", "aabababa", "prefix-shared", "prefix-shared-longer", "测试密钥", strings.Repeat("x", 300)}
	for _, usePatterns := range []bool{false, true} {
		for _, v := range secrets {
			for i := 0; i <= len(v); i++ {
				s := "ordinary text " + v[:i]
				want := 0
				if usePatterns {
					if loc := streamTailRe.FindStringIndex(s); loc != nil {
						want = min(loc[1]-loc[0], maxStreamHold)
					}
				}
				for _, candidate := range secrets {
					for n := 1; n < len(candidate) && n <= maxKnownStreamHold; n++ {
						if strings.HasSuffix(s, candidate[:n]) {
							want = max(want, n)
						}
					}
				}
				if got := holdbackLenMode(s, secrets, usePatterns); got != want {
					t.Fatalf("usePatterns=%v split at byte %d: held %d bytes, want %d", usePatterns, i, got, want)
				}
			}
		}
	}

	// Verify exact-known-secret mode (usePatterns=false) never holds back
	// broad regex prefixes (zero false holdback / zero streaming jitter).
	for _, sample := range []string{
		"Consider Bear",
		"Final answer ---",
		"example key sk-proj-abc123",
		"-----BEGIN RSA PRI",
	} {
		if got := holdbackLenMode(sample, secrets, false); got != 0 {
			t.Fatalf("usePatterns=false unexpectedly held %d bytes for %q", got, sample)
		}
	}

	// Verify maxKnownStreamHold caps pathological oversized secrets.
	huge := strings.Repeat("z", maxKnownStreamHold+50)
	sample := "lead " + huge[:maxKnownStreamHold+20]
	if got := holdbackLenMode(sample, []string{huge}, false); got != maxKnownStreamHold {
		t.Fatalf("oversized secret hold = %d, want %d", got, maxKnownStreamHold)
	}
}
