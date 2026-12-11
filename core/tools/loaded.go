package tools

import (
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
	Names []string `json:"names"`
	// Via is how they were loaded: ViaSearch, ViaCall or ViaNative.
	Via string `json:"via,omitempty"`
}

// How tools were loaded (LoadedData.Via).
const (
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
	Order     []string
	First     map[string]int64
	NonNative map[string]bool
}

// Step folds one event into l (agent's loads only).
func (l *Loads) Step(e session.Event, agent string) {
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
	return Loads{Order: slices.Clone(l.Order), First: maps.Clone(l.First), NonNative: maps.Clone(l.NonNative)}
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
	have := map[string]bool{}
	for _, n := range LoadedIn(ss, agent) {
		have[n] = true
	}
	var add []string
	for _, n := range names {
		if !have[n] {
			have[n] = true
			add = append(add, n)
		}
	}
	if len(add) == 0 {
		return nil, nil
	}
	_, err := ss.Append(TypeToolsLoaded, agent, LoadedData{Names: add, Via: via})
	return add, err
}
