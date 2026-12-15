package schedule

import (
	"context"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/kernel"
)

func countFires(t *testing.T, spec string, start, end time.Time, step time.Duration) []time.Time {
	h := kernel.NewHost(nil)
	defer h.Close()
	clk := &clock{t: start}
	s, err := New(h.Root(), "", clk.now)
	if err != nil {
		t.Fatal(err)
	}
	var fired []time.Time
	s.Handle(h.Root(), "x", func(_ context.Context, f Firing) error {
		fired = append(fired, f.Scheduled)
		return nil
	})
	if _, err := s.Add(Job{Owner: "x", Spec: spec}); err != nil {
		t.Fatal(err)
	}
	for clk.now().Before(end) {
		clk.add(step)
		s.Tick(context.Background())
	}
	return fired
}

func TestDSTFallBackFiresOnce(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip(err)
	}
	// 2026-11-01: 02:00 EDT -> 01:00 EST, so 01:30 happens twice.
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, ny)
	fired := countFires(t, "daily 01:30", start, start.Add(5*time.Hour), 10*time.Second)
	for _, f := range fired {
		t.Logf("fired at %s (%s UTC)", f, f.UTC())
	}
	if len(fired) != 1 {
		t.Errorf("daily 01:30 fired %d times on the fall-back day, want 1", len(fired))
	}
}

func TestDSTSpringForwardStillFires(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip(err)
	}
	// 2026-03-08: 02:00 EST -> 03:00 EDT, 02:30 never exists.
	start := time.Date(2026, 3, 8, 0, 0, 0, 0, ny)
	fired := countFires(t, "daily 02:30", start, time.Date(2026, 3, 8, 23, 0, 0, 0, ny), 10*time.Second)
	for _, f := range fired {
		t.Logf("fired at %s", f)
	}
	if len(fired) != 1 {
		t.Errorf("daily 02:30 fired %d times on 2026-03-08, want 1 (cron runs it at 03:00)", len(fired))
	}
}

func TestShortRestartAcrossDueTimeStillFires(t *testing.T) {
	h := kernel.NewHost(nil)
	defer h.Close()
	dir := t.TempDir()
	clk := &clock{t: time.Date(2026, 12, 1, 8, 59, 58, 0, time.UTC)}
	fired := 0
	load := func() *Service {
		s, err := New(h.Root(), dir, clk.now)
		if err != nil {
			t.Fatal(err)
		}
		s.Handle(h.Root(), "x", func(context.Context, Firing) error { fired++; return nil })
		return s
	}
	s := load()
	j, _ := s.Add(Job{Owner: "x", Spec: "daily 09:00"})
	// process stops at 08:59:58 and is back 5 seconds later
	clk.add(5 * time.Second)
	s = load()
	s.Tick(context.Background())
	got, _ := s.Get(j.ID)
	t.Logf("fired=%d miss=%+v next=%s", fired, got.Miss, got.NextFire)
	if fired != 1 {
		t.Errorf("a 5s restart across 09:00 skipped the run (a 59s-late tick would not)")
	}
}

// A spec for every hour follows real time: the hour that happens twice
// when the clock is set back runs twice.
func TestEveryHourSpecFollowsRealTimeAcrossFallBack(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip(err)
	}
	sp, err := Parse("30 * * * *")
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 11, 1, 0, 0, 0, 0, ny)
	n := 0
	for at = sp.Next(at); at.Before(time.Date(2026, 11, 1, 3, 0, 0, 0, ny)); at = sp.Next(at) {
		n++
	}
	if n != 4 { // 00:30, 01:30 EDT, 01:30 EST, 02:30
		t.Fatalf("fired %d times, want 4", n)
	}
}
