package subagent

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"

	"github.com/hedeqiang/crewbase/capabilities/subagent"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
)

// Only direct human-facing delegations have an independently reviewable
// brief. A board ID alone cannot identify one of several parallel attempts.
func reviewBinding(agents *agent.Registry, call tools.Call, target string) *subagent.RevisionContext {
	ss := call.Session
	if ss == nil || call.ID == "" {
		return nil
	}
	switch ss.Meta().Kind {
	case "agent", "channel":
	default:
		return nil
	}
	parent, ok := agents.Get(call.Agent)
	if !ok || parent.Spec().Ephemeral {
		return nil
	}
	scope := revisionScope(agents, parent, ss, target)
	if scope == "" {
		return nil
	}
	for e := range ss.Backward() {
		if e.Type != session.TypeToolCall || e.Agent != call.Agent {
			continue
		}
		var tc session.ToolCallData
		if e.Decode(&tc) == nil && tc.Call.Name == "delegate" && tc.Call.ID == call.ID {
			return &subagent.RevisionContext{BriefSeq: e.Seq, Scope: scope}
		}
	}
	return nil
}

func revisionScope(agents *agent.Registry, parent *agent.Agent, ss *session.Session, target string) string {
	audience := agents.ConversationScope(parent.ID(), ss.ID())
	if audience == "" {
		return ""
	}
	key := []any{audience, parent.Workspace()}
	if target != "" {
		child, ok := agents.Get(target)
		if !ok {
			return ""
		}
		spec := child.Spec()
		key = append(key, target, spec.Created, spec.TeamID(), spec.Owner, child.Workspace())
	}
	b, _ := json.Marshal(key)
	return fmt.Sprintf("%x", sha256.Sum256(b))
}
