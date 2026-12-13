package schedule

import (
	"context"
	"encoding/json"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/kernel"
)

func TestMissedRestart(t *testing.T) {
	for _, p := range []MissPolicy{"", Skip, Ask, Latest} {
		t.Run(string(p), func(t *testing.T) {
			h := kernel.NewHost(nil)
			defer h.Close()
			c := h.Root()
			dir := t.TempDir()
			clk := &clock{t: time.Date(2026, 12, 1, 8, 30, 0, 0, time.FixedZone("UTC+8", 8*3600))}
			var count atomic.Int32
			var scheduled time.Time
			load := func() *Service {
				s, err := New(c, dir, clk.now)
				if err != nil {
					t.Fatal(err)
				}
				s.Handle(c, "test", func(_ context.Context, f Firing) error { count.Add(1); scheduled = f.Scheduled; return nil })
				return s
			}
			s := load()
			j, err := s.Add(Job{Owner: "test", Spec: "daily 09:00", MissPolicy: p})
			if err != nil {
				t.Fatal(err)
			}
			clk.add(73 * time.Hour)
			s = load()
			s.Tick(t.Context())
			s = load()
			s.Tick(t.Context())
			got, _ := s.Get(j.ID)
			want := clk.now().Add(-30 * time.Minute)
			if got.Miss == nil || !got.Miss.At.Equal(want) || !got.NextFire.Equal(want.Add(24*time.Hour)) {
				t.Fatal(got)
			}
			if p != Latest && count.Load() != 0 {
				t.Fatal("unexpected replay")
			}
			if p == Ask {
				var wins atomic.Int32
				var wg sync.WaitGroup
				for range 10 {
					wg.Go(func() {
						if s.Resolve(t.Context(), j.ID, got.Miss.Token, true) == nil {
							wins.Add(1)
						}
					})
				}
				wg.Wait()
				if wins.Load() != 1 {
					t.Fatal(wins.Load())
				}
			}
			s = load()
			s.Tick(t.Context())
			if p == Latest || p == Ask {
				if count.Load() != 1 || !scheduled.Equal(want) {
					t.Fatal(count.Load(), scheduled)
				}
			} else if got.Miss.State != "skipped" {
				t.Fatal(got.Miss)
			}
		})
	}
}

func TestMissDecisionFailures(t *testing.T) {
	h := kernel.NewHost(nil)
	defer h.Close()
	clk := &clock{t: time.Now().Truncate(time.Second)}
	s, _ := New(h.Root(), t.TempDir(), clk.now)
	calls := 0
	s.Handle(h.Root(), "test", func(context.Context, Firing) error { calls++; return nil })
	if _, err := s.Add(Job{Owner: "test", Spec: "weekly x 09:00"}); err == nil {
		t.Fatal("short weekday")
	}
	if _, err := s.Add(Job{Owner: "test", Spec: "every 1m", MissPolicy: "other"}); err == nil {
		t.Fatal("invalid policy")
	}
	j, _ := s.Add(Job{Owner: "test", Spec: "every 5m", MissPolicy: Ask})
	clk.add(22 * time.Minute)
	s.Tick(t.Context())
	got, _ := s.Get(j.ID)
	if got.Miss == nil || !got.Miss.At.Equal(clk.now().Add(-2*time.Minute)) {
		t.Fatal(got)
	}
	token := got.Miss.Token
	path := s.path
	s.path = filepath.Join(path, "invalid")
	if s.Resolve(t.Context(), j.ID, token, true) == nil || calls != 0 {
		t.Fatal("unpersisted replay")
	}
	s.path = path
	if err := s.Resolve(t.Context(), j.ID, token, false); err != nil {
		t.Fatal(err)
	}
	clk.add(10 * time.Minute)
	s.Tick(t.Context())
	got, _ = s.Get(j.ID)
	if s.Resolve(t.Context(), j.ID, token, true) == nil {
		t.Fatal("stale")
	}
	clk.add(5 * time.Minute)
	if s.Resolve(t.Context(), j.ID, got.Miss.Token, true) == nil {
		t.Fatal("expired")
	}
	s.Tick(t.Context())
	if calls != 1 {
		t.Fatal(calls)
	}
	clk.add(10 * time.Minute)
	s.Tick(t.Context())
	got, _ = s.Get(j.ID)
	s.Update(j.ID, func(x *Job) { x.Enabled = false })
	if s.Resolve(t.Context(), j.ID, got.Miss.Token, true) == nil {
		t.Fatal("disabled")
	}
}

func TestPayloadUpgradePreservesPendingDecision(t *testing.T) {
	h := kernel.NewHost(nil)
	defer h.Close()
	clk := &clock{t: time.Now().Truncate(time.Second)}
	dir := t.TempDir()
	s, err := New(h.Root(), dir, clk.now)
	if err != nil {
		t.Fatal(err)
	}
	s.Handle(h.Root(), "test", func(context.Context, Firing) error { return nil })
	j, err := s.Add(Job{Owner: "test", Spec: "every 5m", MissPolicy: Ask, Payload: json.RawMessage("{}")})
	if err != nil {
		t.Fatal(err)
	}
	clk.add(time.Hour)
	s.Tick(t.Context())
	before, _ := s.Get(j.ID)
	if before.Miss == nil || before.Miss.Token == "" {
		t.Fatal(before)
	}
	upgrade := func(json.RawMessage) json.RawMessage { return json.RawMessage(`{"bound":true}`) }
	if err := s.MigratePayload("test", upgrade); err != nil {
		t.Fatal(err)
	}
	s, err = New(h.Root(), dir, clk.now)
	if err != nil {
		t.Fatal(err)
	}
	after, _ := s.Get(j.ID)
	var v struct{ Bound bool }
	if json.Unmarshal(after.Payload, &v) != nil || !v.Bound || !before.NextFire.Equal(after.NextFire) || after.Miss == nil || before.Miss.Token != after.Miss.Token {
		t.Fatal(after)
	}
}
