package agent_test

import (
	"context"
	"errors"
	"testing"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/prompt"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/kernel"
)

func TestRegistryCreateRejectsInvalidIDAndCleansUpSession(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	if _, err := h.Load(session.Plugin, kernel.LoadOptions{Config: map[string]any{"dir": root + "/sessions"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Load(prompt.Plugin, kernel.LoadOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Load(llm.Plugin, kernel.LoadOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Load(agent.Plugin, kernel.LoadOptions{Config: map[string]any{"root": root}}); err != nil {
		t.Fatal(err)
	}
	reg := kernel.Use[*agent.Registry](h.Root(), agent.ServiceKey)
	sessions := kernel.Use[*session.Store](h.Root(), session.ServiceKey)

	// Explicit invalid IDs (path traversal / separators) must be rejected before creating any session.
	for _, badID := range []string{"../escape", "a/b", "a\\b", "..", "."} {
		if _, err := reg.Create(agent.Spec{ID: badID, Name: "Bad"}); err == nil {
			t.Fatalf("expected invalid agent id %q to be rejected", badID)
		}
	}
	if got := sessions.List(); len(got) != 0 {
		t.Fatalf("invalid IDs leaked sessions: %+v", got)
	}

	// Mid-create failure (Setup returns error) must clean up the unused session and reservation.
	agent.Setup.Listen(h.Root(), func(_ context.Context, a *agent.Agent) (struct{}, error) {
		if a.ID() == "boom" {
			return struct{}{}, errors.New("setup failed")
		}
		return struct{}{}, nil
	})
	if _, err := reg.Create(agent.Spec{ID: "boom", Name: "Boom"}); err == nil {
		t.Fatal("expected Setup failure")
	}
	for _, m := range sessions.List() {
		if !m.Deleted {
			t.Fatalf("failed Create leaked active session: %+v", m)
		}
	}
	if _, ok := reg.Get("boom"); ok {
		t.Fatal("failed Create left agent registered")
	}
}
