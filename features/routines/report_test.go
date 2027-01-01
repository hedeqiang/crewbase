package routines_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/credentials"
	"github.com/hedeqiang/crewbase/capabilities/notify"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/im"
	"github.com/hedeqiang/crewbase/features/im/imtest"
	"github.com/hedeqiang/crewbase/features/routines"
	"github.com/hedeqiang/crewbase/internal/textutil"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/llm/mock"
)

type reportPolicy struct{ allow bool }

func (d *reportPolicy) CanExportReport(agent, source string, started time.Time) bool {
	return d.allow && source == "logs" && agent == "monitor" && !started.IsZero()
}

func TestRoutineReportReachesOnlyAuthorizedGateway(t *testing.T) {
	h := restartHost(t, t.TempDir())
	t.Cleanup(h.Close)
	root := h.Root()
	svc := kernel.Use[*routines.Service](root, routines.ServiceKey)
	worker, err := kernel.Use[*agent.Registry](root, agent.ServiceKey).Create(agent.Spec{Name: "Monitor"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.Load(credentials.Plugin, kernel.LoadOptions{}); err != nil {
		t.Fatal(err)
	}
	f := imtest.NewFake()
	if _, err := h.Load(imtest.Plugin("lark", f), kernel.LoadOptions{Config: map[string]any{"channel": "room", "chatAgents": map[string]any{"room": map[string]any{"allowed": []string{worker.ID()}}}}}); err != nil {
		t.Fatal(err)
	}
	f.Events(t)
	policy := &reportPolicy{true}
	root.MustProvide("datasources", policy)
	reg := kernel.Use[*tools.Registry](root, tools.ServiceKey)
	reg.Register(root, &tools.Tool{Name: "ds_query", Category: tools.CategoryRead, Execute: func(_ context.Context, c tools.Call) (tools.Result, error) {
		if c.String("datasource") == "unknown" {
			return tools.Errorf("agent is not authorized to switch SLS projects. privateDiagnostic"), nil
		}
		return tools.Text("privateRawRows"), nil
	}})
	task, err := svc.Create(routines.Routine{Name: "日报", Agent: worker.ID(), Mode: agent.ModeReadOnly, Prompt: "核对日志", Schedule: "daily 09:00"})
	if err != nil {
		t.Fatal(err)
	}
	ad, _ := kernel.Use[*llm.Registry](root, llm.ServiceKey).Get("mock")
	body := "# 报告\n" + strings.Repeat("重复", 1700) + "\n\n末尾待办"
	var step int
	ad.(*mock.Adapter).Script = func(llm.Request) (llm.Response, error) {
		step++
		if step > 2 {
			return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, body)}, nil
		}
		args := `{"datasource":"logs"}`
		if step == 1 {
			args = `{"datasource":"unknown"}`
		}
		call := &llm.ToolCall{ID: session.NewID("q"), Name: "ds_query", Args: []byte(args)}
		return llm.Response{Message: llm.Message{Role: llm.RoleAssistant, Parts: []llm.Part{{Type: "tool_call", ToolCall: call}}}}, nil
	}
	for index, want := range []string{"sent", "denied", "muted"} {
		step = 0
		policy.allow = index == 0
		ns := kernel.Use[*notify.Service](root, notify.ServiceKey)
		ns.SetEnabled(notify.KindRoutine, "lark", index != 2)
		if err := svc.RunNow(t.Context(), task.ID); err != nil {
			t.Fatal(err)
		}
		if !agentloop.WaitIdle(worker, 5*time.Second) {
			t.Fatal("timeout")
		}
		runs, err := svc.Runs(task.ID)
		if err != nil || len(runs) != index+1 {
			t.Fatal(err, len(runs))
		}
		run := runs[0]
		if run.Status != "incomplete" || !strings.Contains(run.Summary, "未获授权") || !strings.HasSuffix(run.Summary, body) || len(run.Deliveries) != 1 || run.Deliveries[0].Status != want {
			t.Fatalf("run=%s summary=%q deliveries=%+v, want %s", run.Status, textutil.TruncateBytes(run.Summary, 130), run.Deliveries, want)
		}
		posts := f.Posts()
		if len(posts) != 2 || runs[index].Deliveries[0].Sent != 2 || runs[index].Deliveries[0].Total != 2 {
			t.Fatalf("posts=%d receipt=%+v", len(posts), runs[index].Deliveries)
		}
		for i, part := range im.SplitReply(task.Name+"\n"+run.Summary, im.MaxRelay) {
			if posts[i].Msg.Body != part || strings.Contains(part, "private") {
				t.Fatalf("incorrect part %d", i)
			}
		}
		notices := ns.Recent()
		if len(notices) != index+1 || len(notices[index].Body) > 303 || len(svc.ComposeBrief().Attention[0].Summary) > 2003 {
			t.Fatal("preview exposed a full report")
		}
	}
}

func TestRestoreOnlyMatchingLegacyReport(t *testing.T) {
	h := restartHost(t, t.TempDir())
	t.Cleanup(h.Close)
	root := h.Root()
	svc := kernel.Use[*routines.Service](root, routines.ServiceKey)
	reg := kernel.Use[*agent.Registry](root, agent.ServiceKey)
	a, err := reg.Create(agent.Spec{Name: "Ops"})
	if err != nil {
		t.Fatal(err)
	}
	r, err := svc.Create(routines.Routine{Name: "test", Agent: a.ID(), Prompt: "check", Schedule: "daily 09:00"})
	if err != nil {
		t.Fatal(err)
	}
	ss, _ := reg.Sessions().Get(r.Session)
	body := strings.Repeat("检查", 500) + "最后一行"
	full := "检查不完整，部分工具执行失败。\n助手回复：" + body
	short := textutil.TruncateBytes(full, 2000)
	ss.MustAppend(session.TypeAssistantMessage, a.ID(), session.AssistantMessage{Message: llm.TextMessage(llm.RoleAssistant, body)})
	ss.MustAppend(session.TypeTurnEnd, a.ID(), agentloop.TurnEnd{Status: "completed", InputID: "one"})
	for _, id := range []string{"one", "two"} {
		ss.MustAppend(routines.TypeRun, a.ID(), routines.Run{Routine: r.ID, Input: id, Status: "incomplete", Summary: short})
	}
	runs, err := svc.Runs(r.ID)
	if err != nil || len(runs) != 2 || runs[0].Summary != short || runs[1].Summary != full {
		t.Fatal("legacy report not matched to the correct turn", err)
	}
}
