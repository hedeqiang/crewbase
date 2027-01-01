package agentloop

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"sync"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/kernel"
)

func transientRetryDelay(err error, attempt int) (time.Duration, bool) {
	var le *llm.Error
	if !errors.As(err, &le) {
		return 0, false
	}
	if le.Kind != llm.ErrRateLimited && le.Kind != llm.ErrUnavailable {
		return 0, false
	}
	const maxBackoff = 5 * time.Second
	if attempt < 0 || attempt >= 5 || le.RetryAfter > maxBackoff {
		return 0, false
	}
	delay := 200 * time.Millisecond << attempt
	delay += time.Duration(rand.Int64N(int64(delay / 2)))
	if le.RetryAfter > 0 {
		delay = le.RetryAfter
	}
	if delay > maxBackoff {
		delay = maxBackoff
	}
	return delay, true
}

// step performs one model request with failover; returns the model that
// finally answered.
func (l *loop) step(ctx context.Context, a *agent.Agent, ss *session.Session, ref llm.ModelRef, n int, in agent.Input, state *turnState) (llm.ModelRef, llm.Response, error) {
	budget := &state.retry
	mode := agent.Stricter(a.Mode(), in.Mode)
	d := kernel.For(l.c, a.ID())
	tried := map[string]bool{}
	const (
		maxCompactionsPerStep        = 2
		maxTransientRetries          = 2
		maxPrimaryPreFailoverRetries = 1
		maxPrimaryRetryBackoff       = 2 * time.Second
	)
	compactions := 0
	thresholdTried := false
	overflowTried := false
	prevWin := 0
	retries := 0
	for {
		ad, ok := l.llms.Get(ref.Provider)
		if !ok {
			err := &llm.Error{Kind: llm.ErrUnavailable, Provider: ref.Provider, Message: "provider not configured"}
			next, ok2 := l.failover(ctx, a, ss, ref, err, tried)
			if !ok2 || !budget.take(0) {
				return ref, llm.Response{}, err
			}
			ref = next
			retries = 0
			continue
		}
		win := l.window(ctx, ad, ref)
		if prevWin > 0 && win < prevWin && compactions < maxCompactionsPerStep {
			thresholdTried = false
			overflowTried = false
		}
		prevWin = win
		ps, retryCompact, err := l.prepareStepRequest(ctx, d, a, ss, ad, ref, mode, in, state, win, &thresholdTried, &compactions, maxCompactionsPerStep)
		if err != nil {
			return ref, llm.Response{}, err
		}
		if retryCompact {
			continue
		}
		if _, err := ss.Append(session.TypeStepStart, a.ID(), StepStart{Step: n, Model: ref, SSHBoot: state.ssh.Boot, ContextTokens: ps.est, ContextWindow: ps.win}); err != nil {
			return ref, llm.Response{}, err
		}
		resp, terminal, err := l.runStreamAttempt(ctx, d, a, ss, ad, ref, in, ps.req, state)
		if err == nil || terminal {
			return ref, resp, err
		}
		if ctx.Err() != nil {
			return ref, llm.Response{}, ctx.Err()
		}
		RequestError.Emit(d, err)
		if llm.KindOf(err) == llm.ErrContextOverflow && !overflowTried && compactions < maxCompactionsPerStep {
			if cp, ok := kernel.Lookup[Compactor](l.c, CompactionKey); ok {
				overflowTried = true
				didCompact, cerr := runCompaction(ctx, cp, a, ss, ref, "overflow")
				if cerr != nil {
					l.c.Log().Warn("overflow compaction failed", "agent", a.ID(), "err", cerr)
				} else if didCompact {
					compactions++
					continue
				}
			}
		}
		if !llm.ShouldFailover(err) {
			return ref, llm.Response{}, err
		}
		// Give the primary model one short transient retry (<= 2s) on rate-limit
		// or temporary unavailability before failing over to a cold backup model,
		// protecting warm prompt caches against brief hiccups.
		if len(tried) == 0 && retries < maxPrimaryPreFailoverRetries {
			kind := llm.KindOf(err)
			if kind == llm.ErrRateLimited || (kind == llm.ErrUnavailable && l.modelListed(ctx, ref)) {
				if delay, retryable := transientRetryDelay(err, retries); retryable && delay <= maxPrimaryRetryBackoff && budget.take(delay) {
					retries++
					timer := time.NewTimer(delay)
					select {
					case <-ctx.Done():
						timer.Stop()
						return ref, llm.Response{}, ctx.Err()
					case <-timer.C:
					}
					continue
				}
			}
		}
		next, ok := l.failover(ctx, a, ss, ref, err, tried)
		if !ok {
			if retries < maxTransientRetries {
				if delay, retryable := transientRetryDelay(err, retries); retryable && budget.take(delay) {
					retries++
					timer := time.NewTimer(delay)
					select {
					case <-ctx.Done():
						timer.Stop()
						return ref, llm.Response{}, ctx.Err()
					case <-timer.C:
					}
					continue
				}
			}
			return ref, llm.Response{}, fmt.Errorf("no available model: %w", err)
		}
		if !budget.take(0) {
			return ref, llm.Response{}, fmt.Errorf("turn retry budget exhausted: %w", err)
		}
		retries = 0
		ref = next
	}
}

