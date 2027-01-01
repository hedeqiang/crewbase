package telemetry_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	colmetricspb "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	metricspb "go.opentelemetry.io/proto/otlp/metrics/v1"
	"google.golang.org/protobuf/proto"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/capabilities/credentials"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/prompt"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/telemetry"
	"github.com/hedeqiang/crewbase/features/usage"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/llm/mock"
)

type receiver struct {
	mu      sync.Mutex
	traces  [][]byte
	metrics [][]byte
	auth    []string
}

func (rc *receiver) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	rc.mu.Lock()
	rc.auth = append(rc.auth, r.Header.Get("Authorization"))
	switch r.URL.Path {
	case "/v1/traces":
		rc.traces = append(rc.traces, b)
	case "/v1/metrics":
		rc.metrics = append(rc.metrics, b)
	}
	rc.mu.Unlock()
	w.Header().Set("Content-Type", "application/x-protobuf")
	w.WriteHeader(200)
}

func run(t *testing.T, includeContent bool) (*receiver, []string) {
	t.Helper()
	rc := &receiver{}
	srv := httptest.NewServer(rc)
	t.Cleanup(srv.Close)
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	root := t.TempDir()
	for _, x := range []struct {
		s   kernel.Spec
		cfg map[string]any
	}{
		{session.Plugin, nil}, {prompt.Plugin, nil}, {tools.Plugin, nil}, {approval.Plugin, nil},
		{llm.Plugin, nil}, {mock.Plugin, nil}, {credentials.Plugin, nil},
		{agent.Plugin, map[string]any{"root": root, "defaultModels": []string{"mock/default"}}},
		{agentloop.Plugin, nil},
		{telemetry.Plugin, map[string]any{"endpoint": srv.URL, "includeContent": includeContent,
			"headers": map[string]any{"Authorization": "Bearer ${mem:otel}", "X-Plain": "v"}}},
	} {
		p, err := h.Load(x.s, kernel.LoadOptions{Config: x.cfg})
		if err != nil {
			t.Fatal(err)
		}
		if info, _ := h.Plugin(p.ID()); info.State != kernel.StateActive {
			t.Fatalf("%+v", info)
		}
	}
	r := h.Root()
	if err := kernel.Use[*credentials.Service](r, credentials.ServiceKey).Set("mem:otel", "otel-token"); err != nil {
		t.Fatal(err)
	}
	kernel.Use[*tools.Registry](r, tools.ServiceKey).Register(r, &tools.Tool{Name: "noop", Execute: func(context.Context, tools.Call) (tools.Result, error) {
		return tools.Text("SECRET-RESULT"), nil
	}})
	a, _ := kernel.Use[*agent.Registry](r, agent.ServiceKey).Create(agent.Spec{Name: "Tel"})
	if _, err := a.Enqueue(agent.Input{Text: `/tool noop {"q":"SECRET-ARG"}`}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Millisecond)
	if !agentloop.WaitIdle(a, 3*time.Second) {
		t.Fatal("agent did not finish")
	}
	svc := kernel.Use[*telemetry.Service](r, telemetry.ServiceKey)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := svc.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	rc.mu.Lock()
	defer rc.mu.Unlock()
	if len(rc.traces) == 0 || len(rc.metrics) == 0 {
		t.Fatalf("traces=%d metrics=%d", len(rc.traces), len(rc.metrics))
	}
	var names []string
	for _, b := range rc.traces {
		var req coltracepb.ExportTraceServiceRequest
		if err := proto.Unmarshal(b, &req); err != nil {
			t.Fatal(err)
		}
		for _, rs := range req.ResourceSpans {
			for _, ss := range rs.ScopeSpans {
				for _, sp := range ss.Spans {
					names = append(names, sp.Name)
				}
			}
		}
	}
	for _, a := range rc.auth {
		if a != "Bearer otel-token" {
			t.Fatalf("auth header %q", a)
		}
	}
	return rc, names
}

