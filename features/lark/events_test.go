package lark

import (
	"fmt"
	"testing"
)

func TestEventDecision(t *testing.T) {
	for _, tc := range []struct{ name, status, check, want string }{
		{"subscribed", "ready", "ok", "ready"},
		{"unpublished", "blocked", "blocked", "missing"},
		{"other failure", "blocked", "ok", "blocked"},
		{"unrecognized", "unexpected", "ok", "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := fmt.Sprintf(`{"ok":true,"dry_run":true,"data":{"decision":{"event_key":"card.action.trigger","identity":"bot","status":%q,"preconditions":[{"name":"console_event_published","status":%q}]}}}`, tc.status, tc.check)
			if got := eventDecision("card.action.trigger", raw); got != tc.want {
				t.Fatalf("got %s, want %s", got, tc.want)
			}
			if got := eventDecision("im.message.receive_v1", raw); got != "unknown" {
				t.Fatalf("wrong event got %s", got)
			}
		})
	}
	if eventDecision("card.action.trigger", "unsupported flag") != "unknown" {
		t.Fatal("legacy CLI treated as ready")
	}
}