// runStreamAttempt executes a single streaming model attempt with isolated
// attemptCtx and WithStreamFlush middleware state, then post-processes and
// persists the final assistant message on success. When terminal is true, the
// caller must return immediately without triggering RequestError or failover.
func (l *loop) runStreamAttempt(
	ctx context.Context,
	d kernel.Dispatcher,
	a *agent.Agent,
	ss *session.Session,
	ad llm.Adapter,
	ref llm.ModelRef,
	in agent.Input,
	req llm.Request,
	state *turnState,
) (llm.Response, bool, error) {
	started := time.Now()
	var first time.Duration
	var firstOnce sync.Once
	// The answer text this attempt has shown so far (as the person saw
	// it, after the chunk listeners): kept if they stop the reply.
	var shown strings.Builder

	emit := func(c llm.Chunk) {
		if c.Type == "text" {
			shown.WriteString(c.Text)
		}
		if c.Type != "done" {
			Stream.Emit(d, StreamEvent{Agent: a.ID(), Session: ss.ID(), Chunk: c})
		}
	}
	identity := func(_ context.Context, c llm.Chunk) (llm.Chunk, error) { return c, nil }
	attemptCtx, cancelAttempt := context.WithCancel(ctx)
	streamCtx := llm.WithStreamFlush(attemptCtx, emit)
	resp, err := ad.Stream(attemptCtx, req, func(ch llm.Chunk) error {
		if ch.Text != "" || ch.ToolCall != nil {
			firstOnce.Do(func() { first = time.Since(started) })
		}
		out, err := llm.StreamChunk.Run(d, streamCtx, ch, identity)
		if err != nil {
			return err
		}
		emit(out)
		return nil
	})
	if err == nil {
		if out, ferr := llm.StreamChunk.Run(d, streamCtx, llm.Chunk{Type: "done"}, identity); ferr == nil && out.Text != "" {
			emit(out)
		}
	} else {
		// Clear per-attempt stream middleware state without emitting residual text.
		_, _ = llm.StreamChunk.Run(d, llm.WithStreamFlush(attemptCtx, nil), llm.Chunk{Type: "done"}, identity)
	}
	cancelAttempt()
	recordFailure := func(cause error) {
		llm.TrackExtra(d, llm.ExtraCall{Purpose: "attempt", Agent: a.ID(), Session: ss.ID(), InputID: in.ID, Model: ref, Kind: ad.Kind(), Usage: resp.Usage}, started, ctx, cause)
	}
	if err != nil {
		recordFailure(err)
	}
	state.partial = ""
	if err != nil && ctx.Err() != nil {
		state.partial = shown.String()
	}
	if ctx.Err() == nil {
		AttemptMeasured.Emit(d, AttemptMetric{Model: ref, Latency: time.Since(started), First: first, OK: err == nil && resp.StopReason != llm.StopRefusal && resp.StopReason != "max_tokens" && (strings.TrimSpace(resp.Message.Text()) != "" || len(resp.Message.ToolCalls()) > 0)})
	}
	if err != nil {
		return llm.Response{}, false, err
	}
	// Last chance to scrub the complete reply (and tool-call
	// arguments) before it is recorded and executed.
	out, rerr := Response.Run(d, ctx, resp, func(_ context.Context, r llm.Response) (llm.Response, error) { return r, nil })
	if rerr != nil {
		recordFailure(rerr)
		// Fail closed: the raw reply may hold what a listener
		// (redaction) was meant to remove; never log or run it.
		return llm.Response{}, true, fmt.Errorf("response post-processing failed: %w", rerr)
	}
	resp = out
	if _, err := ss.Append(session.TypeAssistantMessage, a.ID(), session.AssistantMessage{Message: resp.Message, Model: ref, Usage: resp.Usage, Stop: resp.StopReason, VisualInputs: visualInputs(req.Messages)}); err != nil {
		recordFailure(err)
		return resp, true, err
	}
	recordNativeLoads(ss, a.ID(), resp.Message)
	return resp, false, nil
}

func (l *loop) failover(ctx context.Context, a *agent.Agent, ss *session.Session, ref llm.ModelRef, cause error, tried map[string]bool) (llm.ModelRef, bool) {
	tried[ref.String()] = true
	// A gateway answers a model it does not have with a generic error
	// (magpie: 503 无可用渠道); the provider's own list says what it is.
	if llm.KindOf(cause) != llm.ErrRateLimited && !l.modelListed(ctx, ref) {
		cause = &llm.Error{Kind: llm.ErrModelNotFound, Provider: ref.Provider, Message: cause.Error()}
	}
	r, ok := l.router()
	if !ok {
		return ref, false
	}
	next, ok := r.Failover(ctx, a, ref, cause)
	if !ok || tried[next.String()] {
		return ref, false
	}
	var le *llm.Error
	reason := "error"
	if errors.As(cause, &le) {
		reason = string(le.Kind)
	}
	_, _ = ss.Append(session.TypeModelSwitched, a.ID(), session.ModelSwitchData{From: ref, To: next, Reason: reason, Detail: cause.Error()})
	return next, true
}

// modelListed reports whether ref's provider lists the model; true when
// it cannot tell (no list, an error, or the CLI-style "default").
func (l *loop) modelListed(ctx context.Context, ref llm.ModelRef) bool {
	ad, ok := l.llms.Get(ref.Provider)
	if !ok {
		return false
	}
	if ref.Model == "" || ref.Model == "default" {
		return true
	}
	c, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	ms, err := l.llms.ModelsOf(c, ad)
	if err != nil || len(ms) == 0 {
		return true
	}
	for _, m := range ms {
		if m.ID == ref.Model {
			return true
		}
	}
	return false
}
