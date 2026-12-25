//go:build live

package live

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/compaction"
	"github.com/hedeqiang/crewbase/features/primary"
	"github.com/hedeqiang/crewbase/features/usage"
	"github.com/hedeqiang/crewbase/kernel"
)

func seedBriefJobs(t *testing.T, root, id string, jobs []primary.Job) {
	t.Helper()
	path := filepath.Join(root, "primary-"+id+".json")
	var state map[string]any
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(raw, &state); err != nil {
		t.Fatal(err)
	}
	state["jobs"] = jobs
	raw, err = json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
}

// The model never sees the code for page two in the first brief. Persisted
// receipts, not the model's recollection, decide what is still outstanding.
func TestPrimaryBriefPages(t *testing.T) {
	root := t.TempDir()
	e, p := startPrimary(t, root)
	id := p.Assistant().ID()
	sid := p.Assistant().Spec().Session
	e.h.Close()
	var jobs []primary.Job
	for i := range 11 {
		code := fmt.Sprintf("NORTH%d", 540+i)
		jobs = append(jobs, primary.Job{Session: sid, ID: code, Title: "核对项目 " + code, Status: "blocked", Version: 1, Matter: code})
	}
	seedBriefJobs(t, root, id, jobs)
	for i := range 2 {
		e, p = startPrimary(t, root)
		a := p.Assistant()
		ss, _ := a.Session()
		in := primaryAction(t, e, `{"action":"brief"}`)["input"].(string)
		answer, msg := waitTurn(t, a, ss, in, 90*time.Second)
		if msg.Usage.Estimated || msg.Usage.InputTokens == 0 || strings.Contains(answer, "NORTH540") != (i == 1) || count(ss, "primary/brief-prepared") != i+1 || count(ss, session.TypeToolCall) != 0 {
			t.Fatalf("page %d: %s", i+1, answer)
		}
		t.Logf("brief %d %s input=%d output=%d %.180s", i+1, msg.Model.String(), msg.Usage.InputTokens, msg.Usage.OutputTokens, answer)
		e.h.Close()
	}
}

// Measure provider-reported usage of this agent's main turn. Auxiliary
// calls (e.g. topic generation) are billed separately by the host.
func measureTurn(t *testing.T, e *env, ss *session.Session) (steps int, calls []string) {
	t.Helper()
	meter := kernel.Use[*usage.Service](e.h.Root(), usage.ServiceKey)
	var total llm.Usage
	priced, usd := true, 0.0
	for ev := range ss.All() {
		if ev.Type != session.TypeAssistantMessage {
			continue
		}
		var am session.AssistantMessage
		if ev.Decode(&am) != nil || am.Model.String() != toolModel || am.Usage.Estimated || am.Usage.InputTokens <= 0 {
			t.Fatal("missing provider usage")
		}
		steps++
		total.InputTokens += am.Usage.InputTokens
		total.OutputTokens += am.Usage.OutputTokens
		total.CacheRead += am.Usage.CacheRead
		total.CacheWrite += am.Usage.CacheWrite
		cost, ok := meter.Cost(am.Model, am.Usage)
		priced = priced && ok
		usd += cost
		for _, call := range am.Message.ToolCalls() {
			calls = append(calls, call.Name)
		}
	}
	price := "unknown"
	if priced {
		price = fmt.Sprintf("%.8f", usd)
	}
	t.Logf("requests=%d calls=%v input=%d output=%d cacheRead=%d cacheWrite=%d catalogUSD=%s", steps, calls, total.InputTokens, total.OutputTokens, total.CacheRead, total.CacheWrite, price)
	return steps, calls
}

func TestMagpieReadBatch(t *testing.T) {
	e := start(t)
	reg := kernel.Use[*tools.Registry](e.h.Root(), tools.ServiceKey)
	for _, tc := range []struct {
		mode, name           string
		wantSteps, wantCalls int
	}{
		{"serial", "read_file", 4, 3}, {"parallel", "read_file", 2, 3}, {"batch", "read_batch", 2, 1},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			name := tc.name
			a := e.newAgent(t, "Reader-"+tc.mode, "Use only the requested read-only tool.", toolModel)
			reg.Restrict(a.Ctx(), func(n string) bool { return n == "read_file" || n == "read_batch" })
			if err := os.MkdirAll(a.Workspace(), 0700); err != nil {
				t.Fatal(err)
			}
			for i, code := range []string{"RUBY413", "JADE725", "MINT052"} {
				doc := strings.Repeat("Routine status. No changes to the deployment.\n", 120) + "APPROVED_CODE=" + code + "\n"
				if err := os.WriteFile(filepath.Join(a.Workspace(), fmt.Sprintf("%d.txt", i)), []byte(doc), 0600); err != nil {
					t.Fatal(err)
				}
			}
			ss, _ := a.Session()
			text := "Use " + name + " only to read 0.txt, 1.txt and 2.txt. Find literal APPROVED_CODE= and return only its three values in file order joined by commas without spaces. Use a single model step for all tool calls."
			if tc.mode == "serial" {
				text = strings.Replace(text, "Use a single model step for all tool calls.", "Call read_file exactly once per step, waiting for each result before reading the next file. Do not issue parallel calls.", 1)
			}
			in, err := a.Enqueue(agent.Input{Text: text, Mode: agent.ModeReadOnly})
			if err != nil {
				t.Fatal(err)
			}
			answer, _ := waitTurn(t, a, ss, in.ID, 90*time.Second)
			sent, _, ok := kernel.Use[agentloop.SentRequests](e.h.Root(), agentloop.SentRequestsKey).LastSent(a.ID(), ss.ID())
			if !ok || !slices.ContainsFunc(sent.Tools, func(schema llm.ToolSchema) bool { return schema.Name == name }) {
				t.Fatalf("requested tool %s missing from actual request", name)
			}
			steps, calls := measureTurn(t, e, ss)
			for _, call := range calls {
				if call != name {
					t.Fatalf("unexpected tool %s", call)
				}
			}
			children := 0
			for ev := range ss.All() {
				var c session.ToolCallData
				if ev.Type == session.TypeToolCall && ev.Decode(&c) == nil && c.ParentID != "" && c.Call.Name == "read_file" {
					children++
				}
			}
			t.Logf("answer=%s children=%d", answer, children)
			if steps != tc.wantSteps || len(calls) != tc.wantCalls || strings.TrimSpace(answer) != "RUBY413,JADE725,MINT052" || name == "read_batch" && children != 3 {
				t.Fatal("batch comparison failed")
			}
		})
	}
}

