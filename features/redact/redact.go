// Package redact scrubs secrets across a layered policy (docs/06 §5, docs/05 §5):
//
//  1. Known Vault/credential secrets (exact literal match, min length 6) are
//     ALWAYS scrubbed across model streams, completed replies, tool outputs,
//     spilled files, logs, and outbound IM messages — zero false positives.
//  2. Broad regex patterns (sk-..., ghp_..., PEM private keys, Bearer tokens,
//     etc.) are OFF by default on model streams and assistant replies
//     (RedactStreamPatterns=false) so code examples and placeholder keys are
//     never mangled, and ON by default on tool outputs sent to cloud models
//     (RedactToolPatterns=true, automatically skipped for pure local models
//     such as Ollama/local or when RedactToolPatterns=false).
package redact

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/kernel"
)

// ServiceKey is the kernel service key of the loaded *Service.
const ServiceKey = "redact"

// Placeholder replaces redacted content.
const Placeholder = "[redacted]"

// MinSecretLen is the shortest known value that is scrubbed literally;
// shorter values would mangle ordinary text.
const MinSecretLen = 6

// MaxDiagnostic is the cap on diagnostic text (docs/06 §5).
const MaxDiagnostic = 4096

// SecretSource yields secret values to scrub (the credentials service
// implements it).
type SecretSource interface {
	Secrets() []string
}

// Config configures optional broad regex pattern scrubbing layers for
// @crewbase/redact. Exact scrubbing of known Vault/credential secrets is
// always active regardless of these switches.
type Config struct {
	// RedactStreamPatterns enables broad regex token/PEM scrubbing on
	// streamed model chunks (llm.StreamChunk) and completed assistant replies
	// (agentloop.Response). Default: false (avoids mangling code examples and
	// dummy keys; known Vault secrets are still scrubbed literally).
	RedactStreamPatterns bool `json:"redactStreamPatterns,omitempty"`
	// RedactToolPatterns enables broad regex token/PEM scrubbing on tool
	// outputs (tools.PostExecute) and clipped/spilled tool outputs.
	// Default: true for non-local models; automatically skipped when the
	// active turn runs exclusively on a local model (adapter Kind == "local")
	// or when set to false. Known Vault secrets are always scrubbed literally.
	RedactToolPatterns *bool `json:"redactToolPatterns,omitempty"`
}

// ToolPatternsEnabled reports whether broad regex pattern scrubbing is
// configured on for tool outputs (defaults to true).
func (c Config) ToolPatternsEnabled() bool {
	return c.RedactToolPatterns == nil || *c.RedactToolPatterns
}

// Service exposes the loaded redact plugin's layered scrubbing operations to
// host-side callers (toolsbasic, subagent, IM gateways).
type Service struct {
	cfg     Config
	secrets func() *secretSet
}

// StreamPatternsEnabled reports whether broad regex patterns are enabled on
// streamed model output and completed assistant responses.
func (s *Service) StreamPatternsEnabled() bool { return s.cfg.RedactStreamPatterns }

// ToolPatternsEnabled reports whether broad regex patterns are configured on
// for tool outputs (before per-context local-model checks).
func (s *Service) ToolPatternsEnabled() bool { return s.cfg.ToolPatternsEnabled() }

// ShouldRedactToolPatterns reports whether broad regex patterns apply to tool
// output for ctx: true iff RedactToolPatterns is enabled and ctx is not
// annotated as running exclusively on a local model (or overridden via
// WithToolPatterns).
func (s *Service) ShouldRedactToolPatterns(ctx context.Context) bool {
	if override, ok := toolPatternsOverride(ctx); ok {
		return override
	}
	return s.cfg.ToolPatternsEnabled() && !agentloop.IsLocalModel(ctx)
}

// ScrubKnown scrubs only exact known Vault/credential secrets from str
// (no broad regex patterns, zero false positives on example code/keys).
func (s *Service) ScrubKnown(str string) string {
	if str == "" {
		return str
	}
	return s.secrets().scrubKnown(str)
}

