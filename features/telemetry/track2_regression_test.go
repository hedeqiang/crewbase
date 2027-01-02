package telemetry

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
)

func TestClipPreservesUTF8Boundaries(t *testing.T) {
	// 3-byte Chinese runes straddling maxContent (4096 bytes).
	s := strings.Repeat("中", maxContent)
	got := clip(s)
	if !utf8.ValidString(got) {
		t.Fatalf("clip produced invalid UTF-8 string")
	}
	if !strings.HasSuffix(got, "…") {
		t.Fatalf("expected ellipsis suffix")
	}
}

func TestTurnStartAndEndCleanUpStepToolsAndInput(t *testing.T) {
	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp))
	mp := sdkmetric.NewMeterProvider()
	meter := mp.Meter("test")
	s := &Service{
		cfg:     Config{IncludeContent: true},
		tp:      tp,
		mp:      mp,
		tracer:  tp.Tracer("test"),
		turnsOn: map[string]*turnState{},
		toolsOn: map[string]toolSpan{},
		input:   map[string]string{},
	}
	var err error
	s.tokens, _ = meter.Int64Counter("t")
	s.cost, _ = meter.Float64Counter("c")
	s.extraCalls, _ = meter.Int64Counter("ec")
	s.extraDur, _ = meter.Float64Histogram("ed")
	s.compactions, _ = meter.Int64Counter("co")
	s.verifications, _ = meter.Int64Counter("v")
	s.turns, _ = meter.Int64Counter("tu")
	s.duration, _ = meter.Float64Histogram("du")
	s.toolsN, err = meter.Int64Counter("tn")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.shutdown)

	emit := func(typ, agentID string, data any) {
		b, _ := json.Marshal(data)
		s.onEvent(session.Appended{
			Session: "s1",
			Event:   session.Event{Type: typ, Agent: agentID, Time: time.Now(), Data: b},
		})
	}

	// Start turn 1, step 1, and an unfinished tool call.
	emit(session.TypeUserMessage, "", session.UserMessage{To: "a1", Text: "hello"})
	emit(session.TypeTurnStart, "a1", agentloop.TurnStart{Input: "in1"})
	emit(session.TypeStepStart, "a1", agentloop.StepStart{Step: 1})
	emit(session.TypeToolCall, "a1", session.ToolCallData{Call: llm.ToolCall{ID: "orphan_call", Name: "bash"}})

	// New turn starts without previous turn/end: old step and orphan tool span must be closed and removed.
	emit(session.TypeTurnStart, "a1", agentloop.TurnStart{Input: "in2"})
	s.mu.Lock()
	toolsCount := len(s.toolsOn)
	s.mu.Unlock()
	if toolsCount != 0 {
		t.Fatalf("expected orphan tool span cleaned on replacement TurnStart, got %d", toolsCount)
	}
	var sawStep, sawTool bool
	for _, sp := range exp.GetSpans() {
		if sp.Name == "crewbase.step" {
			sawStep = true
		}
		if sp.Name == "crewbase.tool bash" {
			sawTool = true
		}
	}
	if !sawStep || !sawTool {
		t.Fatalf("expected old step and orphan tool spans ended: step=%v tool=%v", sawStep, sawTool)
	}

	// TurnEnd cleans up pending tool spans and input entry.
	emit(session.TypeUserMessage, "", session.UserMessage{To: "a1", Text: "later"})
	emit(session.TypeToolCall, "a1", session.ToolCallData{Call: llm.ToolCall{ID: "orphan2", Name: "read_file"}})
	emit(session.TypeTurnEnd, "a1", agentloop.TurnEnd{Status: "cancelled"})
	s.mu.Lock()
	remTools, remInput := len(s.toolsOn), len(s.input)
	s.mu.Unlock()
	if remTools != 0 || remInput != 0 {
		t.Fatalf("expected TurnEnd to clean toolsOn and input, got tools=%d input=%d", remTools, remInput)
	}
}
