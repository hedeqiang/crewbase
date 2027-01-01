package teams_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/capabilities/credentials"
	"github.com/hedeqiang/crewbase/capabilities/notify"
	"github.com/hedeqiang/crewbase/capabilities/subagent"
	"github.com/hedeqiang/crewbase/capabilities/vcs"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/prompt"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/achievements"
	"github.com/hedeqiang/crewbase/features/agentdocs"
	"github.com/hedeqiang/crewbase/features/api"
	"github.com/hedeqiang/crewbase/features/channel"
	"github.com/hedeqiang/crewbase/features/computertools"
	"github.com/hedeqiang/crewbase/features/console"
	"github.com/hedeqiang/crewbase/features/devices"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/features/git"
	"github.com/hedeqiang/crewbase/features/mcp"
	"github.com/hedeqiang/crewbase/features/members"
	"github.com/hedeqiang/crewbase/features/primary"
	"github.com/hedeqiang/crewbase/features/router"
	"github.com/hedeqiang/crewbase/features/routines"
	"github.com/hedeqiang/crewbase/features/schedule"
	"github.com/hedeqiang/crewbase/features/taskboard"
	"github.com/hedeqiang/crewbase/features/teams"
	"github.com/hedeqiang/crewbase/features/workflows"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/llm/mock"
)

type aenv struct {
	base string
	h    *kernel.Host
	ds   *devices.Service
}

func astart(t *testing.T, root string) *aenv {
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
		{agentloop.Plugin, nil}, {channel.Plugin, nil}, {channel.APIPlugin, nil},
		{gateway.Plugin, map[string]any{"addr": "127.0.0.1:0", "token": tok}},
		{api.Plugin, nil}, {console.Plugin, map[string]any{"dir": root}},
		{devices.Plugin, map[string]any{"dir": root}},
		{members.Plugin, map[string]any{"dir": root}},
		{teams.Plugin, map[string]any{"dir": root}},
		{notify.Plugin, nil}, {schedule.Plugin, map[string]any{"dir": root}},
		{routines.Plugin, map[string]any{"dir": root, "brief": "off"}}, {routines.APIPlugin, nil},
		{workflows.Plugin, map[string]any{"dir": root}}, {workflows.APIPlugin, nil},
	} {
		if _, err := h.Load(x.s, kernel.LoadOptions{Config: x.cfg}); err != nil {
			t.Fatal(x.s.Name, err)
		}
	}
	return &aenv{base: "http://" + addr, h: h, ds: kernel.Use[*devices.Service](h.Root(), devices.ServiceKey)}
}

func (e *aenv) do(t *testing.T, token, method, path string, body any) (int, map[string]any) {
	t.Helper()
	var rd *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	} else {
		rd = bytes.NewReader(nil)
	}
	req, _ := http.NewRequest(method, e.base+path, rd)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func (e *aenv) member(t *testing.T, name, role string) (id, token string) {
	t.Helper()
	code, m := e.do(t, tok, "POST", "/api/members", map[string]any{"name": name, "role": role})
	if code != 200 {
		t.Fatal(code, m)
	}
	id = m["id"].(string)
	code, p := e.do(t, tok, "POST", "/api/devices/pairing", map[string]any{"member": id})
	if code != 200 {
		t.Fatal(code, p)
	}
	r, err := e.ds.Redeem(p["code"].(string), name+" phone", "", "")
	if err != nil {
		t.Fatal(err)
	}
	return id, r.Token
}

func names(out map[string]any, key, field string) string {
	var xs []string
	for _, x := range out[key].([]any) {
		xs = append(xs, x.(map[string]any)[field].(string))
	}
	return strings.Join(xs, ",")
}

