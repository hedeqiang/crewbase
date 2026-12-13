package lark

import (
	"context"
	"encoding/json"
	"time"
)

// EventChecks is an on-demand check of the CLI app's console setup. It
// does not open a WebSocket, read messages or change any subscriptions.
type EventChecks struct {
	Messages string `json:"messages"`
	Cards    string `json:"cards"`
}

func (s *Service) checkEvents(ctx context.Context) *EventChecks {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	check := func(key string) string {
		r, err := s.run(ctx, []string{"event", "consume", key, "--as", "bot", "--dry-run"}, "", "")
		if err != nil || r.ExitCode != 0 {
			return "unknown"
		}
		return eventDecision(key, r.Stdout)
	}
	return &EventChecks{Messages: check("im.message.receive_v1"), Cards: check("card.action.trigger")}
}

// Ignore diagnostic details, which can contain identifiers and URLs.
// Only call a subscription missing if the CLI explicitly identifies it.
func eventDecision(key, raw string) string {
	var result struct {
		OK   bool `json:"ok"`
		Dry  bool `json:"dry_run"`
		Data struct {
			Decision struct {
				Key      string                          `json:"event_key"`
				Identity string                          `json:"identity"`
				Status   string                          `json:"status"`
				Checks   []struct{ Name, Status string } `json:"preconditions"`
			} `json:"decision"`
		} `json:"data"`
	}
	if json.Unmarshal([]byte(raw), &result) != nil || !result.OK || !result.Dry {
		return "unknown"
	}
	d := result.Data.Decision
	if d.Key != key || d.Identity != "bot" {
		return "unknown"
	}
	for _, c := range d.Checks {
		if c.Name == "console_event_published" && c.Status == "blocked" {
			return "missing"
		}
	}
	switch d.Status {
	case "ready", "blocked":
		return d.Status
	default:
		return "unknown"
	}
}
