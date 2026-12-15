package agentloop_test

import (
	"context"
	"errors"
	"testing"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
)

func TestRunInputCancellationLeavesOtherQueuedWork(t *testing.T) {
	e := newEnv(t, t.TempDir())
	a, err := e.agents.Create(agent.Spec{Name: "worker"})
	if err != nil {
		t.Fatal(err)
	}
	a.Pause()
	first, err := a.Enqueue(agent.Input{Text: "keep", Tag: "workflow:same"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	_, err = agentloop.RunInput(ctx, e.h.Root(), a, agent.Input{Text: "stop", Tag: first.Tag}, func(agent.Input) { cancel() })
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if q := a.Queue(); len(q) != 1 || q[0].ID != first.ID {
		t.Fatalf("unexpected queue: %+v", q)
	}
}
