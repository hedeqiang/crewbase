// Package redact scrubs secrets from tool results, streamed model text, logs
// and diagnostics (docs/06 §5, docs/05 §5). It replaces every secret value
// known to the credentials service (min length 6) and common token shapes
// with "[redacted]".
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
// values long enough to scrub (for stream holdback), vals those plus their
// JSON-escaped forms, longest first so a secret containing another is
// replaced whole.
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
		if len(v) < MinSecretLen {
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
	sort.SliceStable(ss.vals, func(i, j int) bool { return len(ss.vals[i]) > len(ss.vals[j]) })
	return ss
}

// redact scrubs s with the set's values and the token patterns.
func (ss *secretSet) redact(s string) string {
	if s == "" {
		return s
	}
	for _, v := range ss.vals {
		if strings.Contains(s, v) {
			s = strings.ReplaceAll(s, v, Placeholder)
		}
	}
	return redactPatterns(s)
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
// streamed chunk so it is held until the next chunk arrives.
var streamTailRe = regexp.MustCompile(`(?i)(?:-----BEGIN(?: [A-Z0-9 ]*)?-{0,5}|\b(?:sk-|gh[pousr]_|github_pat_|xox[abprs]-|AKIA|ASIA|cbd_|AIza|Bearer\s+)[A-Za-z0-9\-._~+/=]*|\b(?:sk|gh[pousr]?|github_pat|xox[abprs]?|AKI|ASI|cb|AIz|Bear(?:er)?)|-{2,5}(?:B(?:E(?:G(?:I(?:N)?)?)?)?)?)$`)

const (
	maxStreamHold    = 256
	maxStreamEntries = 128
	maxPEMEndTail    = 64
	streamEntryTTL   = 2 * time.Minute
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
	mu      sync.Mutex
	streams map[any]*streamState
}

func newStreamRedactor() *streamRedactor {
	return &streamRedactor{streams: map[any]*streamState{}}
}

func (sr *streamRedactor) process(ctx context.Context, ch llm.Chunk, secrets *secretSet) (*llm.Chunk, llm.Chunk) {
	key := llm.StreamContextKey(ctx)
	if key == nil || !reflect.TypeOf(key).Comparable() {
		ch.Text = secrets.redact(ch.Text)
		return nil, ch
	}
	now := time.Now()
	sr.mu.Lock()
	defer sr.mu.Unlock()
	if len(sr.streams) > maxStreamEntries {
		for k, st := range sr.streams {
			if now.Sub(st.updated) > streamEntryTTL {
				delete(sr.streams, k)
			}
		}
		if len(sr.streams) > maxStreamEntries {
			sr.streams = map[any]*streamState{}
		}
	}
	if ch.Type != "text" && ch.Type != "thinking" {
		var flushed *llm.Chunk
		if st, ok := sr.streams[key]; ok {
			if st.pending != "" && !st.inPEM {
				if txt := secrets.redact(st.pending); txt != "" {
					flushed = &llm.Chunk{Type: st.lastType, Text: txt}
				}
			}
			delete(sr.streams, key)
		}
		ch.Text = secrets.redact(ch.Text)
		return flushed, ch
	}
	st, ok := sr.streams[key]
	if !ok {
		st = &streamState{}
		sr.streams[key] = st
	}
	st.updated = now
	var flushed *llm.Chunk
	if st.lastType != "" && st.lastType != ch.Type {
		if st.pending != "" && !st.inPEM {
			if txt := secrets.redact(st.pending); txt != "" {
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
	if st.inPEM {
		buf := st.pemTail + text
		loc := pemEndRe.FindStringIndex(buf)
		if loc == nil {
			st.pemTail = tailBytes(buf, maxPEMEndTail)
			ch.Text = ""
			return flushed, ch
		}
		st.inPEM = false
		st.pemTail = ""
		text = buf[loc[1]:]
	}
	if st.inToken {
		i := 0
		for i < len(text) && isTokenChar(text[i]) {
			i++
		}
		if i == len(text) {
			ch.Text = ""
			return flushed, ch
		}
		text = text[i:]
		st.inToken = false
	}

	combined := st.pending + text
	st.pending = ""
	if unclosedIdx, bodyStart := unclosedPEMStart(combined); unclosedIdx >= 0 {
		prefix := secrets.redact(combined[:unclosedIdx])
		st.inPEM = true
		st.pemTail = tailBytes(combined[bodyStart:], maxPEMEndTail)
		ch.Text = prefix + Placeholder
		return flushed, ch
	}
	redacted := secrets.redact(combined)
	if strings.HasSuffix(redacted, Placeholder) && !strings.HasSuffix(combined, Placeholder) && len(combined) > 0 && isTokenChar(combined[len(combined)-1]) && !endsWithPEMEnd(combined) {
		st.inToken = true
		ch.Text = redacted
		return flushed, ch
	}
	hold := holdbackLen(redacted, secrets.raw)
	if hold > maxStreamHold {
		hold = maxStreamHold
	}
	if hold > 0 {
		cut := len(redacted) - hold
		for cut > 0 && !utf8.RuneStart(redacted[cut]) {
			cut--
		}
		st.pending = redacted[cut:]
		ch.Text = redacted[:cut]
		return flushed, ch
	}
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
	if s == "" {
		return 0
	}
	best := 0
	if loc := streamTailRe.FindStringIndex(s); loc != nil {
		best = loc[1] - loc[0]
	}
	for _, v := range secrets {
		// Reject impossible starts with a byte comparison before comparing
		// the full suffix. Only proper prefixes can span two chunks.
		for n := min(len(s), len(v)-1, maxStreamHold); n > best; n-- {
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

// Redact scrubs s with every secret known to loaded redact plugins (via
// the credentials service) and the token patterns. Safe for logs and
// memory files; usable without a loaded plugin (patterns only).
func Redact(s string) string {
	if s == "" {
		return s
	}
	return globalSet().redact(s)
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

// Result redacts a tool result's content and structured data.
func Result(r tools.Result, secrets []string) tools.Result { return redactResult(r, compile(secrets)) }

func redactResult(r tools.Result, secrets *secretSet) tools.Result {
	r.Content = secrets.redact(r.Content)
	if r.Data != nil {
		if b, err := json.Marshal(r.Data); err == nil {
			if red := redactJSON(json.RawMessage(b), secrets); string(red) != string(b) {
				r.Data = red
			}
		}
	}
	return r
}

// Response redacts a complete model reply: consecutive text parts are
// joined first (so a secret split across stream chunks is caught), then
// text, thinking text and every tool call's argument strings are scrubbed.
// A signed thinking part (provider Meta) whose text had to change loses its
// Meta: the signature would no longer verify, and unsigned thinking is not
// sent back to models.
func Response(r llm.Response, secrets []string) llm.Response {
	return redactResponse(r, compile(secrets))
}

func redactResponse(r llm.Response, secrets *secretSet) llm.Response {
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
				p.Text = secrets.redact(p.Text)
				continue
			}
			var original, clean strings.Builder
			for j := i; j < end; j++ {
				original.WriteString(parts[j].Text)
				parts[j].Text = secrets.redact(parts[j].Text)
				clean.WriteString(parts[j].Text)
			}
			if secrets.redact(original.String()) != clean.String() {
				for j := i; j < end; j++ {
					parts[j].Text = Placeholder
				}
			}
			i = end - 1
		case p.Type == "thinking":
			if red := secrets.redact(p.Text); red != p.Text {
				p.Text = red
				p.Meta = nil
			}
		case p.ToolCall != nil:
			tc := *p.ToolCall
			tc.Args = redactJSON(tc.Args, secrets)
			p.ToolCall = &tc
		}
	}
	r.Message.Parts = parts
	return r
}

// JSON redacts every string value (and object key) inside a JSON document,
// keeping it valid JSON. Invalid input is redacted as plain text.
func JSON(raw json.RawMessage, secrets []string) json.RawMessage {
	return redactJSON(raw, compile(secrets))
}

// RedactJSON applies Redact to JSON string values and keys, including
// escaped strings, without treating the JSON syntax as part of a secret.
func RedactJSON(raw json.RawMessage) json.RawMessage {
	return redactJSON(raw, globalSet())
}

func redactJSON(raw json.RawMessage, secrets *secretSet) json.RawMessage {
	if len(raw) == 0 {
		return raw
	}
	var v any
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		return json.RawMessage(secrets.redact(string(raw)))
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return json.RawMessage(secrets.redact(string(raw)))
	}
	changed := false
	var walk func(any) any
	walk = func(x any) any {
		switch t := x.(type) {
		case string:
			if red := secrets.redact(t); red != t {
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
				nk := secrets.redact(k)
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

// Plugin registers redaction on tools/post-execute, agent/response and
// llm/stream. It
// prepends both middlewares and redacts on the way out, so it sees the
// final output of every other listener. Uses the `credentials` service
// when present (looked up per call, so load order does not matter).
var Plugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/redact",
	Optional:    []string{"credentials"},
	Description: "Redacts secrets from tool results, streams and logs.",
	Apply: func(c *kernel.Context) error {
		var cache setCache
		secrets := func() *secretSet {
			if src, ok := kernel.Lookup[SecretSource](c, "credentials"); ok {
				return cache.get(src)
			}
			return emptySet
		}
		addSource(c, secrets)
		tools.PostExecute.Prepend(c, func(ctx context.Context, e tools.Execution, next kernel.Next[tools.Execution, tools.Result]) (tools.Result, error) {
			r, err := next(ctx, e)
			if err != nil {
				// The registry would fall back to the unredacted
				// e.Result on error: return a redacted copy instead.
				c.Log().Warn("post-execute failed; redacting original result", "err", Diagnostic(err.Error()))
				return redactResult(e.Result, secrets()), nil
			}
			return redactResult(r, secrets()), nil
		})
		agentloop.Response.Prepend(c, func(ctx context.Context, r llm.Response, next kernel.Next[llm.Response, llm.Response]) (llm.Response, error) {
			out, err := next(ctx, r)
			if err != nil {
				return redactResponse(r, secrets()), err
			}
			return redactResponse(out, secrets()), nil
		})
		sr := newStreamRedactor()
		llm.StreamChunk.Prepend(c, func(ctx context.Context, ch llm.Chunk, next kernel.Next[llm.Chunk, llm.Chunk]) (llm.Chunk, error) {
			s := secrets()
			flushed, ch := sr.process(ctx, ch, s)
			if flushed != nil && flushed.Text != "" {
				flushFn, hasFlush := llm.StreamFlush(ctx)
				if !hasFlush || flushFn != nil {
					fIn := flushed.Text
					fOut, err := next(ctx, *flushed)
					if err != nil {
						return fOut, err
					}
					if fOut.Text != fIn {
						fOut.Text = s.redact(fOut.Text)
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
				out.Text = s.redact(out.Text)
			}
			return out, err
		})
		return nil
	},
})
