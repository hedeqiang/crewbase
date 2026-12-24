//go:build live

package live

import (
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/session"
	"strings"
	"testing"
	"time"
)

func TestPrimaryBackgroundDelivery(t *testing.T) {
	e, p := startPrimary(t, t.TempDir())
	a := p.Assistant()
	ownerAsk(t, a, `Call coordinate exactly once with {"background":true,"tasks":[{"id":"a","agent":"temporary","task":"Compute 26+47 and return only the number. No tools.","checks":["answer:73"]}]}. Only acknowledge queuing, do not solve it.`)
	ss, _ := a.Session()
	for until := time.Now().Add(100 * time.Second); time.Now().Before(until); time.Sleep(200 * time.Millisecond) {
		jobs := p.Overview(true).Jobs
		if len(jobs) != 1 || !jobs[0].Background {
			for _, e := range ss.Events() {
				if e.Type == session.TypeToolCall || e.Type == session.TypeToolResult {
					t.Logf("%s %.240s", e.Type, e.Data)
				}
			}
			t.Fatalf("no detached job %+v", jobs)
		}
		if jobs[0].Status == "blocked" && a.Idle() && jobs[0].Report == "delivered" {
			t.Fatalf("review blocked: %+v", jobs[0])
		}
		if jobs[0].Status != "completed" || jobs[0].Pending || !a.Idle() {
			continue
		}
		count := 0
		for _, e := range ss.Events() {
			if e.Type != session.TypeInputQueued {
				continue
			}
			var in agent.Input
			if e.Decode(&in) == nil && strings.HasPrefix(in.Tag, "primary-report:") {
				count++
			}
		}
		last, ok := ss.Last(session.TypeAssistantMessage)
		var msg session.AssistantMessage
		if !ok || jobs[0].Report != "delivered" || jobs[0].ReplySeq != last.Seq || last.Decode(&msg) != nil || count != 1 || !jobs[0].Reviewed || !strings.Contains(msg.Message.Text(), "73") {
			t.Fatalf("report count %d, jobs %+v", count, jobs)
		}
		var day struct {
			Entries []struct {
				Seq     int64
				Summary string
			}
		}
		now := time.Now().UTC()
		primaryHTTP(t, e, "/api/primary?from="+now.Add(-12*time.Hour).Format(time.RFC3339)+"&until="+now.Add(12*time.Hour).Format(time.RFC3339), "", &day)
		if len(day.Entries) != 1 || day.Entries[0].Seq != last.Seq || !strings.Contains(day.Entries[0].Summary, "73") {
			t.Fatalf("today did not point to the exact reply: %+v", day)
		}
		t.Logf("reviewed and delivered once: %.150s", msg.Message.Text())
		return
	}
	t.Fatalf("background did not finish: %+v", p.Overview(true).Jobs)
}