func TestSpansWithoutContent(t *testing.T) {
	rc, names := run(t, false)
	got := strings.Join(names, ",")
	for _, want := range []string{"crewbase.turn", "crewbase.step", "crewbase.tool noop"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing span %s in %s", want, got)
		}
	}
	steps := strings.Count(got, "crewbase.step")
	if steps != 2 {
		t.Errorf("want 2 steps (tool call + reply), got %d", steps)
	}
	all := string(append(join(rc.traces), join(rc.metrics)...))
	for _, secret := range []string{"SECRET-ARG", "SECRET-RESULT", "/tool noop"} {
		if strings.Contains(all, secret) {
			t.Errorf("content %q exported without includeContent", secret)
		}
	}
	if !strings.Contains(string(join(rc.metrics)), "crewbase.llm.tokens") || !strings.Contains(string(join(rc.metrics)), "crewbase.turns") {
		t.Error("token / turn metrics missing")
	}
}

func TestIncludeContent(t *testing.T) {
	rc, _ := run(t, true)
	all := string(join(rc.traces))
	for _, want := range []string{"SECRET-ARG", "SECRET-RESULT", "/tool noop"} {
		if !strings.Contains(all, want) {
			t.Errorf("content %q missing with includeContent", want)
		}
	}
}

func TestConfigValidation(t *testing.T) {
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	for i, cfg := range []map[string]any{nil, {"endpoint": "collector:4318"}} {
		p, _ := h.Load(telemetry.Plugin, kernel.LoadOptions{ID: string(rune('a' + i)), Config: cfg})
		if info, _ := h.Plugin(p.ID()); info.State != kernel.StateFailed {
			t.Fatalf("%v: %+v", cfg, info)
		}
	}
}

func join(bs [][]byte) []byte {
	var out []byte
	for _, b := range bs {
		out = append(out, b...)
	}
	return out
}

type staticCatalog struct {
	entry llm.CatalogEntry
}

func (c staticCatalog) Lookup(string) (llm.CatalogEntry, bool) { return c.entry, true }

func decodeMetrics(t *testing.T, payloads [][]byte) map[string][]*metricspb.Metric {
	t.Helper()
	out := map[string][]*metricspb.Metric{}
	for _, b := range payloads {
		var req colmetricspb.ExportMetricsServiceRequest
		if err := proto.Unmarshal(b, &req); err != nil {
			t.Fatal(err)
		}
		for _, rm := range req.ResourceMetrics {
			for _, sm := range rm.ScopeMetrics {
				for _, m := range sm.Metrics {
					out[m.Name] = append(out[m.Name], m)
				}
			}
		}
	}
	return out
}

func sumInt(ms []*metricspb.Metric, match map[string]string) int64 {
	var total int64
	for _, m := range ms {
		sum := m.GetSum()
		if sum == nil {
			continue
		}
		for _, dp := range sum.DataPoints {
			if attrsMatch(dp, match) {
				total += dp.GetAsInt()
			}
		}
	}
	return total
}

func sumFloat(ms []*metricspb.Metric, match map[string]string) float64 {
	var total float64
	for _, m := range ms {
		sum := m.GetSum()
		if sum == nil {
			continue
		}
		for _, dp := range sum.DataPoints {
			if attrsMatch(dp, match) {
				total += dp.GetAsDouble()
			}
		}
	}
	return total
}

func histCount(ms []*metricspb.Metric, match map[string]string) uint64 {
	var total uint64
	for _, m := range ms {
		h := m.GetHistogram()
		if h == nil {
			continue
		}
		for _, dp := range h.DataPoints {
			ok := true
			for k, want := range match {
				found := false
				for _, kv := range dp.Attributes {
					if kv.Key == k && kv.Value.GetStringValue() == want {
						found = true
						break
					}
				}
				if !found {
					ok = false
					break
				}
			}
			if ok {
				total += dp.GetCount()
			}
		}
	}
	return total
}

