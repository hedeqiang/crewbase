package api

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/features/gateway"
)

// req builds a gateway request with a JSON body (nil = no body).
func req(t *testing.T, target string, body any) *gateway.Request {
	t.Helper()
	r := &gateway.Request{HTTP: httptest.NewRequest("GET", target, nil), Params: map[string]string{}, Device: "desktop"}
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r.Body = b
	}
	return r
}

// status is the HTTP status of a gateway error (0 for nil, -1 for another error).
func status(err error) int {
	if err == nil {
		return 0
	}
	var ge *gateway.Error
	if errors.As(err, &ge) {
		return ge.Status
	}
	return -1
}

func TestValidateSend(t *testing.T) {
	h := &handlers{}
	att := func(n int) []map[string]string {
		out := make([]map[string]string, n)
		for i := range out {
			out[i] = map[string]string{"path": "a.txt", "name": "a.txt"}
		}
		return out
	}
	for _, tc := range []struct {
		name string
		body any
		want int
	}{
		{"text", map[string]any{"text": "hi"}, 0},
		{"blank", map[string]any{"text": "  "}, 400},
		{"no body", nil, 400},
		{"attachment only", map[string]any{"attachments": att(1)}, 0},
		{"too many attachments", map[string]any{"text": "hi", "attachments": att(11)}, 400},
		{"model ok", map[string]any{"text": "hi", "model": "mock/default@high"}, 0},
		{"bad model", map[string]any{"text": "hi", "model": "nomodel"}, 400},
		{"bad json", json.RawMessage(`{"text": 3}`), 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := status(h.validateSend(req(t, "/", tc.body))); got != tc.want {
				t.Fatalf("status %d, want %d", got, tc.want)
			}
		})
	}
}

func TestValidateResend(t *testing.T) {
	h := &handlers{}
	for _, tc := range []struct {
		name string
		body any
		want int
	}{
		{"regenerate", map[string]any{"session": "s1", "seq": 3}, 0},
		{"edit", map[string]any{"session": "s1", "seq": 3, "text": "again"}, 0},
		{"no session", map[string]any{"seq": 3}, 400},
		{"no seq", map[string]any{"session": "s1"}, 400},
		{"negative seq", map[string]any{"session": "s1", "seq": -1}, 400},
		{"blank edit", map[string]any{"session": "s1", "seq": 3, "text": " "}, 400},
		{"bad model", map[string]any{"session": "s1", "seq": 3, "model": "x"}, 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := status(h.validateResend(req(t, "/", tc.body))); got != tc.want {
				t.Fatalf("status %d, want %d", got, tc.want)
			}
		})
	}
}

// B-30: Case-variant JSON keys must not bypass validatePatchAgent.
func TestValidatePatchAgentCaseVariantKeys(t *testing.T) {
	h := &handlers{}
	for _, tc := range []struct {
		name   string
		device string
		raw    string
		want   int
	}{
		{"uppercase MODE bogus", "desktop", `{"MODE":"bogus"}`, 400},
		{"mixed ModelRefs bad", "desktop", `{"ModelRefs":["bad"]}`, 400},
		{"mixed ProjectDir mobile", "mobile", `{"ProjectDir":"/etc"}`, 403},
		{"mixed LocalAgent bad", "desktop", `{"LocalAgent":"bogus"}`, 400},
		{"mixed WorktreeMode bad", "desktop", `{"WorktreeMode":"bogus"}`, 400},
		{"mixed Avatar invalid", "desktop", `{"Avatar":"not-a-valid-avatar-url"}`, 400},
		{"valid mixed case mode", "desktop", `{"MODE":"sandbox"}`, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := req(t, "/api/agents/a1", nil)
			r.Device = tc.device
			if tc.device == "desktop" {
				r.HTTP.RemoteAddr = "127.0.0.1:12345"
			}
			r.Body = json.RawMessage(tc.raw)
			if got := status(h.validatePatchAgent(r)); got != tc.want {
				t.Fatalf("status %d, want %d", got, tc.want)
			}
		})
	}
}

func TestValidateSessionEvents(t *testing.T) {
	h := &handlers{}
	for target, want := range map[string]int{
		"/api/sessions/s/events":           0,
		"/api/sessions/s/events?since=12":  0,
		"/api/sessions/s/events?since=x":   400,
		"/api/sessions/s/events?since=1.5": 400,
	} {
		if got := status(h.validateSessionEvents(req(t, target, nil))); got != want {
			t.Errorf("%s: status %d, want %d", target, got, want)
		}
	}
}

func TestValidateDecideOutcome(t *testing.T) {
	h := &handlers{} // no inbox lookup happens for these outcomes
	for outcome, want := range map[string]int{
		"allowed-once": 0,
		"rejected":     0,
		"allowed":      400,
		"":             400,
	} {
		r := req(t, "/", map[string]any{"outcome": outcome})
		if got := status(h.validateDecide(r)); got != want {
			t.Errorf("outcome %q: status %d, want %d", outcome, got, want)
		}
	}
}

func TestQuoteTrims(t *testing.T) {
	if quote(nil) != nil || quote(&session.Quote{Seq: 0, Text: "x"}) != nil {
		t.Fatal("a quote without a seq is dropped")
	}
	q := quote(&session.Quote{Seq: 2, Who: "  " + strings.Repeat("w", 50) + " ", Text: "a\n\n b  " + strings.Repeat("x", 300)})
	if q.Seq != 2 || len([]rune(q.Who)) != 40 {
		t.Fatalf("who %q", q.Who)
	}
	if !strings.HasPrefix(q.Text, "a b x") || !strings.HasSuffix(q.Text, "…") || len([]rune(q.Text)) != 201 {
		t.Fatalf("text %q (%d runes)", q.Text, len([]rune(q.Text)))
	}
}

func TestRoutesTable(t *testing.T) {
	h := &handlers{}
	seen := map[string]bool{}
	for _, rt := range h.routes() {
		key := rt.Method + " " + rt.Path
		if seen[key] {
			t.Errorf("%s registered twice", key)
		}
		seen[key] = true
		if rt.Handle == nil {
			t.Errorf("%s has no handler", key)
		}
	}
	for _, key := range []string{
		"GET /api/health", "POST /api/agents", "PATCH /api/agents/{id}", "POST /api/agents/{id}/clear-session",
		"POST /api/agents/{id}/stop", "POST /api/agents/{id}/pause", "POST /api/agents/{id}/resume",
		"POST /api/agents/{id}/ssh", "POST /api/agents/{id}/resend", "GET /api/sessions/{id}/events", "POST /api/approvals/{callId}", "GET /api/models",
	} {
		if !seen[key] {
			t.Errorf("%s missing", key)
		}
	}
}
