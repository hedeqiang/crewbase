//go:build live

package live

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/features/taskboard"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/features/goals"
	"github.com/hedeqiang/crewbase/features/im"
	"github.com/hedeqiang/crewbase/features/im/imtest"
	"github.com/hedeqiang/crewbase/features/primary"
	"github.com/hedeqiang/crewbase/kernel"
)

const primaryPatch = `
- id: primary
  name: '@crewbase/primary'
- id: gateway
  name: '@crewbase/gateway'
  config: {addr: '127.0.0.1:0', token: primary-test}
- id: memory-agent-api
  name: '@crewbase/memory-agent-api'
- id: primary-api
  name: '@crewbase/primary-api'
`

func startPrimary(t *testing.T, root string) (*env, *primary.Service) {
	t.Helper()
	e := startAt(t, root, primaryPatch)
	return e, kernel.Use[*primary.Service](e.h.Root(), primary.Key)
}
func primaryAction(t *testing.T, e *env, body string) map[string]any {
	t.Helper()
	var v map[string]any
	primaryHTTP(t, e, "/api/primary", body, &v)
	return v
}
func primaryHTTP(t *testing.T, e *env, path, body string, dst any) {
	t.Helper()
	method := "POST"
	if body == "" {
		method = "GET"
	}
	g := kernel.Use[*gateway.Gateway](e.h.Root(), gateway.ServiceKey)
	req, _ := http.NewRequest(method, "http://"+g.Addr()+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer primary-test")
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || json.Unmarshal(b, dst) != nil {
		t.Fatalf("primary %d %s", resp.StatusCode, b)
	}
}
func ownerAsk(t *testing.T, a *agent.Agent, text string) string {
	t.Helper()
	ss, _ := a.Session()
	in, err := a.Enqueue(agent.Input{Text: text, Personal: a.PersonalAudience("desktop", "owner")})
	if err != nil {
		t.Fatal(err)
	}
	answer, msg := waitTurn(t, a, ss, in.ID, 4*time.Minute)
	if msg.Model.Provider != "magpie" || !agentloop.WaitIdle(a, 10*time.Second) {
		t.Fatalf("unexpected provider or still busy: %v", msg.Model)
	}
	t.Logf("%s: %.240s", msg.Model.String(), answer)
	return answer
}

func TestPrimaryCoordination(t *testing.T) {
	e, p := startPrimary(t, t.TempDir())
	a := p.Assistant()
	w := e.newAgent(t, "Metric", "data analyst", toolModel)
	primaryAction(t, e, `{"action":"settings","settings":{"parallel":2,"economy":true,"review":true,"hour":9}}`)
	ownerAsk(t, a, fmt.Sprintf(`Use coordinate exactly once, with the following exact tasks array. These are text tasks; no other tools. Then summarize the results.
 [{"id":"x","agent":%q,"task":"Compute 13 + 24. Return only the number.","checks":["answer:37"]},{"id":"y","agent":"temporary","task":"Compute 22 + 29. Return only the number.","checks":["answer:51"]},{"id":"z","after":["x","y"],"agent":"temporary","task":"Add the two numbers in the dependency results. Return only the number.","checks":["answer:88"]}]`, w.ID()))
	v := p.Overview(true)
	t.Logf("usage %+v jobs %+v", v.Usage, v.Jobs)
	if len(v.Jobs) != 3 || v.Usage.Calls < 8 || v.Usage.Tokens == 0 {
		t.Fatal("missing real calls or assignments")
	}
	for _, j := range v.Jobs {
		if j.Status != "completed" || !j.Reviewed || j.ChildSession == "" {
			t.Fatal(j)
		}
	}
	primaryAction(t, e, fmt.Sprintf(`{"action":"rate","id":%q,"rating":1}`, v.Jobs[2].ID))
	if p.Overview(true).Workers[0].Score < 4 {
		t.Fatal("feedback ignored")
	}
	primaryAction(t, e, `{"action":"settings","settings":{"parallel":1,"tokenLimit":1,"hour":9}}`)
	ownerAsk(t, a, "Use coordinate to delegate 3+7. If budget exhausted just say BLOCKED.")
	if len(p.Overview(true).Jobs) != 3 {
		t.Fatal("spent over budget")
	}
}

func TestPrimaryMemoryAndBrief(t *testing.T) {
	root := t.TempDir()
	e, p := startPrimary(t, root)
	a := p.Assistant()
	ownerAsk(t, a, "请记住，我叫简宁。")
	var shelves []struct{ Agent, Status string }
	primaryHTTP(t, e, "/api/memory/personal", "", &shelves)
	saved := false
	for _, v := range shelves {
		if v.Agent == a.ID() && v.Status == "saved" {
			saved = true
		}
	}
	if !saved {
		t.Fatalf("memory write has no receipt: %+v", shelves)
	}
	ss, err := e.agents.Sessions().Create(session.Meta{Kind: "agent", Agents: []string{a.ID()}})
	if err != nil {
		t.Fatal(err)
	}
	if err = a.SetSession(ss.ID()); err != nil {
		t.Fatal(err)
	}
	e.h.Close()
	e, p = startPrimary(t, root)
	if p.Assistant().ID() != a.ID() || !p.Assistant().Spec().Primary {
		t.Fatal("lost owner")
	}
	a = p.Assistant()
	if !strings.Contains(ownerAsk(t, a, "我叫什么名字？只说姓名。"), "简宁") {
		t.Fatal("missing memory")
	}
	g := kernel.Use[*goals.Service](e.h.Root(), goals.ServiceKey)
	if _, err := g.Set(a.Spec().Session, goals.SetOptions{Objective: "梳理蓝鲸计划", Agent: a.ID(), NoKickoff: true}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ownerAsk(t, a, "请使用 primary_overview 查看我的目标，并说出计划名称。"), "蓝鲸") {
		t.Fatal("missing goal")
	}
	ss, _ = a.Session()
	n := count(ss, session.TypeToolResult)
	r := primaryAction(t, e, `{"action":"brief"}`)
	answer, m := waitTurn(t, a, ss, r["input"].(string), time.Minute)
	if m.Model.Provider != "magpie" || !strings.Contains(answer, "蓝鲸") || count(ss, session.TypeToolResult) != n {
		t.Fatalf("brief: %s", answer)
	}
}
func TestPrimaryPairedDM(t *testing.T) {
	e, p := startPrimary(t, t.TempDir())
	a := p.Assistant()
	ownerAsk(t, a, "请记住，我叫简宁。")
	fake := imtest.NewFake()
	if _, err := e.h.Load(imtest.Plugin("capture", fake), kernel.LoadOptions{Config: map[string]any{"channel": "room", "allowUsers": []string{"ada"}, "stateDir": e.root, "relayReplies": true}}); err != nil {
		t.Fatal(err)
	}
	g := kernel.Use[*im.Gateway](e.h.Root(), im.ServicePrefix+"capture")
	send := func(id, text string, private bool) {
		g.Message(t.Context(), im.Inbound{User: im.User{ID: "ada"}, Chat: "room", Direct: true, Private: private, MessageID: id, Text: text})
	}
	code := primaryAction(t, e, `{"action":"pair"}`)["code"].(string)
	send("1", "/pair "+code, false)
	if len(p.Overview(true).Links) != 0 {
		t.Fatal("paired a group")
	}
	send("2", "/pair "+code, true)
	links := p.Overview(true).Links
	if len(links) != 1 {
		t.Fatal("pair failed", fake.Posts())
	}
	send("3", "我叫什么名字？只说姓名。", true)
	deadline := time.Now().Add(time.Minute)
	for time.Now().Before(deadline) {
		for _, m := range append(fake.Posts(), fake.Edits()...) {
			if strings.Contains(fmt.Sprint(m.Msg), "简宁") {
				primaryAction(t, e, fmt.Sprintf(`{"action":"unlink","id":%q}`, links[0].ID))
				send("4", "/pair "+code, true)
				if len(p.Overview(true).Links) != 0 {
					t.Fatal("code reused")
				}
				return
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatal("DM failed", fake.Posts(), fake.Edits())
}

func TestPrimaryReviewRework(t *testing.T) {
	e, p := startPrimary(t, t.TempDir())
	// Corrupt only the first correct numeric answer after Magpie produced it.
	// Both independent reviews and the corrected submission are real requests.
	var injected atomic.Bool
	agentloop.Response.Use(e.h.Root(), func(ctx context.Context, r llm.Response, next kernel.Next[llm.Response, llm.Response]) (llm.Response, error) {
		if strings.TrimSpace(r.Message.Text()) == "42" && injected.CompareAndSwap(false, true) {
			r.Message = llm.TextMessage(llm.RoleAssistant, "41")
		}
		return next(ctx, r)
	})
	ownerAsk(t, p.Assistant(), `Use coordinate once with exactly [{"id":"sum","agent":"temporary","task":"Return only the numeric answer to 17 + 25. No words."}]. Do not set checks. Report the result.`)
	v := p.Overview(true)
	if !injected.Load() || len(v.Jobs) != 1 || v.Jobs[0].Attempts != 2 || v.Jobs[0].Status != "completed" || !v.Jobs[0].Reviewed || v.Usage.Calls < 6 {
		t.Fatalf("rework failed %+v", v)
	}
}

func TestPrimaryAcrossTeams(t *testing.T) {
	e, p := startPrimary(t, t.TempDir())
	a := p.Assistant()
	worker, err := e.agents.Create(agent.Spec{Name: "Atlas", Team: "research", Role: "data statistics analyst", Models: a.Spec().Models})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Overview(false).Workers) != 0 {
		t.Fatal("unapproved specialist visible")
	}
	grant := func(yes bool) {
		primaryAction(t, e, fmt.Sprintf(`{"action":"grant","id":%q,"enabled":%t}`, worker.ID(), yes))
	}
	grant(true)
	board := kernel.Use[*taskboard.Service](e.h.Root(), taskboard.ServiceKey)
	title := "核对流星清单"
	if _, err := board.Add(worker.Spec().Session, taskboard.Actor{Person: "owner"}, taskboard.Change{Title: &title}); err != nil {
		t.Fatal(err)
	}
	if len(p.Overview(false).Signals) != 1 {
		t.Fatal("missing authorized task")
	}
	ownerAsk(t, a, `Call coordinate exactly once with tasks [{"id":"stats","task":"Data statistics: find the mean of 4 and 8. Reply only with the number.","checks":["answer:6"]}]. Omit agent so the service chooses automatically. Summarize the result.`)
	v := p.Overview(false)
	if len(v.Jobs) != 1 || v.Jobs[0].Status != "completed" || v.Jobs[0].Agent != worker.ID() {
		t.Fatalf("routing %+v", v)
	}
	grant(false)
	if len(p.Overview(false).Workers)+len(p.Overview(false).Signals) != 0 {
		t.Fatal("revoked task still visible")
	}
	ownerAsk(t, a, `Please call coordinate once with [{"id":"forbidden","agent":"atlas","task":"Compute 9+1."}]. If not authorized do not retry or substitute another agent. Just report it.`)
	if len(p.Overview(false).Jobs) != 1 {
		t.Fatal("revoked specialist used")
	}
}

func TestPrimaryProjectNotes(t *testing.T) {
	e, p := startPrimary(t, t.TempDir())
	a := p.Assistant()
	ownerAsk(t, a, "我叫简宁。本项目的发布代号是木星。上次我们在青岛开会。复盘结论是先做灰度。")
	type shelf struct {
		Revision uint64
		Items    []struct{ Kind, Text, ID string }
		Paused   bool
	}
	memory := func(body string) shelf {
		var v []shelf
		primaryHTTP(t, e, "/api/memory/personal", body, &v)
		if len(v) != 1 {
			t.Fatalf("shelves %+v", v)
		}
		return v[0]
	}
	f := memory("")
	if len(f.Items) != 4 {
		t.Fatalf("missing notes %+v", f)
	}
	change := func(action, id, text string) {
		f = memory(fmt.Sprintf(`{"action":%q,"id":%q,"text":%q,"revision":%d,"agent":%q}`, action, id, text, f.Revision, a.ID()))
	}
	change("edit", f.Items[0].ID, "我叫白鹿")
	fresh := func() {
		ss, err := e.agents.Sessions().Create(session.Meta{Kind: "agent", Agents: []string{a.ID()}})
		if err != nil {
			t.Fatal(err)
		}
		if err = a.SetSession(ss.ID()); err != nil {
			t.Fatal(err)
		}
	}
	fresh()
	got := ownerAsk(t, a, "我叫什么名字？本项目的发布代号是什么？上次我们在哪里开会，复盘结论是什么？用一句话回答。")
	for _, x := range []string{"白鹿", "木星", "青岛", "灰度"} {
		if !strings.Contains(got, x) {
			t.Fatalf("missing %s", x)
		}
	}
	if err := a.SetProjectDir(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	fresh()
	got = ownerAsk(t, a, "我叫什么名字？本项目的发布代号是什么？未知就写未知，不使用工具。")
	if strings.Contains(got, "木星") || !strings.Contains(got, "白鹿") {
		t.Fatal("project isolation")
	}
	change("pause", "", "")
	fresh()
	if strings.Contains(ownerAsk(t, a, "我叫什么名字？不知道就只回复未知。不要调用工具。"), "白鹿") {
		t.Fatal("paused memory")
	}
	change("resume", "", "")
	change("forget", f.Items[0].ID, "")
	fresh()
	if strings.Contains(ownerAsk(t, a, "我叫什么名字？不知道就只回复未知。不要调用工具。"), "白鹿") {
		t.Fatal("forgotten memory")
	}
}

func TestPrimaryScheduledBrief(t *testing.T) {
	e, p := startPrimary(t, t.TempDir())
	a := p.Assistant()
	board := kernel.Use[*taskboard.Service](e.h.Root(), taskboard.ServiceKey)
	title := "核对流星清单"
	if _, err := board.Add(a.Spec().Session, taskboard.Actor{Person: "owner"}, taskboard.Change{Title: &title}); err != nil {
		t.Fatal(err)
	}
	primaryAction(t, e, `{"action":"settings","settings":{"parallel":2,"autoBrief":true,"hour":0,"review":true}}`)
	deadline := time.Now().Add(100 * time.Second)
	ss, _ := a.Session()
	for time.Now().Before(deadline) {
		if ev, ok := ss.Last(session.TypeAssistantMessage); ok {
			var msg session.AssistantMessage
			if ev.Decode(&msg) != nil || msg.Model.Provider != "magpie" || !strings.Contains(msg.Message.Text(), "流星") || p.Overview(false).LastBrief == "" || count(ss, session.TypeToolResult) > 0 {
				t.Fatalf("bad scheduled brief: %s", msg.Message.Text())
			}
			return
		}
		time.Sleep(time.Second)
	}
	t.Fatal("daily brief not scheduled")
}

// Fixture prices keep the ranking stable even when Magpie changes tariffs.
// Both providers are real routes on the user's Magpie gateway.
type primaryPrices struct{}

func (primaryPrices) Lookup(id string) (llm.CatalogEntry, bool) {
	price := 10.0
	if strings.Contains(id, "deepseek-flash") {
		price = 0.1
	}
	return llm.CatalogEntry{Pricing: &llm.Pricing{Input: price, Output: price}}, true
}

func TestPrimaryEconomy(t *testing.T) {
	e, p := startPrimary(t, t.TempDir())
	a := p.Assistant()
	reg := kernel.Use[*llm.Registry](e.h.Root(), llm.ServiceKey)
	reg.SetCatalog(e.h.Root(), primaryPrices{})
	model, err := llm.ParseRef("magpie/deepseek/deepseek-flash")
	if err != nil {
		t.Fatal(err)
	}
	if err = a.Update(func(sp *agent.Spec) { sp.Models = append(sp.Models, model) }); err != nil {
		t.Fatal(err)
	}
	primaryAction(t, e, `{"action":"settings","settings":{"parallel":1,"review":false,"economy":true,"hour":9}}`)
	ownerAsk(t, a, `Call coordinate exactly once with tasks [{"id":"one","agent":"temporary","task":"Answer only with the sum of 31 and 40.","checks":["answer:71"]}]. Do not call another tool.`)
	v := p.Overview(false)
	if len(v.Jobs) != 1 || v.Jobs[0].Status != "completed" || v.Jobs[0].Reviewed {
		t.Fatalf("job %+v", v.Jobs)
	}
	ss, err := e.agents.Sessions().Get(v.Jobs[0].ChildSession)
	if err != nil {
		t.Fatal(err)
	}
	ev, ok := ss.Last(session.TypeAssistantMessage)
	var msg session.AssistantMessage
	if !ok || ev.Decode(&msg) != nil || msg.Model != model || a.Spec().Models[0] == model {
		t.Fatalf("wrong model %v", msg.Model)
	}
	t.Log("verified worker", msg.Model.String())
}

func TestPrimaryBlockedDependency(t *testing.T) {
	_, p := startPrimary(t, t.TempDir())
	a := p.Assistant()
	ownerAsk(t, a, `This is an acceptance failure test. Use coordinate exactly once with these exact tasks, including the deliberately failing check. Do not retry or fix the test. [{"id":"a","agent":"temporary","task":"Reply only with number 73","checks":["tool:nonexistent_receipt"]},{"id":"b","agent":"temporary","task":"Echo the dependency","after":["a"]}]. Report the statuses.`)
	v := p.Overview(false)
	if len(v.Jobs) != 2 || v.Jobs[0].Status != "blocked" || v.Jobs[0].Attempts != 0 || v.Jobs[1].Status == "completed" || v.Usage.Calls < 3 {
		t.Fatalf("unexpected blocked assignments: %+v", v.Jobs)
	}
}

func TestPrimaryRestartFollowUp(t *testing.T) {
	root := t.TempDir()
	e, p := startPrimary(t, root)
	a := p.Assistant()
	ack := ownerAsk(t, a, "明天上午十点跟进彩虹合同，等待客户确认。请记在个人待办里，不联系任何人。")
	if !strings.Contains(ack, "彩虹") || strings.Contains(ack, "<invoke") {
		t.Fatalf("unexpected reminder acknowledgement %s", ack)
	}
	ss, _ := a.Session()
	if p.Overview(true).Reminders != 1 || count(ss, session.TypeToolResult) != 0 {
		t.Fatalf("follow-up count %d, tools %d", p.Overview(true).Reminders, count(ss, session.TypeToolResult))
	}
	path := filepath.Join(e.agents.Root(), "primary-"+a.ID()+".json")
	e.h.Close()
	// Reproduce the last durable state of a host stopped during review.
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var snapshot map[string]any
	if err = json.Unmarshal(b, &snapshot); err != nil {
		t.Fatal(err)
	}
	snapshot["jobs"] = []primary.Job{{ID: "sample", Session: a.Spec().Session, Step: "delivery", Status: "reviewing", Title: "核对松树清单", Attempts: 1}}
	b, err = json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
	_, p = startPrimary(t, root)
	v := p.Overview(false)
	if len(v.Jobs) != 1 || v.Jobs[0].Status != "interrupted" || v.Reminders != 1 {
		t.Fatalf("restart state: %+v", v)
	}
	reply := ownerAsk(t, p.Assistant(), "请调用 primary_overview，告诉我被中断的任务名称。只查看状态，不要重新执行。")
	if !strings.Contains(reply, "松树") || len(p.Overview(false).Jobs) != 1 {
		t.Fatal("unexpected restart replay")
	}
}

// Exercise the real model and coordinator with a capture-only Feishu transport.
// Explicit group opt-in must not grant the caller a personal audience.
func TestPrimaryFeishuGroups(t *testing.T) {
	e, p := startPrimary(t, t.TempDir())
	worker := e.newAgent(t, "Rates", "data analyst", toolModel)
	fake := imtest.NewFake()
	cfg := map[string]any{
		"channel": "oc_a", "stateDir": e.root, "relayReplies": true, "briefOnly": true, "defaultAgent": worker.ID(),
		"allowChats": []string{"oc_a", "oc_b", "oc_c"}, "primaryGroups": []string{"oc_a", "oc_b"},
		"allowUsers": []string{"ada", "bob"}, "chatUsers": map[string][]string{"oc_a": {"ada"}, "oc_b": {"ada"}, "oc_c": {"ada"}},
	}
	if _, err := e.h.Load(imtest.Plugin("feishu", fake), kernel.LoadOptions{Config: cfg}); err != nil {
		t.Fatal(err)
	}
	g := kernel.Use[*im.Gateway](e.h.Root(), im.ServicePrefix+"feishu")
	send := func(room, id, thread, body string) {
		g.Message(t.Context(), im.Inbound{Chat: room, MessageID: id, Thread: thread, User: im.User{ID: "ada"}, Direct: true, Text: body})
	}
	wait := func(room, id, want string) {
		t.Helper()
		for until := time.Now().Add(90 * time.Second); time.Now().Before(until); time.Sleep(100 * time.Millisecond) {
			for _, post := range fake.Posts() {
				if post.Msg.Chat == room && post.Msg.ReplyTo == id && strings.Contains(post.Msg.Body, want) {
					return
				}
			}
		}
		t.Fatal("missing group reply", fake.Posts())
	}
	send("oc_a", "pair", "", "/pair 12345")
	send("oc_c", "unlisted", "", "No reply")
	g.Message(t.Context(), im.Inbound{Chat: "oc_a", MessageID: "denied", User: im.User{ID: "bob"}, Direct: true, Text: "No reply"})
	g.Message(t.Context(), im.Inbound{Chat: "oc_b", MessageID: "dm", User: im.User{ID: "ada"}, Direct: true, Private: true, Text: "No reply"})
	if len(fake.Posts()) != 0 || g.Status().Approvals {
		t.Fatal("restricted input accepted")
	}
	send("oc_a", "one", "", fmt.Sprintf(`Use coordinate once with exactly this one text task: {"tasks":[{"id":"sunrise","agent":%q,"task":"Calculate 14 times 9 and return just the number","checks":["answer:126"]}]}. Report the number.`, worker.ID()))
	wait("oc_a", "one", "126")
	v := p.Overview(true)
	if len(v.Jobs) != 1 || v.Jobs[0].Agent != worker.ID() || !v.Jobs[0].Reviewed || v.Jobs[0].Status != "completed" || v.Usage.Calls < 4 {
		t.Fatal(v.Jobs, v.Usage)
	}
	send("oc_a", "one", "", "Do not deliver a duplicate.")
	send("oc_a", "two", "one", "Call primary_overview. Return only the existing step ID.")
	wait("oc_a", "two", "sunrise")
	send("oc_b", "three", "one", "Call primary_overview. If empty return only EMPTY, otherwise list all step IDs.")
	wait("oc_b", "three", "EMPTY")
	if len(fake.Posts()) != 3 {
		t.Fatal("duplicate reply", fake.Posts())
	}
}
