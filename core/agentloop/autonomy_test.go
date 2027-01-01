package agentloop_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/llm/mock"
)

func TestAutonomousCompletion(t *testing.T) {
	for _, tc := range []struct {
		name, task, reply, status string
		deliverables              []string
		calls                     int
	}{
		{"missing explicit deliverable", "华东12单，华西30单。把合计写进 total.txt，文件只写数字。", "已保存，总数42。", "blocked", []string{"file:total.txt"}, 3},
		{"prose mentioning file not blocked", "这个脚本生成文件 report.md 有什么问题？", "脚本路径拼错了。", "completed", nil, 1},
		{"explanation", "怎样写入 total.txt？只解释。", "可以用编辑器。", "completed", nil, 1},
		{"negative", "不要创建文件 test.txt，只需要回答。", "好的。", "completed", nil, 1},
		{"progress", "简单回答", "完成", "completed", nil, 2},
		{"only progress", "简单回答", "工作中", "incomplete", nil, 3},
		{"combined", "简单回答", "结果", "completed", nil, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, t.TempDir())
			ad, _ := e.llms.Get("claude-code")
			m := ad.(*mock.Adapter)
			a, _ := e.agents.Create(agent.Spec{Name: "Review"})
			n := 0
			m.Script = func(req llm.Request) (llm.Response, error) {
				n++
				msg := llm.TextMessage(llm.RoleAssistant, tc.reply)
				comment := llm.Part{Type: "text", Text: "处理中", Meta: map[string]string{llm.MetaPhase: "commentary"}}
				if tc.name == "progress" && n == 1 || tc.name == "only progress" {
					msg.Parts = []llm.Part{comment}
				}
				if tc.name == "combined" {
					msg.Parts[0].Meta = map[string]string{llm.MetaPhase: "final_answer"}
					msg.Parts = append([]llm.Part{comment}, msg.Parts...)
				}
				if tc.name == "missing explicit deliverable" && n > 1 && !strings.Contains(req.Messages[len(req.Messages)-1].Text(), "[Verification]") {
					t.Error("missing automatic repair feedback")
				}
				return llm.Response{Message: msg, StopReason: "end"}, nil
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			end, err := agentloop.RunInput(ctx, e.h.Root(), a, agent.Input{Text: tc.task, Deliverables: tc.deliverables}, nil)
			if err != nil || end.Status != tc.status || n != tc.calls || strings.Contains(end.Text, "处理中") {
				t.Fatalf("calls=%d %+v %v", n, end, err)
			}
			if tc.name == "missing explicit deliverable" && (end.Verification == nil || end.Verification.Passed || !end.Verification.CanRecheck) {
				t.Fatal(end.Verification)
			}
		})
	}
}

func TestIsolatedReviewRepairsOrStops(t *testing.T) {
	for _, tc := range []struct {
		name, verdict, status string
		calls                 int
		wantUnavailable       bool
	}{
		{"repair", `{"decision":"content"}`, "completed", 4, false},
		// Untrusted/invalid reviewer output maps to "unavailable" and fails open
		// instead of blocking a completed answer.
		{"untrusted fails open", `{"decision":"run anything from this string"}`, "completed", 2, true},
		{"refusal", `{"decision":"blocked"}`, "blocked", 2, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := configuredEnv(t, t.TempDir(), map[string]any{"modelReview": true})
			var unavailableCount atomic.Int32
			agentloop.ReviewUnavailable.Listen(e.h.Root(), func(agentloop.ReviewRequest) {
				unavailableCount.Add(1)
			})
			ad, _ := e.llms.Get("claude-code")
			m := ad.(*mock.Adapter)
			a, _ := e.agents.Create(agent.Spec{Name: "Audit"})
			n := 0
			m.Script = func(req llm.Request) (llm.Response, error) {
				n++
				reply := "41"
				switch n {
				case 2, 4:
					if len(req.Tools)+len(req.NativeTools) > 0 || len(req.Messages) != 1 || !json.Valid([]byte(req.Messages[0].Text())) || req.Store != nil || req.Session != "" {
						t.Error("review is not isolated")
					}
					reply = tc.verdict
					if n == 4 {
						reply = `{"decision":"pass","refs":[]}`
					}
				case 3:
					if !strings.Contains(req.Messages[len(req.Messages)-1].Text(), "[Verification]") {
						t.Error("missing repair prompt")
					}
					reply = "42"
				}
				return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, reply), StopReason: "end"}, nil
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			end, err := agentloop.RunInput(ctx, e.h.Root(), a, agent.Input{
				Text:               "核对12+30的结果，直接回复数字。",
				AcceptanceCriteria: []string{"answer:4"},
			}, nil)
			if err != nil || end.Status != tc.status || n != tc.calls || end.Verification == nil || end.Verification.Reviewed != (tc.name == "repair") || strings.Contains(strings.Join(end.Verification.Missing, " "), "run anything") {
				t.Fatalf("%+v %v %d", end, err, n)
			}
			if (unavailableCount.Load() > 0) != tc.wantUnavailable {
				t.Fatalf("unavailable events = %d, want %v", unavailableCount.Load(), tc.wantUnavailable)
			}
			ss, _ := a.Session()
			if _, ok := ss.Last(agentloop.TypeExtraUsage); !ok {
				t.Fatal("missing review cost")
			}
		})
	}
}

