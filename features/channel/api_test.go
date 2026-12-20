package channel_test

import (
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/features/channel"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/kernel"
)

func TestTemplateSurvivesChannelSettingsChanges(t *testing.T) {
	_, agents, h := setupHost(t)
	const token = "test-token-0123456789abcdef0123456789"
	if _, err := h.Load(gateway.Plugin, kernel.LoadOptions{Config: map[string]any{"addr": "127.0.0.1:0", "token": token}}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Load(channel.APIPlugin, kernel.LoadOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := agents.Create(agent.Spec{Name: "Ada"}); err != nil {
		t.Fatal(err)
	}
	g := kernel.Use[*gateway.Gateway](h.Root(), gateway.ServiceKey)
	request := func(method, path, body string) channel.View {
		t.Helper()
		r := httptest.NewRequest(method, "http://127.0.0.1/api/channels"+path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		g.ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatalf("%s: %d %s", method, w.Code, w.Body.String())
		}
		var v channel.View
		if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	ch := request("POST", "", `{"name":"Study","members":["ada"],"template":"research"}`)
	if ch.Settings.Template != "research" || ch.Settings.HandoverConfirm {
		t.Fatalf("create: %+v", ch.Settings)
	}
	request("PATCH", "/"+ch.ID, `{"title":"Results","handoverConfirm":true}`)
	got := request("GET", "/"+ch.ID, "")
	if got.Title != "Results" || got.Settings.Template != "research" || !got.Settings.HandoverConfirm {
		t.Fatalf("updated channel: %+v", got)
	}
	plain := request("POST", "", `{"name":"Manual","members":["ada"]}`)
	if plain.Settings != (channel.Settings{}) {
		t.Fatalf("manual channel: %+v", plain.Settings)
	}
}

func TestTopicDelivery(t *testing.T) {
	s, agents, h := setupHost(t)
	const token = "test-token-0123456789abcdef0123456789"
	if _, err := h.Load(gateway.Plugin, kernel.LoadOptions{Config: map[string]any{"addr": "127.0.0.1:0", "token": token}}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Load(channel.APIPlugin, kernel.LoadOptions{}); err != nil {
		t.Fatal(err)
	}
	g := kernel.Use[*gateway.Gateway](h.Root(), gateway.ServiceKey)
	g.AddToken("test-mobile-member", "mobile")
	a, _ := agents.Create(agent.Spec{Name: "A"})
	a.Pause()
	b, _ := agents.Create(agent.Spec{Name: "Codex", LocalAgent: agent.LocalCodex})
	b.Pause()
	ch, _ := s.Create("demo", []string{a.ID(), b.ID()}, "", "lin")
	ss, _ := agents.Sessions().Get(ch.ID)
	send := func(body string, tok string) channel.PostResult {
		t.Helper()
		r := httptest.NewRequest("POST", "http://127.0.0.1/api/channels/"+ch.ID+"/messages", strings.NewReader(body))
		r.RemoteAddr = "127.0.0.1:6060"
		r.Header.Set("Authorization", "Bearer "+tok)
		w := httptest.NewRecorder()
		g.ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body.String())
		}
		var res channel.PostResult
		if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
			t.Fatal(err)
		}
		return res
	}
	flat := send(`{"text":"@A check"}`, token)
	if _, m := lastUser(t, ss); flat.Thread != 0 || m.Topic || m.Thread != 0 || m.To != "a" {
		t.Fatalf("mention opened a topic: %+v", m)
	}
	plain := send(`{"text":"new discussion","topic":true}`, token)
	if _, m := lastUser(t, ss); plain.Thread != plain.Seq || !m.Topic || m.To != "a" {
		t.Fatalf("explicit topic: %+v", m)
	}
	root := send(`{"text":"@A @Codex check","topic":true,"expectedRecipients":["a","codex"]}`, "test-mobile-member")
	raw, _ := json.Marshal(map[string]any{"text": "continue", "thread": root.Seq})
	next := send(string(raw), "test-mobile-member")
	for _, res := range []channel.PostResult{root, next} {
		if !slices.Equal(res.Agents, []string{"a"}) || !slices.Equal(res.Failed, []string{"codex"}) {
			t.Fatal(res)
		}
	}
	if len(a.Queue()) != 4 {
		t.Fatal(a.Queue())
	}
	raw, _ = json.Marshal(map[string]any{"text": "@Codex proof", "thread": root.Seq, "reply": session.Quote{Seq: root.Seq, Text: "check"}, "use": []session.Invoke{{Kind: session.InvokeSkill, Name: "notes"}}})
	send(string(raw), token)
	x := b.Queue()[0]
	_, m := lastUser(t, ss)

	if x.Thread != root.Seq || x.Reply == nil || !reflect.DeepEqual(x.Reply, m.Reply) || len(x.Use) != 1 || !reflect.DeepEqual(x.Use, m.Use) {
		t.Fatalf("input: %+v log: %+v", x, m)
	}
}
