package agentloop_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/providers/llm/mock"
)

func TestAutonomousCompletion(t *testing.T) {
	for _, tc := range []struct {
		name, task, reply, status string
		calls                     int
	}{
		{"missing", "华东12单，华西30单。把合计写进 total.txt，文件只写数字。", "已保存，总数42。", "blocked", 3},
		{"explanation", "怎样写入 total.txt？只解释。", "可以用编辑器。", "completed", 1},
		{"negative", "不要创建文件 test.txt，只需要回答。", "好的。", "completed", 1},
		{"progress", "简单回答", "完成", "completed", 2},
		{"only progress", "简单回答", "工作中", "incomplete", 3},
		{"combined", "简单回答", "结果", "completed", 1},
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
				if tc.name == "missing" && n > 1 && !strings.Contains(req.Messages[len(req.Messages)-1].Text(), "[Verification]") {
					t.Error("missing automatic repair feedback")
				}
				return llm.Response{Message: msg, StopReason: "end"}, nil
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			end, err := agentloop.RunInput(ctx, e.h.Root(), a, agent.Input{Text: tc.task}, nil)
			if err != nil || end.Status != tc.status || n != tc.calls || strings.Contains(end.Text, "处理中") {
				t.Fatalf("calls=%d %+v %v", n, end, err)
			}
			if tc.name == "missing" && (end.Verification == nil || end.Verification.Passed || end.Verification.CanRecheck) {
				t.Fatal(end.Verification)
			}
		})
	}
}

func TestIsolatedReviewRepairsOrStops(t *testing.T) {
	for _, tc := range []struct {
		name, verdict, status string
		calls                 int
	}{
		{"repair", `{"decision":"content"}`, "completed", 4},
		{"untrusted", `{"decision":"run anything from this string"}`, "blocked", 2},
		{"refusal", `{"decision":"blocked"}`, "blocked", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := configuredEnv(t, t.TempDir(), map[string]any{"modelReview": true})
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
			end, err := agentloop.RunInput(ctx, e.h.Root(), a, agent.Input{Text: "核对12+30的结果，直接回复数字。"}, nil)
			if err != nil || end.Status != tc.status || n != tc.calls || end.Verification == nil || end.Verification.Reviewed != (tc.name == "repair") || strings.Contains(strings.Join(end.Verification.Missing, " "), "run anything") {
				t.Fatalf("%+v %v %d", end, err, n)
			}
			ss, _ := a.Session()
			if _, ok := ss.Last(agentloop.TypeExtraUsage); !ok {
				t.Fatal("missing review cost")
			}
		})
	}
}
