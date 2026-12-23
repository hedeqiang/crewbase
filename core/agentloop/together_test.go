package agentloop_test

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/providers/llm/mock"
)

func togetherNotes(ss *session.Session) (out []string) {
	for _, e := range ss.Events() {
		var d session.InjectData
		if e.Type == session.TypeInject && e.Decode(&d) == nil && d.Source == agentloop.TogetherTag {
			out = append(out, d.Text)
		}
	}
	return out
}

// Messages sent in a row share one reply. The model is told to answer all
// of them, not only the one it was given last.
func TestJoinedMessagesAreListedForTheReply(t *testing.T) {
	e := newEnv(t, t.TempDir())
	ad, _ := e.llms.Get("claude-code")
	var calls atomic.Int32
	var last atomic.Value
	var a *agent.Agent
	ad.(*mock.Adapter).Script = func(req llm.Request) (llm.Response, error) {
		if calls.Add(1) == 1 {
			// sent while the agent works on the first ones
			send(t, a, "third question")
			_, _ = a.Enqueue(agent.Input{Text: "job finished", Tag: "job:1"})
			return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "answer one")}, nil
		}
		last.Store(req.Messages[len(req.Messages)-1].Text())
		return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "all answers")}, nil
	}
	a, _ = e.agents.Create(agent.Spec{Name: "Uma"})
	ss, _ := a.Session()
	a.Pause()
	send(t, a, "first question")
	send(t, a, "second\nquestion "+strings.Repeat("长", 400))
	a.Resume()
	if !agentloop.WaitIdle(a, 5*time.Second) {
		t.Fatal("not idle")
	}
	notes := togetherNotes(ss)
	if len(notes) != 2 {
		t.Fatalf("%d notes: %q", len(notes), notes)
	}
	if !strings.Contains(notes[0], "\n1. first question\n2. second question 长") || !strings.HasSuffix(notes[0], "…") {
		t.Errorf("first note: %q", notes[0])
	}
	if !strings.HasSuffix(notes[1], "\n3. third question") || strings.Contains(notes[1], "job finished") {
		t.Errorf("second note: %q", notes[1])
	}
	if got, _ := last.Load().(string); !strings.Contains(got, "\n1. first question") {
		t.Errorf("the model was not shown the note last: %q", got)
	}
}

// One message, or one plus a background result, needs no note.
func TestSingleMessageHasNoJoinNote(t *testing.T) {
	e := newEnv(t, t.TempDir())
	a, _ := e.agents.Create(agent.Spec{Name: "Uma"})
	ss, _ := a.Session()
	a.Pause()
	send(t, a, "only question")
	if _, err := a.Enqueue(agent.Input{Text: "job finished", Tag: "job:1"}); err != nil {
		t.Fatal(err)
	}
	a.Resume()
	if !agentloop.WaitIdle(a, 5*time.Second) {
		t.Fatal("not idle")
	}
	if notes := togetherNotes(ss); len(notes) != 0 {
		t.Fatalf("notes: %q", notes)
	}
}
