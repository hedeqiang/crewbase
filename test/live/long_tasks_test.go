//go:build live

package live

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/kernel"
)

// Only synthetic deliverables are exported, never host state or credentials.
func longArtifact(t *testing.T, name string, data []byte) {
	t.Helper()
	dir := os.Getenv("CREWBASE_LONG_REPORT_DIR")
	if dir == "" {
		return
	}
	dir = filepath.Join(dir, t.Name())
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
		t.Fatal(err)
	}
}

func longTurn(t *testing.T, a *agent.Agent, question string) string {
	t.Helper()
	ss, err := a.Session()
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	before := ss.LastSeq()
	answer, msg := ask(t, a, question, 3*time.Minute)
	if !agentloop.WaitIdle(a, 10*time.Second) || msg.Model.String() != toolModel || msg.Usage.InputTokens <= 0 || msg.Usage.Estimated {
		t.Fatalf("missing real completed turn: %v", msg.Model)
	}
	var calls []string
	for _, ev := range ss.Since(before) {
		if ev.Type == session.TypeToolCall {
			var c session.ToolCallData
			if ev.Decode(&c) == nil && c.ParentID == "" {
				calls = append(calls, c.Call.Name)
			}
		}
	}
	t.Logf("turn=%d elapsedMs=%d tools=%v lastInput=%d reply=%.140s", count(ss, session.TypeTurnEnd), time.Since(start).Milliseconds(), calls, msg.Usage.InputTokens, answer)
	return strings.TrimSpace(answer)
}

func checkReport(t *testing.T, a *agent.Agent, name string, want []string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(a.Workspace(), name))
	if err != nil {
		t.Fatal(err)
	}
	longArtifact(t, name, data)
	rows := strings.Split(strings.TrimSpace(strings.ReplaceAll(string(data), "\r\n", "\n")), "\n")
	good := 0
	for i, expected := range want {
		if i < len(rows) && rows[i] == expected {
			good++
			continue
		}
		got := "<missing>"
		if i < len(rows) {
			got = rows[i]
		}
		t.Errorf("%s row %d got %.100s, want %s", name, i+1, got, expected)
	}
	if len(rows) != len(want) {
		t.Errorf("%s extra/missing rows %d != %d", name, len(rows), len(want))
	}
	t.Logf("%s verified=%d/%d", name, good, len(want))
}

