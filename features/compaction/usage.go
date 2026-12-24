package compaction

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/prompt"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/features/redact"
	"github.com/hedeqiang/crewbase/kernel"
)

// Segment keys of the context usage breakdown (docs/03 §5.3), in display
// order.
const (
	SegSystem   = "system"   // system prompt (minus memory and skills)
	SegMemory   = "memory"   // MEMORY.md fragment ("agent-memory")
	SegTools    = "tools"    // tool definitions (schemas)
	SegSkills   = "skills"   // skill / sub-agent catalogue fragments
	SegToolIO   = "toolio"   // tool calls and results in the history
	SegMessages = "messages" // user / assistant text
	SegFree     = "free"     // remaining window
)

// MemoryFragment is the prompt fragment counted as memory.
const MemoryFragment = "agent-memory"

// Segment is one bar segment.
type Segment struct {
	Key    string `json:"key"`
	Label  string `json:"label"`
	Tokens int    `json:"tokens"`
}

// Breakdown is the context usage popover model.
//
// Estimated is the sum of the estimated segments and equals what the agent
// loop estimates for the next request (agentloop.EstimateContext, before
// agent/request middleware); the loop compacts on it, so OverThreshold
// follows it. Used is the provider's count of the last request when it
// reported one (Counted), else Estimated. Used + Free = Window when not
// over.
type Breakdown struct {
	Agent     string       `json:"agent"`
	Session   string       `json:"session"`
	Model     llm.ModelRef `json:"model"`
	Window    int          `json:"window"`
	Threshold float64      `json:"threshold"`
	CompactAt int          `json:"compactAt"` // explicit percent, 0 when automatic
	Used      int          `json:"used"`
	Estimated int          `json:"estimated"`
	Free      int          `json:"free"`
	Percent   float64      `json:"percent"` // Used / Window, 0..100+
	// OverThreshold is true when the next step will compact first.
	OverThreshold bool      `json:"overThreshold"`
	Segments      []Segment `json:"segments"`
	// Compactions counts compaction summaries for this agent in the session.
	Compactions int `json:"compactions"`
	// CompactedUpto is the last summarised seq (0 = none).
	CompactedUpto int64 `json:"compactedUpto,omitempty"`

	// Counted: Used comes from the provider's count of the last request
	// (plus the estimate of what was added since), not an estimate.
	Counted bool `json:"counted"`
	// Recorded: the items follow the request the loop last sent
	// (agentloop.SentRequests), not only a re-derived one.
	Recorded bool `json:"recorded,omitempty"`
	// Cache is the prompt cache of the last request, when the provider
	// reported cache reads or writes.
	Cache *Cache `json:"cache,omitempty"`
	// Headroom estimates how many more requests fit before auto-compaction
	// at the average input growth per request; 0 = unknown.
	Headroom int `json:"headroom,omitempty"`
	// Items are the blocks of the context map (see Item), at most MaxItems.
	Items []Item `json:"items"`
	// Deferred definitions are available on demand, outside the current
	// budget. Their counts must never be added to Items or Segments.
	Deferred []Item `json:"deferred,omitempty"`
}

// Cache is the prompt-cache use of one request. Input counts every input
// token (llm.Usage.InputTokens: cache reads and writes included).
type Cache struct {
	Input int `json:"input"`
	Read  int `json:"read"`
	Write int `json:"write"`
	// HitPercent = Read / Input × 100.
	HitPercent float64 `json:"hitPercent"`
}

func isSkillSection(name string) bool {
	n := strings.ToLower(name)
	return n == "mcp-skills-catalog" || strings.HasPrefix(n, "skill") || strings.HasPrefix(n, "subagent") || strings.HasPrefix(n, "sub-agent")
}

// Usage computes the context usage breakdown for agentID in sessionID
// ("" = the agent's current conversation).
func (s *Service) Usage(agentID, sessionID string) (Breakdown, error) {
	b, _, err := s.usage(agentID, sessionID)
	return b, err
}

