package schedule

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/kernel"
)

func TestParseAndNext(t *testing.T) {
	base := time.Date(2026, 11, 14, 8, 59, 30, 0, time.UTC) // Saturday
	cases := []struct {
		spec string
		want time.Time
	}{
		{"*/15 * * * *", time.Date(2026, 11, 14, 9, 0, 0, 0, time.UTC)},
		{"daily 09:30", time.Date(2026, 11, 14, 9, 30, 0, 0, time.UTC)},
		{"daily 08:00", time.Date(2026, 11, 15, 8, 0, 0, 0, time.UTC)},
		{"weekly mon 09:00", time.Date(2026, 11, 16, 9, 0, 0, 0, time.UTC)},
		{"0 9 1 * *", time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)},
		{"30 8-10/2 * * 1-5", time.Date(2026, 11, 16, 8, 30, 0, 0, time.UTC)},
		{"every 5m", base.Add(5 * time.Minute).Truncate(time.Second)},
	}
	for _, c := range cases {
		s, err := Parse(c.spec)
		if err != nil {
			t.Fatalf("%s: %v", c.spec, err)
		}
		if got := s.Next(base); !got.Equal(c.want) {
			t.Errorf("%s: got %s want %s", c.spec, got, c.want)
		}
	}
	for _, bad := range []string{"every 10s", "61 * * * *", "* * *", "daily 25:00", "weekly xyz 09:00", ""} {
		if _, err := Parse(bad); err == nil {
			t.Errorf("%q should fail", bad)
		}
	}
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func TestFiringPersistenceAndIdempotency(t *testing.T) {
	dir := t.TempDir()
	h := kernel.NewHost(nil)
	defer h.Close()
	clk := &clock{t: time.Date(2026, 11, 14, 8, 0, 0, 0, time.UTC)}
	s, err := New(h.Root(), dir, clk.now)
	if err != nil {
		t.Fatal(err)
	}
	var fired []string
	s.Handle(h.Root(), "routine", func(_ context.Context, f Firing) error {
		fired = append(fired, f.Key)
		return nil
	})
	j, err := s.Add(Job{Owner: "routine", Name: "watch", Spec: "every 1m"})
	if err != nil {
		t.Fatal(err)
	}
	s.Tick(context.Background())
	if len(fired) != 0 {
		t.Fatal("fired too early")
	}
	clk.add(61 * time.Second)
	s.Tick(context.Background())
	s.Tick(context.Background()) // same instant: no double fire
	if len(fired) != 1 {
		t.Fatalf("fired %d", len(fired))
	}
	clk.add(61 * time.Second)
	s.Tick(context.Background())
	if len(fired) != 2 || fired[0] == fired[1] {
		t.Fatalf("%v", fired)
	}

	// reload: the job and its last key survive; nothing replays
	s2, err := New(h.Root(), dir, clk.now)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := s2.Get(j.ID)
	if !ok || got.Fires != 2 || got.LastKey != fired[1] {
		t.Fatalf("%+v", got)
	}

	// manual trigger with an idempotency key is delivered once
	s.Trigger(context.Background(), j.ID, "abc", nil)
	s.Trigger(context.Background(), j.ID, "abc", nil)
	if len(fired) != 3 {
		t.Fatalf("idempotent trigger fired %d", len(fired))
	}
	// disabled jobs do not fire
	s.Update(j.ID, func(x *Job) { x.Enabled = false })
	clk.add(10 * time.Minute)
	s.Tick(context.Background())
	if len(fired) != 3 {
		t.Fatal("disabled job fired")
	}
}

func TestWebhookSecret(t *testing.T) {
	h := kernel.NewHost(nil)
	defer h.Close()
	s, _ := New(h.Root(), "", nil)
	j, err := s.Add(Job{Owner: "routine", Spec: "webhook"})
	if err != nil || j.Secret == "" {
		t.Fatal(j, err)
	}
	if !s.CheckSecret(j.ID, j.Secret) || s.CheckSecret(j.ID, "nope") || s.CheckSecret("other", j.Secret) {
		t.Fatal("secret check")
	}
	if view, ok := s.Get(j.ID); !ok || view.Secret != "" || s.List("routine")[0].Secret != "" {
		t.Fatal("stored webhook secret exposed in read API")
	}
	key, ok := s.authenticate(t.Context(), j.ID, j.Secret)
	if !ok {
		t.Fatal("initial authentication failed")
	}
	if _, err := s.Update(j.ID, func(j *Job) { j.Spec = "every 1h" }); err != nil {
		t.Fatal(err)
	}
	replaced, err := s.Update(j.ID, func(j *Job) { j.Spec = "webhook" })
	if err != nil || !s.CheckSecret(j.ID, replaced.Secret) || s.CheckSecret(j.ID, j.Secret) {
		t.Fatal("failed to rotate webhook", err)
	}
	s.Handle(h.Root(), "routine", func(ctx context.Context, f Firing) error {
		t.Fatal("stale request reached new hook")
		return nil
	})
	if err := s.trigger(t.Context(), j.ID, "stale", nil, &key); err == nil {
		t.Fatal("accepted a request authenticated before rotation")
	}
}

