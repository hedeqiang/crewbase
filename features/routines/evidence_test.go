package routines_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/notify"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/routines"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/llm/mock"
)

func probeCall(arg string) llm.Response {
	call := &llm.ToolCall{ID: session.NewID("probe"), Name: "probe", Args: []byte(fmt.Sprintf(`{"item":%q}`, arg))}
	return llm.Response{Message: llm.Message{Role: llm.RoleAssistant, Parts: []llm.Part{{Type: "tool_call", ToolCall: call}}}}
}

func verifiedQuiet(r *kernel.Context) func(llm.Request) llm.Response {
	kernel.Use[*tools.Registry](r, tools.ServiceKey).Register(r, &tools.Tool{Name: "probe", Category: tools.CategoryRead,
		Execute: func(context.Context, tools.Call) (tools.Result, error) { return tools.Text("ok"), nil }})
	return func(req llm.Request) llm.Response {
		if req.Messages[len(req.Messages)-1].Role != llm.RoleTool {
			return probeCall("status")
		}
		return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, routines.Sentinel)}
	}
}

func TestCheckRequiresEvidenceFromThisRun(t *testing.T) {
	h := restartHost(t, t.TempDir())
	t.Cleanup(h.Close)
	r := h.Root()
	svc := kernel.Use[*routines.Service](r, routines.ServiceKey)
	worker, err := kernel.Use[*agent.Registry](r, agent.ServiceKey).Create(agent.Spec{Name: "Monitor"})
	if err != nil {
		t.Fatal(err)
	}
	rt, err := svc.Create(routines.Routine{Name: "probe", Agent: worker.ID(), Prompt: "Check.", Schedule: "daily 09:00", Mode: agent.ModeReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	var notices []notify.Notification
	notify.Sent.Listen(r, func(n notify.Notification) { notices = append(notices, n) })
	var attempts int
	kernel.Use[*tools.Registry](r, tools.ServiceKey).Register(r, &tools.Tool{Name: "probe", Category: tools.CategoryRead,
		Execute: func(ctx context.Context, call tools.Call) (tools.Result, error) {
			switch call.String("item") {
			case "blocked":
				return tools.Result{Content: "privateDiagnostic", Blocked: true, IsError: true}, nil
			case "retry":
				attempts++
				if attempts == 1 {
					return tools.Errorf("privateDiagnostic"), nil
				}
			case "error":
				return tools.Errorf("privateDiagnostic"), nil
			}
			return tools.Text("ok"), nil
		}})
	ad, _ := kernel.Use[*llm.Registry](r, llm.ServiceKey).Get("mock")
	for _, tc := range []struct {
		probes              []string
		answer, status, has string
	}{
		{[]string{"blocked", "other"}, routines.Sentinel, routines.StatusIncomplete, "拒绝"},
		{[]string{"ok"}, routines.Sentinel, routines.StatusQuiet, ""},
		{nil, routines.Sentinel, routines.StatusIncomplete, "缺少"},
		{[]string{"error"}, "一切正常", routines.StatusIncomplete, "工具执行失败"},
		{[]string{"retry", "retry"}, routines.Sentinel, routines.StatusQuiet, ""},
		{[]string{"ok"}, "磁盘空间不足", routines.StatusAttention, "磁盘空间不足"},
	} {
		i := 0
		ad.(*mock.Adapter).Script = func(llm.Request) (llm.Response, error) {
			if i < len(tc.probes) {
				i++
				return probeCall(tc.probes[i-1]), nil
			}
			return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, tc.answer)}, nil
		}
		if err := svc.RunNow(t.Context(), rt.ID); err != nil {
			t.Fatal(err)
		}
		if !agentloop.WaitIdle(worker, 3*time.Second) {
			t.Fatal("timeout")
		}
		runs, err := svc.Runs(rt.ID)
		if err != nil || len(runs) == 0 || runs[0].Status != tc.status || !strings.Contains(runs[0].Summary, tc.has) ||
			strings.Contains(runs[0].Summary, "privateDiagnostic") || strings.Contains(runs[0].Summary, routines.Sentinel) {
			t.Fatalf("case %+v: runs=%+v err=%v", tc, runs, err)
		}
	}
	if brief := svc.ComposeBrief(); len(notices) != 4 || len(brief.Attention) != 4 || brief.Folded != 2 {
		t.Fatalf("brief=%+v notices=%v", brief, notices)
	}
	hook, err := svc.Create(routines.Routine{Name: "hook", Agent: worker.ID(), Prompt: "Check supplied payload.", Schedule: "webhook"})
	if err != nil {
		t.Fatal(err)
	}
	ad.(*mock.Adapter).Script = func(llm.Request) (llm.Response, error) {
		return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, routines.Sentinel)}, nil
	}
	if err := svc.RunWith(t.Context(), hook.ID, "key", []byte(`{"status":"healthy"}`)); err != nil {
		t.Fatal(err)
	}
	if !agentloop.WaitIdle(worker, 3*time.Second) {
		t.Fatal("timeout")
	}
	if runs, err := svc.Runs(hook.ID); err != nil || len(runs) != 1 || runs[0].Status != routines.StatusQuiet {
		t.Fatal(runs, err)
	}
}
