package brief

import (
	"strings"
	"testing"
	"time"
)

func TestFacts(t *testing.T) {
	now := time.Date(2026, 12, 12, 16, 0, 0, 0, time.UTC)
	prev := Day{"2026-12-11", 180, 200}
	curr := Day{"2026-12-12", 170, 200}
	for _, tc := range []struct {
		days []Day
		want string
	}{
		{[]Day{curr, prev}, "下降 5.00 个百分点"},
		{[]Day{prev, {curr.Date, 90, 100}}, "持平"},
		{[]Day{{prev.Date, 1, 3}, {curr.Date, 2, 3}}, "上升 33.33 个百分点"},
		{[]Day{{prev.Date, 0, 100}, {curr.Date, 1, 100000}}, "上升 不足 0.01"},
		{nil, ""}, {[]Day{curr}, ""}, {[]Day{prev, prev}, ""},
		{[]Day{prev, {"2026-12-10", 10, 100}}, ""},
		{[]Day{prev, {curr.Date, 0, 0}}, ""}, {[]Day{prev, {curr.Date, 11, 10}}, ""},
		{[]Day{prev, {curr.Date, -1, 10}}, ""},
	} {
		got, err := Facts("支付成功率", tc.days, now)
		if tc.want == "" {
			if err != ErrData || got != "" {
				t.Errorf("invalid rows accepted: %v", tc.days)
			}
		} else if err != nil || !strings.Contains(got, tc.want) {
			t.Errorf("%v: %s %v", tc.days, got, err)
		}
	}
}

func TestBeijingSchedule(t *testing.T) {
	monday := time.Date(2026, 12, 14, 1, 0, 0, 0, time.UTC)
	s := Schedule{At: "09:00", Weekdays: true}
	if s.Due(monday.Add(-time.Second)) || !s.Due(monday) || !s.Due(monday.Add(14*time.Hour)) || s.Due(monday.Add(15*time.Hour)) || s.Due(monday.Add(-24*time.Hour)) {
		t.Fatal("incorrect Beijing cutoff or weekday")
	}
	s.Weekdays = false
	if !s.Due(monday.Add(-24 * time.Hour)) {
		t.Fatal("Sunday omitted")
	}
	for _, bad := range []string{"", "9:00", "24:00", "23:60", "09:00:00"} {
		if (Schedule{At: bad}).Valid() {
			t.Fatal(bad)
		}
	}
}
