package llm

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"time"

	"github.com/hedeqiang/crewbase/kernel"
)

// ExtraCall accounts only for requests without an assistant message. Do not
// include request bodies, document names, error strings or model output.
type ExtraCall struct {
	ID         string    `json:"id"`
	Time       time.Time `json:"time"`
	Purpose    string    `json:"purpose"`
	Agent      string    `json:"agent,omitempty"`
	Session    string    `json:"session,omitempty"`
	InputID    string    `json:"inputId,omitempty"`
	Model      ModelRef  `json:"model"`
	Kind       string    `json:"kind"`
	Usage      Usage     `json:"usage"`
	Status     string    `json:"status"`
	DurationMS int64     `json:"durationMs"`
}

var ExtraCallEnded = kernel.NewEmit[ExtraCall]("llm/extra-call-ended")

// TrackExtra is also used on failed main-loop attempts, never on a successful
// main-loop message. Failed providers may still return billable usage.
func TrackExtra(d kernel.Dispatcher, call ExtraCall, start time.Time, ctx context.Context, err error) {
	var id [16]byte
	rand.Read(id[:])
	call.ID = hex.EncodeToString(id[:])
	call.Time = time.Now().UTC()
	call.DurationMS = time.Since(start).Milliseconds()
	call.Status = "ok"
	if err != nil {
		call.Status = "failed"
		if ctx.Err() != nil {
			call.Status = "cancelled"
		}
	}
	ExtraCallEnded.Emit(d, call)
}

type auxiliaryAdapter struct {
	Adapter
	dispatcher              kernel.Dispatcher
	purpose, agent, session string
}

// Auxiliary wraps only a single background operation. Do not wrap the registry:
// optional interfaces such as ToolSearcher and PrefixKeeper must stay intact.
func Auxiliary(d kernel.Dispatcher, ad Adapter, purpose, agent, session string) Adapter {
	return auxiliaryAdapter{ad, d, purpose, agent, session}
}

func (a auxiliaryAdapter) Stream(ctx context.Context, req Request, yield func(Chunk) error) (Response, error) {
	start := time.Now()
	resp, err := a.Adapter.Stream(ctx, req, yield)
	TrackExtra(a.dispatcher, ExtraCall{
		Purpose: a.purpose, Agent: a.agent, Session: a.session,
		Kind: a.Kind(), Model: ModelRef{Provider: a.ID(), Model: req.Model, Effort: req.Effort}, Usage: resp.Usage,
	}, start, ctx, err)
	return resp, err
}
