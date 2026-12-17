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
	want := time.Date(2026, 3, 8, 3, 0, 0, 0, ny)
	if len(fired) != 1 || !fired[0].Equal(want) {
		t.Errorf("daily 02:30 fired at %v, want only %s", fired, want)
	}
	sp, err := Parse("daily 02:30")
	if err != nil {
		t.Fatal(err)
	}
	if got := sp.Next(start.Add(105 * time.Minute)); !got.Equal(want) {
		t.Errorf("starting at 01:45: got %s, want %s", got, want)
	}
}

func TestDSTHalfHourGap(t *testing.T) {
	loc, err := time.LoadLocation("Australia/Lord_Howe")
	if err != nil {
		t.Skip(err)
	}
	// 02:00 jumps to 02:30, not the start of the next hour.
	sp, err := Parse("daily 02:15")
	if err != nil {
		t.Fatal(err)
	}
	want := time.Date(2026, 10, 4, 2, 30, 0, 0, loc)
	if got := sp.Next(want.Add(-time.Minute)); !got.Equal(want) {
		t.Errorf("got %s, want %s", got, want)
	}
}

func TestRestartRepairsOnlyEarlySpringDeadline(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip(err)
	}
	dir := t.TempDir()
	early := time.Date(2026, 3, 8, 1, 30, 0, 0, ny)
	want := time.Date(2026, 3, 8, 3, 0, 0, 0, ny)
	clk := &clock{t: early.Add(-time.Hour)}
	s, err := New(nil, dir, clk.now)
	if err != nil {
		t.Fatal(err)
	}
	for _, spec := range []string{"daily 02:30", "daily 01:30", "every 1h", "at " + early.Format(time.RFC3339)} {
		j, err := s.Add(Job{Owner: "test", Spec: spec})
		if err != nil {
			t.Fatal(err)
		}
		s.jobs[j.ID].NextFire = early // old scheduler persisted 01:30 for 02:30 too
	}
	if err := s.saveLocked(); err != nil {
		t.Fatal(err)
	}
	clk.add(75 * time.Minute) // restart between the incorrect and actual deadlines
	s, err = New(nil, dir, clk.now)
	if err != nil {
		t.Fatal(err)
	}
	for _, j := range s.List("test") {
		expected := early
		if j.Spec == "daily 02:30" {
			expected = want
		}
		if !j.NextFire.Equal(expected) || j.overdue != expected.Before(clk.now()) {
			t.Fatalf("%s: got %s, overdue=%t, want %s", j.Spec, j.NextFire, j.overdue, expected)
		}
	}
}

func TestMissedCronAcrossDST(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip(err)
	}
	spring := time.Date(2026, 3, 8, 3, 0, 0, 0, ny)
	first := time.Date(2026, 11, 1, 5, 30, 0, 0, time.UTC).In(ny)
	second := first.Add(time.Hour)
	for _, tc := range []struct {
		spec      string
		now, want time.Time
	}{
		{"daily 02:30", spring.Add(10 * time.Minute), spring},
		{"daily 01:30", second.Add(-10 * time.Minute), first},
		{"daily 01:30", second.Add(10 * time.Minute), first},
		{"30 * * * *", second.Add(10 * time.Minute), second},
	} {
		sp, err := Parse(tc.spec)
		if err != nil {
			t.Fatal(err)
		}
		overdue := sp.Next(tc.now.AddDate(0, 0, -2))
		if got := sp.latest(overdue, tc.now); !got.Equal(tc.want) {
			t.Errorf("%s missed as of %s: got %s, want %s", tc.spec, tc.now, got, tc.want)
		}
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
