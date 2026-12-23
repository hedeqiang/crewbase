//go:build live

package live

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/session"
)

func TestPrimaryFirstMeeting(t *testing.T) {
	root := t.TempDir()
	e, p := startPrimary(t, root)
	a := p.Assistant()
	ss, _ := a.Session()
	open := fmt.Sprintf(`{"action":"introduce","language":"zh","session":%q}`, ss.ID())
	greet := primaryAction(t, e, open)
	id, _ := greet["input"].(string)
	if id == "" {
		t.Fatal("opening not queued", greet)
	}
	answer, msg := waitTurn(t, a, ss, id, 90*time.Second)
	t.Logf("%s opening: %s", msg.Model.Full(), answer)
	if answer == "" || count(ss, session.TypeUserMessage) != 0 || count(ss, session.TypeToolCall) != 0 || !agentloop.WaitIdle(a, 5*time.Second) {
		t.Fatal("expected one generated greeting without side effects")
	}
	if primaryAction(t, e, open)["input"] != nil {
		t.Fatal("duplicate greeting")
	}
	say := func(text string) {
		in, err := a.Enqueue(agent.Input{Text: text, Personal: a.PersonalAudience("desktop", "owner"), OwnerConfirmed: true})
		if err != nil {
			t.Fatal(err)
		}
		reply, _ := waitTurn(t, a, ss, in.ID, 90*time.Second)
		t.Logf("reply: %s", reply)
		if reply == "" || !agentloop.WaitIdle(a, 5*time.Second) {
			t.Fatal("missing reply")
		}
	}
	say("阿屿")
	say("以后你就叫青杏吧，头像换成绿色的小猫。先说结论，有不同意见就直说。")
	if sp := a.Spec(); sp.Name != "青杏" || sp.Introducing || sp.Shape != "cat" {
		t.Fatalf("identity was not applied: %s, %s, introducing %v", sp.Name, sp.Shape, sp.Introducing)
	}
	e.h.Close()
	e, p = startPrimary(t, root)
	a = p.Assistant()
	if a.Spec().Name != "青杏" || a.Spec().Session != ss.ID() || primaryAction(t, e, open)["input"] != nil {
		t.Fatal("lost identity or restarted greeting")
	}
	notes := meetingNotes(t, e, a)
	if !strings.Contains(notes, "阿屿") || !strings.Contains(notes, "先说结论") {
		t.Fatalf("missing personal notes: %s", notes)
	}
	ss, _ = a.Session()
	// Even with a different interface language, let the existing conversation lead.
	reopen := primaryAction(t, e, fmt.Sprintf(`{"action":"meet","language":"en","session":%q}`, ss.ID()))
	id, _ = reopen["input"].(string)
	if id == "" {
		t.Fatal("explicit introduction not queued", reopen)
	}
	reply, _ := waitTurn(t, a, ss, id, 90*time.Second)
	t.Logf("reconnect: %s", reply)
	if reply == "" || !agentloop.WaitIdle(a, 5*time.Second) || a.Spec().Name != "青杏" || count(ss, session.TypeUserMessage) != 2 || meetingNotes(t, e, a) != notes {
		t.Fatal("explicit introduction changed the owner's data")
	}
}

func TestPrimaryMeetingWorkFirst(t *testing.T) {
	e, p := startPrimary(t, t.TempDir())
	a := p.Assistant()
	ss, _ := a.Session()
	in, err := a.Enqueue(agent.Input{Text: "请直接算一下 17 加 26，只回复数字。", Personal: a.PersonalAudience("desktop", "owner"), OwnerConfirmed: true})
	if err != nil {
		t.Fatal(err)
	}
	reply, _ := waitTurn(t, a, ss, in.ID, 90*time.Second)
	t.Logf("work first: %s", reply)
	if strings.TrimSpace(reply) != "43" || !agentloop.WaitIdle(a, 5*time.Second) {
		t.Fatal("unexpected interruption")
	}
	if primaryAction(t, e, fmt.Sprintf(`{"action":"introduce","session":%q}`, ss.ID()))["input"] != nil {
		t.Fatal("automatic introduction after the owner started work")
	}
}

func meetingNotes(t *testing.T, e *env, a *agent.Agent) string {
	t.Helper()
	var shelves []struct {
		Agent string
		Items []struct{ Text string }
	}
	primaryHTTP(t, e, "/api/memory/personal", "", &shelves)
	var notes []string
	for _, shelf := range shelves {
		if shelf.Agent == a.ID() {
			for _, item := range shelf.Items {
				notes = append(notes, item.Text)
			}
		}
	}
	return strings.Join(notes, " / ")
}