// ScrubToolOutput scrubs a tool output string according to ctx's effective
// policy: known Vault/credential secrets and extraSecrets are always scrubbed
// literally; broad regex patterns run only when ShouldRedactToolPatterns(ctx)
// is true.
func (s *Service) ScrubToolOutput(ctx context.Context, str string, extraSecrets ...string) string {
	if str == "" {
		return str
	}
	out := s.secrets().scrubKnown(str)
	if len(extraSecrets) > 0 {
		out = compile(extraSecrets).scrubKnown(out)
	}
	if s.ShouldRedactToolPatterns(ctx) {
		out = redactPatterns(out)
	}
	return out
}

type serviceCtxKey struct{}
type toolPatternsCtxKey struct{}

func withService(ctx context.Context, svc *Service) context.Context {
	if svc == nil {
		return ctx
	}
	return context.WithValue(ctx, serviceCtxKey{}, svc)
}

func serviceFromContext(ctx context.Context) *Service {
	if ctx == nil {
		return nil
	}
	svc, _ := ctx.Value(serviceCtxKey{}).(*Service)
	return svc
}

// WithService attaches the *Service loaded on c (if any) to ctx so
// downstream helpers such as ScrubToolOutput honor that host's Config and
// SecretSource without relying on global state.
func WithService(c *kernel.Context, ctx context.Context) context.Context {
	if c == nil {
		return ctx
	}
	if svc, ok := kernel.Lookup[*Service](c, ServiceKey); ok {
		return withService(ctx, svc)
	}
	return ctx
}

// WithToolPatterns explicitly overrides whether broad regex pattern scrubbing
// runs on tool outputs processed with ctx. Exact known-secret scrubbing always
// remains active.
func WithToolPatterns(ctx context.Context, enabled bool) context.Context {
	return context.WithValue(ctx, toolPatternsCtxKey{}, enabled)
}

func toolPatternsOverride(ctx context.Context) (bool, bool) {
	if ctx == nil {
		return false, false
	}
	v, ok := ctx.Value(toolPatternsCtxKey{}).(bool)
	return v, ok
}

var (
	pemBeginRe = regexp.MustCompile(`-----BEGIN (?:[A-Z0-9 ]+ )?PRIVATE KEY-----`)
	pemEndRe   = regexp.MustCompile(`-----END (?:[A-Z0-9 ]+ )?PRIVATE KEY-----`)
)

// patterns are common token shapes. need is a literal every match contains
// (lower-cased and compared case-insensitively when fold is set): text
// without it skips the regexp entirely, which is most streamed text.
var patterns = []struct {
	re   *regexp.Regexp
	repl string
	need string
	fold bool
}{
	{regexp.MustCompile(`\bsk-[A-Za-z0-9_\-]{16,}`), Placeholder, "sk-", false},
	{regexp.MustCompile(`\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{20,}`), Placeholder, "gh", false},
	{regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,}`), Placeholder, "github_pat_", false},
	{regexp.MustCompile(`\bxox[abprs]-[A-Za-z0-9\-]{10,}`), Placeholder, "xox", false},
	{regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`), Placeholder, "IA", false},
	{regexp.MustCompile(`\bcbd_[A-Za-z0-9_\-]{32,}`), Placeholder, "cbd_", false},
	{regexp.MustCompile(`\bAIza[0-9A-Za-z_\-]{35}`), Placeholder, "AIza", false},
	{regexp.MustCompile(`(?s)-----BEGIN (?:[A-Z0-9 ]+ )?PRIVATE KEY-----.*?(?:-----END (?:[A-Z0-9 ]+ )?PRIVATE KEY-----|$)`), Placeholder, "PRIVATE KEY-----", false},
	{regexp.MustCompile(`(?i)\b(Bearer)\s+[A-Za-z0-9\-._~+/]{8,}=*`), "${1} " + Placeholder, "bearer", true},
}

// containsFoldASCII reports whether s contains the lower-case ASCII word w,
// ignoring ASCII case, without allocating.
func containsFoldASCII(s, w string) bool {
	n := len(w)
	for i := 0; i+n <= len(s); i++ {
		j := 0
		for j < n && s[i+j]|0x20 == w[j] {
			j++
		}
		if j == n {
			return true
		}
	}
	return false
}

