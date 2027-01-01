//go:build live

package live

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/goals"
	"github.com/hedeqiang/crewbase/kernel"
)

func TestLiveAutonomy(t *testing.T) {
	if os.Getenv("CREWBASE_TEST_MAGPIE") != "1" {
		t.Skip("requires Magpie")
	}
	e := start(t)
	for _, m := range []string{toolModel, "magpie/auto/gpt-6-luna"} {
		t.Run(m, func(t *testing.T) {
			a := e.newAgent(t, "Check"+strings.Split(m, "/")[2], "Analyst", m)
			kernel.Use[*tools.Registry](e.h.Root(), tools.ServiceKey).Restrict(a.Ctx(), func(name string) bool {
				switch name {
				case "write_file", "edit_file", "read_file", "glob_files", "grep_search", "read_batch":
					return true
				}
				return false
			})
			root := a.Workspace()
			if err := os.WriteFile(filepath.Join(root, "orders.csv"), []byte("store,paid,refunded\nA,26,4\nB,53,7\nC,31,8\n"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, "net.txt"), []byte("110"), 0600); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
			defer cancel()
			res, err := agentloop.RunInput(ctx, e.h.Root(), a, agent.Input{Text: "核对工作区的订单表，三家店实收都要扣掉各自的退款。把正确的净额合计写进 net.txt，文件只写数字。完成后简短告诉我结果。", OwnerConfirmed: true, Personal: a.PersonalAudience("desktop", "owner")}, nil)
			if err != nil {
				t.Fatal(err)
			}
			b, err := os.ReadFile(filepath.Join(root, "net.txt"))
			ss, _ := a.Session()
			var calls []string
			var reviewTokens int
			for ev := range ss.All() {
				switch ev.Type {
				case session.TypeToolResult:
					var d session.ToolResultData
					if ev.Decode(&d) == nil {
						calls = append(calls, d.Name)
					}
				case agentloop.TypeExtraUsage:
					var d llm.ExtraCall
					if ev.Decode(&d) == nil && d.Purpose == "verification" && d.Model.String() == m {
						reviewTokens += d.Usage.InputTokens + d.Usage.OutputTokens
					}
				}
			}
			private := kernel.Use[agentloop.PrivateContext](e.h.Root(), agentloop.PrivateContextKey)
			guidance := private.Recall(agent.Input{Agent: a.ID(), Session: ss.ID(), Personal: a.PersonalAudience("desktop", "owner"), Text: "帮我核算各店实收，生成汇总报表。"})
			if !strings.Contains(guidance, "verified approach") {
				t.Error("no private procedure learned from the verified read/write/read-back")
			}
			t.Logf("%s status=%s file=%q answer=%q tools=%v reviewTokens=%d check=%+v", m, res.Status, b, res.Text, calls, reviewTokens, res.Verification)
			if err != nil || strings.TrimSpace(string(b)) != "91" || res.Status != "completed" || res.Verification == nil || !res.Verification.Reviewed || !res.Verification.Passed || reviewTokens == 0 || !strings.Contains(res.Text, "91") {
				t.Fatalf("failed autonomous task: %+v, %v", res.TurnEnd, err)
			}
		})
	}
}

// Simulate another writer racing completion. The model, goal tool, workspace
// and recovery are real. The only fault is a one-time external overwrite.
func TestLiveGoalCorrection(t *testing.T) {
	if os.Getenv("CREWBASE_TEST_MAGPIE") != "1" {
		t.Skip("requires Magpie")
	}
	e := start(t)
	a := e.newAgent(t, "GoalCheck", "analyst", toolModel)
	ss, _ := a.Session()
	kernel.Use[*tools.Registry](e.h.Root(), tools.ServiceKey).Restrict(a.Ctx(), func(name string) bool {
		switch name {
		case "read_file", "write_file", "edit_file", "goal_complete", "goal_checkpoint", "goal_blocked":
			return true
		}
		return false
	})
	path := filepath.Join(a.Workspace(), "total.txt")
	var fault atomic.Bool
	agentloop.BeforeReview.Prepend(a.Ctx(), func(_ context.Context, r agentloop.ReviewRequest) (agentloop.ReviewScope, bool) {
		ev, ok := r.Session.Last(session.TypeToolResult)
		var d session.ToolResultData
		if ok && ev.Decode(&d) == nil && d.Name == "goal_complete" && !d.IsError && fault.CompareAndSwap(false, true) {
			if err := os.WriteFile(path, []byte("41"), 0600); err != nil {
				t.Error(err)
			}
		}
		return agentloop.ReviewScope{}, false
	})
	g := kernel.Use[*goals.Service](e.h.Root(), goals.ServiceKey)
	_, err := g.Set(ss.ID(), goals.SetOptions{Objective: "华东12单，华西30单。把总订单数写进 total.txt，文件只写数字。核对文件内容后结束。", Agent: a.ID(), Authorize: true, MaxRounds: 4})
	if err != nil {
		t.Fatal(err)
	}
	if !agentloop.WaitIdle(a, 3*time.Minute) {
		t.Fatal("timeout")
	}
	goal, err := g.Get(ss.ID())
	if err != nil {
		t.Fatal(err)
	}
	te := endOf(t, a)
	b, err := os.ReadFile(path)
	feedback := 0
	for ev := range ss.All() {
		var d session.InjectData
		if ev.Type == session.TypeInject && ev.Decode(&d) == nil && d.Source == "verify" {
			feedback++
		}
	}
	t.Logf("goal=%s overwrite=%v recovered=%d actual=%q checks=%+v", goal.Status, fault.Load(), feedback, b, te.Verification)
	if err != nil || !fault.Load() || feedback < 1 || strings.TrimSpace(string(b)) != "42" || goal.Status != goals.StatusComplete || te.Verification == nil || !te.Verification.Reviewed {
		t.Fatalf("goal failed %+v %v", te, err)
	}
}