func TestAccess(t *testing.T) {
	root := t.TempDir()
	e := astart(t, root)
	// members that existed before teams keep seeing the default team
	_, bobTok := e.member(t, "Bob", "member")
	_, catTok := e.member(t, "Cat", "member")

	_, pub := e.do(t, tok, "POST", "/api/teams", map[string]any{"name": "Public", "visibility": "public"})
	_, priv := e.do(t, tok, "POST", "/api/teams", map[string]any{"name": "Secret", "visibility": "private"})
	pubID, privID := pub["id"].(string), priv["id"].(string)
	e.do(t, tok, "POST", "/api/agents", map[string]any{"name": "Home"})
	e.do(t, tok, "POST", "/api/agents", map[string]any{"name": "Pub", "team": pubID})
	_, sec := e.do(t, tok, "POST", "/api/agents", map[string]any{"name": "Sec", "team": privID})
	secID, secSession := sec["id"].(string), sec["session"].(string)
	_, ownerChat := e.do(t, tok, "POST", "/api/agents", map[string]any{"kind": "chat"})

	// teams: Bob sees the default and the public team, not the private one
	_, out := e.do(t, bobTok, "GET", "/api/teams", nil)
	if got := names(out, "teams", "name"); got != "我的团队,Public" {
		t.Fatalf("bob's teams: %s", got)
	}
	// agents: the private team's agent and the owner's chat are invisible
	_, out = e.do(t, bobTok, "GET", "/api/agents", nil)
	if got := names(out, "agents", "name"); got != "Home,Pub" {
		t.Fatalf("bob's agents: %s", got)
	}
	_, out = e.do(t, bobTok, "GET", "/api/sessions", nil)
	if b, _ := json.Marshal(out); strings.Contains(string(b), secSession) || strings.Contains(string(b), ownerChat["session"].(string)) {
		t.Fatal("hidden sessions listed")
	}
	code, out := e.do(t, bobTok, "GET", "/api/sessions/summary", nil)
	if code != 200 {
		t.Fatalf("summary: %d", code)
	}
	if b, _ := json.Marshal(out); strings.Contains(string(b), secSession) || strings.Contains(string(b), ownerChat["session"].(string)) {
		t.Fatal("hidden sessions in the summary")
	}

	// direct access to a hidden agent or its session: not found
	if code, _ := e.do(t, bobTok, "GET", "/api/agents/"+secID, nil); code != 404 {
		t.Fatalf("hidden agent: %d", code)
	}
	if code, _ := e.do(t, bobTok, "GET", "/api/sessions/"+secSession+"/events", nil); code != 404 {
		t.Fatalf("hidden session: %d", code)
	}
	if code, _ := e.do(t, bobTok, "POST", "/api/agents/"+secID+"/messages", map[string]any{"text": "hi"}); code != 404 {
		t.Fatalf("message to a hidden agent: %d", code)
	}
	// a public team Bob is not in: read-only until he joins
	if code, _ := e.do(t, bobTok, "POST", "/api/agents/pub/messages", map[string]any{"text": "hi"}); code != 403 {
		t.Fatalf("acted in a public team without joining: %d", code)
	}
	if code, v := e.do(t, bobTok, "POST", "/api/teams/"+pubID+"/join", nil); code != 200 || v["myRole"] != "member" || v["canAct"] != true {
		t.Fatalf("join: %d %v", code, v)
	}
	if code, _ := e.do(t, bobTok, "POST", "/api/agents/pub/messages", map[string]any{"text": "hi"}); code != 200 {
		t.Fatalf("member could not act after joining: %d", code)
	}
	// a private team cannot be joined, only seen by its people
	if code, _ := e.do(t, bobTok, "POST", "/api/teams/"+privID+"/join", nil); code != 404 {
		t.Fatalf("joined a private team: %d", code)
	}
	// the owner adds Cat to the private team as a viewer: she sees it, reads only
	e.do(t, tok, "PATCH", "/api/teams/"+privID, map[string]any{"people": []map[string]string{{"id": "owner", "role": "lead"}, {"id": catID(t, e), "role": "viewer"}}})
	_, out = e.do(t, catTok, "GET", "/api/agents", nil)
	if got := names(out, "agents", "name"); !strings.Contains(got, "Sec") {
		t.Fatalf("cat should see Sec: %s", got)
	}
	if code, _ := e.do(t, catTok, "POST", "/api/agents/"+secID+"/messages", map[string]any{"text": "hi"}); code != 403 {
		t.Fatalf("team viewer acted: %d", code)
	}
	if code, _ := e.do(t, catTok, "PATCH", "/api/teams/"+privID, map[string]any{"name": "Mine"}); code != 403 {
		t.Fatalf("non-lead managed a team: %d", code)
	}

	// chats are personal: Bob's chat is his alone, also hidden from the owner
	_, bobChat := e.do(t, bobTok, "POST", "/api/agents", map[string]any{"kind": "chat"})
	if bobChat["owner"] == nil || bobChat["owner"] == "" {
		t.Fatalf("chat owner not set: %v", bobChat)
	}
	_, out = e.do(t, tok, "GET", "/api/agents", nil)
	if strings.Contains(names(out, "agents", "id"), bobChat["id"].(string)) {
		t.Fatal("the owner sees Bob's chat")
	}
	if code, _ := e.do(t, catTok, "GET", "/api/agents/"+bobChat["id"].(string), nil); code != 404 {
		t.Fatal("cat reached bob's chat")
	}

	// the event stream only carries what Bob may see
	req, _ := http.NewRequest("GET", e.base+"/api/events", nil)
	req.Header.Set("Authorization", "Bearer "+bobTok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	got := make(chan string, 64)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			got <- sc.Text()
		}
	}()
	<-got // hello
	e.do(t, tok, "POST", "/api/agents/"+secID+"/messages", map[string]any{"text": "secret plan"})
	e.do(t, tok, "POST", "/api/agents/home/messages", map[string]any{"text": "open plan"})
	deadline := time.After(3 * time.Second)
	sawOpen := false
	for !sawOpen {
		select {
		case l := <-got:
			if strings.Contains(l, "secret plan") || strings.Contains(l, secSession) {
				t.Fatalf("hidden event reached bob: %s", l)
			}
			sawOpen = sawOpen || strings.Contains(l, "open plan")
		case <-deadline:
			t.Fatal("bob did not get the visible event")
		}
	}
	// search: the owner finds the secret plan, Bob does not. A message is
	// recorded (and searchable) when the agent's turn takes it, a moment
	// after it is posted: wait for that
	var found any
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		_, out := e.do(t, tok, "GET", "/api/search?q=secret%20plan", nil)
		if found = out; strings.Contains(fmt.Sprint(out), secSession) {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("owner search: %v", found)
		}
	}
	if code, out := e.do(t, bobTok, "GET", "/api/search?q=secret%20plan", nil); code != 200 || strings.Contains(fmt.Sprint(out), secSession) {
		t.Fatalf("bob search: %d %v", code, out)
	}
}

func catID(t *testing.T, e *aenv) string {
	_, out := e.do(t, tok, "GET", "/api/members", nil)
	for _, m := range out["members"].([]any) {
		if m.(map[string]any)["name"] == "Cat" {
			return m.(map[string]any)["id"].(string)
		}
	}
	t.Fatal("no cat")
	return ""
}

// Routines and workflows run agents: who cannot see an agent does not see
// what runs it, and cannot start, change or cancel it.
func TestRoutinesAndWorkflowsFollowTheirAgents(t *testing.T) {
	root := t.TempDir()
	e := astart(t, root)
	_, bobTok := e.member(t, "Bob", "member")
	_, priv := e.do(t, tok, "POST", "/api/teams", map[string]any{"name": "Secret", "visibility": "private"})
	_, sec := e.do(t, tok, "POST", "/api/agents", map[string]any{"name": "Sec", "team": priv["id"]})
	secID := sec["id"].(string)
	e.do(t, tok, "POST", "/api/agents", map[string]any{"name": "Home"})

	code, rt := e.do(t, tok, "POST", "/api/routines", map[string]any{"name": "salaries", "agent": secID, "prompt": "check payroll", "schedule": "daily 08:30"})
	if code != 200 {
		t.Fatal(code, rt)
	}
	code, wf := e.do(t, tok, "POST", "/api/workflows", map[string]any{"name": "Payroll", "trigger": "manual", "steps": []map[string]any{{"id": "a", "kind": "agent", "agent": secID, "prompt": "go"}}})
	if code != 200 {
		t.Fatal(code, wf)
	}
	rid, wid := rt["id"].(string), wf["id"].(string)

	// Bob is not in the private team: none of it is there for him
	if _, out := e.do(t, bobTok, "GET", "/api/routines", nil); len(out["routines"].([]any)) != 0 {
		t.Fatalf("bob sees a private team's routine: %v", out)
	}
	if _, out := e.do(t, bobTok, "GET", "/api/workflows", nil); len(out["workflows"].([]any)) != 0 {
		t.Fatalf("bob sees a private team's workflow: %v", out)
	}
	for _, x := range []struct{ m, p string }{
		{"POST", "/api/routines/" + rid + "/run"}, {"GET", "/api/routines/" + rid + "/runs"},
		{"GET", "/api/workflows/" + wid}, {"POST", "/api/workflows/" + wid + "/run"}, {"GET", "/api/workflows/" + wid + "/runs"},
	} {
		if code, _ := e.do(t, bobTok, x.m, x.p, map[string]any{}); code != 404 {
			t.Fatalf("%s %s: %d", x.m, x.p, code)
		}
	}
	// nor can he give the private agent a routine
	if code, _ := e.do(t, bobTok, "POST", "/api/routines", map[string]any{"name": "x", "agent": secID, "prompt": "p", "schedule": "daily 09:00"}); code != 403 && code != 404 {
		t.Fatalf("bob gave a private agent a routine: %d", code)
	}
	// a run of it is hidden too
	code, run := e.do(t, tok, "POST", "/api/workflows/"+wid+"/run", map[string]any{})
	if code != 200 {
		t.Fatal(code, run)
	}
	if code, _ := e.do(t, bobTok, "GET", "/api/workflow-runs/"+run["id"].(string), nil); code != 404 {
		t.Fatalf("bob read a private run: %d", code)
	}
	if code, _ := e.do(t, bobTok, "POST", "/api/workflow-runs/"+run["id"].(string)+"/cancel", nil); code != 404 {
		t.Fatalf("bob cancelled a private run: %d", code)
	}
	// the owner still sees and runs all of it
	if _, out := e.do(t, tok, "GET", "/api/routines", nil); len(out["routines"].([]any)) != 1 {
		t.Fatalf("owner's routines: %v", out)
	}
}