func redactPatterns(s string) string {
	for _, p := range patterns {
		if p.fold {
			if !containsFoldASCII(s, p.need) {
				continue
			}
		} else if !strings.Contains(s, p.need) {
			continue
		}
		s = p.re.ReplaceAllString(s, p.repl)
	}
	return s
}

// secretSet is the redaction work that depends only on the secret values,
// built once per change of the set rather than per call: raw holds the
// values long enough to scrub, vals those plus their JSON-escaped forms,
// longest first so a secret containing another is replaced whole.
type secretSet struct {
	raw  []string
	vals []string
}

var emptySet = &secretSet{}

func compile(secrets []string) *secretSet {
	if len(secrets) == 0 {
		return emptySet
	}
	seen := make(map[string]struct{}, len(secrets)*2)
	ss := &secretSet{raw: make([]string, 0, len(secrets)), vals: make([]string, 0, len(secrets)*2)}
	add := func(v string) {
		if _, ok := seen[v]; !ok {
			seen[v] = struct{}{}
			ss.vals = append(ss.vals, v)
		}
	}
	for _, v := range secrets {
		if len(v) < MinSecretLen || strings.TrimSpace(v) == "" {
			continue
		}
		if _, ok := seen[v]; !ok {
			ss.raw = append(ss.raw, v)
		}
		add(v)
		// also the JSON-escaped form, for structured payloads
		if b, err := json.Marshal(v); err == nil {
			if esc := string(b[1 : len(b)-1]); esc != v {
				add(esc)
			}
		}
	}
	if len(ss.vals) == 0 {
		return emptySet
	}
	sort.SliceStable(ss.vals, func(i, j int) bool { return len(ss.vals[i]) > len(ss.vals[j]) })
	return ss
}

// scrubKnown replaces only exact known secret values (and their JSON-escaped
// forms) in s. Zero regex, zero false positives.
func (ss *secretSet) scrubKnown(s string) string {
	if s == "" || len(ss.vals) == 0 {
		return s
	}
	for _, v := range ss.vals {
		if strings.Contains(s, v) {
			s = strings.ReplaceAll(s, v, Placeholder)
		}
	}
	return s
}

func (ss *secretSet) redactWithMode(s string, usePatterns bool) string {
	if s == "" {
		return s
	}
	s = ss.scrubKnown(s)
	if usePatterns {
		s = redactPatterns(s)
	}
	return s
}

// redact scrubs s with the set's values and the token patterns.
func (ss *secretSet) redact(s string) string {
	return ss.redactWithMode(s, true)
}

// versionedSource is implemented by secret sources (the credentials
// service) that can say cheaply whether their set changed.
type versionedSource interface {
	SecretsVersion() uint64
}

type cachedSet struct {
	src SecretSource
	ver uint64
	set *secretSet
}

// setCache memoises the compiled secret set of one source, keyed on the
// source's version; readers are lock-free.
type setCache struct{ p atomic.Pointer[cachedSet] }

func (c *setCache) get(src SecretSource) *secretSet {
	if src == nil {
		return emptySet
	}
	vs, ok := src.(versionedSource)
	if !ok || !reflect.TypeOf(src).Comparable() {
		return compile(src.Secrets())
	}
	// read the version first: if the set changes while compiling, the entry
	// is labelled with the older version and recompiled on the next call
	ver := vs.SecretsVersion()
	if cur := c.p.Load(); cur != nil && cur.src == src && cur.ver == ver {
		return cur.set
	}
	set := compile(src.Secrets())
	c.p.Store(&cachedSet{src: src, ver: ver, set: set})
	return set
}