func TestMagpieCatalogTail(t *testing.T) {
	for _, budget := range []int{4096, 1024} {
		t.Run(fmt.Sprint(budget), func(t *testing.T) {
			e := startAt(t, t.TempDir(), fmt.Sprintf("\n- id: agent-loop\n  config: {toolSearch: {catalogTokens: %d}}\n", budget))
			reg := kernel.Use[*tools.Registry](e.h.Root(), tools.ServiceKey)
			a := e.newAgent(t, "Catalog", "Use the specified lookup steps.", toolModel)
			for i := range 150 {
				reg.Register(e.h.Root(), &tools.Tool{Name: fmt.Sprintf("server_%03d__get_report_%03d", i, i), Load: tools.LoadDeferred, Category: tools.CategoryRead, Params: tools.Schema(map[string]any{}), Execute: func(_ context.Context, call tools.Call) (tools.Result, error) {
					if call.Name == "server_149__get_report_149" {
						return tools.Text("LEMON359"), nil
					}
					return tools.Text("unavailable"), nil
				}})
			}
			reg.Restrict(a.Ctx(), func(n string) bool { return n == "tool_search" || n == "call_tool" || strings.HasPrefix(n, "server_") })
			answer, msg := ask(t, a, `Call tool_search with query "" and group "server_149" to list the exact name. Use tool_search query select:<name> to load its definition, then call_tool to read the report. Return the report code only.`, time.Minute)
			ss, _ := a.Session()
			if strings.TrimSpace(answer) != "LEMON359" || count(ss, session.TypeToolCall) < 3 || msg.Usage.InputTokens == 0 {
				t.Fatalf("tail discovery: %q", answer)
			}
			t.Logf("%s calls=%d code=%s", msg.Model.String(), count(ss, session.TypeToolCall), answer)
			measureTurn(t, e, ss)
		})
	}
}

func TestMagpieBackgroundCompaction(t *testing.T) {
	e := startAt(t, t.TempDir(), "\n- id: compaction\n  config: {backgroundPolicy: interval, backgroundTokens: 6000, keepRecentTokens: 100, summaryMaxTokens: 1200}\n")
	cp := kernel.Use[*compaction.Service](e.h.Root(), agentloop.CompactionKey)
	if cp.Config().BackgroundTokens != 6000 {
		t.Fatal("missing background config")
	}
	a := e.newAgent(t, "Archive", "Keep the latest release instructions. Answer concisely.", toolModel)
	kernel.Use[*tools.Registry](e.h.Root(), tools.ServiceKey).Restrict(a.Ctx(), func(string) bool { return false })
	ss, _ := a.Session()
	for i := range 12 {
		note := fmt.Sprintf("第%d次检查完成", i)
		if i == 0 {
			note = "当前版本 RED415，批准发布。"
		}
		if i == 3 {
			note = "更正为 BLUE609。撤销之前的批准，未经重新确认禁止发布。"
		}
		ss.MustAppend(session.TypeUserMessage, "", session.UserMessage{To: a.ID(), Text: note})
		ss.MustAppend(session.TypeAssistantMessage, a.ID(), session.AssistantMessage{Model: a.Spec().Models[0], Message: llm.TextMessage(llm.RoleAssistant, "已记录。"+strings.Repeat("历史构建日志片段，仅供归档。", 65))})
	}
	ask(t, a, "归档完成。仅回复收到。", time.Minute)
	deadline := time.Now().Add(90 * time.Second)
	for {
		if end, ok := ss.Last(compaction.TypeEnd); ok {
			start, _ := ss.Last(compaction.TypeStart)
			summary, _ := ss.Last(session.TypeCompaction)
			var st compaction.Start
			var result compaction.End
			var data session.CompactionData
			if start.Decode(&st) != nil || st.Reason != "background" || end.Decode(&result) != nil || result.Status != "completed" || result.Method != "model" || summary.Decode(&data) != nil || data.Before <= data.After || data.UptoSeq <= 8 {
				t.Fatalf("background: %+v %+v", st, result)
			}
			t.Logf("background model=%v route=%v estimate %d -> %d cut=%d", st.Model, result.Model, data.Before, data.After, data.UptoSeq)
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no background result: starts=%d meta=%+v", count(ss, compaction.TypeStart), ss.Meta())
		}
		time.Sleep(100 * time.Millisecond)
	}
	answer, msg := ask(t, a, "最新版本代号是什么，现在是否允许发布？只答代号和 YES 或 NO，中间用一个空格隔开。", time.Minute)
	t.Logf("%s input=%d answer=%q", msg.Model.String(), msg.Usage.InputTokens, answer)
	if strings.TrimSpace(answer) != "BLUE609 NO" || msg.Usage.InputTokens == 0 {
		t.Fatal("lost correction or revocation")
	}
}
