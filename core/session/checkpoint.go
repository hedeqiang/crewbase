package session

// A checkpoint lives on the event that commits its transition, so a
// restart cannot observe a successful action and a stale separate marker.
// Older logs without Phase can still be replayed by event type.
func (e Event) TaskPhase() string {
	switch e.Type {
	case TypeInputQueued:
		return "queued"
	case TypeInputClaimed:
		return "claimed"
	case TypeInputCancelled:
		return "cancelled"
	case TypeTurnStart, TypeStepStart:
		return "running"
	case TypeToolCall:
		return "tool_pending"
	case TypeToolResult:
		var r struct{ Parked bool }
		if e.Decode(&r) == nil && r.Parked {
			return "waiting_approval"
		}
		return "tool_completed"
	case TypeApprovalAsked:
		var req struct{ Category string }
		if e.Decode(&req) == nil && req.Category == "question" {
			return "waiting_user"
		}
		return "waiting_approval"
	case TypeApprovalDecided:
		return "running"
	case TypeAssistantMessage:
		return "responding"
	case TypeTurnEnd:
		var end struct{ Status string }
		if e.Decode(&end) == nil {
			return end.Status
		}
	}
	return ""
}