// streamTailRe matches an incomplete secret token prefix at the very end of a
// streamed chunk so it is held until the next chunk arrives (only used when
// RedactStreamPatterns is explicitly enabled).
var streamTailRe = regexp.MustCompile(`(?i)(?:-----BEGIN(?: [A-Z0-9 ]*)?-{0,5}|\b(?:sk-|gh[pousr]_|github_pat_|xox[abprs]-|AKIA|ASIA|cbd_|AIza|Bearer\s+)[A-Za-z0-9\-._~+/=]*|\b(?:sk|gh[pousr]?|github(?:_(?:p(?:a(?:t)?)?)?)?|xox[abprs]?|AKI|ASI|cbd?|AIz?|Be(?:a(?:r(?:e(?:r)?)?)?)?)|-{2,5}(?:B(?:E(?:G(?:I(?:N)?)?)?)?)?)$`)

const (
	maxStreamHold      = 256
	maxKnownStreamHold = 4096
	maxStreamEntries   = 128
	maxPEMEndTail      = 64
	streamEntryTTL     = 2 * time.Minute
)

type streamState struct {
	pending  string
	pemTail  string
	lastType string
	inToken  bool
	inPEM    bool
	updated  time.Time
}

type streamRedactor struct {
	active  atomic.Int32
	mu      sync.Mutex
	streams map[any]*streamState
}

func newStreamRedactor() *streamRedactor {
	return &streamRedactor{streams: map[any]*streamState{}}
}

func (sr *streamRedactor) process(ctx context.Context, ch llm.Chunk, secrets *secretSet, usePatterns bool) (*llm.Chunk, llm.Chunk) {
	key := llm.StreamContextKey(ctx)
	if key == nil || !reflect.TypeOf(key).Comparable() {
		ch.Text = secrets.redactWithMode(ch.Text, usePatterns)
		return nil, ch
	}
	now := time.Now()
	sr.mu.Lock()
	defer func() {
		sr.active.Store(int32(len(sr.streams)))
		sr.mu.Unlock()
	}()
	if _, exists := sr.streams[key]; !exists && len(sr.streams) >= maxStreamEntries {
		for k, st := range sr.streams {
			if now.Sub(st.updated) > streamEntryTTL {
				delete(sr.streams, k)
			}
		}
		for len(sr.streams) >= maxStreamEntries {
			var oldestKey any
			var oldestTime time.Time
			var oldestNonPEMKey any
			var oldestNonPEMTime time.Time
			for k, st := range sr.streams {
				if oldestKey == nil || st.updated.Before(oldestTime) {
					oldestKey, oldestTime = k, st.updated
				}
				if !st.inPEM && (oldestNonPEMKey == nil || st.updated.Before(oldestNonPEMTime)) {
					oldestNonPEMKey, oldestNonPEMTime = k, st.updated
				}
			}
			if oldestNonPEMKey != nil {
				delete(sr.streams, oldestNonPEMKey)
			} else if oldestKey != nil {
				delete(sr.streams, oldestKey)
			} else {
				break
			}
		}
	}
	if ch.Type != "text" && ch.Type != "thinking" {
		var flushed *llm.Chunk
		if st, ok := sr.streams[key]; ok {
			if st.pending != "" && !st.inPEM {
				if txt := secrets.redactWithMode(st.pending, usePatterns); txt != "" {
					flushed = &llm.Chunk{Type: st.lastType, Text: txt}
				}
			}
			delete(sr.streams, key)
		}
		ch.Text = secrets.redactWithMode(ch.Text, usePatterns)
		return flushed, ch
	}
	st := sr.streams[key]
	if st == nil && !usePatterns && len(secrets.vals) == 0 {
		return nil, ch
	}
	if st == nil {
		st = &streamState{}
	}
	st.updated = now
	var flushed *llm.Chunk
	if st.lastType != "" && st.lastType != ch.Type {
		if st.pending != "" && !st.inPEM {
			if txt := secrets.redactWithMode(st.pending, usePatterns); txt != "" {
				flushed = &llm.Chunk{Type: st.lastType, Text: txt}
			}
		}
		st.pending = ""
		st.pemTail = ""
		st.inToken = false
		st.inPEM = false
	}
	st.lastType = ch.Type

	text := ch.Text
	if usePatterns && st.inPEM {
		buf := st.pemTail + text
		loc := pemEndRe.FindStringIndex(buf)
		if loc == nil {
			st.pemTail = tailBytes(buf, maxPEMEndTail)
			sr.streams[key] = st
			ch.Text = ""
			return flushed, ch
		}
		st.inPEM = false
		st.pemTail = ""
		text = buf[loc[1]:]
	}
	if usePatterns && st.inToken {
		i := 0
		for i < len(text) && isTokenChar(text[i]) {
			i++
		}
		if i == len(text) {
			sr.streams[key] = st
			ch.Text = ""
			return flushed, ch
		}
		text = text[i:]
		st.inToken = false
	}

	combined := st.pending + text
	st.pending = ""
	if usePatterns {
		if unclosedIdx, bodyStart := unclosedPEMStart(combined); unclosedIdx >= 0 {
			prefix := secrets.redactWithMode(combined[:unclosedIdx], true)
			st.inPEM = true
			st.pemTail = tailBytes(combined[bodyStart:], maxPEMEndTail)
			sr.streams[key] = st
			ch.Text = prefix + Placeholder
			return flushed, ch
		}
	}
	redacted := secrets.redactWithMode(combined, usePatterns)
	if usePatterns && strings.HasSuffix(redacted, Placeholder) && !strings.HasSuffix(combined, Placeholder) && len(combined) > 0 && isTokenChar(combined[len(combined)-1]) && !endsWithPEMEnd(combined) {
		st.inToken = true
		sr.streams[key] = st
		ch.Text = redacted
		return flushed, ch
	}
	hold := holdbackLenMode(redacted, secrets.vals, usePatterns)
	if hold > 0 {
		cut := len(redacted) - hold
		for cut > 0 && !utf8.RuneStart(redacted[cut]) {
			cut--
		}
		st.pending = redacted[cut:]
		sr.streams[key] = st
		ch.Text = redacted[:cut]
		return flushed, ch
	}
	delete(sr.streams, key)
	ch.Text = redacted
	return flushed, ch
}

