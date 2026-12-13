package memory_test

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/features/audit"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/features/memory"
	"github.com/hedeqiang/crewbase/kernel"
)

func TestVersionsAreScopedAndRejectStaleEdits(t *testing.T) {
	dir := t.TempDir()
	e := newEnv(t, dir, true)
	for _, s := range []kernel.Spec{gateway.Plugin, audit.Plugin, memory.PanelAPIPlugin} {
		if _, err := e.h.Load(s, kernel.LoadOptions{Config: map[string]any{"dir": dir, "addr": "127.0.0.1:0", "token": "test"}}); err != nil {
			t.Fatal(err)
		}
	}
	gw := kernel.Use[*gateway.Gateway](e.h.Root(), gateway.ServiceKey)
	req := func(path string, b map[string]any, want int) []byte {
		raw, _ := json.Marshal(b)
		r := httptest.NewRequest("POST", "/api/memories/"+path, bytes.NewReader(raw))
		r.Header.Set("Authorization", "Bearer test")
		w := httptest.NewRecorder()
		gw.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%d %s", w.Code, w.Body.String())
		}
		return w.Body.Bytes()
	}
	for _, name := range []string{"Alicia", "Ben"} {
		a, err := e.agents.Create(agent.Spec{Name: name})
		if err != nil {
			t.Fatal(err)
		}
		raw, err := e.mem.Add(a.ID(), name)
		if err != nil {
			t.Fatal(err)
		}
		b := map[string]any{"agent": a.ID(), "kind": "memory", "raw": raw, "correction": "same"}
		var edited memory.PanelEntry
		if err = json.Unmarshal(req("wrong", b, 200), &edited); err != nil {
			t.Fatal(err)
		}
		req("wrong", b, 409)
		b["line"], b["raw"] = edited.Line, edited.Raw
		var history []struct{ Text string }
		if err = json.Unmarshal(req("versions", b, 200), &history); err != nil || len(history) != 1 || history[0].Text != name {
			t.Fatal(history, err)
		}
		req("delete", b, 200)
		req("versions", b, 409)
	}
}
