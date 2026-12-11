package im_test

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/features/im"
	"github.com/hedeqiang/crewbase/features/im/imtest"
	"github.com/hedeqiang/crewbase/kernel"
)

// slowEditTransport simulates a slow IM API: while gate is set, every
// preview edit (body ending in the cursor) blocks until gate is closed.
type slowEditTransport struct {
	mu       sync.Mutex
	gate     chan struct{}
	started  chan string // body of each edit as it starts
	inFlight int
	maxConc  int
	edits    []im.Message // completed edits, in completion order
}

func (s *slowEditTransport) Run(ctx context.Context, ev im.Events) error {
	ev.Connected(true, nil)
	<-ctx.Done()
	return nil
}

func (s *slowEditTransport) Post(_ context.Context, m im.Message) (im.Ref, error) {
	return im.Ref{Chat: m.Chat, ID: "m_card"}, nil
}

func (s *slowEditTransport) Edit(ctx context.Context, _ im.Ref, m im.Message) error {
	s.mu.Lock()
	s.inFlight++
	s.maxConc = max(s.maxConc, s.inFlight)
	gate := s.gate
	s.mu.Unlock()
	s.started <- m.Body
	if gate != nil && strings.HasSuffix(m.Body, " ▍") {
		select {
		case <-gate:
		case <-ctx.Done():
		}
	}
	s.mu.Lock()
	s.inFlight--
	s.edits = append(s.edits, m)
	s.mu.Unlock()
	return nil
}

func (s *slowEditTransport) SupportsStreaming() bool { return true }

func (s *slowEditTransport) setGate(g chan struct{}) {
	s.mu.Lock()
	s.gate = g
	s.mu.Unlock()
}

func (s *slowEditTransport) bodies() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, len(s.edits))
	for i, e := range s.edits {
		out[i] = e.Body
	}
	return out
}

func waitStarted(t *testing.T, tr *slowEditTransport) string {
	t.Helper()
	select {
	case b := <-tr.started:
		return b
	case <-time.After(3 * time.Second):
		t.Fatal("edit did not start")
		return ""
	}
}

func TestStreamCardFinalEditNeverOverwrittenBySlowPreview(t *testing.T) {
	env := imtest.New(t)
	a := env.Agent("Nova")
	tr := &slowEditTransport{started: make(chan string, 16)}
	g, err := im.Start(env.Host.Root(), "feishu", im.Config{
		Channel: "oc_1", AllowUsers: []string{"ou_1"}, DefaultAgent: a.ID(), RelayReplies: true, RatePerMinute: 6000,
	}, func(_ *im.Gateway) (im.Transport, error) { return tr, nil })
	if err != nil {
		t.Fatal(err)
	}
	var clockMu sync.Mutex
	clock := time.Unix(1_000_000, 0)
	g.SetNow(func() time.Time { clockMu.Lock(); defer clockMu.Unlock(); return clock })
	tick := func() { clockMu.Lock(); clock = clock.Add(time.Second); clockMu.Unlock() }

	g.Message(context.Background(), im.Inbound{User: im.User{ID: "ou_1"}, Chat: "oc_1", MessageID: "om_1", Direct: true, Text: "hi"})
	in, ok := a.Claim()
	if !ok {
		t.Fatal("no input")
	}
	ss, err := kernel.Use[*session.Store](env.Host.Root(), session.ServiceKey).Get(in.Session)
	if err != nil {
		t.Fatal(err)
	}
	d := kernel.For(env.Host.Root(), a.ID())
	chunk := func(s string) {
		tick()
		agentloop.Stream.Emit(d, agentloop.StreamEvent{Agent: a.ID(), Session: ss.ID(), Chunk: llm.Chunk{Type: "text", Text: s}})
	}
	agentloop.TurnStarted.Emit(d, agentloop.TurnStartEvent{Agent: a, Session: ss, Input: in})

	// Phase 1, latest wins: the first preview is stuck in a slow edit while
	// two more arrive; only the newest of those is sent afterwards.
	gate := make(chan struct{})
	tr.setGate(gate)
	chunk("A")
	if b := waitStarted(t, tr); b != "A ▍" {
		t.Fatal(b)
	}
	chunk("B")
	chunk("C")
	close(gate)
	if b := waitStarted(t, tr); b != "ABC ▍" {
		t.Fatalf("pending preview must be replaced by the newest, got %q", b)
	}

	// Phase 2, the race: a preview is in flight on a slow API when the turn
	// ends. The final text must land last.
	time.Sleep(20 * time.Millisecond)
	gate = make(chan struct{})
	tr.setGate(gate)
	chunk("D")
	if b := waitStarted(t, tr); b != "ABCD ▍" {
		t.Fatal(b)
	}
	chunk("E") // pending preview, must be dropped by the final edit
	agentloop.TurnEnded.Emit(d, agentloop.TurnEndEvent{
		Agent: a.ID(), Session: ss.ID(), Input: in, Text: "final answer",
		TurnEnd: agentloop.TurnEnd{Status: "completed", Steps: 1},
	})
	select {
	case b := <-tr.started:
		t.Fatalf("edit %q started while a preview was in flight", b)
	case <-time.After(100 * time.Millisecond):
	}
	close(gate)
	if b := waitStarted(t, tr); b != "final answer" {
		t.Fatalf("expected the final edit next, got %q", b)
	}
	chunk("late") // after the final edit: ignored
	time.Sleep(100 * time.Millisecond)

	got := tr.bodies()
	want := []string{"A ▍", "ABC ▍", "ABCD ▍", "final answer"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("edits = %q, want %q", got, want)
	}
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if tr.maxConc != 1 {
		t.Fatalf("at most one edit per card may be in flight, saw %d", tr.maxConc)
	}
	if last := tr.edits[len(tr.edits)-1]; last.Footer != "" {
		t.Fatalf("card left in progress: %+v", last)
	}
}
