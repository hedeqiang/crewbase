package terminal

import (
	"context"
	"fmt"
	"time"
)

// Interact feeds the same PTY across tool calls. Only a new line may
// start a shell. Follow-up keystrokes must never reach a different process.
// The caller serializes interactions; a separate cursor leaves the UI's
// replay intact and picks up output produced while the model was thinking.
func (s *Service) Interact(ctx context.Context, key, cwd string, start bool, input []byte, wait time.Duration) (string, error) {
	var ts *termSession
	if start {
		var err error
		var ch chan Event
		ts, _, ch, err = s.attach(key, cwd, 100, 32, false, false)
		if err != nil {
			return "", err
		}
		ts.unsubscribe(ch)
	} else {
		s.mu.Lock()
		ts = s.sessions[key]
		s.mu.Unlock()
		if ts == nil {
			return "", ErrNotRunning
		}
	}
	if err := ts.waitReady(ctx); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if len(input) > 0 {
		if _, err := ts.proc.Write(input); err != nil {
			return "", err
		}
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-timer.C:
	case <-ts.done:
	}
	ts.mu.Lock()
	defer ts.mu.Unlock()
	state := "PTY active; use terminal=read to poll or terminal=input to send keys"
	if !ts.running {
		state = "PTY exited"
		if ts.exitErr != nil {
			state += fmt.Sprintf(" (%v)", ts.exitErr)
		}
	}
	n := ts.total - ts.cursor
	limit := int64(min(len(ts.ring), 32768))
	if n > limit {
		state += "; earlier output truncated"
		n = limit
	}
	ts.cursor = ts.total
	return "[" + state + "]\n" + string(ts.ring[int64(len(ts.ring))-n:]), nil
}