func TestWebhookDedupAfterRestart(t *testing.T) {
	h := kernel.NewHost(nil)
	defer h.Close()
	dir := t.TempDir()
	clk := &clock{t: time.Now().UTC()}
	var keys []string
	load := func() *Service {
		s, err := New(h.Root(), dir, clk.now)
		if err != nil {
			t.Fatal(err)
		}
		s.Handle(h.Root(), "test", func(ctx context.Context, f Firing) error { keys = append(keys, f.Key); return nil })
		return s
	}
	s := load()
	j, err := s.Add(Job{Owner: "test", Spec: "webhook"})
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"A", "B", "A"} {
		if err := s.Trigger(t.Context(), j.ID, k, nil); err != nil {
			t.Fatal(err)
		}
	}
	if len(keys) != 2 {
		t.Fatal(keys)
	}
	s = load()
	if err := s.Trigger(t.Context(), j.ID, "A", nil); err != nil {
		t.Fatal(err)
	}
	if len(keys) != 2 {
		t.Errorf("redelivery after restart: %v", keys)
	}
	// A failed claim must not suppress the next attempt.
	path := s.path
	s.path = filepath.Join(path, "invalid")
	if s.Trigger(t.Context(), j.ID, "C", nil) == nil || len(keys) != 2 {
		t.Fatal("delivered without persisting the key")
	}
	s.path = path
	if err := s.Trigger(t.Context(), j.ID, "C", nil); err != nil || len(keys) != 3 {
		t.Fatal("failed to retry", err, keys)
	}
	clk.add(25 * time.Hour)
	s = load()
	if err := s.Trigger(t.Context(), j.ID, "C", nil); err != nil || len(keys) != 4 {
		t.Fatal("expired key still blocked", err, keys)
	}
}

func TestCronSundayRange(t *testing.T) {
	sunday := time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)
	for days, gap := range map[string]int{"5-7": 5, "1-7": 1, "5-7/2": 5, "7": 7, "0": 7, "*/7": 7} {
		sp, err := Parse("0 9 * * " + days)
		if err != nil {
			t.Error(days, err)
			continue
		}
		if !sp.Next(sunday.Add(-time.Minute)).Equal(sunday) || !sp.Next(sunday).Equal(sunday.AddDate(0, 0, gap)) {
			t.Errorf("wrong Sunday or following occurrence for %s", days)
		}
	}
	if _, err := Parse("0 9 * * 5-8"); err == nil {
		t.Fatal("accepted invalid weekday")
	}
}

func TestLateCronTickRespectsMinInterval(t *testing.T) {
	h := kernel.NewHost(nil)
	defer h.Close()
	clk := &clock{t: time.Date(2026, 12, 15, 8, 59, 0, 0, time.UTC)}
	s, _ := New(h.Root(), "", clk.now)
	var times []time.Time
	s.Handle(h.Root(), "test", func(context.Context, Firing) error { times = append(times, clk.now()); return nil })
	_, err := s.Add(Job{Owner: "test", Spec: "* * * * *"})
	if err != nil {
		t.Fatal(err)
	}
	clk.add(119 * time.Second)
	s.Tick(t.Context())
	clk.add(time.Second)
	s.Tick(t.Context())
	if len(times) != 1 {
		t.Fatalf("expected only the late delivery: %v", times)
	}
	clk.add(59 * time.Second)
	s.Tick(t.Context())
	if len(times) != 2 || times[1].Sub(times[0]) != MinInterval {
		t.Fatalf("expected the next delivery after one minute: %v", times)
	}
}

func TestParseErrorsNameTheForms(t *testing.T) {
	for _, bad := range []string{"every banana", "weekdays 09:30", "at tomorrow", "daily 9", "* * *"} {
		_, err := Parse(bad)
		if err == nil {
			t.Fatalf("%q should fail", bad)
		}
		msg := err.Error()
		if strings.Contains(msg, "time:") || strings.Contains(msg, "parsing time") || strings.Contains(msg, "2006-01-02") {
			t.Errorf("%q: Go internals in %q", bad, msg)
		}
		for _, form := range []string{"daily HH:MM", "weekly mon HH:MM", "every 30m", "cron", "webhook", "at "} {
			if !strings.Contains(msg, form) {
				t.Errorf("%q: %q does not offer %q", bad, msg, form)
			}
		}
	}
	if _, err := Parse("every banana"); !strings.Contains(err.Error(), `"banana"`) {
		t.Errorf("the wrong part is not named: %v", err)
	}
}

func TestAtWithoutZoneIsLocal(t *testing.T) {
	want := time.Date(2026, 12, 18, 9, 0, 0, 0, time.Local)
	for _, spec := range []string{"at 2026-12-18T09:00:00", "at 2026-12-18T09:00", "at 2026-12-18 09:00", "at 2026-12-18 09:00:00"} {
		sp, err := Parse(spec)
		if err != nil {
			t.Fatalf("%s: %v", spec, err)
		}
		if got := sp.Next(want.Add(-time.Hour)); !got.Equal(want) {
			t.Errorf("%s: got %s want %s", spec, got, want)
		}
	}
	sp, err := Parse("at 2026-12-18T09:00:00Z")
	if err != nil || !sp.Next(time.Time{}).Equal(time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)) {
		t.Fatal(sp, err)
	}
}
