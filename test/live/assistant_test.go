//go:build live

package live

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/features/api"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/features/im/imtest"
	"github.com/hedeqiang/crewbase/features/memory"
	"github.com/hedeqiang/crewbase/features/router"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/llm/magpie"
)

// Explicit opt-in: the loopback gateway may forward these synthetic
// prompts to hosted providers. Never read the user's Crewbase workspace.
func TestMagpieAssistant(t *testing.T) {
	models := os.Getenv("CREWBASE_MAGPIE_TEST_MODELS")
	if models == "" {
		t.Skip("set CREWBASE_MAGPIE_TEST_MODELS to comma-separated gateway IDs")
	}
	for _, model := range strings.Split(models, ",") {
		t.Run(model, func(t *testing.T) {
			e := imtest.New(t)
			for _, s := range []kernel.Spec{llm.Plugin, magpie.Plugin, router.Plugin, agentloop.Plugin, gateway.Plugin, api.Plugin, memory.Plugin, memory.WorkingPlugin} {
				cfg := map[string]any{"root": t.TempDir(), "dir": t.TempDir(), "addr": "127.0.0.1:0", "token": "test", "rescanInterval": "0"}
				if _, err := e.Host.Load(s, kernel.LoadOptions{Config: cfg}); err != nil {
					t.Fatal(err)
				}
			}
			root := e.Host.Root()
			gw := kernel.Use[*gateway.Gateway](root, gateway.ServiceKey)
			request := func(path string, b any, out any) {
				data, _ := json.Marshal(b)
				r := httptest.NewRequest("POST", "/api/"+path, bytes.NewReader(data))
				r.Header.Set("Authorization", "Bearer test")
				w := httptest.NewRecorder()
				gw.ServeHTTP(w, r)
				if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), out) != nil {
					t.Fatal(w.Code, w.Body.String())
				}
			}
			var home, next struct {
				Agent api.AgentView
				Meta  session.Meta
			}
			request("assistant", map[string]bool{}, &home)
			a, ok := e.Agents.Get(home.Agent.ID)
			if !ok || a.Spec().Kind != agent.KindAssistant {
				t.Fatal(home)
			}
			if err := a.Update(func(s *agent.Spec) { s.Models = []llm.ModelRef{{Provider: "magpie", Model: model}} }); err != nil {
				t.Fatal(err)
			}
			e.Tools.Restrict(a.Ctx(), func(string) bool { return false })
			done := make(chan agentloop.TurnEndEvent, 4)
			agentloop.TurnEnded.Listen(root, func(ev agentloop.TurnEndEvent) {
				if ev.Agent == a.ID() {
					done <- ev
				}
			})
			ask := func(sid, text, want string) {
				var in agent.Input
				request("agents/"+a.ID()+"/messages", map[string]string{"session": sid, "text": text}, &in)
				select {
				case ev := <-done:
					t.Logf("session %s: %q", sid, ev.Text)
					if ev.Error != "" || ev.Session != sid || strings.TrimSpace(ev.Text) != want {
						t.Fatalf("want %q: %s", want, ev.Error)
					}
				case <-time.After(100 * time.Second):
					t.Fatal("timeout")
				}
			}
			ask(home.Meta.ID, "For this thread only, the temporary word is ZEBRA82. Reply exactly OK.", "OK")
			if _, err := kernel.Use[*memory.Store](root, memory.ServiceKey).Add(a.ID(), "My preferred report code is IRIS47."); err != nil {
				t.Fatal(err)
			}
			request("assistant", map[string]bool{"fresh": true}, &next)
			if next.Agent.ID != a.ID() || next.Meta.ID == home.Meta.ID {
				t.Fatal("identity mismatch")
			}
			ask(next.Meta.ID, "Output my preferred report code from MEMORY.md followed by a slash and the temporary word from THIS thread. Use NONE for a missing value. Output only those two values.", "IRIS47/NONE")
		})
	}
}
