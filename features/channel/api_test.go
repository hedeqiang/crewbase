package channel_test

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hedeqiang/crewbase/core/agent"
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
