//go:build live

package live

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/features/memory"
	"github.com/hedeqiang/crewbase/kernel"
)

// An edit must supersede contradictory history in the original thread as
// well as carry across to a clean session. No history or file tools.
func TestLocalPersonalMemory(t *testing.T) {
	e, a, obs := localAgent(t)
	for _, spec := range []kernel.Spec{gateway.Plugin, memory.PersonalPlugin, memory.PersonalAPIPlugin} {
		if _, err := e.Host.Load(spec, kernel.LoadOptions{Config: map[string]any{"addr": "127.0.0.1:0", "token": "test"}}); err != nil {
			t.Fatal(err)
		}
	}
	e.Tools.Restrict(a.Ctx(), func(string) bool { return false })
	gw := kernel.Use[*gateway.Gateway](e.Host.Root(), gateway.ServiceKey)
	type shelf struct {
		Items    []struct{ ID string }
		Revision int
	}
	manage := func(body any) shelf {
		t.Helper()
		b, _ := json.Marshal(body)
		method := "GET"
		if body != nil {
			method = "POST"
		}
		r := httptest.NewRequest(method, "/api/memory/personal", bytes.NewReader(b))
		r.Header.Set("Authorization", "Bearer test")
		w := httptest.NewRecorder()
		gw.ServeHTTP(w, r)
		var shelves []shelf
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &shelves) != nil || len(shelves) != 1 {
			t.Fatalf("personal memory HTTP %d", w.Code)
		}
		return shelves[0]
	}
	results := make(chan agentloop.TurnEndEvent, 1)
	agentloop.TurnEnded.Listen(e.Host.Root(), func(ev agentloop.TurnEndEvent) { results <- ev })
	ask := func(session, text, want string) {
		t.Helper()
		_, err := a.Enqueue(agent.Input{Session: session, Text: text, Personal: a.PersonalAudience("desktop", "owner")})
		if err != nil || !agentloop.WaitIdle(a, 90*time.Second) {
			t.Fatalf("personal memory request: %v", err)
		}
		select {
		case ev := <-results:
			if ev.Status != "completed" {
				t.Fatalf("turn failed: %s", ev.Error)
			}
			if want != "" && !strings.Contains(strings.ToUpper(ev.Text), want) {
				t.Fatalf("expected %s, got %q", want, ev.Text)
			}
			t.Logf("model answer %q", ev.Text)
		case <-time.After(5 * time.Second):
			t.Fatal("missing model answer")
		}
	}
	const q = "What is my preferred project label? Answer with the latest label only, or UNKNOWN if unavailable."
	ss := a.Spec().Session
	ask(ss, "I prefer the project label CEDAR71.", "")
	v := manage(nil)
	if len(v.Items) != 1 {
		t.Fatal("explicit preference missing")
	}
	id := v.Items[0].ID
	v = manage(map[string]any{"agent": a.ID(), "revision": v.Revision, "id": id, "action": "edit", "text": "I prefer the project label ORBIT92."})
	ask(ss, q, "ORBIT92")
	ask(newConversation(t, e, a).ID(), q, "ORBIT92")
	manage(map[string]any{"agent": a.ID(), "revision": v.Revision, "id": id, "action": "forget"})
	ask(newConversation(t, e, a).ID(), q, "UNKNOWN")
	obs.mu.Lock()
	defer obs.mu.Unlock()
	prompt := obs.prompts[len(obs.prompts)-1]
	if strings.Contains(prompt, "ORBIT92") || strings.Contains(prompt, "CEDAR71") {
		t.Fatal("forgotten preference reached model")
	}
}