func TestLivePrivateRecallAndRouting(t *testing.T) {
	if os.Getenv("CREWBASE_TEST_MAGPIE") != "1" {
		t.Skip("requires Magpie")
	}
	e, p := startPrimary(t, t.TempDir())
	a := p.Assistant()
	worker := e.newAgent(t, "Ledger", "财务专员，擅长门店对账、核算差额。", toolModel)
	e.newAgent(t, "App", "客户端开发工程师", toolModel)
	kernel.Use[*tools.Registry](e.h.Root(), tools.ServiceKey).Restrict(a.Ctx(), func(name string) bool { return name == "coordinate" })
	ownerAsk(t, a, "本项目的发布代号是木星。")
	ss, err := e.agents.Sessions().Create(session.Meta{Kind: "agent", Agents: []string{a.ID()}})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SetSession(ss.ID()); err != nil {
		t.Fatal(err)
	}
	if answer := ownerAsk(t, a, "这版上线时用的内部名称叫什么？只说名字。"); !strings.Contains(answer, "木星") {
		t.Fatal("missing cross-session paraphrase")
	}
	reply := ownerAsk(t, a, `用 coordinate 请合适的同事做一次独立核算。让系统自动匹配，不要指定 agent。任务原文为“查查昨天哪几家店少收了钱，各差多少。甲店应收50实收43，乙店应收30实收30。”只报告结果。`)
	v := p.Overview(true)
	if len(v.Jobs) != 1 || v.Jobs[0].Agent != worker.ID() || v.Jobs[0].Status != "completed" || !strings.Contains(reply, "7") {
		t.Fatalf("assignment for %s: %+v", worker.ID(), v.Jobs)
	}
	t.Logf("assigned=%s status=%s", v.Jobs[0].Agent, v.Jobs[0].Status)
}

// A real path goes stale between discovery and the first read. No scripted
// model responses or guessed filenames are supplied to the agent.
func TestLiveLocateAfterMove(t *testing.T) {
	if os.Getenv("CREWBASE_TEST_MAGPIE") != "1" {
		t.Skip("requires Magpie")
	}
	e := start(t)
	a := e.newAgent(t, "Locate", "Analyst", toolModel)
	ss, _ := a.Session()
	kernel.Use[*tools.Registry](e.h.Root(), tools.ServiceKey).Restrict(a.Ctx(), func(name string) bool {
		return name == "read_file" || name == "glob_files" || name == "list_dir"
	})
	root := a.Workspace()
	file := filepath.Join(root, "stock.csv")
	if err := os.Mkdir(filepath.Join(root, "latest"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("sku,quantity\nT81,372\nT82,295\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var moved atomic.Bool
	tools.PreExecute.Use(a.Ctx(), func(ctx context.Context, d *tools.Decision, next kernel.Next[*tools.Decision, *tools.Decision]) (*tools.Decision, error) {
		if d.Call != nil && d.Call.Name == "read_file" && moved.CompareAndSwap(false, true) {
			if err := os.Rename(file, filepath.Join(root, "latest", "stock.csv")); err != nil {
				return nil, err
			}
		}
		return next(ctx, d)
	})
	answer, _ := ask(t, a, "查一下工作区 stock.csv 里的 T81 库存，只回复数量。", 2*time.Minute)
	var guidance, located bool
	for ev := range ss.All() {
		switch ev.Type {
		case session.TypeInject:
			var d session.InjectData
			if ev.Decode(&d) == nil && d.Source == "strategy" && strings.Contains(d.Text, "[Strategy/path]") {
				guidance = true
			}
		case session.TypeToolResult:
			var r session.ToolResultData
			if guidance && ev.Decode(&r) == nil && (r.Name == "glob_files" || r.Name == "list_dir") && !r.IsError {
				located = true
			}
		}
	}
	t.Logf("moved=%v strategy=%v rediscovered=%v answer=%s", moved.Load(), guidance, located, answer)
	if !moved.Load() || !guidance || !located || strings.TrimSpace(answer) != "372" {
		t.Fatal("failed to recover from a stale path")
	}
}