func unclosedPEMStart(s string) (int, int) {
	if !strings.Contains(s, "PRIVATE KEY-----") {
		return -1, -1
	}
	pos := 0
	for pos < len(s) {
		b := pemBeginRe.FindStringIndex(s[pos:])
		if b == nil {
			return -1, -1
		}
		bStart, bEnd := pos+b[0], pos+b[1]
		e := pemEndRe.FindStringIndex(s[bEnd:])
		if e == nil {
			return bStart, bEnd
		}
		pos = bEnd + e[1]
	}
	return -1, -1
}

func endsWithPEMEnd(s string) bool {
	if !strings.HasSuffix(s, "PRIVATE KEY-----") {
		return false
	}
	locs := pemEndRe.FindAllStringIndex(s, -1)
	return len(locs) > 0 && locs[len(locs)-1][1] == len(s)
}

func tailBytes(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[len(s)-maxLen:]
}

func isTokenChar(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') ||
		b == '-' || b == '_' || b == '.' || b == '~' || b == '+' || b == '/' || b == '='
}

func holdbackLen(s string, secrets []string) int {
	return holdbackLenMode(s, secrets, true)
}

func holdbackLenMode(s string, secrets []string, usePatterns bool) int {
	if s == "" {
		return 0
	}
	best := 0
	if usePatterns {
		if loc := streamTailRe.FindStringIndex(s); loc != nil {
			best = min(loc[1]-loc[0], maxStreamHold)
		}
	}
	for _, v := range secrets {
		// Reject impossible starts with a byte comparison before comparing
		// the full suffix. Only proper prefixes can span two chunks.
		for n := min(len(s), len(v)-1, maxKnownStreamHold); n > best; n-- {
			if s[len(s)-n] == v[0] && s[len(s)-n:] == v[:n] {
				best = n
				break
			}
		}
	}
	return best
}

var (
	sourcesMu sync.RWMutex
	sources   = map[*kernel.Context]func() *secretSet{}
)

// addSource registers a lazily evaluated source for ctx's lifetime.
func addSource(c *kernel.Context, fn func() *secretSet) {
	sourcesMu.Lock()
	sources[c] = fn
	sourcesMu.Unlock()
	c.Defer(func() {
		sourcesMu.Lock()
		delete(sources, c)
		sourcesMu.Unlock()
	})
}

