package teams_test

import (
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/features/memory"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/llm/mock"
)

func TestPersonalContextStopsWhenTeamGainsViewer(t *testing.T) {
	e := astart(t, t.TempDir())
	if _, err := e.h.Load(memory.PersonalPlugin, kernel.LoadOptions{}); err != nil {
		t.Fatal(err)
	}
	reg := kernel.Use[*agent.Registry](e.h.Root(), agent.ServiceKey)
	a, _ := reg.Create(agent.Spec{Name: "Ops"})
	ad, _ := kernel.Use[*llm.Registry](e.h.Root(), llm.ServiceKey).Get("mock")
	ask := func(msg string) string {
		t.Helper()
		code, out := e.do(t, tok, "POST", "/api/agents/"+a.ID()+"/messages", map[string]string{"text": msg})
		if code != 200 || !agentloop.WaitIdle(a, 5*time.Second) {
			t.Fatal(code, out)
		}
		calls := ad.(*mock.Adapter).Requests()
		req := calls[len(calls)-1]
		if strings.Contains(req.System, "River") {
			t.Fatalf("personal memory leaked into req.System: %q", req.System)
		}
		if len(req.Messages) == 0 {
			return ""
		}
		last := req.Messages[len(req.Messages)-1]
		for i := len(last.Parts) - 1; i >= 0; i-- {
			if last.Parts[i].Type == "text" && strings.HasPrefix(last.Parts[i].Text, "<system-reminder>") {
				return last.Parts[i].Text
			}
		}
		return ""
	}
	ask("我叫 River")
	if !strings.Contains(ask("我叫什么？"), "River") {
		t.Fatal("owner should get personal context in private session")
	}
	e.member(t, "Guest", "viewer")
	if strings.Contains(ask("我叫什么？"), "River") {
		t.Fatal("team-visible agent received personal context")
	}
}