func TestWorkflowHistoryRequiresAllParticipants(t *testing.T) {
	e := astart(t, t.TempDir())
	_, bob := e.member(t, "Bob", "member")
	_, priv := e.do(t, tok, "POST", "/api/teams", map[string]any{"name": "Sec", "visibility": "private"})
	_, home := e.do(t, tok, "POST", "/api/agents", map[string]any{"name": "Home"})
	_, sec := e.do(t, tok, "POST", "/api/agents", map[string]any{"name": "Hidden", "team": priv["id"]})
	ss, err := kernel.Use[*session.Store](e.h.Root(), session.ServiceKey).Create(session.Meta{Kind: workflows.SessionKind, Agents: []string{home["id"].(string), sec["id"].(string)}})
	if err != nil {
		t.Fatal(err)
	}
	if code, _ := e.do(t, bob, "GET", "/api/sessions/"+ss.ID()+"/events", nil); code != 404 {
		t.Fatal(code)
	}
}

func TestIMHistoryRetainsOriginalTeamAfterAgentMoves(t *testing.T) {
	e := astart(t, t.TempDir())
	_, bob := e.member(t, "Bob", "member")
	_, priv := e.do(t, tok, "POST", "/api/teams", map[string]any{"name": "Original", "visibility": "private"})
	reg := kernel.Use[*agent.Registry](e.h.Root(), agent.ServiceKey)
	a, err := reg.Create(agent.Spec{Name: "Writer", Team: priv["id"].(string)})
	if err != nil {
		t.Fatal(err)
	}
	ss, err := reg.Sessions().Create(session.Meta{Kind: "im", Team: a.Spec().TeamID(), Agents: []string{a.ID()}})
	if err != nil {
		t.Fatal(err)
	}
	ss.MustAppend(session.TypeUserMessage, a.ID(), session.UserMessage{Text: "private input"})
	if err = a.Update(func(sp *agent.Spec) { sp.Team = "" }); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/sessions", "/api/sessions/summary", "/api/search?q=private"} {
		for token, visible := range map[string]bool{tok: true, bob: false} {
			code, out := e.do(t, token, "GET", path, nil)
			b, _ := json.Marshal(out)
			if code != 200 || strings.Contains(string(b), ss.ID()) != visible {
				t.Fatalf("%s: status %d, wanted visible=%v", path, code, visible)
			}
		}
	}
	if code, _ := e.do(t, bob, "GET", "/api/sessions/"+ss.ID()+"/events", nil); code != 404 {
		t.Fatalf("the new team can read old IM messages: %d", code)
	}
}

func TestWorkflowRetainsSourceTeamAfterAgentMoves(t *testing.T) {
	e := astart(t, t.TempDir())
	_, bob := e.member(t, "Bob", "member")
	_, priv := e.do(t, tok, "POST", "/api/teams", map[string]any{"name": "Original", "visibility": "private"})
	reg := kernel.Use[*agent.Registry](e.h.Root(), agent.ServiceKey)
	a, err := reg.Create(agent.Spec{Name: "Writer", Team: priv["id"].(string)})
	if err != nil {
		t.Fatal(err)
	}
	svc := kernel.Use[*workflows.Service](e.h.Root(), workflows.ServiceKey)
	wf, err := svc.Create(workflows.Workflow{Name: "Private workflow", Steps: []workflows.Step{{ID: "draft", Agent: a.ID(), Prompt: "draft"}}})
	if err != nil {
		t.Fatal(err)
	}
	run, err := svc.Start(wf.ID, "private input")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = svc.Wait(t.Context(), run.ID); err != nil {
		t.Fatal(err)
	}
	ss, _ := reg.Sessions().Get(run.ID)
	fork, err := reg.Sessions().Fork(ss, ss.LastSeq(), session.Meta{})
	if err != nil {
		t.Fatal(err)
	}
	if err = a.Update(func(sp *agent.Spec) { sp.Team = "" }); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/workflows/" + wf.ID, "/api/workflow-runs/" + run.ID, "/api/sessions/" + run.ID + "/events", "/api/sessions/" + fork.ID() + "/events"} {
		if code, _ := e.do(t, bob, "GET", path, nil); code != 404 {
			t.Fatal(path, code)
		}
	}
	if _, err = svc.Start(wf.ID, "again"); err == nil {
		t.Fatal("scheduled work inherited by new team")
	}
}

