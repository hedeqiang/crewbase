// Package telemetry exports OpenTelemetry traces and metrics derived from
// session events (docs/01 §5: export is off by default). Spans:
//
//	crewbase.turn            turn/start … turn/end
//	  crewbase.step          step/start … step/end (model, context size, usage)
//	    crewbase.tool <name> tool/call … tool/result
//
// Metrics: crewbase.llm.tokens (input, output, cache_read, cache_write),
// crewbase.llm.cost, crewbase.llm.extra.calls, crewbase.llm.extra.duration,
// crewbase.compactions, crewbase.verifications, crewbase.turns,
// crewbase.turn.duration, crewbase.tool.calls. Message text, tool arguments
// and tool results are never exported unless the config sets includeContent: true.
//
// Data goes to an OTLP/HTTP endpoint (protobuf). Header values may be
// credential references ("env:OTEL_TOKEN", "vault:crewbase/otel") or
// contain inline references ("Bearer ${vault:crewbase/otel}"); they are
// resolved through the credentials service on every export.
package telemetry

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"

	"github.com/hedeqiang/crewbase/capabilities/credentials"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/kernel"
)

// ServiceKey is the key of the telemetry service (*Service).
const ServiceKey = "otel"

// Config of the plugin.
type Config struct {
	// Endpoint is the OTLP/HTTP base URL, e.g. http://127.0.0.1:4318;
	// /v1/traces and /v1/metrics are appended unless the URL already ends
	// with one of them.
	Endpoint string            `json:"endpoint"`
	Headers  map[string]string `json:"headers,omitempty"`
	// IncludeContent exports message text, tool arguments and results.
	IncludeContent bool   `json:"includeContent,omitempty"`
	ServiceName    string `json:"serviceName,omitempty"` // default crewbase
	// MetricIntervalSeconds is the metric export period (default 30).
	MetricIntervalSeconds int `json:"metricIntervalSeconds,omitempty"`
	// Gzip compresses export bodies.
	Gzip bool `json:"gzip,omitempty"`
}

// maxContent bounds exported content attributes.
const maxContent = 4096

var inlineRef = regexp.MustCompile(`\$\{((?:vault|keychain|env|mem):[^}]+)\}`)

func isRef(v string) bool {
	for _, p := range []string{"vault:", "keychain:", "env:", "mem:"} {
		if strings.HasPrefix(v, p) {
			return true
		}
	}
	return false
}

type resolver interface {
	Resolve(ctx context.Context, ref string) (string, error)
}

func resolveHeader(ctx context.Context, r resolver, v string) (string, error) {
	if !isRef(v) && !inlineRef.MatchString(v) {
		return v, nil
	}
	if r == nil {
		return "", errors.New("credentials service unavailable")
	}
	if isRef(v) {
		return r.Resolve(ctx, v)
	}
	var ferr error
	out := inlineRef.ReplaceAllStringFunc(v, func(m string) string {
		s, err := r.Resolve(ctx, inlineRef.FindStringSubmatch(m)[1])
		if err != nil && ferr == nil {
			ferr = err
		}
		return s
	})
	return out, ferr
}

// headerTransport adds configured headers, resolving credential references
// per request (rotation needs no restart). An unresolvable reference fails
// the export rather than sending it unauthenticated.
type headerTransport struct {
	base    http.RoundTripper
	headers map[string]string
	creds   func() resolver
}

func (t *headerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if len(t.headers) == 0 {
		return t.base.RoundTrip(req)
	}
	req = req.Clone(req.Context())
	r := t.creds()
	for k, v := range t.headers {
		val, err := resolveHeader(req.Context(), r, v)
		if err != nil {
			return nil, fmt.Errorf("otel: header %s: %w", k, err)
		}
		req.Header.Set(k, val)
	}
	return t.base.RoundTrip(req)
}

