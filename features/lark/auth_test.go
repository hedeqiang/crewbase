package lark

import "testing"

func TestAuthStatusUserScopeCounts(t *testing.T) {
	for _, tc := range []struct {
		name, raw string
		want      int
	}{
		{"nested user", `{"identity":"user","identities":{"user":{"available":true,"scope":"im:chat:read   im:resource"},"bot":{"available":true,"scope":"im:message"}}}`, 2},
		{"wrapped array", `{"data":{"identity":"user","identities":{"user":{"scopes":["im:chat:read"]}}}}`, 1},
		{"legacy", `{"scopes":["a","b"],"identities":{"user":{"scope":"a"}}}`, 2},
		{"bot only", `{"identity":"bot","identities":{"bot":{"scope":"im:message"}}}`, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := parseAuthStatus(tc.raw, "").ScopesCount; got != tc.want {
				t.Fatalf("got %d scopes, want %d", got, tc.want)
			}
		})
	}
}
