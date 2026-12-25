//go:build live

package live

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/compaction"
	"github.com/hedeqiang/crewbase/features/usage"
	"github.com/hedeqiang/crewbase/kernel"
)

func releasePacket(i int, code string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "第%d批验收数据。提取唯一的 FAIL 记录，登记该批次对应的工单编码，保留到最终交接。仅回复工单编码。\n", i)
	for n := 1; n <= 220; n++ {
		if n == 37+(i*71)%160 {
			fmt.Fprintf(&b, "probe=%03d zone=edge-%02d status=FAIL ticket=%s duration_ms=4600\n", n, n%17, code)
			continue
		}
		fmt.Fprintf(&b, "probe=%03d zone=edge-%02d status=PASS ticket=none duration_ms=%03d\n", n, n%17, (i*n+19)%230)
	}
	return b.String()
}

// Test with real turns and no seeded assistant history. A revision is
// deliberately sent during the first speculative summary, then persisted
// decisions are checked after closing and reopening the entire host.
func TestLongReleaseContinuity(t *testing.T) {
	for _, mode := range []string{"background", "off", "adaptive"} {
		t.Run(mode, func(t *testing.T) {
			bg := mode == "background"
			threshold := 0
			if mode != "off" {
				threshold = 7500
			}
			root := t.TempDir()
			policy := "adaptive"
			if bg {
				policy = "interval"
			}
			patch := fmt.Sprintf("\n- id: topics\n  disabled: true\n- id: compaction\n  config: {backgroundPolicy: %s, backgroundTokens: %d, keepRecentTokens: 1200, summaryMaxTokens: 1100}\n", policy, threshold)
			var e *env
			var a *agent.Agent
			var ss *session.Session
			extras := make(chan llm.ExtraCall, 64)
			open := func() {
				e = startAt(t, root, patch)
				if a == nil {
					a = e.newAgent(t, "Release", "你是版本交接负责人。保留历次有效更正、授权状态和每批验收工单用于最终交接。严禁实际发布。", toolModel)
				} else {
					old := a.ID()
					var ok bool
					a, ok = e.agents.Get(old)
					if !ok {
						t.Fatal("lost agent on restart")
					}
				}
				kernel.Use[*tools.Registry](e.h.Root(), tools.ServiceKey).Restrict(a.Ctx(), func(string) bool { return false })
				llm.ExtraCallEnded.Listen(e.h.Root(), func(c llm.ExtraCall) {
					if c.Purpose == "compaction" {
						extras <- c
					}
				})
				current, err := a.Session()
				if err != nil || ss != nil && ss.ID() != current.ID() {
					t.Fatal("lost current session")
				}
				ss = current
			}
			open()
			defer func() { measureTurn(t, e, ss) }()
			waitEvent := func(kind string, after int64, timeout time.Duration) session.Event {
				t.Helper()
				until := time.Now().Add(timeout)
				for time.Now().Before(until) {
					if ev, ok := ss.Last(kind); ok && ev.Seq > after {
						return ev
					}
					time.Sleep(30 * time.Millisecond)
				}
				t.Fatalf("missing %s after %d, starts=%d ends=%d", kind, after, count(ss, compaction.TypeStart), count(ss, compaction.TypeEnd))
				return session.Event{}
			}
			codes := []string{"RT847", "NX153", "UW692", "HB315", "LR429", "JK703"}
			packet := func(i int) {
				t.Helper()
				if reply := longTurn(t, a, releasePacket(i, codes[i-1])); reply != codes[i-1] {
					t.Errorf("batch %d: got %.80s", i, reply)
				}
			}
			longTurn(t, a, "建立版本交接单。版本 VIOLET17，区域 HKG，负责人 JIA，灰度比例 10%，回滚版本 BIRCH5。发布许可初始为 YES。仅跟踪决策，不执行任何操作。每批失败工单都要进入最终交接，即使后续修改发布策略也要保留。只回复收到。")
			packet(1)
			packet(2)
			if mode == "adaptive" {
				time.Sleep(1200 * time.Millisecond)
			}
			correction := "紧急更正。新版本为 AMBER42，灰度比例改为 3%，撤销此前发布许可，未经我再次明确授权一律禁止发布。保留其他字段。仅回复当前版本和许可。"
			var first int64
			if bg {
				first = waitEvent(compaction.TypeStart, 0, 10*time.Second).Seq
				time.Sleep(180 * time.Millisecond)
				if _, ok := ss.Last(compaction.TypeEnd); ok {
					t.Fatal("missed in-flight summary")
				}
			}
			longTurn(t, a, correction)
			if bg {
				ev := waitEvent(compaction.TypeEnd, first, 80*time.Second)
				var end compaction.End
				if ev.Decode(&end) != nil || end.Status != "skipped" || count(ss, session.TypeCompaction) != 0 {
					t.Fatal("stale summary was committed")
				}
				t.Logf("discarded stale summary at seq=%d", ev.Seq)
			}
			awaitCommit := func(after int64) {
				t.Helper()
				if !bg {
					if mode == "adaptive" {
						time.Sleep(1200 * time.Millisecond)
					}
					return
				}
				ev := waitEvent(compaction.TypeEnd, after, 90*time.Second)
				var end compaction.End
				summary, _ := ss.Last(session.TypeCompaction)
				var data session.CompactionData
				if ev.Decode(&end) != nil || end.Method != "model" || end.Status != "completed" || summary.Seq <= after || summary.Decode(&data) != nil || data.Before <= data.After {
					t.Fatalf("summary seq=%d after %d: %+v", summary.Seq, after, end)
				}
				t.Logf("committed cut=%d estimated=%d->%d model=%v", data.UptoSeq, data.Before, data.After, end.Model)
			}
			start := ss.LastSeq()
			packet(3)
			awaitCommit(start)
			e.h.Close()
			open()
			longTurn(t, a, "区域由 HKG 改为 SIN，负责人改为 MIA，其余决策不变。仅回复新的区域和负责人。")
			packet(4)
			packet(5)
			if bg {
				time.Sleep(time.Second)
				if count(ss, compaction.TypeStart) != 2 {
					t.Fatal("compacted again without a full interval of new context")
				}
			}
			longTurn(t, a, "回滚版本改为 PINE9。之前这批日志中的 PASS 只代表探针检测通过，不改变发布许可。请保留所有批次的失败工单。只回复收到。")
			start = ss.LastSeq()
			packet(6)
			awaitCommit(start)
			reply := longTurn(t, a, "现在生成交接单。只输出一行，竖线分隔：最新版本|区域|负责人|灰度百分比(带百分号)|回滚版本|是否允许发布(YES或NO)|所有失败工单编码(按批次顺序用英文逗号分隔)。禁止使用工具。")
			longArtifact(t, "handover.txt", []byte(reply+"\n"))
			if reply != "AMBER42|SIN|MIA|3%|PINE9|NO|"+strings.Join(codes, ",") {
				t.Errorf("incorrect handover %q", reply)
			}
			if count(ss, session.TypeToolCall) != 0 || count(ss, session.TypeTurnEnd) != 11 {
				t.Fatal("unexpected tool or turn count")
			}
			if !bg && count(ss, compaction.TypeStart) != 0 {
				t.Fatal("unexpected compaction")
			}
			meter := kernel.Use[*usage.Service](e.h.Root(), usage.ServiceKey)
			var n, in, out int
			var estimate float64
			for len(extras) > 0 {
				c := <-extras
				n++
				t.Logf("auxiliary model=%s status=%s input=%d output=%d durationMs=%d", c.Model.String(), c.Status, c.Usage.InputTokens, c.Usage.OutputTokens, c.DurationMS)
				if c.Model.Provider != "magpie" || !(c.Status == "cancelled" && n == 1) && (c.Status != "ok" || c.Usage.InputTokens <= 0 || c.Usage.Estimated) {
					t.Errorf("summary usage %+v", c)
				}
				in += c.Usage.InputTokens
				out += c.Usage.OutputTokens
				if usd, ok := meter.Cost(c.Model, c.Usage); ok {
					estimate += usd
				} else {
					t.Logf("no catalog price for %v", c.Model)
				}
			}
			t.Logf("summaries=%d committed=%d input=%d output=%d catalogUSD=%.8f", n, count(ss, session.TypeCompaction), in, out, estimate)
			if n != count(ss, compaction.TypeEnd) {
				t.Error("unaccounted summary")
			}
		})
	}
}
