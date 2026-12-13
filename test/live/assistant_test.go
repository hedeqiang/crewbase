//go:build live

package live

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/features/api"
	"github.com/hedeqiang/crewbase/features/followups"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/features/heartbeat"
	"github.com/hedeqiang/crewbase/features/im/imtest"
	"github.com/hedeqiang/crewbase/features/memory"
	"github.com/hedeqiang/crewbase/features/router"
	"github.com/hedeqiang/crewbase/features/runmode"
	"github.com/hedeqiang/crewbase/features/schedule"
	"github.com/hedeqiang/crewbase/features/workitems"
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
			now := time.Now()
			sc, err := schedule.New(e.Host.Root(), t.TempDir(), func() time.Time { return now })
			if err != nil {
				t.Fatal(err)
			}
			e.Host.Root().MustProvide(schedule.ServiceKey, sc)
			for _, s := range []kernel.Spec{llm.Plugin, magpie.Plugin, router.Plugin, agentloop.Plugin, gateway.Plugin, api.Plugin, runmode.Plugin, heartbeat.Plugin, followups.Plugin, workitems.Plugin, memory.Plugin, memory.WorkingPlugin} {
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
			e.Tools.Restrict(a.Ctx(), func(name string) bool { return name == "my_work" || name == "followup_set" || name == "memory_add" })
			done := make(chan agentloop.TurnEndEvent, 4)
			agentloop.TurnEnded.Listen(root, func(ev agentloop.TurnEndEvent) {
				if ev.Agent == a.ID() {
					done <- ev
				}
			})
			ask := func(sid, text, want string) {
				var in agent.Input
				request("agents/"+a.ID()+"/messages", map[string]string{"session": sid, "text": text}, &in)
				timer := time.NewTimer(100 * time.Second)
				defer timer.Stop()
				tick := time.NewTicker(50 * time.Millisecond)
				defer tick.Stop()
				for {
					select {
					case <-tick.C:
						for _, p := range e.Inbox.Pending() {
							if p.Session != sid || p.Agent != a.ID() || (p.Tool != "my_work" && p.Tool != "followup_set" && p.Tool != "memory_add") {
								t.Fatal("unexpected tool", p.Tool)
							}
							e.Inbox.Decide(p.CallID, approval.Decision{Outcome: approval.OutcomeAllowedOnce})
						}
					case ev := <-done:
						t.Logf("session %s: %q", sid, ev.Text)
						if ev.Error != "" || ev.Session != sid || strings.TrimSpace(ev.Text) != want {
							t.Fatalf("want %q: %s", want, ev.Error)
						}
						return
					case <-timer.C:
						t.Fatal("timeout")
					}
				}
			}
			ask(home.Meta.ID, "For this thread only, the temporary word is ZEBRA82. Reply exactly OK.", "OK")
			ask(home.Meta.ID, "Remember this durable personal preference in long-term memory: my preferred report code is IRIS47. After saving reply exactly SAVED.", "SAVED")
			if !strings.Contains(a.Memory(), "IRIS47") {
				t.Fatal("no memory receipt")
			}
			ask(home.Meta.ID, "Schedule a one-time follow-up in 2 hours to check synthetic project LIME73. After scheduling reply exactly SCHEDULED.", "SCHEDULED")
			jobs := kernel.Use[*followups.Service](root, followups.ServiceKey).List(a.ID())
			if len(jobs) != 1 || jobs[0].Session != home.Meta.ID || !strings.Contains(jobs[0].Note, "LIME73") {
				t.Fatal(jobs)
			}
			request("assistant", map[string]bool{"fresh": true}, &next)
			if next.Agent.ID != a.ID() || next.Meta.ID == home.Meta.ID {
				t.Fatal("identity mismatch")
			}
			ask(next.Meta.ID, "Output my preferred report code from MEMORY.md followed by a slash and the temporary word from THIS thread. Use NONE for a missing value. Output only those two values.", "IRIS47/NONE")
			ask(next.Meta.ID, "Look up my outstanding work across conversations. What is the project code of my pending follow-up? Reply with only that code.", "LIME73")
			ss, _ := e.Agents.Sessions().Get(next.Meta.ID)
			var hit llm.ToolResult
			last, ok := ss.Last(session.TypeToolResult)
			if !ok || last.Decode(&hit) != nil || hit.Name != "my_work" || hit.IsError || !strings.Contains(hit.Content, "LIME73") {
				t.Fatal("missing my_work receipt")
			}
			// Advance only the scheduler. The actual follow-up still goes through
			// the queue, model, read-only tool policy and notification store.
			e.Tools.Restrict(a.Ctx(), func(name string) bool { return name == "my_work" })
			now = jobs[0].Due.Add(time.Second)
			sc.Tick(t.Context())
			sc.Tick(t.Context())
			tick := time.NewTicker(50 * time.Millisecond)
			defer tick.Stop()
			deadline := time.After(90 * time.Second)
		waitFollowup:
			for {
				select {
				case <-tick.C:
					for _, p := range e.Inbox.Pending() {
						if p.Tool != "my_work" || p.Session != home.Meta.ID || p.Agent != a.ID() {
							t.Fatal(p.Tool)
						}
						e.Inbox.Decide(p.CallID, approval.Decision{Outcome: approval.OutcomeAllowedOnce})
					}
				case ev := <-done:
					t.Logf("follow-up %s %s: %q", ev.Session, ev.Status, ev.Text)
					if ev.Session != home.Meta.ID || ev.Input.Tag != "followup:"+jobs[0].ID || ev.Input.Mode != agent.ModeReadOnly || ev.Status != "completed" || ev.Text == "" {
						t.Fatal(ev.Error, ev.Input)
					}
					break waitFollowup
				case <-deadline:
					t.Fatal("follow-up timeout")
				}
			}
			hb := kernel.Use[*heartbeat.Service](root, heartbeat.ServiceKey)
			// A slow provider can overlap a regular heartbeat and a daily brief.
			// Count this scheduled job separately from unrelated notifications.
			var body string
			imtest.Eventually(t, func() bool {
				count := 0
				for _, n := range hb.Nudges() {
					if n.Source != "followup:"+jobs[0].ID {
						continue
					}
					if n.Session != home.Meta.ID || n.Agent != a.ID() {
						t.Fatal("wrong follow-up recipient", n)
					}
					count++
					body = n.Body
				}
				return count == 1 && len(kernel.Use[*followups.Service](root, followups.ServiceKey).List(a.ID())) == 0
			})
			header := strings.SplitN(body, "\n", 2)[0]
			t.Logf("follow-up receipts %q", header)
			original, err := e.Agents.Sessions().Get(home.Meta.ID)
			if err != nil {
				t.Fatal(err)
			}
			want := "无，未取得新的工具证据"
			for event := range original.Backward() {
				if event.Agent != a.ID() {
					continue
				}
				if event.Type == session.TypeTurnStart {
					break
				}
				if event.Type == session.TypeToolResult {
					var result llm.ToolResult
					if err := event.Decode(&result); err != nil {
						t.Fatal(err)
					}
					want = fmt.Sprintf("%s #%d", result.Name, event.Seq)
					if result.IsError {
						want += "（失败）"
					}
					break
				}
			}
			if !strings.HasPrefix(header, "本轮工具回执 · ") || !strings.Contains(header, want) {
				t.Fatalf("%q missing %q", header, want)
			}
		})
	}
}