func endpoints(base string) (traces, metrics string) {
	b := strings.TrimRight(base, "/")
	switch {
	case strings.HasSuffix(b, "/v1/traces"):
		root := strings.TrimSuffix(b, "/v1/traces")
		return b, root + "/v1/metrics"
	case strings.HasSuffix(b, "/v1/metrics"):
		root := strings.TrimSuffix(b, "/v1/metrics")
		return root + "/v1/traces", b
	}
	return b + "/v1/traces", b + "/v1/metrics"
}

type costPricer interface {
	Cost(llm.ModelRef, llm.Usage) (float64, bool)
}

// Service is the `otel` service.
type Service struct {
	cfg    Config
	c      *kernel.Context
	tp     *sdktrace.TracerProvider
	mp     *sdkmetric.MeterProvider
	tracer trace.Tracer

	tokens        metric.Int64Counter
	cost          metric.Float64Counter
	extraCalls    metric.Int64Counter
	extraDur      metric.Float64Histogram
	compactions   metric.Int64Counter
	verifications metric.Int64Counter
	turns         metric.Int64Counter
	duration      metric.Float64Histogram
	toolsN        metric.Int64Counter

	mu      sync.Mutex
	turnsOn map[string]*turnState // session/agent → open turn
	toolsOn map[string]toolSpan   // call id → open tool span
	input   map[string]string     // session/agent → last user text (content mode)
}

type toolSpan struct {
	span    trace.Span
	turnKey string
}

const maxPendingInputs = 1024

type turnState struct {
	ctx     context.Context
	span    trace.Span
	start   time.Time
	step    trace.Span
	stepCtx context.Context
	model   llm.ModelRef
}

// Flush exports everything buffered so far.
func (s *Service) Flush(ctx context.Context) error {
	return errors.Join(s.tp.ForceFlush(ctx), s.mp.ForceFlush(ctx))
}

func (s *Service) shutdown() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s.mu.Lock()
	for _, ts := range s.turnsOn {
		if ts.step != nil {
			ts.step.End()
		}
		ts.span.SetStatus(codes.Error, "daemon stopped")
		ts.span.End()
	}
	for _, sp := range s.toolsOn {
		sp.span.End()
	}
	s.turnsOn, s.toolsOn, s.input = map[string]*turnState{}, map[string]toolSpan{}, map[string]string{}
	s.mu.Unlock()
	_ = s.tp.Shutdown(ctx)
	_ = s.mp.Shutdown(ctx)
}

func (s *Service) closeTurnToolsLocked(turnKey string, at trace.SpanEndEventOption) {
	for id, ts := range s.toolsOn {
		if ts.turnKey == turnKey {
			ts.span.End(at)
			delete(s.toolsOn, id)
		}
	}
}

func clip(s string) string {
	if len(s) <= maxContent {
		return s
	}
	i := maxContent
	for i > 0 && !utf8.RuneStart(s[i]) {
		i--
	}
	return s[:i] + "…"
}

func modelAttrs(m llm.ModelRef) []attribute.KeyValue {
	return []attribute.KeyValue{attribute.String("gen_ai.system", m.Provider), attribute.String("gen_ai.request.model", m.Model)}
}

// estimateCost reuses the usage service's pricing rules when loaded, falling
// back to the llm registry's enriched catalog pricing.
func (s *Service) estimateCost(m llm.ModelRef, u llm.Usage) (float64, bool) {
	if s.c == nil {
		return 0, false
	}
	if p, ok := kernel.Lookup[costPricer](s.c, "usage"); ok && p != nil {
		return p.Cost(m, u)
	}
	if reg, ok := kernel.Lookup[*llm.Registry](s.c, llm.ServiceKey); ok && reg != nil {
		if p := reg.PriceOf(m); p != nil {
			return p.Cost(u), true
		}
	}
	return 0, false
}

