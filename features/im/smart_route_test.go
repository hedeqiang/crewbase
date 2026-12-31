package im_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/features/im"
	"github.com/hedeqiang/crewbase/features/im/imtest"
	"github.com/hedeqiang/crewbase/features/router"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/llm/mock"
)

type routingModel struct {
	*mock.Adapter
	answer string
	err    error
	calls  []llm.Request
}

func (m *routingModel) Stream(ctx context.Context, req llm.Request, _ func(llm.Chunk) error) (llm.Response, error) {
	m.calls = append(m.calls, req)
	if _, ok := ctx.Deadline(); !ok {
		return llm.Response{}, errors.New("routing deadline missing")
	}
	return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, m.answer)}, m.err
}

func TestFeishuSmartRouting(t *testing.T) {
	e := imtest.New(t)
	load := func(spec kernel.Spec, cfg map[string]any) {
		t.Helper()
		if _, err := e.Host.Load(spec, kernel.LoadOptions{Config: cfg}); err != nil {
			t.Fatal(err)
		}
	}
	load(llm.Plugin, nil)
	root := e.Host.Root()
	model := &routingModel{Adapter: mock.New("cheap", 8192), answer: "2"}
	reg := kernel.Use[*llm.Registry](root, llm.ServiceKey)
	if err := reg.Register(root, model); err != nil {
		t.Fatal(err)
	}
	load(router.Plugin, map[string]any{"routes": []map[string]string{{"task": "title", "model": "cheap/default"}}})
	create := func(name, role, team string) *agent.Agent {
		t.Helper()
		a, err := e.Agents.Create(agent.Spec{Name: name, Role: role, Team: team, Models: []llm.ModelRef{{Provider: "cheap", Model: "main"}}, Instructions: "private instructions never sent"})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	db := create("DB", "订单查询", "")
	logs := create("SLS", "日志排障", "")
	create("Forbidden", "不可见", "")
	create("Outside", "其他团队", "other")
	local := mock.New("local", 8192)
	local.SetKind("local")
	if err := reg.Register(root, local); err != nil {
		t.Fatal(err)
	}
	private, err := e.Agents.Create(agent.Spec{Name: "Local", Models: []llm.ModelRef{{Provider: "local", Model: "default"}}})
	if err != nil {
		t.Fatal(err)
	}
	f := imtest.NewFake()
	load(imtest.Plugin("feishu", f), map[string]any{
		"channel": "A", "allowUsers": []string{"ada"}, "team": "default", "defaultAgent": db.ID(), "relayReplies": true, "ratePerMinute": 60000,
		"chatAgents": map[string]any{
			"A": map[string]any{"allowed": []string{db.ID(), logs.ID(), "outside"}},
			"B": map[string]any{"allowed": []string{logs.ID()}},
			"C": map[string]any{"defaultAgent": ""},
			"D": map[string]any{"allowed": []string{}},
			"E": map[string]any{"defaultAgent": "removed", "allowed": []string{db.ID(), logs.ID()}},
			"F": map[string]any{"allowed": []string{db.ID(), private.ID()}},
		},
	})
	g := kernel.Use[*im.Gateway](root, im.ServicePrefix+"feishu")
	f.Events(t)
	// Check each dispatch independently, including the queues of forbidden
	// agents and the number of extra calls for this particular message.
	check := func(in im.Inbound, want *agent.Agent, calls int) {
		t.Helper()
		queued := map[*agent.Agent]int{}
		for _, a := range e.Agents.List() {
			queued[a] = len(a.Queue())
		}
		before := len(model.calls)
		g.Message(t.Context(), in)
		if got := len(model.calls) - before; got != calls {
			t.Fatalf("%s: got %d routing calls, want %d", in.MessageID, got, calls)
		}
		for a, n := range queued {
			if a == want {
				n++
			}
			if got := len(a.Queue()); got != n {
				t.Fatalf("%s: %s has %d queued messages, want %d", in.MessageID, a.ID(), got, n)
			}
		}
	}
	send := func(chat, thread, id, text string, want *agent.Agent, calls int) {
		t.Helper()
		check(im.Inbound{User: im.User{ID: "ada"}, Chat: chat, MessageID: id, Thread: thread, Text: text, Direct: true}, want, calls)
	}
	send("A", "", "a", "看看刚才的报错", logs, 1)
	req := model.calls[0]
	if req.Model != "default" || len(req.Messages) != 1 || len(req.Tools) != 0 {
		t.Fatal("expected a single lightweight classification without tools")
	}
	prompt := req.System + req.Messages[0].Text()
	for _, secret := range []string{"Forbidden", "Outside", "private instructions", "不可见", "其他团队"} {
		if strings.Contains(prompt, secret) {
			t.Fatal("routing leaked private or excluded material")
		}
	}
	if !strings.Contains(prompt, "日志排障") || !strings.Contains(prompt, "看看刚才的报错") {
		t.Fatal("missing role or current message")
	}
	send("A", "", "a", "duplicate", nil, 0)
	send("A", "a", "reply", "查下订单", logs, 0)
	if logs.Queue()[0].Session != logs.Queue()[1].Session {
		t.Fatal("a follow-up lost its session")
	}
	send("A", "a", "switch", "@db 手动切换", db, 0)
	if db.Queue()[0].Text != "手动切换" {
		t.Fatal("explicit address should be stripped")
	}
	send("A", "a", "blocked", "@forbidden 越权", nil, 0)
	send("A", "", "missing", "@missing 无此助手", nil, 0)
	send("B", "", "single", "只有一位", logs, 0)
	send("C", "", "manual", "必须点名", nil, 0)
	send("C", "", "named", "＠sls 看日志", logs, 0)
	send("D", "", "empty", "无人可用", nil, 0)
	check(im.Inbound{User: im.User{ID: "stranger"}, Chat: "A", Direct: true, MessageID: "unknown", Text: "ignore"}, nil, 0)
	check(im.Inbound{User: im.User{ID: "ada"}, Chat: "A", MessageID: "plain", Text: "not addressed"}, nil, 0)
	check(im.Inbound{User: im.User{ID: "ada"}, Chat: "A", Direct: true, Private: true, MessageID: "dm", Text: "私聊"}, db, 0)
	send("F", "", "local", "只能在本地判断", db, 0)
	send("A", "", "cmd", "/status", db, 0)
	send("A", "", "denied", "forbidden：未授权", nil, 0)
	for _, text := range []string{"＠sls 查错误", "sls：查错误", "@sls：查错误", "SLS: 查错误"} {
		send("A", "", text, text, logs, 0)
		if q := logs.Queue(); q[len(q)-1].Text != "查错误" {
			t.Fatalf("address not stripped for %q", text)
		}
	}
	for _, bad := range []string{"0", "3", "-1", "@sls", "2 and 1", ""} {
		model.answer = bad
		send("A", "", "bad"+bad, "不确定", db, 1)
	}
	model.err = errors.New("provider offline")
	model.answer = "2"
	send("A", "", "fail", "模型不可用", db, 1)
	send("E", "", "no-default", "无法判断", nil, 1)
	if posts := f.Posts(); len(posts) == 0 || !strings.Contains(posts[len(posts)-1].Msg.Body, "助手ID：问题") {
		t.Fatal("an unavailable override should prompt for a name")
	}
	model.err = nil
	rt := kernel.Use[*router.Router](root, agentloop.RouterKey)
	rt.SetRoutes(nil)
	send("A", "", "colon", "订单号：12345", logs, 1)
	if q := logs.Queue(); model.calls[len(model.calls)-1].Model != "main" || q[len(q)-1].Text != "订单号：12345" {
		t.Fatal("no title route should use the agent model and preserve an ordinary colon")
	}
}