// globalSet is the union of every registered source's (cached) set.
func globalSet() *secretSet {
	sourcesMu.RLock()
	fns := make([]func() *secretSet, 0, len(sources))
	for _, fn := range sources {
		fns = append(fns, fn)
	}
	sourcesMu.RUnlock()
	switch len(fns) {
	case 0:
		return emptySet
	case 1:
		return fns[0]()
	}
	var raw []string
	for _, fn := range fns {
		raw = append(raw, fn().raw...)
	}
	return compile(raw)
}

// With redacts s using the given secret values plus the token patterns.
func With(s string, secrets []string) string {
	if s == "" {
		return s
	}
	return compile(secrets).redact(s)
}

// WithKnown scrubs s using ONLY the given exact secret values (no broad regex
// patterns). Values shorter than MinSecretLen are ignored.
func WithKnown(s string, secrets []string) string {
	if s == "" || len(secrets) == 0 {
		return s
	}
	return compile(secrets).scrubKnown(s)
}

// RedactKnown scrubs s using ONLY exact secrets known to loaded redact plugins
// (via the credentials service). Broad regex patterns are never applied.
func RedactKnown(s string) string {
	if s == "" {
		return s
	}
	return globalSet().scrubKnown(s)
}

// Redact scrubs s with every secret known to loaded redact plugins (via
// the credentials service) and the token patterns. Safe for logs and
// memory files; usable without a loaded plugin (patterns only).
func Redact(s string) string {
	if s == "" {
		return s
	}
	return globalSet().redact(s)
}

// ScrubToolOutput scrubs a tool output string for ctx: known Vault/credential
// secrets and extraSecrets are always scrubbed literally; broad regex patterns
// are applied according to the host's RedactToolPatterns policy (default true)
// unless ctx is annotated as running exclusively on a local model or explicitly
// overridden via WithToolPatterns.
func ScrubToolOutput(ctx context.Context, s string, extraSecrets ...string) string {
	if s == "" {
		return s
	}
	if svc := serviceFromContext(ctx); svc != nil {
		return svc.ScrubToolOutput(ctx, s, extraSecrets...)
	}
	usePatterns := !agentloop.IsLocalModel(ctx)
	if override, ok := toolPatternsOverride(ctx); ok {
		usePatterns = override
	}
	out := globalSet().scrubKnown(s)
	if len(extraSecrets) > 0 {
		out = compile(extraSecrets).scrubKnown(out)
	}
	if usePatterns {
		out = redactPatterns(out)
	}
	return out
}

// ScrubToolOutputFor scrubs a tool output string using the *Service loaded on
// c when present, falling back to ScrubToolOutput(ctx, ...).
func ScrubToolOutputFor(c *kernel.Context, ctx context.Context, s string, extraSecrets ...string) string {
	if s == "" {
		return s
	}
	if c != nil {
		if svc, ok := kernel.Lookup[*Service](c, ServiceKey); ok {
			return svc.ScrubToolOutput(ctx, s, extraSecrets...)
		}
	}
	return ScrubToolOutput(ctx, s, extraSecrets...)
}

// Diagnostic redacts s and caps it at MaxDiagnostic bytes (on a UTF-8
// boundary), for sub-agent and plugin diagnostics.
func Diagnostic(s string) string {
	s = Redact(s)
	if len(s) <= MaxDiagnostic {
		return s
	}
	const marker = "…[truncated]"
	cut := MaxDiagnostic - len(marker)
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + marker
}

// Result redacts a tool result's content and structured data (known secrets
// plus broad regex token/PEM patterns).
func Result(r tools.Result, secrets []string) tools.Result {
	return redactResult(r, compile(secrets), true)
}

func redactResult(r tools.Result, secrets *secretSet, usePatterns bool) tools.Result {
	r.Content = secrets.redactWithMode(r.Content, usePatterns)
	if r.Data != nil {
		if b, err := json.Marshal(r.Data); err == nil {
			if red := redactJSON(json.RawMessage(b), secrets, usePatterns); string(red) != string(b) {
				r.Data = red
			}
		}
	}
	return r
}