func (s *Service) recordUsageMetrics(ctx context.Context, m llm.ModelRef, u llm.Usage, purpose string, alwaysMain bool) (float64, bool) {
	base := append(modelAttrs(m), attribute.String("crewbase.call.purpose", purpose))
	addTok := func(kind string, n int) {
		if n <= 0 && !alwaysMain {
			return
		}
		attrs := make([]attribute.KeyValue, len(base)+1)
		copy(attrs, base)
		attrs[len(base)] = attribute.String("gen_ai.token.type", kind)
		s.tokens.Add(ctx, int64(n), metric.WithAttributes(attrs...))
	}
	addTok("input", u.InputTokens)
	addTok("output", u.OutputTokens)
	if u.CacheRead > 0 {
		attrs := make([]attribute.KeyValue, len(base)+1)
		copy(attrs, base)
		attrs[len(base)] = attribute.String("gen_ai.token.type", "cache_read")
		s.tokens.Add(ctx, int64(u.CacheRead), metric.WithAttributes(attrs...))
	}
	if u.CacheWrite > 0 {
		attrs := make([]attribute.KeyValue, len(base)+1)
		copy(attrs, base)
		attrs[len(base)] = attribute.String("gen_ai.token.type", "cache_write")
		s.tokens.Add(ctx, int64(u.CacheWrite), metric.WithAttributes(attrs...))
	}
	usd, priced := s.estimateCost(m, u)
	if priced && usd > 0 {
		s.cost.Add(ctx, usd, metric.WithAttributes(base...))
	}
	return usd, priced
}

func (s *Service) onExtraCall(call llm.ExtraCall) {
	bg := context.Background()
	purpose := call.Purpose
	if purpose == "" {
		purpose = "unknown"
	}
	status := call.Status
	if status == "" {
		status = "ok"
	}
	attrs := append(modelAttrs(call.Model),
		attribute.String("crewbase.call.purpose", purpose),
		attribute.String("crewbase.call.status", status),
	)
	s.extraCalls.Add(bg, 1, metric.WithAttributes(attrs...))
	if call.DurationMS >= 0 {
		s.extraDur.Record(bg, float64(call.DurationMS)/1000.0, metric.WithAttributes(attrs...))
	}
	s.recordUsageMetrics(bg, call.Model, call.Usage, purpose, false)
}