func (s *Service) usage(agentID, sessionID string) (Breakdown, []*Item, error) {
	a, ok := s.agents.Get(agentID)
	if !ok {
		return Breakdown{}, nil, fmt.Errorf("agent %s not found", agentID)
	}
	if sessionID == "" {
		sessionID = s.CurrentSession(a)
	}
	ss, err := s.agents.Sessions().Get(sessionID)
	if err != nil {
		return Breakdown{}, nil, err
	}
	if ss.Meta().Deleted {
		return Breakdown{}, nil, fmt.Errorf("session %s is deleted", sessionID)
	}
	events := ss.View() // read-only: no copy of the whole history
	ctx := context.Background()
	ref := s.currentModel(a, events)
	win := s.window(ctx, ref)

	kind := ss.Meta().Kind
	snap := s.snapshot(a, ss, ref, win, events)

	segs := map[string]int{}
	var items []*Item
	// System prompt: split by section. Sections are joined with "\n\n" in
	// Assemble; the separators are attributed to the system segment so that
	// the segments add up to EstimateTokens(system) exactly.
	sections := snap.sections
	system := agentloop.JoinSections(sections)
	total := llm.EstimateTokens(system)
	var sysItems []*Item
	for _, sec := range sections {
		n := llm.EstimateTokens(sec.Text)
		it := &Item{ID: "sys:" + sec.Name, Kind: SegSystem, Label: sec.Name, Tokens: n, MCP: strings.HasPrefix(sec.Name, "mcp-"), content: one("text", "markdown", sec.Text)}
		switch {
		case sec.Name == MemoryFragment || sec.Name == "team-memory" || sec.Name == "working-memory":
			it.Kind = SegMemory
			segs[SegMemory] += n
		case isSkillSection(sec.Name):
			it.Kind = SegSkills
			segs[SegSkills] += n
		default:
			sysItems = append(sysItems, it)
		}
		items = append(items, it)
	}
	segs[SegSystem] = max(0, total-segs[SegMemory]-segs[SegSkills])
	// The system items add up to the segment: the rounding of the joined
	// text and its separators go to the largest section.
	sum := 0
	for _, it := range sysItems {
		sum += it.Tokens
	}
	if d := segs[SegSystem] - sum; d != 0 {
		if len(sysItems) == 0 {
			items = append(items, &Item{ID: "sys:", Kind: SegSystem, Label: "separators", Tokens: d})
		} else {
			big := sysItems[0]
			for _, it := range sysItems {
				if it.Tokens > big.Tokens {
					big = it
				}
			}
			big.Tokens += d
		}
	}

	// Tool definitions as the loop sends them for this session kind: what
	// the next request would carry. Deferred tools held back by tool search
	// are left out (the planner is the agent loop's own choice).
	allTools := agentloop.ToolSchemas(s.toolsR, a, kind)
	ts := snap.tools
	for _, t := range ts {
		if t.Deferred {
			continue // native tool search: outside the context until loaded
		}
		n := schemaTokens(t)
		segs[SegTools] += n
		items = append(items, toolItem(t, s.toolGroup(agentID, t), n))
	}
	names := s.agents.Names()
	seq := int64(0)
	if len(events) > 0 {
		seq = events[len(events)-1].Seq
	}
	msgs, derived := snap.messages, snap.derived
	spec := a.Spec()
	defaultThreshold := s.cfg.Threshold
	if defaults, ok := kernel.Lookup[agentloop.ContextDefaults](s.c, agentloop.ContextDefaultsKey); ok {
		defaultThreshold = defaults.CompactThreshold
	}
	b := Breakdown{Agent: agentID, Session: sessionID, Model: ref, Window: win, CompactAt: spec.CompactAt, Threshold: agentloop.CompactRatio(events, agentID, ref, spec.CompactRatio(defaultThreshold))}
	labels := map[string]string{
		SegSystem: "System prompt", SegMemory: "Memory", SegTools: "Tool definitions",
		SegSkills: "Skills & sub-agents", SegToolIO: "Tool calls & results", SegMessages: "Messages",
		SegOther: "Counted beyond the estimate", SegFree: "Free",
	}
	segKeys := []string{SegSystem, SegMemory, SegTools, SegSkills, SegToolIO, SegMessages}
	b.Recorded = snap.recorded
	// Message items already include each part exactly once, including
	// results attached to a call and results with no matching call.
	history := messageItems(msgs)
	for _, it := range history {
		segs[it.Kind] += it.Tokens
	}
	items = append(items, history...)
	for _, k := range segKeys {
		b.Segments = append(b.Segments, Segment{Key: k, Label: labels[k], Tokens: segs[k]})
		b.Estimated += segs[k]
	}
	b.Used = b.Estimated
	{
		if c := s.cachedCount(events, agentID, sessionID, seq, ref, names, derived); c.used > 0 {
			b.Used, b.Counted, b.Cache = c.used, true, c.cache
			if extra := c.used - b.Estimated; extra > 0 {
				b.Segments = append(b.Segments, Segment{Key: SegOther, Label: labels[SegOther], Tokens: extra})
				items = append(items, &Item{ID: "other", Kind: SegOther, Label: labels[SegOther], Tokens: extra})
			}
			if c.growth > 0 && win > 0 {
				if left := int(b.Threshold*float64(win)) - b.Used; left > 0 {
					b.Headroom = int(float64(left) / c.growth)
				}
			}
		}
	}
	b.Free = max(0, win-b.Used)
	b.Segments = append(b.Segments, Segment{Key: SegFree, Label: labels[SegFree], Tokens: b.Free})
	if win > 0 {
		b.Percent = float64(b.Used) * 100 / float64(win)
		b.OverThreshold = float64(b.Estimated) > b.Threshold*float64(win)
	}
	for _, e := range events {
		if e.Type == session.TypeCompaction && (e.Agent == agentID || e.Agent == "") {
			b.Compactions++
			var c session.CompactionData
			if e.Decode(&c) == nil {
				b.CompactedUpto = c.UptoSeq
			}
		}
	}
	// Generic search omits unloaded tools and native search marks them.
	// Subtract active definitions before roll-up so both paths agree.
	active := make(map[string]bool, len(ts))
	for _, it := range items {
		if it.Kind == SegTools {
			active[it.Label] = true
		}
	}
	var deferred []*Item
	for _, tool := range allTools {
		if active[tool.Name] {
			continue
		}
		deferred = append(deferred, toolItem(tool, s.toolGroup(agentID, tool), schemaTokens(tool)))
	}
	items = rollUp(items, MaxItems)
	deferred = rollUp(deferred, MaxItems)
	for _, it := range deferred {
		it.ID = "deferred:" + it.ID
	}
	b.Items, b.Deferred = publicItems(items), publicItems(deferred)
	return b, append(items, deferred...), nil
}

