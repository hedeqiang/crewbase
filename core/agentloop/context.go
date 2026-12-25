package agentloop

import (
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
)

// What a request takes of the model's context. The loop's compaction
// trigger and the context meter (features/compaction) both count it this
// way, so the meter shows what the loop acts on.

// ChatTools are the tools a's requests offer out of ts: none for a blank
// chat (a plain conversation), ts for agents.
func ChatTools(a *agent.Agent, ts []llm.ToolSchema) []llm.ToolSchema {
	if a.IsChat() {
		return nil
	}
	return ts
}

// ToolSchemas are the tool schemas a's requests in a session of kind
// carry (what the loop's build sends).
func ToolSchemas(r *tools.Registry, a *agent.Agent, kind string) []llm.ToolSchema {
	return ChatTools(a, r.SchemasFor(a.ID(), kind))
}

// EstimateContext estimates the context req takes (llm.EstimateRequest).
func EstimateContext(req llm.Request) int { return llm.EstimateRequest(req) }

// ContextDefaultsKey publishes the active loop's sizing defaults so usage
// displays the same policy even when a deployment customizes the loop.
const ContextDefaultsKey = "agentloop-context-defaults"

type ContextDefaults struct {
	CompactThreshold float64
	Window           int
}

// ToolPlannerKey is the service key of the ToolPlanner (the agent loop).
const ToolPlannerKey = "agentloop-tools"

// ToolPlanner reports the tool definitions the next request of an agent in
// a session would carry (core + loaded on the generic tool-search path;
// deferred ones marked on the native path, which take no context room).
type ToolPlanner interface {
	PlannedTools(a *agent.Agent, ss *session.Session, ad llm.Adapter, model string, window int) []llm.ToolSchema
}

// RecordedRequest is a model request as it was sent (see SentRequests).
type RecordedRequest struct {
	// Only in-memory requests without hidden additions or native tools
	// can be considered for a same-model checkpoint.
	ReusablePrefix bool `json:"-"`
	// System is the system prompt, block by block as sent.
	System []RecordedBlock `json:"system"`
	// ExtraTools contains only definitions added by request middleware.
	ExtraTools []llm.ToolSchema `json:"-"`
	// Tools are the tool definitions sent.
	Tools    []llm.ToolSchema `json:"tools"`
	Messages []llm.Message    `json:"messages"`
}

// RecordedBlock is one system prompt block of a recorded request.
type RecordedBlock struct {
	Name string `json:"name,omitempty"`
	Text string `json:"text"`
}

// PlannedTools implements ToolPlanner.
func (l *loop) PlannedTools(a *agent.Agent, ss *session.Session, ad llm.Adapter, model string, window int) []llm.ToolSchema {
	return ChatTools(a, l.planTools(a, ss, ad, model, window).Tools)
}

// ToolPreview returns both schemas and the generic discovery instructions,
// without updating the agent's callable offers. A nil history uses the live
// plan; a non-nil history allows projecting a proposed compaction.
type ToolPreview interface {
	PreviewTools(a *agent.Agent, ss *session.Session, ad llm.Adapter, model string, window int, history []session.Event) ([]llm.ToolSchema, string)
}

func (l *loop) PreviewTools(a *agent.Agent, ss *session.Session, ad llm.Adapter, model string, window int, history []session.Event) ([]llm.ToolSchema, string) {
	p := l.planToolsWith(a, ss, ad, model, window, history)
	return ChatTools(a, p.Tools), p.Section
}

// SkillRestorer adds still-valid skills from an active compacted turn to a
// private message snapshot. It does not modify session history.
type SkillRestorer interface {
	RestoreSkills(*agent.Agent, *session.Session, []session.Event, []llm.Message, int)
}