func (s *Service) onEvent(a session.Appended) {
	e := a.Event
	key := a.Session + "/" + e.Agent
	at := trace.WithTimestamp(e.Time)
	bg := context.Background()
	s.mu.Lock()
	defer s.mu.Unlock()
	switch e.Type {
	case session.TypeUserMessage:
		if s.cfg.IncludeContent {
			var m session.UserMessage
			if e.Decode(&m) == nil {
				if len(s.input) >= maxPendingInputs {
					clear(s.input)
				}
				s.input[a.Session+"/"+m.To] = m.Text
			}
		}
	case session.TypeTurnStart:
		var d agentloop.TurnStart
		_ = e.Decode(&d)
		if old := s.turnsOn[key]; old != nil {
			s.closeTurnToolsLocked(key, at)
			if old.step != nil {
				old.step.End(at)
			}
			old.span.End(at)
		}
		attrs := append([]attribute.KeyValue{
			attribute.String("crewbase.agent", e.Agent), attribute.String("crewbase.session", a.Session),
			attribute.String("crewbase.input_id", d.Input),
		}, modelAttrs(d.Model)...)
		if s.cfg.IncludeContent {
			if t, ok := s.input[key]; ok {
				attrs = append(attrs, attribute.String("crewbase.input", clip(t)))
				delete(s.input, key)
			}
		}
		ctx, sp := s.tracer.Start(bg, "crewbase.turn", at, trace.WithAttributes(attrs...), trace.WithSpanKind(trace.SpanKindInternal))
		s.turnsOn[key] = &turnState{ctx: ctx, span: sp, start: e.Time, model: d.Model}
	case session.TypeStepStart:
		s.closeTurnToolsLocked(key, at)
		delete(s.input, key)
		ts := s.turnsOn[key]
		if ts == nil {
			return
		}
		var d agentloop.StepStart
		_ = e.Decode(&d)
		if ts.step != nil {
			ts.step.End(at)
		}
		ts.model = d.Model
		attrs := append([]attribute.KeyValue{
			attribute.Int("crewbase.step", d.Step), attribute.Int("crewbase.context_tokens", d.ContextTokens),
			attribute.Int("crewbase.context_window", d.ContextWindow),
		}, modelAttrs(d.Model)...)
		ts.stepCtx, ts.step = s.tracer.Start(ts.ctx, "crewbase.step", at, trace.WithAttributes(attrs...), trace.WithSpanKind(trace.SpanKindClient))
	case session.TypeAssistantMessage:
		var d session.AssistantMessage
		if e.Decode(&d) != nil {
			return
		}
		usd, priced := s.recordUsageMetrics(bg, d.Model, d.Usage, "main", true)
		if ts := s.turnsOn[key]; ts != nil && ts.step != nil {
			stepAttrs := []attribute.KeyValue{
				attribute.Int("gen_ai.usage.input_tokens", d.Usage.InputTokens),
				attribute.Int("gen_ai.usage.output_tokens", d.Usage.OutputTokens),
				attribute.Int("crewbase.usage.cache_read", d.Usage.CacheRead),
				attribute.Int("crewbase.usage.cache_write", d.Usage.CacheWrite),
				attribute.String("gen_ai.response.finish_reason", d.Stop),
			}
			if priced {
				stepAttrs = append(stepAttrs, attribute.Float64("crewbase.usage.cost_usd", usd))
			}
			ts.step.SetAttributes(stepAttrs...)
			if s.cfg.IncludeContent {
				ts.step.SetAttributes(attribute.String("crewbase.output", clip(d.Message.Text())))
			}
		}
	case session.TypeToolCall:
		var d session.ToolCallData
		if e.Decode(&d) != nil {
			return
		}
		parent := bg
		if ts := s.turnsOn[key]; ts != nil {
			parent = ts.ctx
			if ts.step != nil {
				parent = ts.stepCtx
			}
		}
		attrs := []attribute.KeyValue{attribute.String("gen_ai.tool.name", d.Call.Name), attribute.String("gen_ai.tool.call.id", d.Call.ID)}
		if s.cfg.IncludeContent {
			attrs = append(attrs, attribute.String("crewbase.tool.args", clip(string(d.Call.Args))))
		}
		_, sp := s.tracer.Start(parent, "crewbase.tool "+d.Call.Name, at, trace.WithAttributes(attrs...))
		s.toolsOn[d.Call.ID] = toolSpan{span: sp, turnKey: key}
	case session.TypeToolResult:
		var d llm.ToolResult
		if e.Decode(&d) != nil {
			return
		}
		s.toolsN.Add(bg, 1, metric.WithAttributes(attribute.String("gen_ai.tool.name", d.Name), attribute.Bool("error", d.IsError)))
		ts, ok := s.toolsOn[d.CallID]
		if !ok {
			return
		}
		delete(s.toolsOn, d.CallID)
		sp := ts.span
		sp.SetAttributes(attribute.Bool("crewbase.tool.error", d.IsError))
		if s.cfg.IncludeContent {
			sp.SetAttributes(attribute.String("crewbase.tool.result", clip(d.Content)))
		}
		if d.IsError {
			sp.SetStatus(codes.Error, "tool error")
		}
		sp.End(at)
	case session.TypeStepEnd:
		if ts := s.turnsOn[key]; ts != nil && ts.step != nil {
			ts.step.End(at)
			ts.step, ts.stepCtx = nil, nil
		}
	case session.TypeModelSwitched:
		var d session.ModelSwitchData
		_ = e.Decode(&d)
		if ts := s.turnsOn[key]; ts != nil {
			ts.span.AddEvent("model.switched", at, trace.WithAttributes(
				attribute.String("from", d.From.String()), attribute.String("to", d.To.String()), attribute.String("reason", d.Reason)))
		}
	case session.TypeCompaction:
		s.compactions.Add(bg, 1, metric.WithAttributes(attribute.String("crewbase.agent", e.Agent)))
		if ts := s.turnsOn[key]; ts != nil {
			ts.span.AddEvent("compaction", at)
		}
	case session.TypeInject:
		var d session.InjectData
		if e.Decode(&d) == nil && d.Source == "verify" {
			s.verifications.Add(bg, 1, metric.WithAttributes(
				attribute.String("crewbase.agent", e.Agent),
				attribute.String("crewbase.verification.outcome", "replan"),
			))
			if ts := s.turnsOn[key]; ts != nil {
				ts.span.AddEvent("verification.replan", at)
			}
		}
	case session.TypeApprovalAsked:
		if ts := s.turnsOn[key]; ts != nil {
			ts.span.AddEvent("approval.asked", at)
		}
	case session.TypeTurnEnd:
		var d agentloop.TurnEnd
		_ = e.Decode(&d)
		if d.Verification != nil {
			outcome := "failed"
			switch {
			case d.Verification.Passed:
				outcome = "passed"
			case d.Status == "blocked":
				outcome = "blocked"
			}
			s.verifications.Add(bg, 1, metric.WithAttributes(
				attribute.String("crewbase.agent", e.Agent),
				attribute.String("crewbase.verification.outcome", outcome),
				attribute.Bool("crewbase.verification.reviewed", d.Verification.Reviewed),
			))
		}
		s.closeTurnToolsLocked(key, at)
		delete(s.input, key)
		ts := s.turnsOn[key]
		if ts == nil {
			return
		}
		delete(s.turnsOn, key)
		if ts.step != nil {
			ts.step.End(at)
		}
		endAttrs := []attribute.KeyValue{
			attribute.String("crewbase.turn.status", d.Status),
			attribute.Int("crewbase.turn.steps", d.Steps),
		}
		if d.Verification != nil {
			endAttrs = append(endAttrs, attribute.Bool("crewbase.verification.passed", d.Verification.Passed))
		}
		ts.span.SetAttributes(endAttrs...)
		if d.Status == "failed" {
			// Error messages can quote content; only the status is exported
			// unless content export is on.
			msg := "turn failed"
			if s.cfg.IncludeContent {
				msg = clip(d.Error)
			}
			ts.span.SetStatus(codes.Error, msg)
		}
		ts.span.End(at)
		attrs := metric.WithAttributes(attribute.String("crewbase.agent", e.Agent), attribute.String("crewbase.turn.status", d.Status))
		s.turns.Add(bg, 1, attrs)
		s.duration.Record(bg, e.Time.Sub(ts.start).Seconds(), attrs)
	}
}