// Reuse the loop's cached schema estimate. The deferred list passes the
// original (unmarked) schema to show what loading it would cost.
func schemaTokens(tool llm.ToolSchema) int {
	return llm.EstimateRequest(llm.Request{Tools: []llm.ToolSchema{tool}})
}

func publicItems(items []*Item) []Item {
	out := make([]Item, len(items))
	for i, it := range items {
		// Item() also returns the original metadata alongside its parts.
		it.Label, it.Group = redact.Redact(it.Label), redact.Redact(it.Group)
		out[i] = *it
		out[i].content = nil
	}
	return out
}

// growthSamples is how many recent requests the headroom growth averages.
const growthSamples = 10

type countedUsage struct {
	used   int
	cache  *Cache
	growth float64 // average input growth per request; 0 = unknown
}

// counted is the provider's count of agentID's last request in events
// (llm.Usage.InputTokens of the latest reply, cache reads and writes
// included) plus the estimate of what was added since: that reply and any
// later messages. Zero when the latest reply came from another provider,
// carries no count or one the adapter estimated, or a compaction followed
// it. growth averages the input growth over the counted requests since the
// last compaction (at least three, at most growthSamples).
func counted(events []session.Event, agentID string, ref llm.ModelRef, names map[string]string, derived []llm.Message) countedUsage {
	var out countedUsage
	var inputs []int // newest first
	last := -1
	var u llm.Usage
	for i := len(events) - 1; i >= 0 && len(inputs) < growthSamples; i-- {
		e := events[i]
		if e.Type == session.TypeCompaction && (e.Agent == agentID || e.Agent == "") {
			break
		}
		if e.Type != session.TypeAssistantMessage || e.Agent != agentID {
			continue
		}
		var m session.AssistantMessage
		if e.Decode(&m) != nil || m.Model.Provider != ref.Provider || m.Usage.Estimated || m.Usage.InputTokens <= 0 {
			break
		}
		if last < 0 {
			last, u = i, m.Usage
		}
		inputs = append(inputs, m.Usage.InputTokens)
	}
	if last < 0 {
		return out
	}
	// Compare like-for-like history, before applying the sent request's
	// hydrated attachments and middleware changes to the display.
	before := session.DeriveMessages(events[:last], agentID, names)
	added := llm.EstimateRequest(llm.Request{Messages: derived}) - llm.EstimateRequest(llm.Request{Messages: before})
	out.used = u.InputTokens + max(0, added)
	out.cache = cacheOf(u)
	if n := len(inputs); n >= 3 {
		if g := float64(inputs[0]-inputs[n-1]) / float64(n-1); g > 0 {
			out.growth = g
		}
	}
	return out
}

