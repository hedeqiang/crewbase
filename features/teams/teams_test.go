package teams_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	capsub "github.com/hedeqiang/crewbase/capabilities/subagent"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/prompt"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/api"
	"github.com/hedeqiang/crewbase/features/channel"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/features/router"
	"github.com/hedeqiang/crewbase/features/subagent"
	"github.com/hedeqiang/crewbase/features/teams"
	"github.com/hedeqiang/crewbase/features/workitems"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/llm/mock"
)

const tok = "desk-token-xxxxxxxxxxxxxxxxxxxxxxxxxxxx"

type env struct {
	base   string
	h      *kernel.Host
	agents *agent.Registry
	ch     *channel.Service
	root   string
}

func start(t *testing.T, root string) *env {
	t.Helper()
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	var addr string
	gateway.Listening.Listen(h.Root(), func(a string) { addr = a })
	for _, x := range []struct {
		s   kernel.Spec
		cfg map[string]any
	}{
		{session.Plugin, map[string]any{"dir": root + "/sessions"}},
		{prompt.Plugin, nil}, {tools.Plugin, nil}, {approval.Plugin, nil}, {approval.DesktopPlugin, nil},
		{llm.Plugin, nil}, {mock.Plugin, nil}, {router.Plugin, nil},
		{agent.Plugin, map[string]any{"root": root, "defaultModels": []string{"mock/default"}}},
		{agentloop.Plugin, nil}, {channel.Plugin, nil},
		{capsub.Plugin, nil}, {subagent.RunnerPlugin, nil}, {subagent.LocalPlugin, nil}, {subagent.DelegatePlugin, nil},
		{gateway.Plugin, map[string]any{"addr": "127.0.0.1:0", "token": tok}},
		{api.Plugin, nil}, {teams.Plugin, map[string]any{"dir": root}},
	} {
		if _, err := h.Load(x.s, kernel.LoadOptions{Config: x.cfg}); err != nil {
			t.Fatal(err)
		}
	}
	r := h.Root()
	return &env{base: "http://" + addr, h: h, root: root, agents: kernel.Use[*agent.Registry](r, agent.ServiceKey), ch: kernel.Use[*channel.Service](r, channel.ServiceKey)}
}

