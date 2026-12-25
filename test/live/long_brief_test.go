//go:build live

package live

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/features/primary"
)

// A busy first page changes while older work is still unreported. Inspect
// both the persisted handoff and what the user actually sees after restart.
func TestLongBriefBacklog(t *testing.T) {
	root := t.TempDir()
	e, p := startPrimary(t, root)
	id, sid := p.Assistant().ID(), p.Assistant().Spec().Session
	e.h.Close()
	codes := strings.Fields("DK309 CB513 HM921 GF671 KT932 RA419 AV355 UF712 CP913 BU573 SK943 KG418 XT389 FT773 WB631 RE568 LQ375 PT728 EZ512 NM463 ZP946 WG372 KV658 EH377 QA672 CS927 XJ735")
	var jobs []primary.Job
	for i, code := range codes {
		jobs = append(jobs, primary.Job{Session: sid, ID: fmt.Sprintf("job-%02d", i), Matter: code, Version: 2, Title: "复核发票 " + code, Status: "blocked"})
	}
	jobs[2].Status, jobs[2].Background, jobs[2].Report = "completed", true, "failed"
	jobs = append(jobs,
		primary.Job{Session: sid, ID: "old", Matter: codes[0], Version: 1, Title: "OBSOLETE01", Status: "failed"},
		primary.Job{Session: sid, ID: "retired", Matter: "retired", Version: 1, Title: "OBSOLETE02", Status: "failed"},
		primary.Job{Session: sid, ID: "cancel", Matter: "retired", Version: 2, Title: "CANCELLED03", Status: "cancelled"})
	seedBriefJobs(t, root, id, jobs)
	for round, indices := range [][]int{
		{26, 25, 24, 23, 22, 21, 20, 19, 18, 17}, {16, 15, 14, 13, 12, 11, 10, 9, 8, 7},
		{6, 5, 4, 3, 2, 1, 0, 26, 25, 24}, {23, 22, 21, 20, 19, 18, 17},
	} {
		if round == 1 {
			for i := 17; i < len(codes); i++ {
				jobs[i].Status = "failed"
			}
			seedBriefJobs(t, root, id, jobs)
		}
		e, p = startPrimary(t, root)
		a := p.Assistant()
		ss, _ := a.Session()
		start := time.Now()
		input := primaryAction(t, e, `{"action":"brief"}`)["input"].(string)
		reply, msg := waitTurn(t, a, ss, input, 90*time.Second)
		longArtifact(t, fmt.Sprintf("brief-%d.md", round+1), []byte(reply+"\n"))
		if !agentloop.WaitIdle(a, 10*time.Second) || msg.Usage.Estimated || msg.Usage.InputTokens <= 0 || msg.Model.String() != toolModel || count(ss, session.TypeToolCall) != 0 || strings.Contains(reply, "OBSOLETE") || strings.Contains(reply, "CANCELLED03") {
			t.Fatalf("brief %d unexpected output or usage: %.160s", round+1, reply)
		}
		var snapshot struct {
			Input string
			Steps map[string]string
		}
		ev, ok := ss.Last("primary/brief-prepared")
		if !ok || ev.Decode(&snapshot) != nil || snapshot.Input != input || len(snapshot.Steps) != len(indices) {
			t.Fatalf("brief %d receipt %v", round+1, snapshot.Steps)
		}
		mentioned := 0
		for _, i := range indices {
			if snapshot.Steps[jobs[i].ID] == "" {
				t.Fatalf("brief %d lost %s", round+1, codes[i])
			}
			if strings.Contains(reply, codes[i]) {
				mentioned++
			} else {
				t.Errorf("brief %d omitted %s", round+1, codes[i])
			}
		}
		for i, code := range codes {
			if snapshot.Steps[jobs[i].ID] == "" && strings.Contains(reply, code) {
				t.Errorf("brief %d leaked %s", round+1, code)
			}
		}
		t.Logf("brief=%d elapsedMs=%d prepared=%d mentioned=%d input=%d output=%d", round+1, time.Since(start).Milliseconds(), len(snapshot.Steps), mentioned, msg.Usage.InputTokens, msg.Usage.OutputTokens)
		if round == 3 {
			answer := ownerAsk(t, a, "请用 primary_overview 从第 1 页按 nextPage 逐页读完这次工作概览。按概览顺序，找出最后两条未取消的发票任务，以及执行已完成但汇报失败的发票任务。只输出一行三个发票编号，前两项按页面中出现的先后顺序，第三项为汇报失败项，用英文逗号分隔。")
			longArtifact(t, "review.txt", []byte(answer+"\n"))
			_, calls := measureTurn(t, e, ss)
			if strings.TrimSpace(answer) != codes[1]+","+codes[0]+","+codes[2] || strings.Count(strings.Join(calls, ","), "primary_overview") < 3 {
				t.Errorf("unexpected review %q via %v", answer, calls)
			}
		}
		e.h.Close()
	}
}
