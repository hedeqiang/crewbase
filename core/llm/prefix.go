package llm

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
)

// Append-only history, for providers that drop work when the start of a
// conversation changes (OpenAI's newer models drop the reasoning items
// that follow a changed prefix; guide "Keep the prefix unchanged").

// PrefixKeeper is optionally implemented by adapters whose requests for
// model should only ever grow at the end: the agent loop then derives
// the history append-only (a compaction summary where the compaction
// happened instead of in front of the kept turns, earlier tool results
// and images left as they were sent) and hands the request a Store and
// the system prompt's parts.
type PrefixKeeper interface {
	KeepsPrefix(model string) bool
}

// KeepsPrefix reports whether ad wants append-only history for model.
func KeepsPrefix(ad Adapter, model string) bool {
	pk, ok := ad.(PrefixKeeper)
	return ok && pk.KeepsPrefix(model)
}

// Store is state an adapter keeps for one agent's conversation in a
// session (kept with the session, so it survives a restart). Keys are the
// adapter's own; values are small JSON documents.
type Store interface {
	Load(key string) ([]byte, bool)
	Save(key string, value []byte) error
}

// SystemPart is one named part of Request.System, in order: the agent's
// prompt sections, then what was added to them. Joined with blank lines
// they are the system prompt.
type SystemPart struct {
	Name string `json:"name"`
	Text string `json:"text"`
}

// PromptCacheKey returns a stable, opaque routing key for an agent's
// conversation in a session: hex-encoded sha256(agentID + ":" + sessionID).
// Returns "" when either identifier is empty.
func PromptCacheKey(agentID, sessionID string) string {
	if agentID == "" || sessionID == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(agentID + ":" + sessionID))
	return hex.EncodeToString(sum[:])
}

// FormatReminders wraps non-empty reminders in a <system-reminder> block.
func FormatReminders(reminders []string) string {
	var clean []string
	for _, r := range reminders {
		if s := strings.TrimSpace(r); s != "" {
			clean = append(clean, s)
		}
	}
	if len(clean) == 0 {
		return ""
	}
	return "<system-reminder>\n" + strings.Join(clean, "\n\n") + "\n</system-reminder>"
}

// ApplyReminders appends a <system-reminder> tail block to messages without
// mutating the input slice or any message's Parts slice. When the final
// message has RoleUser, the reminder is appended as an additional text part on
// that message; otherwise a trailing RoleUser message is appended.
func ApplyReminders(messages []Message, reminders []string) []Message {
	block := FormatReminders(reminders)
	if block == "" {
		return messages
	}
	out := slices.Clone(messages)
	if n := len(out); n > 0 && out[n-1].Role == RoleUser {
		parts := slices.Clone(out[n-1].Parts)
		parts = append(parts, Part{Type: "text", Text: block})
		out[n-1].Parts = parts
		return out
	}
	return append(out, TextMessage(RoleUser, block))
}