// cacheOf is the prompt-cache use of a request, nil when the provider
// reported no cache reads or writes.
func cacheOf(u llm.Usage) *Cache {
	if u.CacheRead+u.CacheWrite <= 0 || u.InputTokens <= 0 {
		return nil
	}
	return &Cache{Input: u.InputTokens, Read: u.CacheRead, Write: u.CacheWrite, HitPercent: float64(u.CacheRead) * 100 / float64(u.InputTokens)}
}

// CompactNow compacts agentID's session ("" = current) with the agent's
// current model ("compact now" on the popover). It should be called while
// the agent is idle; concurrent compactions of one session are serialised.
func (s *Service) CompactNow(ctx context.Context, agentID, sessionID string) (Result, error) {
	a, ok := s.agents.Get(agentID)
	if !ok {
		return Result{}, fmt.Errorf("agent %s not found", agentID)
	}
	if sessionID == "" {
		sessionID = s.CurrentSession(a)
	}
	ss, err := s.agents.Sessions().Get(sessionID)
	if err != nil {
		return Result{}, err
	}
	if ss.Meta().Deleted {
		return Result{}, fmt.Errorf("session %s is deleted", sessionID)
	}
	return s.compact(ctx, a, ss, s.currentModel(a, ss.View()), "manual")
}

// NewConversation starts a fresh direct session for the same agent
// (workspace, memory and queue are unchanged) and makes it current.
func (s *Service) NewConversation(a *agent.Agent) (*session.Session, error) {
	old := s.CurrentSession(a)
	sp := a.Spec()
	ns, err := s.agents.Sessions().Create(session.Meta{Kind: "agent", Title: sp.Name, Agents: []string{sp.ID}, Folder: sp.Folder, Parent: ""})
	if err != nil {
		return nil, err
	}
	// Link the old conversation to the new one (history navigation).
	if prev, err := s.agents.Sessions().Get(old); err == nil {
		if _, err := prev.Append(TypeNextConversation, sp.ID, map[string]string{"session": ns.ID()}); err != nil {
			return nil, err
		}
	}
	if err := a.SetSession(ns.ID()); err != nil {
		return nil, err
	}
	return ns, nil
}

