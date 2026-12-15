package agentloop

import (
	"context"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/kernel"
)

// RunInput queues a distinct turn and waits for its result. Register before
// enqueue so even a synchronous rejection is observed. Tags identify a
// producer, not a unique request. The optional callback receives the queued
// input before this function returns any result.
func RunInput(ctx context.Context, owner *kernel.Context, a *agent.Agent, in agent.Input, queued func(agent.Input)) (TurnEndEvent, error) {
	if err := ctx.Err(); err != nil {
		return TurnEndEvent{}, err
	}
	lifetime := a.Ctx().Context()
	if err := lifetime.Err(); err != nil {
		return TurnEndEvent{}, err
	}
	sub := owner.Fork(a.ID())
	defer sub.Dispose()
	if err := sub.Context().Err(); err != nil {
		return TurnEndEvent{}, err
	}

	id := session.NewID("in")
	in.ID, in.Queue = id, true
	result := make(chan TurnEndEvent, 1)
	TurnEnded.Listen(sub, func(e TurnEndEvent) {
		if e.Agent == a.ID() && e.Input.ID == id {
			select {
			case result <- e:
			default:
			}
		}
	})
	cancelled := make(chan struct{}, 1)
	agent.InputCancelled.Listen(sub, func(in agent.Input) {
		if in.Agent == a.ID() && in.ID == id {
			select {
			case cancelled <- struct{}{}:
			default:
			}
		}
	})
	input, err := a.Enqueue(in)
	if err != nil {
		return TurnEndEvent{}, err
	}
	if queued != nil {
		queued(input)
	}
	select {
	case e := <-result:
		return e, nil
	case <-cancelled:
		return TurnEndEvent{}, context.Canceled
	case <-lifetime.Done():
		return TurnEndEvent{}, lifetime.Err()
	case <-ctx.Done():
		err = ctx.Err()
	case <-sub.Context().Done():
		err = sub.Context().Err()
	}

	// A claimed turn may still have a tool in flight. Never stop a later
	// input on this agent.
	if !a.Cancel(id) && a.StopInput(id) {
		select {
		case <-result:
		case <-cancelled:
		case <-lifetime.Done():
		case <-sub.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}
	return TurnEndEvent{}, err
}