func TestRoutineCannotFollowAgentBetweenTeams(t *testing.T) {
	e := astart(t, t.TempDir())
	_, bob := e.member(t, "Bob", "member")
	_, priv := e.do(t, tok, "POST", "/api/teams", map[string]any{"name": "Original", "visibility": "private"})
	reg := kernel.Use[*agent.Registry](e.h.Root(), agent.ServiceKey)
	a, err := reg.Create(agent.Spec{Name: "Writer", Team: priv["id"].(string)})
	if err != nil {
		t.Fatal(err)
	}
	svc := kernel.Use[*routines.Service](e.h.Root(), routines.ServiceKey)
	rt, err := svc.Create(routines.Routine{Name: "Internal", Agent: a.ID(), Schedule: "daily 10:00", Prompt: "private note"})
	if err != nil {
		t.Fatal(err)
	}
	if err = a.Update(func(sp *agent.Spec) { sp.Team = "" }); err != nil {
		t.Fatal(err)
	}
	if code, out := e.do(t, bob, "GET", "/api/routines", nil); code != 200 || len(out["routines"].([]any)) != 0 {
		t.Fatal(out)
	}
	for _, path := range []string{"/api/routines/" + rt.ID + "/runs", "/api/sessions/" + rt.Session + "/events"} {
		if code, _ := e.do(t, bob, "GET", path, nil); code != 404 {
			t.Fatal(path, code)
		}
	}
	if err := svc.RunNow(t.Context(), rt.ID); err == nil {
		t.Fatal("moved routine was allowed")
	}
}

