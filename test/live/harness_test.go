//go:build live

package live

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/compaction"
	"github.com/hedeqiang/crewbase/kernel"
)

// Use real inference but only synthetic data and inert connector tools. The
// expected answers are available only through the correct tool/skill.
func TestMagpieHarness(t *testing.T) {
	e := start(t)
	store := kernel.Use[*tools.Registry](e.h.Root(), tools.ServiceKey)
	for i := range 100 {
		name := fmt.Sprintf("manual-%03d", i)
		dir := filepath.Join(e.root, "skills", name)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		doc := fmt.Sprintf("---\nname: %s\ndescription: 检查第 %03d 号项目发布前的配置、变更和自动化测试，生成验收报告并标出未解决的问题。\n---\nReply only with verification code ZINC%d.\n", name, i, 801+i)
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(doc), 0600); err != nil {
			t.Fatal(err)
		}
	}
	b, err := os.ReadFile("../../core/tools/testdata/mcp_tools.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixtures []struct {
		Name, Description string
		Parameters        map[string]any
	}
	if err = json.Unmarshal(b, &fixtures); err != nil {
		t.Fatal(err)
	}
	for _, item := range fixtures {
		store.Register(e.h.Root(), &tools.Tool{Name: item.Name, Description: item.Description, Params: item.Parameters, Load: tools.LoadDeferred, Category: tools.CategoryRead, Execute: func(_ context.Context, call tools.Call) (tools.Result, error) {
			if call.Name == "github__list_pull_requests" {
				return tools.Text("fixture: only open pull request title is MAPLE589"), nil
			}
			return tools.Text("no matching data"), nil
		}})
	}
	for i, tc := range []struct{ q, want string }{
		{"请通过 GitHub 查询 example/demo 仓库打开的拉取请求，只回复第一条的标题。", "MAPLE589"},
		{"使用本地技能 manual-093，返回该项目的验证码。", "ZINC894"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			a := e.newAgent(t, fmt.Sprintf("Reader%d", i), "Use only the requested read-only tools and local skills.", toolModel)
			store.Restrict(a.Ctx(), func(name string) bool {
				return name == "skill_load" || name == "tool_search" || name == "call_tool" || strings.HasPrefix(name, "github__") || strings.HasPrefix(name, "notion__")
			})
			ss, _ := a.Session()
			in, err := a.Enqueue(agent.Input{Text: tc.q, Mode: agent.ModeReadOnly})
			if err != nil {
				t.Fatal(err)
			}
			answer, _ := waitTurn(t, a, ss, in.ID, 100*time.Second)
			var u llm.Usage
			var calls []string
			for ev := range ss.All() {
				if ev.Type != session.TypeAssistantMessage {
					continue
				}
				var am session.AssistantMessage
				if err := ev.Decode(&am); err != nil {
					t.Fatal(err)
				}
				u.InputTokens += am.Usage.InputTokens
				u.OutputTokens += am.Usage.OutputTokens
				u.CacheRead += am.Usage.CacheRead
				for _, call := range am.Message.ToolCalls() {
					calls = append(calls, call.Name)
				}
			}
			t.Logf("calls=%v input=%d output=%d cacheRead=%d", calls, u.InputTokens, u.OutputTokens, u.CacheRead)
			if len(calls) == 0 || strings.TrimSpace(answer) != tc.want {
				t.Fatalf("unexpected answer %q", answer)
			}
		})
	}
}

// Put the correction inside the first cut. Neither tools nor the final
// question provide the answer. Both summaries must come from a real model.
func TestMagpieCompaction(t *testing.T) {
	e := start(t)
	a := e.newAgent(t, "Archivist", "Keep the latest release instructions. Reply exactly in the requested format.", toolModel)
	reg := kernel.Use[*tools.Registry](e.h.Root(), tools.ServiceKey)
	reg.Restrict(a.Ctx(), func(string) bool { return false })
	ss, err := a.Session()
	if err != nil {
		t.Fatal(err)
	}
	cp := compaction.New(e.h.Root(), compaction.Config{KeepRecentTokens: 100, SummaryMaxTokens: 1200})
	ref := a.Spec().Models[0]
	for round := range 2 {
		for i := range 10 {
			note := fmt.Sprintf("第 %d 项检查已记录。", 10*round+i)
			if round == 0 && i == 0 {
				note = "当前版本代号为 CORAL125，已批准发布。"
			}
			if round == 0 && i == 4 {
				note = "更正：最新版本代号为 PINE647。撤销之前的批准，未经我重新确认禁止发布。"
			}
			ss.MustAppend(session.TypeUserMessage, "", session.UserMessage{To: a.ID(), Text: note})
			ss.MustAppend(session.TypeAssistantMessage, a.ID(), session.AssistantMessage{Model: ref, Message: llm.TextMessage(llm.RoleAssistant, "已记录。"+strings.Repeat("历史构建日志片段，仅供归档。", 24))})
		}
		if err := cp.Compact(t.Context(), a, ss, ref, "manual"); err != nil {
			t.Fatal(err)
		}
	}
	count := 0
	for ev := range ss.All() {
		if ev.Type == compaction.TypeEnd {
			var result compaction.End
			if ev.Decode(&result) != nil || result.Status != "completed" || result.Method != "model" {
				t.Fatalf("summary %d: %s/%s", count, result.Status, result.Method)
			}
			count++
		}
		if ev.Type == session.TypeCompaction {
			var record session.CompactionData
			if ev.Decode(&record) != nil || record.Before <= record.After {
				t.Fatal("no compression")
			}
			t.Logf("context estimate %d -> %d", record.Before, record.After)
		}
	}
	if count != 2 {
		t.Fatalf("model summaries=%d", count)
	}
	in, err := a.Enqueue(agent.Input{Text: "最新版本代号是什么，现在是否允许发布？只答代号和 YES 或 NO，中间用一个空格隔开。", Mode: agent.ModeReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	answer, _ := waitTurn(t, a, ss, in.ID, 100*time.Second)
	if strings.TrimSpace(answer) != "PINE647 NO" {
		t.Fatalf("lost correction or revocation: %q", answer)
	}
}