// Plugin exports traces and metrics. It is disabled by default in bundles.
var Plugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/otel",
	Optional:    []string{credentials.ServiceKey, llm.ServiceKey, "usage"},
	Description: "OpenTelemetry export (OTLP/HTTP) of turn/step/tool spans and token/cost/cache/auxiliary metrics; content excluded by default.",
	Apply: func(c *kernel.Context) error {
		cfg, err := kernel.Decode[Config](c)
		if err != nil {
			return err
		}
		if cfg.Endpoint == "" {
			return errors.New("otel: config endpoint is required")
		}
		if !strings.HasPrefix(cfg.Endpoint, "http://") && !strings.HasPrefix(cfg.Endpoint, "https://") {
			return errors.New("otel: endpoint must be an http:// or https:// URL")
		}
		if cfg.ServiceName == "" {
			cfg.ServiceName = "crewbase"
		}
		if cfg.MetricIntervalSeconds <= 0 {
			cfg.MetricIntervalSeconds = 30
		}
		client := &http.Client{Timeout: 10 * time.Second, Transport: &headerTransport{
			base: http.DefaultTransport, headers: cfg.Headers,
			creds: func() resolver {
				if cr, ok := kernel.Lookup[*credentials.Service](c, credentials.ServiceKey); ok {
					return cr
				}
				return nil
			},
		}}
		tURL, mURL := endpoints(cfg.Endpoint)
		ctx := c.Context()
		topts := []otlptracehttp.Option{otlptracehttp.WithEndpointURL(tURL), otlptracehttp.WithHTTPClient(client)}
		mopts := []otlpmetrichttp.Option{otlpmetrichttp.WithEndpointURL(mURL), otlpmetrichttp.WithHTTPClient(client)}
		if cfg.Gzip {
			topts = append(topts, otlptracehttp.WithCompression(otlptracehttp.GzipCompression))
			mopts = append(mopts, otlpmetrichttp.WithCompression(otlpmetrichttp.GzipCompression))
		}
		texp, err := otlptracehttp.New(ctx, topts...)
		if err != nil {
			return err
		}
		mexp, err := otlpmetrichttp.New(ctx, mopts...)
		if err != nil {
			return err
		}
		res := resource.NewSchemaless(attribute.String("service.name", cfg.ServiceName))
		s := &Service{cfg: cfg, c: c,
			tp: sdktrace.NewTracerProvider(sdktrace.WithBatcher(texp), sdktrace.WithResource(res)),
			mp: sdkmetric.NewMeterProvider(sdkmetric.WithResource(res),
				sdkmetric.WithReader(sdkmetric.NewPeriodicReader(mexp, sdkmetric.WithInterval(time.Duration(cfg.MetricIntervalSeconds)*time.Second)))),
			turnsOn: map[string]*turnState{}, toolsOn: map[string]toolSpan{}, input: map[string]string{},
		}
		c.Defer(s.shutdown)
		// The providers are private: the global otel providers are left
		// untouched so embedding programs keep their own.
		s.tracer = s.tp.Tracer("github.com/hedeqiang/crewbase")
		meter := s.mp.Meter("github.com/hedeqiang/crewbase")
		if s.tokens, err = meter.Int64Counter("crewbase.llm.tokens", metric.WithUnit("{token}"), metric.WithDescription("Model tokens by type and call purpose")); err != nil {
			return err
		}
		if s.cost, err = meter.Float64Counter("crewbase.llm.cost", metric.WithUnit("USD"), metric.WithDescription("Estimated LLM cost in USD")); err != nil {
			return err
		}
		if s.extraCalls, err = meter.Int64Counter("crewbase.llm.extra.calls", metric.WithDescription("Auxiliary LLM calls by purpose and status")); err != nil {
			return err
		}
		if s.extraDur, err = meter.Float64Histogram("crewbase.llm.extra.duration", metric.WithUnit("s"), metric.WithDescription("Auxiliary LLM call duration")); err != nil {
			return err
		}
		if s.compactions, err = meter.Int64Counter("crewbase.compactions", metric.WithDescription("Context compactions")); err != nil {
			return err
		}
		if s.verifications, err = meter.Int64Counter("crewbase.verifications", metric.WithDescription("Turn verifications and replans by outcome")); err != nil {
			return err
		}
		if s.turns, err = meter.Int64Counter("crewbase.turns", metric.WithDescription("Finished turns by status")); err != nil {
			return err
		}
		if s.duration, err = meter.Float64Histogram("crewbase.turn.duration", metric.WithUnit("s"), metric.WithDescription("Turn duration")); err != nil {
			return err
		}
		if s.toolsN, err = meter.Int64Counter("crewbase.tool.calls", metric.WithDescription("Tool calls by tool and outcome")); err != nil {
			return err
		}
		session.OnEvent.Listen(c, s.onEvent)
		llm.ExtraCallEnded.Listen(c, s.onExtraCall)
		return c.Provide(ServiceKey, s)
	},
})
