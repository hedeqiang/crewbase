package api_test

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/kernel"
)

func TestSSHSocketRejectsUnboundClientsBeforeUpgrade(t *testing.T) {
	base, h := start(t)
	do(t, base, tok, http.MethodPost, "/api/agents", map[string]any{"name": "Kai"})
	a, _ := kernel.Use[*agent.Registry](h.Root(), agent.ServiceKey).Get("kai")
	ss, err := a.Session()
	if err != nil {
		t.Fatal(err)
	}
	path := "/ws/ssh-terminal?agent=kai&remote=expired&session=" + url.QueryEscape(ss.ID()) + "&terminal="
	for _, tc := range []struct {
		token, slot string
		status      int
	}{
		{"", "1", 401},
		{"mobile-token-xxxxxxxxxxxxxxxxxxxxxxxx", "1", 403},
		{tok, "unknown", 404},
		{tok, "1", 409},
		{tok, "agent", 409},
	} {
		code, _ := do(t, base, tc.token, http.MethodGet, path+tc.slot, nil)
		if code != tc.status {
			t.Errorf("slot %s: got %d, want %d", tc.slot, code, tc.status)
		}
	}
}
