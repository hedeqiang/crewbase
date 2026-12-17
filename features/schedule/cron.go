package schedule

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Spec is a parsed trigger: a 5-field cron expression, "every <duration>",
// "daily HH:MM", "weekly <weekday> HH:MM" or "at <RFC3339>".
type Spec struct {
	raw   string
	every time.Duration
	at    time.Time
	cron  *cron
}

func (s Spec) String() string { return s.raw }

// MinInterval is the smallest allowed gap between two firings.
const MinInterval = 60 * time.Second

// Parse parses a trigger spec.
func Parse(raw string) (Spec, error) {
	raw = strings.TrimSpace(raw)
	s := Spec{raw: raw}
	fields := strings.Fields(raw)
	if len(fields) == 0 {
		return s, fmt.Errorf("empty schedule")
	}
	switch strings.ToLower(fields[0]) {
	case "every":
		if len(fields) != 2 {
			return s, fmt.Errorf("want: every <duration>")
		}
		d, err := time.ParseDuration(fields[1])
		if err != nil {
			return s, err
		}
		if d < MinInterval {
			return s, fmt.Errorf("interval %s is below the minimum of %s", d, MinInterval)
		}
		s.every = d
		return s, nil
	case "at":
		if len(fields) != 2 {
			return s, fmt.Errorf("want: at <RFC3339 time>")
		}
		t, err := time.Parse(time.RFC3339, fields[1])
		if err != nil {
			return s, err
		}
		s.at = t
		return s, nil
	case "daily":
		if len(fields) != 2 {
			return s, fmt.Errorf("want: daily HH:MM")
		}
		h, m, err := hhmm(fields[1])
		if err != nil {
			return s, err
		}
		c, _ := parseCron(fmt.Sprintf("%d %d * * *", m, h))
		s.cron = c
		return s, nil
	case "weekly":
		if len(fields) != 3 || len(fields[1]) < 3 {
			return s, fmt.Errorf("want: weekly <mon|tue|...> HH:MM")
		}
		wd, ok := weekdays[strings.ToLower(fields[1])[:3]]
		if !ok {
			return s, fmt.Errorf("unknown weekday %q", fields[1])
		}
		h, m, err := hhmm(fields[2])
		if err != nil {
			return s, err
		}
		c, _ := parseCron(fmt.Sprintf("%d %d * * %d", m, h, wd))
		s.cron = c
		return s, nil
	}
	c, err := parseCron(raw)
	if err != nil {
		return s, err
	}
	s.cron = c
	return s, nil
}

var weekdays = map[string]int{"sun": 0, "mon": 1, "tue": 2, "wed": 3, "thu": 4, "fri": 5, "sat": 6}

func hhmm(v string) (int, int, error) {
	hs, ms, ok := strings.Cut(v, ":")
	h, err1 := strconv.Atoi(hs)
	m, err2 := strconv.Atoi(ms)
	if !ok || err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, 0, fmt.Errorf("bad time %q (want HH:MM)", v)
	}
	return h, m, nil
}

// Next returns the first firing strictly after t, or zero if none.
func (s Spec) Next(t time.Time) time.Time {
	switch {
	case s.every > 0:
		return t.Add(s.every).Truncate(time.Second)
	case !s.at.IsZero():
		if s.at.After(t) {
			return s.at
		}
		return time.Time{}
	case s.cron != nil:
		return s.cron.next(t)
	}
	return time.Time{}
}

// ---------------------------------------------------------------- cron

type cron struct {
	min, hour, dom, mon, dow uint64 // bitsets
	domStar, dowStar         bool
}

func parseCron(expr string) (*cron, error) {
	f := strings.Fields(expr)
	if len(f) != 5 {
		return nil, fmt.Errorf("cron needs 5 fields (min hour dom mon dow), got %d", len(f))
	}
	var c cron
	var err error
	if c.min, err = field(f[0], 0, 59); err != nil {
		return nil, fmt.Errorf("minute: %w", err)
	}
	if c.hour, err = field(f[1], 0, 23); err != nil {
		return nil, fmt.Errorf("hour: %w", err)
	}
	if c.dom, err = field(f[2], 1, 31); err != nil {
		return nil, fmt.Errorf("day of month: %w", err)
	}
	if c.mon, err = field(f[3], 1, 12); err != nil {
		return nil, fmt.Errorf("month: %w", err)
	}
	if c.dow, err = field(f[4], 0, 7); err != nil {
		return nil, fmt.Errorf("day of week: %w", err)
	}
	// Expand ranges and steps before folding Sunday (7) onto Sunday (0).
	if has(c.dow, 7) {
		c.dow = c.dow&^(1<<7) | 1
	}
	c.domStar, c.dowStar = f[2] == "*", f[4] == "*"
	return &c, nil
}

func field(s string, lo, hi int) (uint64, error) {
	var bits uint64
	for _, part := range strings.Split(s, ",") {
		step := 1
		if base, st, ok := strings.Cut(part, "/"); ok {
			n, err := strconv.Atoi(st)
			if err != nil || n <= 0 {
				return 0, fmt.Errorf("bad step %q", st)
			}
			part, step = base, n
		}
		a, b := lo, hi
		if part != "*" {
			x, y, isRange := strings.Cut(part, "-")
			var err error
			if a, err = strconv.Atoi(x); err != nil {
				return 0, fmt.Errorf("bad value %q", x)
			}
			b = a
			if isRange {
				if b, err = strconv.Atoi(y); err != nil {
					return 0, fmt.Errorf("bad value %q", y)
				}
			} else if step > 1 {
				b = hi
			}
		}
		if a < lo || b > hi || a > b {
			return 0, fmt.Errorf("value out of range %d-%d", lo, hi)
		}
		for i := a; i <= b; i += step {
			bits |= 1 << uint(i)
			if step > b-i {
				break
			}
		}
	}
	return bits, nil
}

