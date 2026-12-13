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
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/features/audit"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/features/memory"
	"github.com/hedeqiang/crewbase/kernel"
)

func TestLocalMemory(t *testing.T) {
	checkRecall(t, "The user prefers blue. Favorite color: blue.", "The user prefers green. Favorite color: green.", "blue", "green", "What is my favorite color? Use the preference from MEMORY.md. Answer in one word.")
}

func TestLocalProjectLabel(t *testing.T) {
	checkRecall(t, "My preferred project label is CEDAR71.", "My preferred project label is ORBIT92.", "cedar71", "orbit92", "What is my preferred project label? Return only that label from memory, or UNKNOWN if unavailable.")
}

func checkRecall(t *testing.T, old, next, before, after, questionText string) {
	e, a, obs := localAgent(t)
	for _, s := range []kernel.Spec{gateway.Plugin, audit.Plugin, memory.Plugin, memory.WorkingPlugin, memory.PanelAPIPlugin} {
		if _, err := e.Host.Load(s, kernel.LoadOptions{Config: map[string]any{"dir": t.TempDir(), "root": t.TempDir(), "addr": "127.0.0.1:0", "token": "test"}}); err != nil {
			t.Fatal(err)
		}
	}
	// Test recall from injected memory alone. The model must not be able
	// to look up the answer in history, tools or files.
	e.Tools.Restrict(a.Ctx(), func(string) bool { return false })
	root := e.Host.Root()
	gw := kernel.Use[*gateway.Gateway](root, gateway.ServiceKey)
	st := kernel.Use[*memory.Store](root, memory.ServiceKey)
	req := func(path string, body any, out any) {
		b, _ := json.Marshal(body)
		r := httptest.NewRequest("POST", "/api/memories/"+path, bytes.NewReader(b))
		r.Header.Set("Authorization", "Bearer test")
		w := httptest.NewRecorder()
		gw.ServeHTTP(w, r)
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), out) != nil {
			t.Fatalf("%d %s", w.Code, w.Body.String())
		}
	}

	line, err := st.Add(a.ID(), old)
	if err != nil {
		t.Fatal(err)
	}
	var updated memory.PanelEntry
	req("wrong", map[string]any{"kind": "memory", "agent": a.ID(), "raw": line, "correction": next}, &updated)
	updated.Agent = a.ID()
	updated.Kind = "memory"
	var history []struct{ Text string }
	req("versions", updated, &history)
	if len(history) != 1 || history[0].Text != old {
		t.Fatal(history)
	}
	ask := func(kind, want, absent string) {
		ss, err := e.Agents.Sessions().Create(session.Meta{Kind: kind, Agents: []string{a.ID()}})
		if err != nil {
			t.Fatal(err)
		}
		result := make(chan string, 1)
		agentloop.TurnEnded.Listen(root, func(ev agentloop.TurnEndEvent) {
			if ev.Session == ss.ID() {
				result <- ev.Text
			}
		})
		question := "/no_think " + questionText
		if kind == "im" {
			question = "/no_think Reply with only the sum of 12 and 17 in digits."
		}
		_, err = a.Enqueue(agent.Input{Session: ss.ID(), Text: question})
		if err != nil || !agentloop.WaitIdle(a, 90*time.Second) {
			t.Fatal(err)
		}
		obs.mu.Lock()
		prompt := strings.ToLower(obs.prompts[len(obs.prompts)-1])
		obs.mu.Unlock()

		if !strings.Contains(prompt, want) || strings.Contains(prompt, absent) || (kind == "im" && strings.Contains(prompt, before)) {
			t.Fatal("wrong prompt scope")
		}
		select {
		case answer := <-result:
			answer = strings.ToLower(answer)
			t.Logf("%s %s model output %q", a.Spec().Models[0].Model, kind, answer)
			if (kind != "im" && !strings.Contains(answer, want)) || (kind == "im" && (strings.Contains(answer, before) || strings.Contains(answer, after) || !strings.Contains(answer, "29"))) {
				t.Errorf("preference was not followed: %q", answer)
			}
		case <-time.After(time.Second):
			t.Fatal("no answer")
		}
	}
	ask("direct", after, before)
	ask("im", "", after)
	req("wrong", map[string]any{"kind": "memory", "agent": a.ID(), "raw": updated.Raw, "line": updated.Line, "correction": history[0].Text}, &updated)
	ask("direct", before, after)
}
