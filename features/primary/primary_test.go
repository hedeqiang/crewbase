package primary

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestMatchRespectsAccessSkillLoadAndHistory(t *testing.T) {
	roster := []Worker{
		{ID: "denied", Role: "data", Score: 20},
		{ID: "busy", Role: "data", Allowed: true, Busy: true, Score: 20},
		{ID: "paused", Role: "data", Allowed: true, Paused: true, Score: 20},
		{ID: "analyst", Role: "数据", Allowed: true},
		{ID: "preferred", Role: "统计", Allowed: true, Score: 4},
		{ID: "expert", Skills: []string{"sheet-helper"}, Allowed: true},
	}
	if got := choose("分析数据", roster, nil); got != "preferred" {
		t.Fatal(got)
	}
	if got := choose("分析数据", roster, map[string]bool{"preferred": true}); got != "analyst" {
		t.Fatal(got)
	}
	if got := choose("use sheet-helper", roster, nil); got != "expert" {
		t.Fatal(got)
	}
	if got := choose("translate a poem", roster, nil); got != "" {
		t.Fatal("expected temporary", got)
	}
}

func TestSettingsAndAtomicUpdate(t *testing.T) {
	s := &Service{path: filepath.Join(t.TempDir(), "state")}
	for _, v := range []Settings{{Parallel: 4}, {Parallel: 0}, {Parallel: 2, Hour: 24}, {Parallel: 2, TokenLimit: -1}} {
		if _, err := s.update(action{Action: "settings", Settings: v}); err == nil {
			t.Fatal("accepted invalid settings", v)
		}
	}
	if err := s.change(func(d *state) error {
		d.Settings = Settings{Parallel: 1, TokenLimit: 42}
		d.Usage.Tokens = 42
		d.Grants["a"] = "old"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !exhausted(s.snapshot()) {
		t.Fatal("limit not enforced")
	}
	_ = s.change(func(d *state) error { d.Grants["a"] = "new"; return errors.New("cancel") })
	if s.snapshot().Grants["a"] != "old" {
		t.Fatal("failed write became visible")
	}
	s.data.Usage.Day = "yesterday"
	if exhausted(s.snapshot()) {
		t.Fatal("no daily reset")
	}
	if err := s.record(Job{ID: "one", Status: "completed"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.update(action{Action: "rate", ID: "one", Rating: 1}); err != nil {
		t.Fatal(err)
	}
	if err := s.record(Job{ID: "one", Status: "completed"}); err != nil {
		t.Fatal(err)
	}
	if s.snapshot().Jobs[0].Rating != 1 {
		t.Fatal("update clobbered owner feedback")
	}
}

func TestGroupChecksAndOverview(t *testing.T) {
	if !groupTask(assignment{Checks: []string{"answer:hello", "json:field"}}) || groupTask(assignment{Write: true}) {
		t.Fatal("wrong group policy")
	}
	for _, bad := range []string{"tool:x", "file:secret", "test:echo hello", "answer", " unknown"} {
		if groupTask(assignment{Checks: []string{"answer:ok", bad}}) {
			t.Fatal(bad)
		}
	}
	s := &Service{data: state{Jobs: []Job{{Session: "a", Title: "private", Step: "alpha", Status: "completed"}, {Session: "b", Step: "beta"}}}}
	if got := s.groupDigest("a"); got != `[{"step":"alpha","status":"completed","reviewed":false}]` {
		t.Fatal(got)
	}
	if got := s.groupDigest("c"); got != "[]" {
		t.Fatal(got)
	}
}
