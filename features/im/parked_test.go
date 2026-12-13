package im_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/im"
	"github.com/hedeqiang/crewbase/features/im/imtest"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/llm/mock"
)

func TestParkedIMApprovalKeepsOriginalRequest(t *testing.T) {
	for _, revoke := range []bool{false, true} {
		name := "retained"
		if revoke {
			name = "revoked"
		}
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			e := imtest.New(t)
			root := e.Host.Root()
			for _, spec := range []kernel.Spec{llm.Plugin, agentloop.Plugin} {
				if _, err := e.Host.Load(spec, kernel.LoadOptions{}); err != nil {
					t.Fatal(err)
				}
			}
			m := mock.New("local", 0)
			m.Script = func(req llm.Request) (llm.Response, error) {
				last := req.Messages[len(req.Messages)-1]
				if last.Role == llm.RoleUser && (strings.Contains(last.Text(), "please check") || strings.Contains(last.Text(), "[Approved]")) {
					tc := &llm.ToolCall{ID: session.NewID("call"), Name: "check", Args: json.RawMessage(`{}`)}
					return llm.Response{StopReason: "tool_use", Message: llm.Message{Role: llm.RoleAssistant, Parts: []llm.Part{{Type: "tool_call", ToolCall: tc}}}}, nil
				}
				return llm.Response{StopReason: "end", Message: llm.TextMessage(llm.RoleAssistant, "done")}, nil
			}
			if err := kernel.Use[*llm.Registry](root, llm.ServiceKey).Register(root, m); err != nil {
				t.Fatal(err)
			}
			a, err := e.Agents.Create(agent.Spec{Name: "Kai", Models: []llm.ModelRef{{Provider: "local", Model: "default"}}})
			if err != nil {
				t.Fatal(err)
			}
			var runs atomic.Int32
			e.Tools.Register(root, &tools.Tool{Name: "check", Category: tools.CategoryRead, Description: "check", Execute: func(context.Context, tools.Call) (tools.Result, error) {
				runs.Add(1)
				return tools.Text("checked"), nil
			}})
			cfg := map[string]any{"channel": "room", "defaultAgent": a.ID(), "stateDir": dir, "approvals": false, "relayReplies": true, "ratePerMinute": 6000}
			f, g := start(t, e, cfg)
			a.Pause()
			g.Message(t.Context(), im.Inbound{Chat: "room", MessageID: "question", Direct: true, User: im.User{ID: "u-ada", Name: "Sam"}, Text: "please check"})
			original := a.Queue()[0]
			a.Resume()
			req := e.WaitPending(1)[0]
			if req.Rememberable || !e.Tools.Park(a.ID()) {
				t.Fatal("approval did not park as one-time")
			}
			if !agentloop.WaitIdle(a, 3*time.Second) {
				t.Fatal("still waiting for approval")
			}
			imtest.Eventually(t, func() bool { return len(f.Posts()) == 2 })
			a.Pause()
			if revoke {
				if !e.Host.Unload("imtest-fake") {
					t.Fatal("unload")
				}
				cfg["allowUsers"] = []string{"another"}
				f, g = start(t, e, cfg)
			}
			if !e.Inbox.DecidePending(req, approval.Decision{By: "desktop", Outcome: approval.OutcomeAllowedOnce}) {
				t.Fatal("missing decision")
			}
			imtest.Eventually(t, func() bool { return len(a.Queue()) > 0 })
			cont := a.Queue()[0]
			if cont.OriginInput != original.ID || cont.Tag != original.Tag || cont.SenderID != original.SenderID || cont.Scope != original.Scope || cont.Mode != original.Mode {
				t.Fatal("lost origin")
			}
			before := len(m.Requests())
			a.Resume()
			if !agentloop.WaitIdle(a, 3*time.Second) {
				t.Fatal("approval replayed or stalled")
			}
			if revoke {
				if len(m.Requests()) != before || runs.Load() != 0 || len(f.Posts()) != 0 || len(g.DeliveryIssues()) != 0 {
					t.Fatal("retired user continued after approval")
				}
				return
			}
			imtest.Eventually(t, func() bool { return len(f.Posts()) == 3 })
			if runs.Load() != 1 || f.Posts()[2].Msg.ReplyTo != "question" {
				t.Fatal("approved tool did not run exactly once in original thread")
			}
		})
	}
}
