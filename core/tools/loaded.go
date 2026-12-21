package tools

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"slices"

	"github.com/hedeqiang/crewbase/core/session"
)

// TypeToolsLoaded records deferred tools an agent loaded into a session
// (tool search). It is session state, not message content: it survives
// restarts and compaction, and the agent loop offers the loaded tools
// from the next step on.
const TypeToolsLoaded = "tools/loaded"

// LoadedData is the payload of TypeToolsLoaded.
type LoadedData struct {
	Ambiguous   bool              `json:"ambiguous,omitempty"`
	Definitions map[string]string `json:"definitions,omitempty"`
	Names       []string          `json:"names"`
	// Via is how they were loaded: ViaSearch, ViaSelect, ViaCall or ViaNative.
	Via string `json:"via,omitempty"`
}

// How tools were loaded (LoadedData.Via).
const (
	ViaSelect = "select" // by exact name or an explicitly requested shortlist
	ViaSearch = "search" // the tool_search meta-tool
	ViaCall   = "call"   // the model called a deferred tool it had not loaded
	ViaNative = "native" // the provider's own tool search
)

// Loaded lists the tools agent loaded in events, in load order.
func Loaded(events []session.Event, agent string) []string {
	return LoadedVia(events, agent, nil)
}

// LoadedVia lists the tools agent loaded in events in a way keep accepts
// (nil: any), in load order.
func LoadedVia(events []session.Event, agent string, keep func(via string) bool) []string {
	var out []string
	seen := map[string]bool{}
	for _, e := range events {
		if e.Type != TypeToolsLoaded || e.Agent != agent {
			continue
		}
		var d LoadedData
		if e.Decode(&d) != nil || (keep != nil && !keep(d.Via)) {
			continue
		}
		for _, n := range d.Names {
			if !seen[n] {
				seen[n] = true
				out = append(out, n)
			}
		}
	}
	return out
}

// Loads is an incremental projection of an agent's tool loads (see
// LoadsIn): every tool in first-load order, with the seq of its first load
// and whether it was ever loaded other than by the provider's own search.
type Loads struct {
	ambiguous   map[string]bool
	definitions map[string]string
	Order       []string
	First       map[string]int64
	NonNative   map[string]bool
}

// Step folds one event into l (agent's loads only).
func (l *Loads) Step(e session.Event, agent string) {
	if e.Type == session.TypeTurnStart && e.Agent == agent {
		l.ambiguous = nil
	}
	if e.Type != TypeToolsLoaded || e.Agent != agent {
		return
	}
	var d LoadedData
	if e.Decode(&d) != nil {
		return
	}
	if l.First == nil {
		l.First, l.NonNative = map[string]int64{}, map[string]bool{}
	}
	for _, n := range d.Names {
		if d.Ambiguous {
			if l.ambiguous == nil {
				l.ambiguous = map[string]bool{}
			}
			l.ambiguous[n] = true
		}
		if digest := d.Definitions[n]; digest != "" {
			if l.definitions == nil {
				l.definitions = make(map[string]string)
			}
			l.definitions[n] = digest
		}
		if _, ok := l.First[n]; !ok {
			l.First[n] = e.Seq
			l.Order = append(l.Order, n)
		}
		if d.Via != ViaNative {
			l.NonNative[n] = true
		}
	}
}

// Clone copies l.
func (l *Loads) Clone() Loads {
	return Loads{ambiguous: maps.Clone(l.ambiguous), definitions: maps.Clone(l.definitions), Order: slices.Clone(l.Order), First: maps.Clone(l.First), NonNative: maps.Clone(l.NonNative)}
}

func loadsKey(agent string) string { return TypeToolsLoaded + "|" + agent }

// LoadsIn returns agent's tool loads in ss, folded incrementally: each
// call reads only the events appended since the previous one.
func LoadsIn(ss *session.Session, agent string) Loads {
	return session.Fold(ss, loadsKey(agent),
		func(l *Loads, e session.Event) { l.Step(e, agent) },
		func(l *Loads) Loads { return l.Clone() })
}

// LoadedIn lists the tools agent loaded in ss, in load order: Loaded over
// the session's whole log, without rescanning it on every call.
func LoadedIn(ss *session.Session, agent string) []string {
	return session.Fold(ss, loadsKey(agent),
		func(l *Loads, e session.Event) { l.Step(e, agent) },
		func(l *Loads) []string { return slices.Clone(l.Order) })
}

// MarkLoaded records names (those not loaded yet) as loaded for agent in
// ss; it returns the newly loaded ones.
func MarkLoaded(ss *session.Session, agent string, names []string, via string) ([]string, error) {
	return recordDefinitions(ss, agent, names, via, nil, false)
}

// MarkDefinitions remembers exactly the schemas shown by tool_search or
// the unloaded tool gate. Reusing a name after hot reload is not enough.
func MarkDefinitions(ss *session.Session, agent string, ts []*Tool, via string, ambiguous bool) error {
	names := make([]string, len(ts))
	digests := make(map[string]string, len(ts))
	for i, t := range ts {
		names[i] = t.Name
		digests[t.Name] = definitionDigest(t)
	}
	_, err := recordDefinitions(ss, agent, names, via, digests, ambiguous)
	return err
}

func definitionDigest(t *Tool) string {
	b, _ := json.Marshal([]any{t.Source, t.Plugin, t.Category, t.Schema()})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// DefinitionChanged checks a previously shown generic tool without
// replaying tool bodies. Older logs and provider-native loads have no hash.
func DefinitionChanged(ss *session.Session, agent string, t *Tool) bool {
	digest := session.Fold(ss, loadsKey(agent),
		func(l *Loads, e session.Event) { l.Step(e, agent) },
		func(l *Loads) string { return l.definitions[t.Name] })
	return digest != "" && digest != definitionDigest(t)
}

// Even host mode shouldn't silently execute a write picked from tied
// alternatives. No standing approval is inferred from an earlier search.
func ambiguousMatch(ss *session.Session, agent, name string) bool {
	return session.Fold(ss, loadsKey(agent),
		func(l *Loads, e session.Event) { l.Step(e, agent) },
		func(l *Loads) bool { return l.ambiguous[name] })
}

func recordDefinitions(ss *session.Session, agent string, names []string, via string, digests map[string]string, ambiguous bool) ([]string, error) {
	have := LoadsIn(ss, agent)
	var add, record []string
	seen := map[string]bool{}
	for _, n := range names {
		if seen[n] {
			continue
		}
		seen[n] = true
		_, ok := have.First[n]
		if !ok {
			add = append(add, n)
		}
		if !ok || via == ViaSelect || (ambiguous && !have.ambiguous[n]) || (digests[n] != "" && have.definitions[n] != digests[n]) {
			record = append(record, n)
		}
	}
	if len(record) == 0 {
		return nil, nil
	}
	_, err := ss.Append(TypeToolsLoaded, agent, LoadedData{Names: record, Via: via, Definitions: digests, Ambiguous: ambiguous})
	return add, err
}