func TestBoardChecksConversationAndRootOnEveryRequest(t *testing.T) {
	e := astart(t, t.TempDir())
	for _, spec := range []kernel.Spec{taskboard.Plugin, taskboard.APIPlugin} {
		if _, err := e.h.Load(spec, kernel.LoadOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	id, token := e.member(t, "Reader", "member")
	_, team := e.do(t, tok, "POST", "/api/teams", map[string]any{"name": "Restricted", "visibility": "private"})
	_, lead := e.do(t, tok, "POST", "/api/agents", map[string]any{"name": "Lead", "team": team["id"]})
	_, helper := e.do(t, tok, "POST", "/api/agents", map[string]any{"name": "Helper"})
	root := lead["session"].(string)
	st := kernel.Use[*session.Store](e.h.Root(), session.ServiceKey)
	child, err := st.Create(session.Meta{Parent: root, Kind: "subagent", Agents: []string{helper["id"].(string)}})
	if err != nil {
		t.Fatal(err)
	}
	role := func(r string) {
		people := []map[string]string{{"id": "owner", "role": "lead"}}
		if r != "" {
			people = append(people, map[string]string{"id": id, "role": r})
		}
		if code, data := e.do(t, tok, "PATCH", "/api/teams/"+team["id"].(string), map[string]any{"people": people}); code != 200 {
			t.Fatal(code, data)
		}
	}
	check := func(sid, method, path string, want int) {
		t.Helper()
		code, data := e.do(t, token, method, "/api/board"+path+"?session="+sid, map[string]string{"title": "Private checklist"})
		if code != want {
			t.Fatalf("%s %s: %d %+v", method, path, code, data)
		}
	}
	role("member")
	parent, _ := st.Get(root)
	parent.MustAppend(subagent.TypeSpawned, "lead", subagent.SpawnedData{ParentSession: root, ChildSession: child.ID(), Child: "dev", CallID: "call"})
	review := func(sid, decision string, want int) {
		t.Helper()
		code, out := e.do(t, token, "POST", "/api/board/reviews?session="+sid, map[string]string{"childSession": child.ID(), "member": "owner", "decision": decision})
		if code != want || code == 200 && (out["member"] != id || out["decision"] != decision) {
			t.Fatal(code, out)
		}
	}
	review(root, "accepted", 400)
	parent.MustAppend(subagent.TypeFinished, "lead", subagent.FinishedData{Child: "dev", ChildSession: child.ID(), StopReason: "completed"})
	review(root, "unknown", 400)
	review(root, "accepted", 200)
	seq := parent.LastSeq()
	review(root, "accepted", 200)
	if parent.LastSeq() != seq {
		t.Fatal("duplicate review")
	}
	review(root, "returned", 200)
	review(helper["session"].(string), "accepted", 404)
	check(root, "POST", "/tasks", 200)
	check(child.ID(), "GET", "", 200)
	for _, r := range []string{"viewer", ""} {
		role(r)
		read, write := 200, 403
		if r == "" {
			read, write = 404, 404
		}
		review(root, "accepted", write)
		check(root, "POST", "/revisions", write)
		for _, sid := range []string{root, child.ID()} {
			check(sid, "GET", "", read)
			check(sid, "POST", "/tasks", write)
			check(sid, "PATCH", "/tasks/1", write)
			check(sid, "DELETE", "/tasks/1", write)
		}
	}
	privateChild, err := st.Create(session.Meta{Parent: helper["session"].(string), Kind: "subagent", Agents: []string{lead["id"].(string)}})
	if err != nil {
		t.Fatal(err)
	}
	check(privateChild.ID(), "GET", "", 404)
	check(privateChild.ID(), "POST", "/tasks", 404)
}

func TestPrimaryIsPrivateToHostOwner(t *testing.T) {
	e := astart(t, t.TempDir())
	for _, plugin := range []kernel.Spec{subagent.Plugin, primary.Plugin, primary.APIPlugin} {
		if _, err := e.h.Load(plugin, kernel.LoadOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	p := kernel.Use[*primary.Service](e.h.Root(), primary.Key)
	a := p.Assistant()
	if code, out := e.do(t, tok, "GET", "/api/primary", nil); code != 200 || out["agent"] != a.ID() {
		t.Fatal(code, out)
	}
	if code, _ := e.do(t, tok, "DELETE", "/api/agents/"+a.ID(), nil); code != 409 {
		t.Fatal("deleted primary", code)
	}
	if code, out := e.do(t, tok, "POST", "/api/agents", map[string]any{"name": "Other", "primary": true}); code != 200 || out["primary"] == true {
		t.Fatal("client-set primary", code, out)
	}
	for _, role := range []string{"member", "admin"} {
		_, token := e.member(t, role, role)
		for _, path := range []string{"/api/primary", "/api/agents/" + a.ID(), "/api/sessions/" + a.Spec().Session + "/events"} {
			if code, _ := e.do(t, token, "GET", path, nil); code != 404 && code != 403 {
				t.Errorf("access %s %s: %d", role, path, code)
			}
		}
		_, out := e.do(t, token, "GET", "/api/agents", nil)
		if got := names(out, "agents", "name"); strings.Contains(got, a.Spec().Name) {
			t.Fatal("private agent visible", role)
		}
	}
	pair, err := e.ds.StartPairing("mobile")
	if err != nil {
		t.Fatal(err)
	}
	phone, err := e.ds.Redeem(pair.Code, "owner", "ios", "lan")
	if err != nil {
		t.Fatal(err)
	}
	if code, _ := e.do(t, phone.Token, "GET", "/api/primary", nil); code != 200 {
		t.Fatal("owner mobile", code)
	}
	if code, _ := e.do(t, phone.Token, "POST", "/api/primary", map[string]string{"action": "pair"}); code != 403 {
		t.Fatal("mobile paired without desktop", code)
	}
}

// A message names the conversation it goes to in its body. Being allowed to
// work with the agent is not enough: the person must be able to act in that
// conversation too, or a member posts into (and rewinds) one they cannot see.
func TestMessageSessionMustBeReachable(t *testing.T) {
	e := astart(t, t.TempDir())
	_, bobTok := e.member(t, "Bob", "member")
	_, pub := e.do(t, tok, "POST", "/api/teams", map[string]any{"name": "Public", "visibility": "public"})
	_, priv := e.do(t, tok, "POST", "/api/teams", map[string]any{"name": "Secret", "visibility": "private"})
	pubID, privID := pub["id"].(string), priv["id"].(string)
	e.do(t, tok, "POST", "/api/agents", map[string]any{"name": "Pub", "team": pubID})
	_, sec := e.do(t, tok, "POST", "/api/agents", map[string]any{"name": "Sec", "team": privID})
	if code, _ := e.do(t, bobTok, "POST", "/api/teams/"+pubID+"/join", nil); code != 200 {
		t.Fatal("join", code)
	}
	agents := kernel.Use[*agent.Registry](e.h.Root(), agent.ServiceKey)
	pubAgent, _ := agents.Get("pub")
	pubAgent.Pause() // nothing runs: only what gets queued matters
	// the private team's room, with the public team's agent invited
	room, err := agents.Sessions().Create(session.Meta{Kind: "channel", Team: privID, Agents: []string{"pub"}})
	if err != nil {
		t.Fatal(err)
	}
	// a private conversation Sec handed over to Pub
	private, err := agents.Sessions().Create(session.Meta{Kind: "agent", Agents: []string{sec["id"].(string), "pub"}})
	if err != nil {
		t.Fatal(err)
	}
	seq := private.MustAppend(session.TypeUserMessage, "", session.UserMessage{Text: "secret plan", To: "pub"}).Seq
	for _, id := range []string{room.ID(), private.ID()} {
		if code, _ := e.do(t, bobTok, "GET", "/api/sessions/"+id+"/events", nil); code != 404 {
			t.Fatalf("setup: bob reads %s: %d", id, code)
		}
		if code, _ := e.do(t, bobTok, "POST", "/api/agents/pub/messages", map[string]any{"text": "hi", "session": id}); code != 404 {
			t.Errorf("bob posted into a conversation he cannot see: %d", code)
		}
	}
	if code, _ := e.do(t, bobTok, "POST", "/api/agents/pub/resend", map[string]any{"session": private.ID(), "seq": seq}); code != 404 {
		t.Errorf("bob resent a message of a conversation he cannot see: %d", code)
	}
	if q := pubAgent.Queue(); len(q) != 0 {
		t.Errorf("%d inputs queued from a person without access", len(q))
	}
	if _, ok := private.Last(session.TypeRewind); ok {
		t.Error("hidden conversation rewound")
	}
	// the owner still reaches both, and Bob his agent's own conversation
	if code, _ := e.do(t, tok, "POST", "/api/agents/pub/messages", map[string]any{"text": "hi", "session": room.ID()}); code != 200 {
		t.Errorf("owner: %d", code)
	}
	if code, _ := e.do(t, bobTok, "POST", "/api/agents/pub/messages", map[string]any{"text": "hi", "session": pubAgent.Spec().Session}); code != 200 {
		t.Errorf("bob in the agent's own conversation: %d", code)
	}
}

// H1: Owner must not bypass personal chat isolation through /api/sessions/{id}
// or /api/approvals/{callId}.
func TestOwnerIsolatedFromOtherPeoplesChatSessionsAndApprovals(t *testing.T) {
	e := astart(t, t.TempDir())
	_, bobTok := e.member(t, "Bob", "member")
	_, bobChat := e.do(t, bobTok, "POST", "/api/agents", map[string]any{"kind": "chat"})
	bobAgentID := bobChat["id"].(string)
	bobSessID := bobChat["session"].(string)

	// Bob forks his own personal chat
	code, forked := e.do(t, bobTok, "POST", "/api/sessions/"+bobSessID+"/fork", map[string]any{"title": "Bob branch"})
	if code != 200 {
		t.Fatalf("bob fork: %d %v", code, forked)
	}
	bobForkID := forked["meta"].(map[string]any)["id"].(string)

	// Owner cannot reach Bob's chat agent, session events, fork, or delete Bob's fork
	for _, tc := range []struct{ method, path string }{
		{"GET", "/api/agents/" + bobAgentID},
		{"GET", "/api/sessions/" + bobSessID + "/events"},
		{"POST", "/api/sessions/" + bobSessID + "/fork"},
		{"DELETE", "/api/sessions/" + bobForkID},
	} {
		if code, out := e.do(t, tok, tc.method, tc.path, map[string]any{}); code != 404 {
			t.Errorf("owner %s %s: got %d want 404 (%v)", tc.method, tc.path, code, out)
		}
	}

	// Register a pending approval belonging to Bob's personal chat session
	in := kernel.Use[*approval.Inbox](e.h.Root(), approval.InboxKey)
	waitCh := make(chan approval.Decision, 1)
	go func() {
		d, _ := in.Respond(t.Context(), approval.Request{
			CallID:   "bob-chat-call",
			Agent:    bobAgentID,
			Session:  bobSessID,
			Tool:     "shell",
			Category: "read",
		})
		waitCh <- d
	}()
	deadline := time.Now().Add(2 * time.Second)
	for len(in.Pending()) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if len(in.Pending()) == 0 {
		t.Fatal("pending approval did not appear")
	}

	// Owner cannot see or decide Bob's chat approval
	if code, out := e.do(t, tok, "POST", "/api/approvals/bob-chat-call", map[string]any{"outcome": "allowed-once"}); code != 404 {
		t.Fatalf("owner decided bob's chat approval: %d %v", code, out)
	}
	// Bob can decide his own approval
	if code, out := e.do(t, bobTok, "POST", "/api/approvals/bob-chat-call", map[string]any{"outcome": "allowed-once"}); code != 200 {
		t.Fatalf("bob decided own chat approval: %d %v", code, out)
	}
	select {
	case d := <-waitCh:
		if d.Outcome != approval.OutcomeAllowedOnce {
			t.Fatalf("unexpected outcome: %+v", d)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("approval did not resolve")
	}
}

// H1: GET /api/achievements (including ?scope=) and GET /api/achievements/{id}
// must filter invisible private-team and personal-chat agents for mobile,
// viewer, and owner callers.
func TestAchievementsAccessControl(t *testing.T) {
	root := t.TempDir()
	e := astart(t, root)
	if _, err := e.h.Load(achievements.Plugin, kernel.LoadOptions{Config: map[string]any{"dir": root}}); err != nil {
		t.Fatal(err)
	}
	_, bobTok := e.member(t, "Bob", "member")
	_, viewerTok := e.member(t, "Val", "viewer")

	_, pub := e.do(t, tok, "POST", "/api/teams", map[string]any{"name": "Public", "visibility": "public"})
	_, priv := e.do(t, tok, "POST", "/api/teams", map[string]any{"name": "Secret", "visibility": "private"})
	_, pubAg := e.do(t, tok, "POST", "/api/agents", map[string]any{"name": "PubAg", "team": pub["id"]})
	_, secAg := e.do(t, tok, "POST", "/api/agents", map[string]any{"name": "SecAg", "team": priv["id"]})
	_, bobChat := e.do(t, bobTok, "POST", "/api/agents", map[string]any{"kind": "chat"})

	pubID, secID, bobChatID := pubAg["id"].(string), secAg["id"].(string), bobChat["id"].(string)

	ach := kernel.Use[*achievements.Service](e.h.Root(), achievements.ServiceKey)
	ach.Record(achievements.CustomEvent{AgentID: pubID, Metric: "pty_sessions", Delta: 1})
	ach.Record(achievements.CustomEvent{AgentID: secID, Metric: "pty_sessions", Delta: 5})
	ach.Record(achievements.CustomEvent{AgentID: bobChatID, Metric: "pty_sessions", Delta: 3})

	// Wait for the async achievements worker to apply all 3 events.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if det, err := ach.Detail("pty_pilot"); err == nil && det.Badge.Progress >= 9 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	// Non-admin (member & viewer) cannot inspect private agent scope.
	for name, token := range map[string]string{"bob": bobTok, "viewer": viewerTok} {
		for _, q := range []string{"?scope=" + secID, "?scope=agent:" + secID} {
			if code, _ := e.do(t, token, "GET", "/api/achievements"+q, nil); code != 404 {
				t.Errorf("%s GET /api/achievements%s: got %d want 404", name, q, code)
			}
		}
		// Global snapshot hides SecAg and omits private-team activity / quests.
		code, snap := e.do(t, token, "GET", "/api/achievements", nil)
		if code != 200 {
			t.Fatalf("%s GET /api/achievements: %d", name, code)
		}
		raw, _ := json.Marshal(snap)
		if strings.Contains(string(raw), secID) || strings.Contains(string(raw), "SecAg") {
			t.Errorf("%s global snapshot leaked private agent: %s", name, raw)
		}
		if snap["quests"] != nil {
			t.Errorf("%s non-admin should not receive workspace quests: %v", name, snap["quests"])
		}
		// Public scope snapshot also filters its agent list.
		code, pSnap := e.do(t, token, "GET", "/api/achievements?scope="+pubID, nil)
		if code != 200 {
			t.Fatalf("%s GET /api/achievements?scope=%s: %d", name, pubID, code)
		}
		pRaw, _ := json.Marshal(pSnap)
		if strings.Contains(string(pRaw), secID) || strings.Contains(string(pRaw), "SecAg") {
			t.Errorf("%s public-scope snapshot leaked private agent: %s", name, pRaw)
		}
		// Badge detail omits private contributors and their progress.
		code, det := e.do(t, token, "GET", "/api/achievements/pty_pilot", nil)
		if code != 200 {
			t.Fatalf("%s GET /api/achievements/pty_pilot: %d", name, code)
		}
		dRaw, _ := json.Marshal(det)
		if strings.Contains(string(dRaw), secID) || strings.Contains(string(dRaw), "SecAg") {
			t.Errorf("%s badge detail leaked private agent: %s", name, dRaw)
		}
		badge := det["badge"].(map[string]any)
		if prog := badge["progress"].(float64); prog >= 5 {
			t.Errorf("%s badge progress leaked private agent count: got %v", name, prog)
		}
	}

	// Viewer also cannot see Bob's personal chat.
	if code, _ := e.do(t, viewerTok, "GET", "/api/achievements?scope="+bobChatID, nil); code != 404 {
		t.Errorf("viewer accessed bob's chat achievements: %d", code)
	}

	// Owner cannot inspect Bob's personal chat in scope or contributors, while seeing SecAg.
	if code, _ := e.do(t, tok, "GET", "/api/achievements?scope="+bobChatID, nil); code != 404 {
		t.Errorf("owner accessed bob's chat achievements: %d", code)
	}
	code, ownerDet := e.do(t, tok, "GET", "/api/achievements/pty_pilot", nil)
	if code != 200 {
		t.Fatalf("owner detail: %d", code)
	}
	oRaw, _ := json.Marshal(ownerDet)
	if strings.Contains(string(oRaw), bobChatID) {
		t.Errorf("owner detail leaked bob's personal chat: %s", oRaw)
	}
	if !strings.Contains(string(oRaw), secID) {
		t.Errorf("owner detail should include SecAg: %s", oRaw)
	}
}

// H1: GET /api/agentdocs filters identities to visible agents and
// GET /api/agentdocs/page denies non-admin / viewer devices from borrowing the
// host's stored admin docs credentials.
func TestAgentDocsAccessControl(t *testing.T) {
	fakeDocs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "GET" && r.URL.Path == "/api/v1/me":
			fmt.Fprint(w, `{"user":{"id":"admin","name":"admin","kind":"agent"},"workspaces":[{"id":"ws1","name":"Docs","role":"owner"}]}`)
		case r.Method == "GET" && r.URL.Path == "/api/v1/workspaces/ws1/agents":
			fmt.Fprint(w, `{"agents":[]}`)
		case r.Method == "POST" && r.URL.Path == "/api/v1/workspaces/ws1/agents":
			var b struct{ Name, Scope string }
			_ = json.NewDecoder(r.Body).Decode(&b)
			w.WriteHeader(201)
			fmt.Fprintf(w, `{"agent":{"id":"id-%s","name":%q,"scope":%q},"token":"oad_%s"}`, b.Name, b.Name, b.Scope, b.Name)
		case r.Method == "GET" && r.URL.Path == "/api/v1/pages/secret1":
			fmt.Fprint(w, `{"kind":"page","id":"secret1","title":"Top Secret"}`)
		case r.Method == "GET" && r.URL.Path == "/api/v1/pages/secret1/content":
			fmt.Fprint(w, `{"markdown":"confidential","total":1}`)
		default:
			w.WriteHeader(200)
			fmt.Fprint(w, `{}`)
		}
	}))
	defer fakeDocs.Close()

	root := t.TempDir()
	e := astart(t, root)
	for _, x := range []struct {
		s   kernel.Spec
		cfg map[string]any
	}{
		{credentials.Plugin, map[string]any{"root": root}},
		{mcp.Plugin, map[string]any{"dir": root}},
		{agentdocs.Plugin, map[string]any{"dir": root}},
		{agentdocs.APIPlugin, nil},
	} {
		if _, err := e.h.Load(x.s, kernel.LoadOptions{Config: x.cfg}); err != nil {
			t.Fatal(x.s.Name, err)
		}
	}

	_, adminTok := e.member(t, "Ann", "admin")
	_, bobTok := e.member(t, "Bob", "member")
	_, viewerTok := e.member(t, "Val", "viewer")

	// Owner-paired mobile and viewer devices (not tied to a member record).
	pairMob, err := e.ds.StartPairing("mobile")
	if err != nil {
		t.Fatal(err)
	}
	ownerMob, err := e.ds.Redeem(pairMob.Code, "Owner Phone", "ios", "lan")
	if err != nil {
		t.Fatal(err)
	}
	pairView, err := e.ds.StartPairing("viewer")
	if err != nil {
		t.Fatal(err)
	}
	ownerView, err := e.ds.Redeem(pairView.Code, "Wall Screen", "web", "lan")
	if err != nil {
		t.Fatal(err)
	}

	_, pub := e.do(t, tok, "POST", "/api/teams", map[string]any{"name": "Public", "visibility": "public"})
	_, priv := e.do(t, tok, "POST", "/api/teams", map[string]any{"name": "Secret", "visibility": "private"})
	_, pubAg := e.do(t, tok, "POST", "/api/agents", map[string]any{"name": "PubDoc", "team": pub["id"]})
	_, secAg := e.do(t, tok, "POST", "/api/agents", map[string]any{"name": "SecDoc", "team": priv["id"]})
	pubID, secID := pubAg["id"].(string), secAg["id"].(string)

	svc := kernel.Use[*agentdocs.Service](e.h.Root(), agentdocs.ServiceKey)
	if _, err := svc.Connect(context.Background(), agentdocs.ConnectRequest{
		URL:    fakeDocs.URL,
		Token:  "oad_admin",
		Agents: []string{pubID, secID},
	}); err != nil {
		t.Fatal(err)
	}

	// GET /api/agentdocs filters identities and settings.agents for non-admins.
	for name, token := range map[string]string{"bob": bobTok, "viewer": viewerTok} {
		code, st := e.do(t, token, "GET", "/api/agentdocs", nil)
		if code != 200 {
			t.Fatalf("%s GET /api/agentdocs: %d", name, code)
		}
		raw, _ := json.Marshal(st)
		if strings.Contains(string(raw), secID) || strings.Contains(string(raw), "SecDoc") {
			t.Errorf("%s /api/agentdocs leaked private agent: %s", name, raw)
		}
		if !strings.Contains(string(raw), pubID) {
			t.Errorf("%s /api/agentdocs should include visible agent %s: %s", name, pubID, raw)
		}
	}

	// GET /api/agentdocs/page allows host owner/admin (non-viewer) and blocks members/viewers.
	pagePath := "/api/agentdocs/page?url=" + fakeDocs.URL + "/p/secret1"
	for name, tc := range map[string]struct {
		token string
		want  int
	}{
		"owner-desktop": {tok, 200},
		"owner-mobile":  {ownerMob.Token, 200},
		"host-admin":    {adminTok, 200},
		"member":        {bobTok, 403},
		"viewer-member": {viewerTok, 403},
		"viewer-device": {ownerView.Token, 403},
	} {
		code, out := e.do(t, tc.token, "GET", pagePath, nil)
		if code != tc.want {
			t.Errorf("%s GET %s: got %d want %d (%v)", name, pagePath, code, tc.want, out)
		}
	}
}

// H2: SSE filtering for achievement.unlocked, agent.deleted, git.changed,
// and computer.state across desktop owner, owner mobile, and mobile member.
func TestSSEEventFilteringHardening(t *testing.T) {
	root := t.TempDir()
	e := astart(t, root)
	if err := e.h.Root().Provide(computertools.ServiceKey, (*computertools.Service)(nil)); err != nil {
		t.Fatal(err)
	}
	for _, x := range []struct {
		s   kernel.Spec
		cfg map[string]any
	}{
		{achievements.Plugin, map[string]any{"dir": root}},
		{git.Plugin, map[string]any{"dir": root}},
		{git.APIPlugin, nil},
		{computertools.APIPlugin, nil},
	} {
		if _, err := e.h.Load(x.s, kernel.LoadOptions{Config: x.cfg}); err != nil {
			t.Fatal(x.s.Name, err)
		}
	}

	_, bobTok := e.member(t, "Bob", "member")
	pairMob, err := e.ds.StartPairing("mobile")
	if err != nil {
		t.Fatal(err)
	}
	ownerMob, err := e.ds.Redeem(pairMob.Code, "Owner Phone", "ios", "lan")
	if err != nil {
		t.Fatal(err)
	}
	_, pub := e.do(t, tok, "POST", "/api/teams", map[string]any{"name": "Public", "visibility": "public"})
	_, priv := e.do(t, tok, "POST", "/api/teams", map[string]any{"name": "Secret", "visibility": "private"})
	_, pubAg := e.do(t, tok, "POST", "/api/agents", map[string]any{"name": "PubSSE", "team": pub["id"]})
	_, secAg := e.do(t, tok, "POST", "/api/agents", map[string]any{"name": "SecSSE", "team": priv["id"]})
	_, bobChat := e.do(t, bobTok, "POST", "/api/agents", map[string]any{"kind": "chat"})
	pubID, secID, bobChatID := pubAg["id"].(string), secAg["id"].(string), bobChat["id"].(string)

	type sseFrame struct{ event, data string }
	subscribe := func(token string) (<-chan sseFrame, func()) {
		req, _ := http.NewRequest("GET", e.base+"/api/events", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		ch := make(chan sseFrame, 128)
		go func() {
			defer close(ch)
			sc := bufio.NewScanner(resp.Body)
			var cur sseFrame
			for sc.Scan() {
				line := sc.Text()
				if strings.HasPrefix(line, "event: ") {
					cur.event = strings.TrimPrefix(line, "event: ")
				} else if strings.HasPrefix(line, "data: ") {
					cur.data = strings.TrimPrefix(line, "data: ")
				} else if line == "" && cur.event != "" {
					ch <- cur
					cur = sseFrame{}
				}
			}
		}()
		// consume initial hello
		<-ch
		return ch, func() { resp.Body.Close() }
	}

	ownerSSE, closeOwner := subscribe(tok)
	defer closeOwner()
	ownerMobSSE, closeOwnerMob := subscribe(ownerMob.Token)
	defer closeOwnerMob()
	bobSSE, closeBob := subscribe(bobTok)
	defer closeBob()

	// 1. computer.state is desktop/admin-only.
	computertools.Changed.Emit(e.h.Root(), computertools.State{
		Live: []computertools.Live{{Agent: secID, App: "com.apple.Terminal", Action: "type"}},
	})
	// 2. git.changed omits local repo path and filters private agent.
	vcs.Changed.Emit(e.h.Root(), vcs.Event{Type: "git/commit", Repo: "/private/secret/repo/path", ID: "sha-sec", Agent: secID})
	vcs.Changed.Emit(e.h.Root(), vcs.Event{Type: "git/commit", Repo: "/private/pub/repo/path", ID: "sha-pub", Agent: pubID})
	// 3. achievement.unlocked filters private agent and carries both agentId and agent.
	hub := kernel.Use[*gateway.Gateway](e.h.Root(), gateway.ServiceKey).Hub()
	hub.Publish("achievement.unlocked", achievements.UnlockEvent{
		Kind: achievements.KindBadge, Scope: achievements.ScopeGlobal, BadgeID: "pty_pilot",
		NewTier: 1, AgentID: secID, Agent: secID, At: "2026-12-10T00:00:00Z",
	})
	hub.Publish("achievement.unlocked", achievements.UnlockEvent{
		Kind: achievements.KindBadge, Scope: achievements.ScopeGlobal, BadgeID: "pty_pilot",
		NewTier: 1, AgentID: pubID, Agent: pubID, At: "2026-12-10T00:00:01Z",
	})
	// 4. agent.deleted filters private team agent and personal chat.
	agents := kernel.Use[*agent.Registry](e.h.Root(), agent.ServiceKey)
	if err := agents.Delete(secID); err != nil {
		t.Fatal(err)
	}
	if err := agents.Delete(bobChatID); err != nil {
		t.Fatal(err)
	}
	if err := agents.Delete(pubID); err != nil {
		t.Fatal(err)
	}

	collectUntil := func(name string, ch <-chan sseFrame) []sseFrame {
		var seen []sseFrame
		deadline := time.After(3 * time.Second)
		for {
			select {
			case f := <-ch:
				seen = append(seen, f)
				if f.event == "agent.deleted" && strings.Contains(f.data, pubID) {
					return seen
				}
			case <-deadline:
				t.Fatalf("%s timed out waiting for pub agent.deleted; saw %+v", name, seen)
			}
		}
	}

	bobSeen := collectUntil("bob", bobSSE)
	var sawBobPubGit, sawBobPubAch, sawBobOwnChatDel bool
	for _, f := range bobSeen {
		if f.event == "computer.state" {
			t.Errorf("bob received computer.state: %+v", f)
		}
		if strings.Contains(f.data, secID) || strings.Contains(f.data, "/private/secret/repo/path") || strings.Contains(f.data, "/private/pub/repo/path") {
			t.Errorf("bob received leaked private/repo data in %s: %s", f.event, f.data)
		}
		if f.event == "git.changed" && strings.Contains(f.data, "sha-pub") {
			sawBobPubGit = true
		}
		if f.event == "achievement.unlocked" && strings.Contains(f.data, pubID) {
			if !strings.Contains(f.data, `"agentId":"`+pubID+`"`) || !strings.Contains(f.data, `"agent":"`+pubID+`"`) {
				t.Errorf("achievement.unlocked missing agentId/agent keys: %s", f.data)
			}
			sawBobPubAch = true
		}
		if f.event == "agent.deleted" && strings.Contains(f.data, bobChatID) {
			sawBobOwnChatDel = true
		}
	}
	if !sawBobPubGit || !sawBobPubAch || !sawBobOwnChatDel {
		t.Errorf("bob missing expected visible events: pubGit=%v pubAch=%v ownChatDel=%v (all=%+v)",
			sawBobPubGit, sawBobPubAch, sawBobOwnChatDel, bobSeen)
	}

	ownerMobSeen := collectUntil("owner-mobile", ownerMobSSE)
	for _, f := range ownerMobSeen {
		if f.event == "computer.state" {
			t.Errorf("owner mobile received desktop-only computer.state: %+v", f)
		}
	}

	ownerSeen := collectUntil("owner-desktop", ownerSSE)
	var sawOwnerComp, sawOwnerSecDel bool
	for _, f := range ownerSeen {
		if f.event == "agent.deleted" && strings.Contains(f.data, bobChatID) {
			t.Errorf("owner received bob's personal chat deletion: %+v", f)
		}
		if f.event == "computer.state" {
			sawOwnerComp = true
		}
		if f.event == "agent.deleted" && strings.Contains(f.data, secID) {
			sawOwnerSecDel = true
		}
	}
	if !sawOwnerComp || !sawOwnerSecDel {
		t.Errorf("owner missing expected events: computer=%v secDel=%v", sawOwnerComp, sawOwnerSecDel)
	}
}
