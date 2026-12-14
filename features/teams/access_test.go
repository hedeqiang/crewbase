package teams_test

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/capabilities/notify"
	"github.com/hedeqiang/crewbase/capabilities/subagent"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/prompt"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/api"
	"github.com/hedeqiang/crewbase/features/channel"
	"github.com/hedeqiang/crewbase/features/console"
	"github.com/hedeqiang/crewbase/features/devices"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/features/members"
	"github.com/hedeqiang/crewbase/features/router"
	"github.com/hedeqiang/crewbase/features/routines"
	"github.com/hedeqiang/crewbase/features/schedule"
	"github.com/hedeqiang/crewbase/features/taskboard"
	"github.com/hedeqiang/crewbase/features/teams"
	"github.com/hedeqiang/crewbase/features/workflows"
	"github.com/hedeqiang/crewbase/features/workitems"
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

func TestPrivateAssistant(t *testing.T) {
	e := astart(t, t.TempDir())
	if _, err := e.h.Load(workitems.Plugin, kernel.LoadOptions{}); err != nil {
		t.Fatal(err)
	}
	bob, bt := e.member(t, "Bob", "member")
	_, ct := e.member(t, "Cat", "member")
	get := func(fresh bool) (string, string) {
		code, out := e.do(t, bt, "POST", "/api/assistant", map[string]any{"fresh": fresh, "owner": "owner"})
		if code != 200 {
			t.Fatal(code, out)
		}
		a := out["agent"].(map[string]any)
		if a["owner"] != bob || a["mode"] != "ask" || a["kind"] != "assistant" || a["name"] != agent.AssistantDefaultName {
			t.Fatal(a)
		}
		return a["id"].(string), out["meta"].(map[string]any)["id"].(string)
	}
	id, home := get(false)
	if a, s := get(false); a != id || s != home {
		t.Fatal(a, s)
	}
	a, s := get(true)
	if a != id || s == home {
		t.Fatal(a, s)
	}
	for _, token := range []string{tok, ct} {
		for _, path := range []string{"/api/agents/" + id, "/api/agents/" + id + "/work", "/api/sessions/" + s + "/events", "/api/sessions/" + home + "/events"} {
			if code, _ := e.do(t, token, "GET", path, nil); code != 404 {
				t.Fatal(path, code)
			}
		}
	}
	if code, _ := e.do(t, bt, "POST", "/api/agents", map[string]string{"kind": "assistant", "name": "fake"}); code == 200 {
		t.Fatal("forged")
	}
	if code, _ := e.do(t, tok, "POST", "/api/channels", map[string]any{"name": "leak", "members": []string{id}}); code == 200 {
		t.Fatal("shared")
	}
	reg := kernel.Use[*agent.Registry](e.h.Root(), agent.ServiceKey)
	mine, _ := reg.Get(id)
	mine.Pause()
	done := make(chan agentloop.TurnEndEvent, 1)
	agentloop.TurnEnded.Listen(e.h.Root(), func(ev agentloop.TurnEndEvent) {
		if ev.Agent == id {
			done <- ev
		}
	})
	if _, err := mine.Enqueue(agent.Input{Session: s, Text: "queued while authorized"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := kernel.Use[*members.Service](e.h.Root(), members.ServiceKey).Remove(bob); err != nil {
		t.Fatal(err)
	}
	mine.Resume()
	select {
	case ev := <-done:
		if ev.Status != "rejected" || !strings.Contains(ev.Error, "owner") {
			t.Fatal(ev)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("queue stalled")
	}
	if err := reg.Delete(id); err != nil {
		t.Fatal(err)
	}
	if code, _ := e.do(t, tok, "GET", "/api/sessions/"+s+"/events", nil); code != 404 {
		t.Fatal("orphan", code)
	}
}

func TestAssistantWorkRecovery(t *testing.T) {
	root := t.TempDir()
	start := func() *aenv {
		e := astart(t, root)
		if _, err := e.h.Load(workitems.Plugin, kernel.LoadOptions{}); err != nil {
			t.Fatal(err)
		}
		return e
	}
	e := start()
	_, home := e.do(t, tok, "POST", "/api/assistant", map[string]bool{})
	id := home["agent"].(map[string]any)["id"].(string)
	reg := kernel.Use[*agent.Registry](e.h.Root(), agent.ServiceKey)
	a, _ := reg.Get(id)
	ss, _ := a.Session()
	ss.MustAppend(session.TypeInputQueued, id, agent.Input{ID: "in1", Text: "sample", Session: ss.ID()})
	ss.MustAppend(session.TypeInputClaimed, id, map[string]string{"id": "in1"})
	ss.MustAppend(session.TypeTurnStart, id, agentloop.TurnStart{Input: "in1"})
	ss.MustAppend(session.TypeToolResult, id, llm.ToolResult{Name: "check"})
	ss.MustAppend(session.TypeAssistantMessage, id, session.AssistantMessage{Message: llm.TextMessage("assistant", "answer")})
	ev := ss.MustAppend(session.TypeTurnEnd, id, agentloop.TurnEnd{Status: "completed"})
	path := "/api/agents/" + id + "/work"
	check := func(want string) {
		t.Helper()
		code, out := e.do(t, tok, "GET", path, nil)
		if code != 200 || names(out, "items", "status") != want {
			t.Fatal(code, out)
		}
	}
	check("review")
	review := map[string]any{"session": ss.ID(), "id": "in1", "seq": ev.Seq, "decision": "accepted"}
	if code, out := e.do(t, tok, "POST", path, review); code != 200 {
		t.Fatal(code, out)
	}
	if code, _ := e.do(t, tok, "POST", path, review); code != 409 {
		t.Fatal(code)
	}
	check("accepted")
	e.h.Close()
	e = start()
	check("accepted")
	_, same := e.do(t, tok, "POST", "/api/assistant", map[string]bool{})
	if same["agent"].(map[string]any)["id"] != id {
		t.Fatal(same)
	}
}

// A lead is an ordinary team bot. Its workbench may read its direct session,
// never a private assistant, channel or unrelated session with the same actor.
func TestTeamLeadTemplate(t *testing.T) {
	root := t.TempDir()
	e := astart(t, root)
	if _, err := e.h.Load(workitems.Plugin, kernel.LoadOptions{}); err != nil {
		t.Fatal(err)
	}
	ensure := func() string {
		t.Helper()
		code, out := e.do(t, tok, "POST", "/api/agents", map[string]any{
			"template": "lead", "name": "主理人", "role": "主理人", "ensureLead": true, "greet": true, "mode": "sandbox",
		})
		if code != 200 || out["template"] != "lead" || out["kind"] != nil || out["mode"] != "ask" {
			t.Fatal(code, out)
		}
		return out["id"].(string)
	}
	id := ensure()
	reg := kernel.Use[*agent.Registry](e.h.Root(), agent.ServiceKey)
	a, _ := reg.Get(id)
	ss, err := a.Session()
	if err != nil {
		t.Fatal(err)
	}
	if _, exists := ss.Last(session.TypeInputQueued); exists || ss.Meta().PrivateAgent != "" {
		t.Fatal("default lead must be a normal idle bot")
	}
	if err := a.Update(func(sp *agent.Spec) { sp.Name = "Studio" }); err != nil {
		t.Fatal(err)
	}
	if ensure() != id || a.Spec().Name != "Studio" {
		t.Fatal("a changed name must survive startup")
	}
	other, err := reg.Sessions().Create(session.Meta{Kind: "agent", Agents: []string{id}})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []*session.Session{ss, other} {
		s.MustAppend(session.TypeInputQueued, id, agent.Input{ID: s.ID(), Session: s.ID(), Text: s.ID()})
	}
	path := "/api/agents/" + id + "/work"
	if code, out := e.do(t, tok, "GET", path, nil); code != 200 || names(out, "items", "title") != ss.ID() {
		t.Fatal(code, out)
	}
	if code, _ := e.do(t, tok, "POST", path, map[string]any{"session": other.ID(), "decision": "resolved"}); code != 404 {
		t.Fatal("unrelated session can be reviewed", code)
	}
	if code, out := e.do(t, tok, "POST", "/api/channels", map[string]any{"name": "Project", "members": []string{id}}); code != 200 {
		t.Fatal("normal lead must be eligible for channels", code, out)
	}
	e.h.Close()
	e = astart(t, root)
	if ensure() != id {
		t.Fatal("lead not reused on restart")
	}
}
