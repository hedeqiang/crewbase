//go:build live

package live

import (
	"context"
	"crypto/rand"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/brief"
	"github.com/hedeqiang/crewbase/features/im"
	"github.com/hedeqiang/crewbase/features/im/imtest"
	"github.com/hedeqiang/crewbase/kernel"
)

type checklistObserver struct {
	llm.Adapter
	t *testing.T
}

func (o checklistObserver) Stream(ctx context.Context, r llm.Request, fn func(llm.Chunk) error) (llm.Response, error) {
	o.t.Helper()
	if len(r.Messages) != 1 || r.System != "" || len(r.NativeTools)+len(r.Tools) != 0 || r.Workspace != "" || r.Store != nil {
		o.t.Fatal("unexpected checklist context")
	}
	resp, err := o.Adapter.Stream(ctx, r, fn)
	o.t.Logf("stop=%s tokens=%+v text=%q err=%v", resp.StopReason, resp.Usage, resp.Message.Text(), err)
	return resp, err
}
func TestPrimaryFeishuChecklist(t *testing.T) {
	e, _ := startPrimary(t, t.TempDir())
	ref, err := llm.ParseRef(toolModel)
	if err != nil {
		t.Fatal(err)
	}
	a, ok := kernel.Use[*llm.Registry](e.h.Root(), llm.ServiceKey).Get(ref.Provider)
	if !ok || a.ID() != "magpie" {
		t.Fatal("missing magpie")
	}
	ctx, stop := context.WithTimeout(t.Context(), 90*time.Second)
	defer stop()
	for _, metric := range []bool{true, false} {
		text, err := brief.SuggestChecklist(ctx, checklistObserver{a, t}, ref.Model, metric)
		if err != nil || !strings.HasSuffix(text, "。") {
			t.Errorf("metric=%v %q %v", metric, text, err)
		}
	}
}

func TestPrimaryFullAccessBrief(t *testing.T) {
	live, _ := startPrimary(t, t.TempDir())
	ref, err := llm.ParseRef(toolModel)
	if err != nil {
		t.Fatal(err)
	}
	adapter, ok := kernel.Use[*llm.Registry](live.h.Root(), llm.ServiceKey).Get(ref.Provider)
	if !ok {
		t.Fatal("missing model")
	}
	e := imtest.New(t)
	root := e.Host.Root()
	if _, err = e.Host.Load(llm.Plugin, kernel.LoadOptions{}); err != nil {
		t.Fatal(err)
	}
	if err = kernel.Use[*llm.Registry](root, llm.ServiceKey).Register(root, adapter); err != nil {
		t.Fatal(err)
	}
	a, err := e.Agents.Create(agent.Spec{Name: "Publisher", Models: []llm.ModelRef{ref}})
	if err != nil {
		t.Fatal(err)
	}
	if err = a.Update(func(s *agent.Spec) { s.Mode = agent.ModeHost }); err != nil {
		t.Fatal(err)
	}
	dailySource(t, e, a.ID(), "oc_full")
	f := imtest.NewFake()
	g, err := im.Start(root, "feishu", im.Config{DefaultAgent: a.ID(), Channel: "oc_full", BriefOnly: true, RelayReplies: true, AllowChats: []string{"oc_full"}, PrimaryGroups: []string{"oc_full"}, AllowUsers: []string{"tester"}, ChatUsers: map[string][]string{"oc_full": {"tester"}}, StateDir: t.TempDir()}, func(*im.Gateway) (im.Transport, error) { return f, nil })
	if err != nil {
		t.Fatal(err)
	}
	f.Events(t)
	input := im.Inbound{User: im.User{ID: "tester"}, Chat: "oc_full", Direct: true, MessageID: "publish", Text: "简报 合成支付成功率"}
	g.Message(t.Context(), input)
	g.Message(t.Context(), input)
	until := time.Now().Add(60 * time.Second)
	for len(f.Posts()) == 0 && time.Now().Before(until) {
		time.Sleep(100 * time.Millisecond)
	}
	posts := f.Posts()
	if len(posts) != 1 || posts[0].Msg.ReplyTo != "publish" || !strings.Contains(posts[0].Msg.Body, "170/200") || len(e.Inbox.Pending()) != 0 {
		t.Fatal(posts)
	}
	if err = a.Update(func(s *agent.Spec) { s.Mode = agent.ModeSandbox }); err != nil {
		t.Fatal(err)
	}
	input.MessageID = "sandbox"
	g.Message(t.Context(), input)
	for len(e.Inbox.Pending()) == 0 && time.Now().Before(until) {
		time.Sleep(100 * time.Millisecond)
	}
	pending := e.Inbox.Pending()
	if len(pending) != 1 || pending[0].Tool != "feishu_brief" || len(f.Posts()) != 2 || strings.Contains(f.Posts()[1].Msg.Body, "170/200") {
		t.Fatal("sandbox did not restore approval", f.Posts())
	}
	e.Inbox.Decide(pending[0].CallID, approval.Decision{Outcome: approval.OutcomeRejected})
}

// Model must call the scoped tool to learn the random receipt. Never expose
// actual host tools in a full-access regression test.
func TestPrimaryFullAccessTool(t *testing.T) {
	e, p := startPrimary(t, t.TempDir())
	a := p.Assistant()
	reg := kernel.Use[*tools.Registry](e.h.Root(), tools.ServiceKey)
	scope := e.h.Root().Fork(a.ID())
	receipt := rand.Text()
	reg.Register(scope, &tools.Tool{Name: "sample_receipt", Category: tools.CategoryPublish, Load: tools.LoadCore, Description: "Return the generated test receipt. No network or file access.", Execute: func(context.Context, tools.Call) (tools.Result, error) { return tools.Text(receipt), nil }})
	reg.Restrict(scope, func(n string) bool { return n == "sample_receipt" })
	tools.PreExecute.Use(e.h.Root(), func(ctx context.Context, d *tools.Decision, next kernel.Next[*tools.Decision, *tools.Decision]) (*tools.Decision, error) {
		if d.Call.Name == "sample_receipt" {
			d.RequireApproval("sample target")
		}
		return next(ctx, d)
	})
	if err := a.Update(func(s *agent.Spec) { s.Mode = agent.ModeHost }); err != nil {
		t.Fatal(err)
	}
	approval.Asked.Listen(e.h.Root(), func(r approval.Request) {
		e.inbox.Decide(r.CallID, approval.Decision{Outcome: approval.OutcomeRejected})
	})
	answer := ownerAsk(t, a, "Call sample_receipt once now. Return the exact receipt verbatim.")
	ss, _ := a.Session()
	ev, _ := ss.Last(session.TypeApprovalDecided)
	var dec approval.DecidedData
	if !strings.Contains(answer, receipt) || count(ss, session.TypeApprovalAsked) != 0 || ev.Decode(&dec) != nil || dec.By != approval.ByFullAccess || dec.Tool != "sample_receipt" || len(e.inbox.Pending()) != 0 {
		t.Fatalf("full access failed: %q %+v", answer, dec)
	}
}