// Response scrubs known secret values from a complete model reply: consecutive
// text parts are joined first (so a secret split across stream chunks is
// caught), then text, thinking text and every tool call's argument strings are
// scrubbed. Broad regex patterns are not applied by default (matching the
// streaming policy). A signed thinking part (provider Meta) whose text had to
// change loses its Meta: the signature would no longer verify, and unsigned
// thinking is not sent back to models.
func Response(r llm.Response, secrets []string) llm.Response {
	return redactResponse(r, compile(secrets), false)
}

func redactResponse(r llm.Response, secrets *secretSet, usePatterns bool) llm.Response {
	if !usePatterns && len(secrets.vals) == 0 {
		return r
	}
	parts := make([]llm.Part, 0, len(r.Message.Parts))
	for _, p := range r.Message.Parts {
		if n := len(parts); n > 0 && p.Type == "text" && parts[n-1].Type == "text" && (len(p.Meta) == 0 || len(p.Meta) == 1 && p.Meta[llm.MetaPhase] != "") && maps.Equal(p.Meta, parts[n-1].Meta) {
			parts[n-1].Text += p.Text
			continue
		}
		parts = append(parts, p)
	}
	for i := 0; i < len(parts); i++ {
		p := &parts[i]
		switch {
		case p.Type == "text":
			// Preserve provider phases even if a secret crosses a boundary.
			// If per-part scrubbing would miss a match, withhold that run.
			end := i + 1
			for end < len(parts) && parts[end].Type == "text" {
				end++
			}
			if end == i+1 {
				p.Text = secrets.redactWithMode(p.Text, usePatterns)
				continue
			}
			var original, clean strings.Builder
			for j := i; j < end; j++ {
				original.WriteString(parts[j].Text)
				parts[j].Text = secrets.redactWithMode(parts[j].Text, usePatterns)
				clean.WriteString(parts[j].Text)
			}
			if secrets.redactWithMode(original.String(), usePatterns) != clean.String() {
				for j := i; j < end; j++ {
					parts[j].Text = Placeholder
				}
			}
			i = end - 1
		case p.Type == "thinking":
			if red := secrets.redactWithMode(p.Text, usePatterns); red != p.Text {
				p.Text = red
				p.Meta = nil
			}
		case p.ToolCall != nil:
			tc := *p.ToolCall
			tc.Args = redactJSON(tc.Args, secrets, usePatterns)
			p.ToolCall = &tc
		}
	}
	r.Message.Parts = parts
	return r
}

// JSON redacts every string value (and object key) inside a JSON document,
// keeping it valid JSON. Invalid input is redacted as plain text.
func JSON(raw json.RawMessage, secrets []string) json.RawMessage {
	return redactJSON(raw, compile(secrets), true)
}

// RedactJSON applies Redact to JSON string values and keys, including
// escaped strings, without treating the JSON syntax as part of a secret.
func RedactJSON(raw json.RawMessage) json.RawMessage {
	return redactJSON(raw, globalSet(), true)
}

func redactJSON(raw json.RawMessage, secrets *secretSet, usePatterns bool) json.RawMessage {
	if len(raw) == 0 || (!usePatterns && len(secrets.vals) == 0) {
		return raw
	}
	var v any
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		return json.RawMessage(secrets.redactWithMode(string(raw), usePatterns))
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return json.RawMessage(secrets.redactWithMode(string(raw), usePatterns))
	}
	changed := false
	var walk func(any) any
	walk = func(x any) any {
		switch t := x.(type) {
		case string:
			if red := secrets.redactWithMode(t, usePatterns); red != t {
				changed = true
				return red
			}
			return t
		case []any:
			for i := range t {
				t[i] = walk(t[i])
			}
			return t
		case map[string]any:
			out := make(map[string]any, len(t))
			for k, val := range t {
				nk := secrets.redactWithMode(k, usePatterns)
				if nk != k {
					changed = true
				}
				out[nk] = walk(val)
			}
			return out
		}
		return x
	}
	v = walk(v)
	if !changed {
		return raw
	}
	b, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return b
}