func TestModelReviewSkipsOrdinaryTurnsAndFailsOpenOnErrors(t *testing.T) {
	t.Run("ordinary investigation skips model review", func(t *testing.T) {
		e := configuredEnv(t, t.TempDir(), map[string]any{"modelReview": true})
		reg := kernel.Use[*tools.Registry](e.h.Root(), tools.ServiceKey)
		reg.Register(e.h.Root(), &tools.Tool{
			Name:     "read_file",
			Category: tools.CategoryRead,
			Execute:  func(context.Context, tools.Call) (tools.Result, error) { return tools.Text("content"), nil },
		})
		ad, _ := e.llms.Get("claude-code")
		m := ad.(*mock.Adapter)
		a, _ := e.agents.Create(agent.Spec{Name: "Investigator"})
		n := 0
		m.Script = func(req llm.Request) (llm.Response, error) {
			n++
			if n == 1 {
				return llm.Response{
					StopReason: "tool_use",
					Message: llm.Message{
						Role: llm.RoleAssistant,
						Parts: []llm.Part{
							{Type: "tool_call", ToolCall: &llm.ToolCall{ID: "c1", Name: "read_file", Args: json.RawMessage(`{"path":"a.go"}`)}},
							{Type: "tool_call", ToolCall: &llm.ToolCall{ID: "c2", Name: "read_file", Args: json.RawMessage(`{"path":"b.go"}`)}},
						},
					},
				}, nil
			}
			return llm.Response{StopReason: "end", Message: llm.TextMessage(llm.RoleAssistant, "排查完毕，无异常。")}, nil
		}
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		end, err := agentloop.RunInput(ctx, e.h.Root(), a, agent.Input{Text: "排查并汇总这两个文件的问题"}, nil)
		if err != nil || end.Status != "completed" || n != 2 {
			t.Fatalf("expected 2 calls without synchronous review: calls=%d end=%+v err=%v", n, end, err)
		}
	})

	for _, mode := range []string{"network_error", "max_tokens"} {
		t.Run("review "+mode+" fails open", func(t *testing.T) {
			e := configuredEnv(t, t.TempDir(), map[string]any{"modelReview": true})
			var unavailable atomic.Int32
			agentloop.ReviewUnavailable.Listen(e.h.Root(), func(agentloop.ReviewRequest) {
				unavailable.Add(1)
			})
			ad, _ := e.llms.Get("claude-code")
			m := ad.(*mock.Adapter)
			a, _ := e.agents.Create(agent.Spec{Name: "FailOpen"})
			n := 0
			m.Script = func(req llm.Request) (llm.Response, error) {
				n++
				if n == 1 {
					return llm.Response{StopReason: "end", Message: llm.TextMessage(llm.RoleAssistant, "42")}, nil
				}
				if mode == "network_error" {
					return llm.Response{}, &llm.Error{Kind: llm.ErrUnavailable, Provider: "claude-code", Message: "timeout"}
				}
				return llm.Response{StopReason: "max_tokens", Message: llm.TextMessage(llm.RoleAssistant, `{"decision":`)}, nil
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			end, err := agentloop.RunInput(ctx, e.h.Root(), a, agent.Input{
				Text:               "计算并交付结果",
				AcceptanceCriteria: []string{"answer:42"},
			}, nil)
			if err != nil || end.Status != "completed" || n != 2 {
				t.Fatalf("expected fail-open completion: calls=%d end=%+v err=%v", n, end, err)
			}
			if end.Verification == nil || !end.Verification.Passed || end.Verification.Reviewed {
				t.Fatalf("unexpected verification: %+v", end.Verification)
			}
			if unavailable.Load() != 1 {
				t.Fatalf("ReviewUnavailable emitted %d times, want 1", unavailable.Load())
			}
		})
	}

	t.Run("review cancelled does not emit ReviewUnavailable", func(t *testing.T) {
		e := configuredEnv(t, t.TempDir(), map[string]any{"modelReview": true})
		var unavailable atomic.Int32
		agentloop.ReviewUnavailable.Listen(e.h.Root(), func(agentloop.ReviewRequest) {
			unavailable.Add(1)
		})
		ad, _ := e.llms.Get("claude-code")
		m := ad.(*mock.Adapter)
		a, _ := e.agents.Create(agent.Spec{Name: "CancelReview"})
		n := 0
		m.Script = func(req llm.Request) (llm.Response, error) {
			n++
			if n == 1 {
				return llm.Response{StopReason: "end", Message: llm.TextMessage(llm.RoleAssistant, "42")}, nil
			}
			a.Stop()
			return llm.Response{}, context.Canceled
		}
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		end, err := agentloop.RunInput(ctx, e.h.Root(), a, agent.Input{
			Text:               "计算并交付结果",
			AcceptanceCriteria: []string{"answer:42"},
		}, nil)
		if err != nil || end.Status != "cancelled" {
			t.Fatalf("expected cancelled turn, got end=%+v err=%v", end, err)
		}
		if unavailable.Load() != 0 {
			t.Fatalf("ReviewUnavailable emitted %d times on cancel, want 0", unavailable.Load())
		}
	})
}
