package brief

import "time"

// Schedule is attached to a verified query, never to an arbitrary prompt.
// A missed firing may catch up until midnight in the same reporting zone.
type Schedule struct {
	At       string `json:"at"`
	Weekdays bool   `json:"weekdays,omitempty"`
}

var beijing = time.FixedZone("UTC+8", 8*3600)

func Date(now time.Time) string { return now.In(beijing).Format(time.DateOnly) }

func (s Schedule) Valid() bool {
	t, err := time.Parse("15:04", s.At)
	return err == nil && t.Format("15:04") == s.At
}

func (s Schedule) Due(now time.Time) bool {
	t := now.In(beijing)
	return s.Valid() && (!s.Weekdays || t.Weekday() != time.Saturday && t.Weekday() != time.Sunday) && t.Format("15:04") >= s.At
}

type Planner interface {
	DueBriefs(gateway, agent string, now time.Time) []Scope
}