// Plugin registers layered redaction on tools/execute, tools/post-execute,
// agent/response and llm/stream, and provides *Service under ServiceKey.
// It prepends middlewares and redacts on the way out, so it sees the final
// output of every other listener. Uses the `credentials` service when present
// (looked up per call, so load order does not matter).
var Plugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/redact",
	Optional:    []string{"credentials"},
	Description: "Redacts known Vault secrets everywhere and optional token patterns on tool outputs.",
	Apply: func(c *kernel.Context) error {
		cfg, err := kernel.Decode[Config](c)
		if err != nil {
			return err
		}
		var cache setCache
		secrets := func() *secretSet {
			if src, ok := kernel.Lookup[SecretSource](c, "credentials"); ok {
				return cache.get(src)
			}
			return emptySet
		}
		svc := &Service{cfg: cfg, secrets: secrets}
		if err := c.Provide(ServiceKey, svc); err != nil {
			return err
		}
		addSource(c, secrets)

		// Propagate *Service into tool Execute contexts so toolsbasic/subagent
		// pre-slice redaction (ClipOutputContext) respects this host's config.
		tools.ExecuteHook.Prepend(c, func(ctx context.Context, call tools.Call, next kernel.Next[tools.Call, tools.Result]) (tools.Result, error) {
			return next(withService(ctx, svc), call)
		})

		tools.PostExecute.Prepend(c, func(ctx context.Context, e tools.Execution, next kernel.Next[tools.Execution, tools.Result]) (tools.Result, error) {
			usePatterns := svc.ShouldRedactToolPatterns(ctx)
			r, err := next(ctx, e)
			if err != nil {
				// The registry would fall back to the unredacted
				// e.Result on error: return a redacted copy instead.
				c.Log().Warn("post-execute failed; redacting original result", "err", Diagnostic(err.Error()))
				return redactResult(e.Result, secrets(), usePatterns), nil
			}
			return redactResult(r, secrets(), usePatterns), nil
		})

		agentloop.Response.Prepend(c, func(ctx context.Context, r llm.Response, next kernel.Next[llm.Response, llm.Response]) (llm.Response, error) {
			usePatterns := cfg.RedactStreamPatterns
			out, err := next(ctx, r)
			if err != nil {
				return redactResponse(r, secrets(), usePatterns), err
			}
			return redactResponse(out, secrets(), usePatterns), nil
		})

		sr := newStreamRedactor()
		llm.StreamChunk.Prepend(c, func(ctx context.Context, ch llm.Chunk, next kernel.Next[llm.Chunk, llm.Chunk]) (llm.Chunk, error) {
			s := secrets()
			usePatterns := cfg.RedactStreamPatterns
			// Zero-buffering / zero-latency pass-through when stream patterns
			// are disabled, no known Vault secrets exist, and no prior
			// holdback state is active.
			if !usePatterns && len(s.vals) == 0 && sr.active.Load() == 0 {
				in := ch.Text
				out, err := next(ctx, ch)
				if out.Text != in {
					out.Text = secrets().scrubKnown(out.Text)
				}
				return out, err
			}
			flushed, ch := sr.process(ctx, ch, s, usePatterns)
			if flushed != nil && flushed.Text != "" {
				flushFn, hasFlush := llm.StreamFlush(ctx)
				if !hasFlush || flushFn != nil {
					fIn := flushed.Text
					fOut, err := next(ctx, *flushed)
					if err != nil {
						return fOut, err
					}
					if fOut.Text != fIn {
						fOut.Text = secrets().redactWithMode(fOut.Text, usePatterns)
					}
					if flushFn != nil && fOut.Text != "" {
						flushFn(fOut)
					}
				}
			}
			in := ch.Text
			out, err := next(ctx, ch)
			// text no later listener changed is already redacted
			if out.Text != in {
				out.Text = secrets().redactWithMode(out.Text, usePatterns)
			}
			return out, err
		})
		return nil
	},
})