// Change only availability of batch extraction. The prompt specifies the
// business rule, not which tools to call. Every final row has a source line.
func TestLongStoreReconciliation(t *testing.T) {
	for _, batch := range []bool{false, true} {
		label := "ordinary"
		if batch {
			label = "batch"
		}
		t.Run(label, func(t *testing.T) {
			e := startAt(t, t.TempDir(), fmt.Sprintf("\n- id: tools-basic\n  config: {disableReadBatch: %t}\n", !batch))
			a := e.newAgent(t, "Reconcile", "核对门店交接记录，按原始记录逐行交付可复核的结果。", toolModel)
			reg := kernel.Use[*tools.Registry](e.h.Root(), tools.ServiceKey)
			reg.Restrict(a.Ctx(), func(name string) bool {
				return name == "list_dir" || name == "read_file" || name == "read_batch" || name == "write_file"
			})
			ss, _ := a.Session()
			defer measureTurn(t, e, ss)
			if err := os.MkdirAll(a.Workspace(), 0700); err != nil {
				t.Fatal(err)
			}
			want := []string{"store,receipt,net,line"}
			revised := []string{want[0]}
			sources := map[string]string{}
			for i := 1; i <= 18; i++ {
				name := fmt.Sprintf("store-%02d.log", i)
				var text strings.Builder
				sale, refund := 100+i*6, 3+i%7
				receipt := fmt.Sprintf("S%02d-K%d", i, (i*337+157)%997)
				line := 73 + i
				if i == 4 || i == 13 {
					line = 106
				}
				for n := 1; n <= 110; n++ {
					switch {
					case n == line:
						fmt.Fprintf(&text, "SETTLED day=04-16 receipt=%s sale=%d refund=%d\n", receipt, sale, refund)
					case n == 4 || n == 48 || (n == 70 && line == 106):
						fmt.Fprintf(&text, "SETTLED day=04-16 receipt=OLD-%d-%d sale=999 refund=1\n", i, n)
					case n == 108:
						text.WriteString("PENDING day=04-16 receipt=TEMP sale=888 refund=0\n")
					default:
						fmt.Fprintf(&text, "scan #%03d aisle=%02d status=ok\n", n, (n+i)%19)
					}
				}
				sources[name] = text.String()
				if err := os.WriteFile(filepath.Join(a.Workspace(), name), []byte(text.String()), 0600); err != nil {
					t.Fatal(err)
				}
				want = append(want, fmt.Sprintf("%02d,%s,%d,%d", i, receipt, sale-refund, line))
				if i != 3 {
					revised = append(revised, want[i])
				}
			}
			longTurn(t, a, "工作区有 store-01.log 至 store-18.log 共18个日志。完成4月16日交接对账。逐店取最后一条以 SETTLED 开头的记录，忽略 PENDING。可能有多次更正，若搜索结果不完整务必核对最后一条。净额为 sale 减 refund。按店号升序创建 audit.csv，表头严格为 store,receipt,net,line，每店一行，店号两位数字，line 是源文件行号。不要添加合计行，禁止改日志。优先节省读取量。保存后只简短说明核对结果。")
			checkReport(t, a, "audit.csv", want)
			longTurn(t, a, "门店03移交其他区域。保留原始对账表，在相同目录另存 audit-v2.csv。沿用上轮表头、格式和顺序，排除03，其余均保持上轮最后有效的结果。保存后简短汇报。")
			checkReport(t, a, "audit-v2.csv", revised)
			seen := map[string]bool{}
			batches, writes := 0, 0
			outcomes := map[string]session.ToolResultData{}
			for ev := range ss.All() {
				var data session.ToolResultData
				if ev.Type == session.TypeToolResult && ev.Decode(&data) == nil {
					outcomes[data.CallID] = data
				}
			}
			for ev := range ss.All() {
				if ev.Type != session.TypeToolCall {
					continue
				}
				var c session.ToolCallData
				if err := ev.Decode(&c); err != nil {
					t.Fatal(err)
				}
				result, ok := outcomes[c.Call.ID]
				if !ok {
					t.Fatal("missing tool outcome")
				}
				if result.IsError || result.Denied || result.Parked {
					t.Logf("unsuccessful tool=%s denied=%t parked=%t", c.Call.Name, result.Denied, result.Parked)
					if c.Call.Name == "read_batch" {
						var args struct{ Paths []string }
						_ = json.Unmarshal(c.Call.Args, &args)
						t.Logf("batch error paths=%d reason=%.140s", len(args.Paths), result.Content)
					}
					continue
				}
				if c.ParentID != "" && (result.ParentID != c.ParentID || result.Content != "") {
					t.Fatal("nested read missing parent or persisted content")
				}
				var args struct{ Path string }
				if err := json.Unmarshal(c.Call.Args, &args); err != nil {
					t.Fatal(err)
				}
				if filepath.IsAbs(args.Path) {
					rel, err := filepath.Rel(a.Workspace(), args.Path)
					if err != nil || !filepath.IsLocal(rel) {
						t.Fatalf("unexpected path %s", args.Path)
					}
					args.Path = rel
				} else if args.Path != "" {
					args.Path = filepath.Clean(args.Path)
				}
				switch c.Call.Name {
				case "read_file":
					if _, ok := sources[args.Path]; ok {
						seen[args.Path] = true
					}
				case "list_dir":
				case "read_batch":
					batches++
				case "write_file":
					writes++
					if args.Path != "audit.csv" && args.Path != "audit-v2.csv" {
						t.Fatalf("unexpected write: %s", args.Path)
					}
				default:
					t.Fatalf("unexpected successful tool %s", c.Call.Name)
				}
			}
			t.Logf("sources=%d batchCalls=%d writes=%d", len(seen), batches, writes)
			if len(seen) != len(sources) || batch != (batches > 0) || writes != 2 {
				t.Error("incomplete evidence or incorrect tool selection")
			}
			for path, original := range sources {
				data, err := os.ReadFile(filepath.Join(a.Workspace(), path))
				if err != nil || string(data) != original {
					t.Fatalf("source changed: %s", path)
				}
			}
		})
	}
}