// CurrentSession returns the agent's current direct conversation: the spec
// session, followed along conversation/next links written by
// NewConversation.
func (s *Service) CurrentSession(a *agent.Agent) string {
	id := a.Spec().Session
	seen := map[string]bool{}
	for !seen[id] {
		seen[id] = true
		ss, err := s.agents.Sessions().Get(id)
		if err != nil {
			break
		}
		e, ok := ss.Last(TypeNextConversation)
		if !ok {
			break
		}
		var m map[string]string
		if e.Decode(&m) != nil || m["session"] == "" {
			break
		}
		id = m["session"]
	}
	return id
}

// currentModel is the model of the latest step in the session, else the
// router's (or first configured) model.
func (s *Service) currentModel(a *agent.Agent, events []session.Event) llm.ModelRef {
	for i := len(events) - 1; i >= 0; i-- {
		if events[i].Type == session.TypeStepStart && events[i].Agent == a.ID() {
			var st agentloop.StepStart
			if events[i].Decode(&st) == nil && st.Model.Provider != "" {
				return st.Model
			}
		}
	}
	if r, ok := kernel.Lookup[agentloop.Router](s.c, agentloop.RouterKey); ok {
		if ref, ok := r.Select(a); ok {
			return ref
		}
	}
	if ms := a.Spec().Models; len(ms) > 0 {
		return ms[0]
	}
	return llm.ModelRef{}
}

func (s *Service) window(ctx context.Context, ref llm.ModelRef) int {
	if ad, ok := s.llms.Get(ref.Provider); ok {
		if ms, err := s.llms.ModelsOf(ctx, ad); err == nil {
			for _, m := range ms {
				if m.ID == ref.Model && m.ContextWindow > 0 {
					return m.ContextWindow
				}
			}
		}
	}
	if defaults, ok := kernel.Lookup[agentloop.ContextDefaults](s.c, agentloop.ContextDefaultsKey); ok {
		return defaults.Window
	}
	return s.cfg.DefaultWindow
}

// requestSnapshot is shared by the context inspector and the before/after
// compaction estimates. The latter can project an event without appending it.
// Never hydrate files, recall personal notes or run request middleware here.
type requestSnapshot struct {
	sections          []prompt.Section
	tools             []llm.ToolSchema
	derived, messages []llm.Message
	recorded          bool
}

func (r requestSnapshot) estimate() int {
	return agentloop.EstimateContext(llm.Request{System: agentloop.JoinSections(r.sections), Tools: r.tools, Messages: r.messages})
}