func attrsMatch(dp *metricspb.NumberDataPoint, match map[string]string) bool {
	for k, want := range match {
		found := false
		for _, kv := range dp.Attributes {
			if kv.Key != k {
				continue
			}
			if kv.Value.GetStringValue() == want {
				found = true
				break
			}
			if want == "true" && kv.Value.GetBoolValue() {
				found = true
				break
			}
			if want == "false" && !kv.Value.GetBoolValue() {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func TestCacheCostExtraCallsCompactionAndVerificationMetrics(t *testing.T) {
	rc := &receiver{}
	srv := httptest.NewServer(rc)
	t.Cleanup(srv.Close)

	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	root := t.TempDir()
	for _, x := range []struct {
		s   kernel.Spec
		cfg map[string]any
	}{
		{session.Plugin, nil}, {prompt.Plugin, nil}, {tools.Plugin, nil}, {approval.Plugin, nil},
		{llm.Plugin, nil}, {mock.Plugin, nil},
		{agent.Plugin, map[string]any{"root": root, "defaultModels": []string{"mock/default"}}},
		{usage.Plugin, nil},
		{telemetry.Plugin, map[string]any{"endpoint": srv.URL}},
	} {
		if _, err := h.Load(x.s, kernel.LoadOptions{Config: x.cfg}); err != nil {
			t.Fatal(err)
		}
	}

	r := h.Root()
	// Register a priced API provider pricing entry in the catalog.
	llms := kernel.Use[*llm.Registry](r, llm.ServiceKey)
	llms.SetCatalog(r, staticCatalog{entry: llm.CatalogEntry{
		Pricing: &llm.Pricing{
			Input:      3.0,
			Output:     15.0,
			CacheRead:  0.3,
			CacheWrite: 3.75,
		},
	}})

	st := kernel.Use[*session.Store](r, session.ServiceKey)
	ss, err := st.Create(session.Meta{Kind: "agent"})
	if err != nil {
		t.Fatal(err)
	}
	model := llm.ModelRef{Provider: "anthropic", Model: "claude-sonnet"}

	// 1. Main turn with cache_read + cache_write + compaction + verification replan + blocked turn end.
	ss.MustAppend(session.TypeTurnStart, "kai", agentloop.TurnStart{Input: "in1", Model: model})
	ss.MustAppend(session.TypeStepStart, "kai", agentloop.StepStart{Step: 1, Model: model})
	ss.MustAppend(session.TypeAssistantMessage, "kai", session.AssistantMessage{
		Model:   model,
		Message: llm.TextMessage(llm.RoleAssistant, "working"),
		Usage:   llm.Usage{InputTokens: 1000000, OutputTokens: 100000, CacheRead: 400000, CacheWrite: 200000},
		Stop:    "end",
	})
	ss.MustAppend(session.TypeStepEnd, "kai", map[string]any{})
	ss.MustAppend(session.TypeCompaction, "kai", session.CompactionData{Summary: "compact", UptoSeq: 1})
	ss.MustAppend(session.TypeInject, "kai", session.InjectData{Source: "verify", Text: "replan"})
	ss.MustAppend(session.TypeTurnEnd, "kai", agentloop.TurnEnd{
		Status:       "blocked",
		Steps:        1,
		Verification: &agentloop.Verification{Passed: false, Reviewed: true, Missing: []string{"test:go test"}},
	})

	// 2. Passed verification turn.
	ss.MustAppend(session.TypeTurnStart, "kai", agentloop.TurnStart{Input: "in2", Model: model})
	ss.MustAppend(session.TypeTurnEnd, "kai", agentloop.TurnEnd{
		Status:       "completed",
		Steps:        1,
		Verification: &agentloop.Verification{Passed: true, Reviewed: false},
	})

	// 3. Auxiliary calls: compaction, verification, attempt.
	llm.ExtraCallEnded.Emit(r, llm.ExtraCall{
		ID: "ex1", Purpose: "compaction", Agent: "kai", Session: ss.ID(),
		Model: model, Status: "ok", DurationMS: 450,
		Usage: llm.Usage{InputTokens: 50000, OutputTokens: 2000, CacheRead: 30000},
	})
	llm.ExtraCallEnded.Emit(r, llm.ExtraCall{
		ID: "ex2", Purpose: "verification", Agent: "kai", Session: ss.ID(),
		Model: model, Status: "ok", DurationMS: 220,
		Usage: llm.Usage{InputTokens: 10000, OutputTokens: 500, CacheWrite: 4000},
	})
	llm.ExtraCallEnded.Emit(r, llm.ExtraCall{
		ID: "ex3", Purpose: "attempt", Agent: "kai", Session: ss.ID(),
		Model: model, Status: "failed", DurationMS: 1200,
		Usage: llm.Usage{InputTokens: 8000},
	})

	svc := kernel.Use[*telemetry.Service](r, telemetry.ServiceKey)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := svc.Flush(ctx); err != nil {
		t.Fatal(err)
	}

	rc.mu.Lock()
	ms := decodeMetrics(t, rc.metrics)
	rc.mu.Unlock()

	// Check cache_read & cache_write tokens on main call.
	if got := sumInt(ms["crewbase.llm.tokens"], map[string]string{"gen_ai.token.type": "cache_read", "crewbase.call.purpose": "main"}); got != 400000 {
		t.Fatalf("main cache_read tokens = %d, want 400000", got)
	}
	if got := sumInt(ms["crewbase.llm.tokens"], map[string]string{"gen_ai.token.type": "cache_write", "crewbase.call.purpose": "main"}); got != 200000 {
		t.Fatalf("main cache_write tokens = %d, want 200000", got)
	}
	// Check USD cost on main call:
	// uncached input = 1M - 400k - 200k = 400k * $3/1M = $1.20
	// cache_read = 400k * $0.3/1M = $0.12
	// cache_write = 200k * $3.75/1M = $0.75
	// output = 100k * $15/1M = $1.50
	// total = $3.57
	if got := sumFloat(ms["crewbase.llm.cost"], map[string]string{"crewbase.call.purpose": "main"}); got < 3.56 || got > 3.58 {
		t.Fatalf("main cost = %.4f USD, want ~3.57", got)
	}

	// Check auxiliary calls (tokens, counts, durations, costs).
	if got := sumInt(ms["crewbase.llm.tokens"], map[string]string{"gen_ai.token.type": "cache_read", "crewbase.call.purpose": "compaction"}); got != 30000 {
		t.Fatalf("compaction cache_read tokens = %d, want 30000", got)
	}
	if got := sumInt(ms["crewbase.llm.tokens"], map[string]string{"gen_ai.token.type": "cache_write", "crewbase.call.purpose": "verification"}); got != 4000 {
		t.Fatalf("verification cache_write tokens = %d, want 4000", got)
	}
	if got := sumInt(ms["crewbase.llm.extra.calls"], map[string]string{"crewbase.call.purpose": "attempt", "crewbase.call.status": "failed"}); got != 1 {
		t.Fatalf("attempt extra calls = %d, want 1", got)
	}
	if got := histCount(ms["crewbase.llm.extra.duration"], map[string]string{"crewbase.call.purpose": "compaction", "crewbase.call.status": "ok"}); got != 1 {
		t.Fatalf("compaction duration count = %d, want 1", got)
	}
	if got := sumFloat(ms["crewbase.llm.cost"], map[string]string{"crewbase.call.purpose": "compaction"}); got <= 0 {
		t.Fatalf("expected positive compaction cost, got %f", got)
	}

	// Check compaction & verification counters.
	if got := sumInt(ms["crewbase.compactions"], map[string]string{"crewbase.agent": "kai"}); got != 1 {
		t.Fatalf("compactions = %d, want 1", got)
	}
	if got := sumInt(ms["crewbase.verifications"], map[string]string{"crewbase.verification.outcome": "replan"}); got != 1 {
		t.Fatalf("verification replans = %d, want 1", got)
	}
	if got := sumInt(ms["crewbase.verifications"], map[string]string{"crewbase.verification.outcome": "blocked", "crewbase.verification.reviewed": "true"}); got != 1 {
		t.Fatalf("verification blocked = %d, want 1", got)
	}
	if got := sumInt(ms["crewbase.verifications"], map[string]string{"crewbase.verification.outcome": "passed", "crewbase.verification.reviewed": "false"}); got != 1 {
		t.Fatalf("verification passed = %d, want 1", got)
	}
}