func (e *env) do(t *testing.T, method, path string, body any) (int, map[string]any) {
	t.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest(method, e.base+path, bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func TestTeams(t *testing.T) {
	root := t.TempDir()
	e := start(t, root)

	// the default team exists and holds what was there before
	old, _ := e.agents.Create(agent.Spec{Name: "Old"})
	code, out := e.do(t, "GET", "/api/teams", nil)
	list := out["teams"].([]any)
	if code != 200 || len(list) != 1 || list[0].(map[string]any)["id"] != agent.DefaultTeam || list[0].(map[string]any)["agents"].(float64) != 1 {
		t.Fatalf("%d %v", code, out)
	}

	// create teams; names are unique, visibility checked
	code, shop := e.do(t, "POST", "/api/teams", map[string]any{"name": "电商店铺", "visibility": "private"})
	if code != 200 || shop["visibility"] != "private" || !strings.Contains(string(mustJSON(shop["people"])), `"owner"`) {
		t.Fatalf("%d %v", code, shop)
	}
	if code, _ := e.do(t, "POST", "/api/teams", map[string]any{"name": "电商店铺"}); code != 400 {
		t.Fatal("duplicate name accepted")
	}
	if code, _ := e.do(t, "POST", "/api/teams", map[string]any{"name": "x", "visibility": "secret"}); code != 400 {
		t.Fatal("bad visibility accepted")
	}
	shopID := shop["id"].(string)

	// agents are created in a team; unknown teams are refused
	if code, _ := e.do(t, "POST", "/api/agents", map[string]any{"name": "Nope", "team": "team-missing"}); code != 400 {
		t.Fatal("unknown team accepted")
	}
	_, a1 := e.do(t, "POST", "/api/agents", map[string]any{"name": "Ops", "team": shopID})
	_, a2 := e.do(t, "POST", "/api/agents", map[string]any{"name": "Writer", "team": shopID})
	ops, _ := e.agents.Get(a1["id"].(string))
	writer, _ := e.agents.Get(a2["id"].(string))

	// a channel stays inside one team
	if _, err := e.ch.Create("mixed", []string{ops.ID(), old.ID()}, "", "desktop"); err == nil || !strings.Contains(err.Error(), "另一个团队") {
		t.Fatalf("mixed channel: %v", err)
	}
	v, err := e.ch.Create("launch", []string{ops.ID(), writer.ID()}, "", "desktop")
	if err != nil || v.Meta.Team != shopID {
		t.Fatalf("channel: %v %+v", err, v.Meta)
	}
	if err := e.ch.AddMember(v.Meta.ID, old.ID()); err == nil {
		t.Fatal("an agent of another team joined the channel")
	}

	// the roster and delegation stay inside the team
	if r := subagent.Team(e.agents, ops.ID()); !strings.Contains(r, "Writer") || strings.Contains(r, "Old") {
		t.Fatalf("roster: %q", r)
	}
	reg := kernel.Use[*tools.Registry](e.h.Root(), tools.ServiceKey)
	ss, _ := ops.Session()
	args, _ := json.Marshal(map[string]any{"task": "x", "agent": old.ID()})
	exe := reg.Run(t.Context(), e.h.Root(), tools.Call{ID: "d", Name: "delegate", Agent: ops.ID(), Session: ss, Args: args})
	if !exe.Result.IsError || !strings.Contains(exe.Result.Content, "another team") {
		t.Fatalf("cross-team delegation: %+v", exe.Result)
	}

	// moving: not while in a channel of the current team; then it moves
	if code, out := e.do(t, "POST", "/api/teams/"+agent.DefaultTeam+"/agents", map[string]any{"agent": ops.ID()}); code != 409 || !strings.Contains(out["error"].(map[string]any)["message"].(string), "launch") {
		t.Fatalf("move while in a channel: %d %v", code, out)
	}
	if code, _ := e.do(t, "POST", "/api/teams/"+shopID+"/agents", map[string]any{"agent": old.ID()}); code != 200 {
		t.Fatal("move")
	}
	if a, _ := e.agents.Get(old.ID()); a.Spec().TeamID() != shopID {
		t.Fatal("not moved")
	}

	// deleting: only empty teams, never the default one
	if code, _ := e.do(t, "DELETE", "/api/teams/"+shopID, nil); code != 409 {
		t.Fatal("non-empty team deleted")
	}
	if code, _ := e.do(t, "DELETE", "/api/teams/"+agent.DefaultTeam, nil); code != 409 {
		t.Fatal("default team deleted")
	}
	_, empty := e.do(t, "POST", "/api/teams", map[string]any{"name": "Empty"})
	if code, _ := e.do(t, "DELETE", "/api/teams/"+empty["id"].(string), nil); code != 200 {
		t.Fatal("empty team not deleted")
	}

	// teams persist
	if code, out := e.do(t, "PATCH", "/api/teams/"+shopID, map[string]any{"name": "Shop", "visibility": "public"}); code != 200 || out["name"] != "Shop" {
		t.Fatalf("rename: %d %v", code, out)
	}
	e.h.Close()
	e2 := start(t, root)
	_, out = e2.do(t, "GET", "/api/teams", nil)
	if got := string(mustJSON(out["teams"])); !strings.Contains(got, `"name":"Shop"`) || !strings.Contains(got, `"visibility":"public"`) || strings.Contains(got, "Empty") {
		t.Fatalf("after restart: %s", got)
	}
}

func mustJSON(v any) []byte { b, _ := json.Marshal(v); return b }

// What a team shares: its memory reaches every team agent's prompt (not
// other teams'), agents add to it, new agents start in the team's default
// run mode, and team-scoped tools are only visible inside the team.
func TestTeamShared(t *testing.T) {
	root := t.TempDir()
	e := start(t, root)
	_, shop := e.do(t, "POST", "/api/teams", map[string]any{"name": "Shop"})
	shopID := shop["id"].(string)
	if code, out := e.do(t, "PATCH", "/api/teams/"+shopID, map[string]any{"defaultMode": "read-only"}); code != 200 || out["defaultMode"] != "read-only" {
		t.Fatalf("default mode: %d %v", code, out)
	}
	if code, home := e.do(t, "POST", "/api/assistant", map[string]string{"team": shopID}); code != 200 || home["agent"].(map[string]any)["mode"] != "read-only" {
		t.Fatal(code, home)
	}
	if code, _ := e.do(t, "PATCH", "/api/teams/"+shopID, map[string]any{"defaultMode": "host"}); code != 400 {
		t.Fatal("host accepted as a team default")
	}
	_, a := e.do(t, "POST", "/api/agents", map[string]any{"name": "Ops", "team": shopID})
	if a["mode"] != "read-only" {
		t.Fatalf("new agent mode: %v", a["mode"])
	}
	_, other := e.do(t, "POST", "/api/agents", map[string]any{"name": "Elsewhere"})
	ops, _ := e.agents.Get(a["id"].(string))

	// memory: set by a lead, added to by an agent, in team prompts only
	if code, _ := e.do(t, "PUT", "/api/teams/"+shopID+"/memory", map[string]any{"text": "# Team memory\n- prices include VAT\n"}); code != 200 {
		t.Fatal("set memory")
	}
	reg := kernel.Use[*tools.Registry](e.h.Root(), tools.ServiceKey)
	ss, _ := ops.Session()
	exe := reg.Run(t.Context(), e.h.Root(), tools.Call{ID: "m", Name: "team_memory_add", Agent: ops.ID(), Session: ss, Args: json.RawMessage(`{"note":"orders ship on Mondays"}`)})
	if exe.Result.IsError {
		t.Fatalf("team_memory_add: %s", exe.Result.Content)
	}
	pa := kernel.Use[*prompt.Assembler](e.h.Root(), prompt.ServiceKey)
	mine := pa.Assemble(ops.ID())
	if !strings.Contains(mine, "prices include VAT") || !strings.Contains(mine, "orders ship on Mondays") {
		t.Fatalf("team memory not in the team agent's prompt:\n%s", mine)
	}
	if theirs := pa.Assemble(other["id"].(string)); strings.Contains(theirs, "prices include VAT") {
		t.Fatal("team memory leaked to another team")
	}

	// a tool shared with the team only
	reg.Register(e.h.Root(), &tools.Tool{Name: "shop_db", Description: "x", Teams: []string{shopID},
		Execute: func(context.Context, tools.Call) (tools.Result, error) { return tools.Text("ok"), nil }})
	if _, ok := reg.Get(ops.ID(), "shop_db"); !ok {
		t.Fatal("team tool hidden from the team")
	}
	if _, ok := reg.Get(other["id"].(string), "shop_db"); ok {
		t.Fatal("team tool visible to another team")
	}
}

func TestConcurrentTeamAdditions(t *testing.T) {
	e := start(t, t.TempDir())
	svc := kernel.Use[*teams.Service](e.h.Root(), teams.ServiceKey)
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Go(func() {
			if err := svc.AddMemory(agent.DefaultTeam, fmt.Sprintf("entry-%d", i), "test"); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if n := strings.Count(svc.Memory(agent.DefaultTeam), "entry-"); n != 12 {
		t.Fatal(n)
	}
}

func TestPrivateWorkBatch(t *testing.T) {
	e := start(t, t.TempDir())
	if _, err := e.h.Load(workitems.Plugin, kernel.LoadOptions{}); err != nil {
		t.Fatal(err)
	}
	code, out := e.do(t, "POST", "/api/assistant", map[string]any{})
	if code != 200 {
		t.Fatal(code, out)
	}
	a, _ := e.agents.Get(out["agent"].(map[string]any)["id"].(string))
	ss, _ := a.Session()
	reg := kernel.Use[*tools.Registry](e.h.Root(), tools.ServiceKey)
	call := func(name, args string) tools.Result {
		return reg.Run(t.Context(), e.h.Root(), tools.Call{ID: session.NewID("call"), Name: name, Agent: a.ID(), Session: ss, Mode: a.Mode(), Args: json.RawMessage(args)}).Result
	}
	if !call("team_memory_add", `{"note":"secret"}`).IsError {
		t.Fatal("shared private note")
	}
	if !call("work_parallel", `{"jobs":[{"brief":"ok","criteria":"x"},{"brief":"ok","criteria":"y"}]}`).IsError {
		t.Fatal("duplicate work")
	}
	if !call("work_parallel", `{"jobs":[{"brief":"one","criteria":"x"},{"brief":"two","criteria":"y","task_id":"999"}]}`).IsError {
		t.Fatal("invalid batch")
	}
	if _, ok := ss.Last(capsub.TypeSpawned); ok {
		t.Fatal("charged for invalid batch")
	}
	r := call("work_parallel", `{"jobs":[{"brief":"one","criteria":"x"},{"brief":"two","criteria":"y"}]}`)
	if r.IsError {
		t.Fatal(r.Content)
	}
	rows := r.Data.([]capsub.Result)
	if len(rows) != 2 || !strings.Contains(rows[0].Output, "criteria: x") || !strings.Contains(rows[1].Output, "criteria: y") || rows[0].ChildSession == rows[1].ChildSession {
		t.Fatal(rows)
	}
	for _, x := range rows {
		if _, ok := e.agents.Get(x.Child); ok {
			t.Fatal("leaked worker")
		}
		if status, _ := e.do(t, "GET", "/api/sessions/"+x.ChildSession+"/events", nil); status != 200 {
			t.Fatal("missing child session", status)
		}
	}
}
