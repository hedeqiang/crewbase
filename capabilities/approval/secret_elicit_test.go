package approval

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/kernel"
)

type fixedResponder struct {
	d Decision
}

func (f fixedResponder) Name() string { return "desktop" }
func (f fixedResponder) Respond(context.Context, Request) (Decision, bool) {
	return f.d, true
}

// A secret elicitation returns Values in-memory to the caller (so the tool
// can save it to the encrypted vault), while stripping Values before writing
// to the session log or broadcasting approval/decided events.
func TestSecretElicitationNeverLogsPlaintext(t *testing.T) {
	h := kernel.NewHost(nil)
	defer h.Close()

	svc := NewService(h, 5*time.Second)
	const secret = "sk-super-secret-value-1234567890"
	svc.AddResponder(h.Root(), &fixedResponder{d: Decision{
		Outcome: OutcomeAllowedOnce,
		Values:  map[string]any{"name": "stripe_key", "value": secret},
	}})

	var emitted DecidedData
	Decided.Listen(h.Root(), func(dd DecidedData) { emitted = dd })

	st, err := session.NewStore(h, "")
	if err != nil {
		t.Fatal(err)
	}
	ss, err := st.Create(session.Meta{Kind: "agent"})
	if err != nil {
		t.Fatal(err)
	}
	got := svc.Ask(context.Background(), ss, Request{
		CallID:   "c1~secret",
		Parent:   "c1",
		Session:  "s1",
		Agent:    "kai",
		Tool:     "request_secret",
		Category: "secret",
		Summary:  "Request secret: stripe_key",
		Elicit: &Elicitation{
			Server:     "vault",
			Mode:       "secret",
			Message:    "Needed to call Stripe API",
			SecretName: "stripe_key",
			EnvHint:    "STRIPE_API_KEY",
		},
	})

	if got.Outcome != OutcomeAllowedOnce || got.Values["value"] != secret {
		t.Fatalf("caller did not receive secret in memory: %+v", got)
	}
	if emitted.Values != nil {
		t.Fatalf("emitted DecidedData leaked Values: %+v", emitted.Values)
	}
	for _, ev := range ss.Since(0) {
		if strings.Contains(string(ev.Data), secret) {
			t.Fatalf("session event %s leaked plaintext secret: %s", ev.Type, string(ev.Data))
		}
	}
}