func has(bits uint64, v int) bool { return bits&(1<<uint(v)) != 0 }

func (c *cron) dayMatches(t time.Time) bool {
	d, w := has(c.dom, t.Day()), has(c.dow, int(t.Weekday()))
	switch {
	case c.domStar && c.dowStar:
		return true
	case c.domStar:
		return w
	case c.dowStar:
		return d
	default:
		return d || w // standard cron: either matches
	}
}

// allHours: a spec for every hour follows real time, as cron runs it.
const allHours = 1<<24 - 1

func (c *cron) fixedHours() bool { return c.hour&allHours != allHours }

func (c *cron) matches(t time.Time) bool {
	return has(c.mon, int(t.Month())) && c.dayMatches(t) && has(c.hour, t.Hour()) && has(c.min, t.Minute())
}

// Older versions could save a fixed deadline before a spring gap when
// time.Date rounded back. Repair only that exact mapping, never a valid
// occurrence or a recorded delivery.
func (j *Job) repairSpringGap(loc *time.Location) {
	t := j.NextFire.In(loc)
	_, transition := t.ZoneBounds()
	if transition.IsZero() || !t.Equal(t.Truncate(time.Minute)) {
		return
	}
	_, saved := j.NextFire.Zone()
	_, before := t.Zone()
	_, after := transition.Zone()
	gap := time.Duration(after-before) * time.Second
	if saved != before || gap < transition.Sub(t) || !j.LastFire.Before(t) {
		return
	}
	sp, err := Parse(j.Spec)
	if err != nil || sp.cron == nil || !sp.cron.fixedHours() || sp.cron.matches(t) {
		return
	}
	wall := wallOf(t, loc).Add(gap)
	if sp.cron.matches(wall) && time.Date(wall.Year(), wall.Month(), wall.Day(), wall.Hour(), wall.Minute(), 0, 0, loc).Equal(t) {
		j.NextFire = transition
	}
}

// next returns the first firing after t. A spec for fixed hours walks the
// wall clock, not the instants: each local time it names fires once, at
// its first instant when the clock is set back (the hour that happens
// twice), and when the clock skips it (spring forward), at the instant the
// skip ends, as cron does. A spec for every hour walks the instants.
func (c *cron) next(t time.Time) time.Time {
	if !c.fixedHours() {
		return c.nextInstant(t)
	}
	loc := t.Location()
	lt := t.In(loc)
	// wall times are held in UTC so stepping them never meets a clock change
	wall := time.Date(lt.Year(), lt.Month(), lt.Day(), lt.Hour(), lt.Minute(), 0, 0, time.UTC).Add(time.Minute)
	limit := wall.AddDate(5, 0, 0)
	for wall.Before(limit) {
		if !has(c.mon, int(wall.Month())) {
			wall = time.Date(wall.Year(), wall.Month()+1, 1, 0, 0, 0, 0, time.UTC)
			continue
		}
		if !c.dayMatches(wall) {
			wall = time.Date(wall.Year(), wall.Month(), wall.Day()+1, 0, 0, 0, 0, time.UTC)
			continue
		}
		if !has(c.hour, wall.Hour()) {
			wall = wall.Truncate(time.Hour).Add(time.Hour)
			continue
		}
		if !has(c.min, wall.Minute()) {
			wall = wall.Add(time.Minute)
			continue
		}
		if at := atWall(wall, loc); at.After(t) {
			return at
		}
		wall = wall.Add(time.Minute)
	}
	return time.Time{}
}

func (c *cron) nextInstant(t time.Time) time.Time {
	t = t.Truncate(time.Minute).Add(time.Minute)
	limit := t.AddDate(5, 0, 0)
	for t.Before(limit) {
		if !has(c.mon, int(t.Month())) {
			t = time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, t.Location())
			continue
		}
		if !c.dayMatches(t) {
			t = time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, t.Location())
			continue
		}
		if !has(c.min, t.Minute()) {
			t = t.Add(time.Minute)
			continue
		}
		return t
	}
	return time.Time{}
}

// wallOf is the local clock reading of t in loc, as a UTC time.
func wallOf(t time.Time, loc *time.Location) time.Time {
	l := t.In(loc)
	return time.Date(l.Year(), l.Month(), l.Day(), l.Hour(), l.Minute(), l.Second(), 0, time.UTC)
}

// atWall is the first instant at which loc's clock reads wall or, when a
// clock change skips that reading, the instant the change ends.
func atWall(wall time.Time, loc *time.Location) time.Time {
	at := time.Date(wall.Year(), wall.Month(), wall.Day(), wall.Hour(), wall.Minute(), 0, 0, loc)
	actual := wallOf(at, loc)
	if actual.Equal(wall) {
		for _, back := range []time.Duration{time.Hour, 30 * time.Minute} {
			if e := at.Add(-back); wallOf(e, loc).Equal(wall) {
				return e // the clock was set back: the first of the two
			}
		}
		return at
	}
	// For a nonexistent wall time, time.Date may choose either side
	// of the gap. Both zones share the transition instant.
	start, end := at.ZoneBounds()
	if actual.Before(wall) {
		return end
	}
	return start
}