func (s *Service) snapshot(a *agent.Agent, ss *session.Session, ref llm.ModelRef, win int, events []session.Event) requestSnapshot {
	id, kind := a.ID(), ss.Meta().Kind
	r := requestSnapshot{sections: agentloop.SystemSectionsFor(s.prompts, a, kind)}
	ad, _ := s.llms.Get(ref.Provider)
	var seq int64
	if len(events) > 0 {
		seq = events[len(events)-1].Seq
	}
	var index string
	if p, ok := kernel.Lookup[agentloop.ToolPreview](s.c, agentloop.ToolPlannerKey); ok && ad != nil {
		var history []session.Event
		if seq != ss.LastSeq() {
			history = events
		}
		r.tools, index = p.PreviewTools(a, ss, ad, ref.Model, win, history)
		if index != "" {
			r.sections = append(r.sections, prompt.Section{Name: "tool-search", Text: index})
		}
	} else if p, ok := kernel.Lookup[agentloop.ToolPlanner](s.c, agentloop.ToolPlannerKey); ok && ad != nil {
		r.tools = p.PlannedTools(a, ss, ad, ref.Model, win)
	} else {
		r.tools = agentloop.ToolSchemas(s.toolsR, a, kind)
	}
	opt := session.DeriveOptions{AppendOnly: llm.KeepsPrefix(ad, ref.Model)}
	names := s.agents.Names()
	if seq == ss.LastSeq() {
		r.derived = ss.DeriveMessages(id, names, opt)
	}
	if seq != ss.LastSeq() {
		r.derived = session.DeriveMessagesWith(events, id, names, opt)
	}
	s.RestoreSkills(a, ss, events, r.derived, win)
	r.messages = r.derived
	sr, ok := kernel.Lookup[agentloop.SentRequests](s.c, agentloop.SentRequestsKey)
	if !ok {
		return r
	}
	q, sentSeq, ok := sr.LastSent(id, ss.ID())
	if !ok || sentSeq > seq || invalidatedSince(events, id, sentSeq) {
		return r
	}
	r.recorded = true
	for _, blk := range q.System {
		if blk.Name == "additions" {
			// Older sent.json notes included the discovery index.
			if extra := strings.TrimSpace(strings.TrimPrefix(blk.Text, index)); extra != "" {
				r.sections = append(r.sections, prompt.Section{Name: "additions", Text: extra})
			}
		}
	}
	if len(q.ExtraTools) > 0 {
		have := map[string]bool{}
		for _, t := range r.tools {
			have[t.Name] = true
		}
		for _, t := range q.ExtraTools {
			if !have[t.Name] && !t.Deferred {
				r.tools = append(r.tools, t)
			}
		}
	}
	if len(r.messages) >= len(q.Messages) {
		r.messages = append(append([]llm.Message(nil), q.Messages...), r.messages[len(q.Messages):]...)
		// A sent summary may carry temporary skill instructions. Reuse
		// hydrated attachments, but take the summary text from the current
		// projection after turn and skill visibility checks.
		for i, sent := range q.Messages {
			msg := r.derived[i]
			if msg.Role != llm.RoleUser || len(msg.Parts) == 0 || sent.Role != msg.Role || len(sent.Parts) == 0 {
				continue
			}
			if _, ok := cutSummary(msg.Parts[0].Text); ok {
				if _, prior := cutSummary(sent.Parts[0].Text); prior && sent.Parts[0].Text != msg.Parts[0].Text {
					r.messages[i].Parts = slices.Clone(sent.Parts)
					r.messages[i].Parts[0].Text = msg.Parts[0].Text
				}
				break
			}
		}
	}
	return r
}

// Replaying the sent prefix after a rewind could expose withdrawn content.
func invalidatedSince(events []session.Event, agentID string, seq int64) bool {
	for i := len(events) - 1; i >= 0 && events[i].Seq > seq; i-- {
		e := events[i]
		if e.Agent != agentID && e.Agent != "" {
			continue
		}
		switch e.Type {
		case session.TypeRewind, session.TypeCompaction, session.TypeToolPruned:
			return true
		}
	}
	return false
}

// Only numeric history totals are shared. Sections, tools and viewer-specific
// previews must be rebuilt even when no event was appended.
type countEntry struct {
	seq   int64
	model llm.ModelRef
	names map[string]string
	usage countedUsage
}

func (s *Service) cachedCount(events []session.Event, id, sid string, seq int64, ref llm.ModelRef, names map[string]string, derived []llm.Message) countedUsage {
	key := [2]string{id, sid}
	s.mu.Lock()
	entry, ok := s.counts[key]
	s.mu.Unlock()
	if !ok || entry.seq != seq || entry.model != ref || !maps.Equal(entry.names, names) {
		entry = countEntry{seq, ref, names, counted(events, id, ref, names, derived)}
		s.mu.Lock()
		if s.counts == nil || len(s.counts) >= 64 {
			s.counts = make(map[[2]string]countEntry)
		}
		s.counts[key] = entry
		s.mu.Unlock()
	}
	out := entry.usage
	if out.cache != nil {
		c := *out.cache
		out.cache = &c
	}
	return out
}
