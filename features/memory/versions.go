package memory

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"time"

	"github.com/hedeqiang/crewbase/features/audit"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/kernel"
)

// Bind a revision to the exact dated line in the current owner and team.
// An external rewrite or a moved line ends the chain conservatively.
func fingerprint(line int, raw string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%d\n%s", line, raw))))
}

func revision(m memLine, text string, team bool) map[string]any {
	data := map[string]any{"before": m.text, "after": text, "oldKey": fingerprint(m.line, m.raw)}
	if text != "" {
		data["newKey"] = fingerprint(m.line, replaceText(m, text, team))
	}
	return data
}

type version struct {
	Time time.Time `json:"time"`
	Text string    `json:"text"`
}

// Use the existing audit trail on demand. Never search other entries by
// matching preference text. Deleted entries have no history endpoint.
func (p *panel) versions(r *gateway.Request, x change) (any, error) {
	log, ok := kernel.Lookup[*audit.Service](p.c, audit.ServiceKey)
	out := []version{}
	if !ok {
		return out, nil
	}
	var current string
	var since time.Time
	switch x.Kind {
	case KindMemory:
		a, err := p.agent(x.Agent)
		if err != nil {
			return nil, err
		}
		current = a.Memory()
		since = a.Spec().Created
	case KindTeam:
		ts := p.teams()
		if ts == nil || !ts.Exists(x.Team) {
			return nil, gateway.NotFound()
		}
		current = ts.Memory(x.Team)
	default:
		return nil, gateway.NotFound()
	}
	found := false
	for _, m := range parseLines(current, x.Kind == KindTeam) {
		if m.line == x.Line && m.raw == x.Raw {
			found = true
			break
		}
	}
	if !found {
		return nil, gateway.Conflict("memory changed, please refresh")
	}
	records, err := log.Log().Query(since, time.Time{}, "memory/", 0)
	if err != nil {
		return nil, err
	}
	key := fingerprint(x.Line, x.Raw)
	for i := len(records) - 1; i >= 0 && len(out) < 10; i-- {
		rec := records[i]
		if rec.Type != AuditEdited && rec.Type != AuditFlagged && rec.Type != AuditDeleted {
			continue
		}
		var data struct{ Kind, Team, OldKey, NewKey, Before string }
		if json.Unmarshal(rec.Data, &data) != nil || data.Kind != x.Kind || rec.Agent != x.Agent || data.Team != x.Team {
			continue
		}
		if data.OldKey == key && data.NewKey != key {
			break
		}
		if data.NewKey != key || data.Before == "" || data.OldKey == "" || data.OldKey == key {
			continue
		}
		out = append(out, version{Time: rec.Time, Text: data.Before})
		key = data.OldKey
	}
	return out, nil
}
