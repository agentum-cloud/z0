// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"errors"
	"fmt"
	"strings"
	"time"
	_ "time/tzdata" // a cron's zone is the same on every host, whatever the host has installed
)

// MinEvery is the shortest interval of an `every` schedule.
const MinEvery = time.Minute

// scanDays is how far a search of the due instants of a cron looks: a year and a leap day. A cron with no due instant in it is refused at the save
// (it is one that names a day no calendar has, 30 February).
const scanDays = 366

// Schedule is the trigger `schedule` of a definition: the instants a run is due. Every version of a flow has the same sequence for the same
// schedule (`every`: the multiples of the interval from the Unix epoch, UTC; `cron`: the five fields read in the zone), never counted from an
// activation, so two versions, two runners and two clocks agree on which instant is due.
type Schedule struct {
	every time.Duration
	cron  *cron
	loc   *time.Location
}

// NewEvery is the schedule of the multiples of d (at least MinEvery) from the Unix epoch.
func NewEvery(d time.Duration) (Schedule, error) {
	if d < MinEvery {
		return Schedule{}, fmt.Errorf("at least %s", MinEvery)
	}
	return Schedule{every: d}, nil
}

// NewCron is the schedule of a five field cron expression read in the IANA zone tz: minute hour day-of-month month day-of-week, each `*`, a number,
// a range a-b, a list a,b and a step (*/n, a-b/n, a/n). When both day fields are restricted a day matches if either does (cron's rule). A local time
// that does not exist runs at the instant the clock jumps over it; a local time that happens twice runs once, the earlier. An expression with no
// due instant in a year is refused.
func NewCron(expr, tz string) (Schedule, error) {
	if tz == "" || tz == "Local" {
		return Schedule{}, errors.New("tz: an IANA zone name (Europe/Paris) is required")
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return Schedule{}, errors.New("tz: no such zone")
	}
	c, err := parseCron(expr)
	if err != nil {
		return Schedule{}, err
	}
	s := Schedule{cron: c, loc: loc}
	if _, ok := s.Next(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)); !ok {
		return Schedule{}, errors.New("no due instant in a year")
	}
	return s, nil
}

// Next is the first due instant after t.
func (s Schedule) Next(t time.Time) (time.Time, bool) {
	if s.cron == nil {
		n := s.every.Nanoseconds()
		return time.Unix(0, (floorDiv(t.UnixNano(), n)+1)*n).UTC(), true
	}
	l := t.In(s.loc)
	day := time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, time.UTC)
	for i := 0; i <= scanDays; i++ {
		for _, d := range s.cron.dues(s.loc, day.AddDate(0, 0, i)) {
			if d.After(t) {
				return d, true
			}
		}
	}
	return time.Time{}, false
}

// Latest is the last due instant in (after, now]: a window that holds several (an outage) has one answer, its last.
// Law: Schedule.one_run_per_due
func (s Schedule) Latest(after, now time.Time) (time.Time, bool) {
	if !now.After(after) {
		return time.Time{}, false
	}
	if s.cron == nil {
		n := s.every.Nanoseconds()
		d := time.Unix(0, floorDiv(now.UnixNano(), n)*n).UTC()
		return d, d.After(after)
	}
	l := now.In(s.loc)
	day := time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, time.UTC)
	a := after.In(s.loc)
	first := time.Date(a.Year(), a.Month(), a.Day(), 0, 0, 0, 0, time.UTC)
	for i := 0; i <= scanDays && !day.AddDate(0, 0, -i).Before(first); i++ {
		ds := s.cron.dues(s.loc, day.AddDate(0, 0, -i))
		for j := len(ds) - 1; j >= 0; j-- {
			if !ds[j].After(now) {
				return ds[j], ds[j].After(after)
			}
		}
	}
	return time.Time{}, false
}

func floorDiv(a, n int64) int64 {
	q := a / n
	if a%n < 0 {
		q--
	}
	return q
}

// ScheduleOf is the schedule of a stored definition; ok is false for a definition with none.
func ScheduleOf(def any) (Schedule, bool) {
	d, _ := def.(map[string]any)
	t, _ := d["trigger"].(map[string]any)
	m, _ := t["schedule"].(map[string]any)
	if m == nil {
		return Schedule{}, false
	}
	var s Schedule
	var err error
	if e, has := m["every"].(string); has {
		var dur time.Duration
		if dur, err = time.ParseDuration(e); err == nil {
			s, err = NewEvery(dur)
		}
	} else {
		c, _ := m["cron"].(string)
		tz, _ := m["tz"].(string)
		s, err = NewCron(c, tz)
	}
	return s, err == nil
}

// Scheduled says the definition has a `schedule` or an `at`: the activation of its version starts a row that makes its runs.
func Scheduled(def any) bool {
	d, _ := def.(map[string]any)
	t, _ := d["trigger"].(map[string]any)
	_, has := t["schedule"]
	_, hasAt := t["at"]
	return has || hasAt
}

// TriggerPrefixAt is the prefix of the trigger_key of a run a due date makes: at:<flow>:<record>:<due instant>.
const TriggerPrefixAt = "at:"

// AtKey is the trigger_key of the run of record rec of flow fid that comes due at due.
func AtKey(fid, rec string, due time.Time) string {
	return TriggerPrefixAt + fid + ":" + rec + ":" + due.UTC().Format(time.RFC3339Nano)
}

// cron is the five fields as sets of numbers (bit n set: n matches).
type cron struct {
	min, hour, dom, month, dow uint64
	domStar, dowStar           bool
}

func parseCron(expr string) (*cron, error) {
	f := strings.Fields(expr)
	if len(f) != 5 || len(expr) > 200 {
		return nil, errors.New("cron: five fields: minute hour day-of-month month day-of-week")
	}
	c := &cron{domStar: strings.HasPrefix(f[2], "*"), dowStar: strings.HasPrefix(f[4], "*")}
	for i, p := range []struct {
		name   string
		to     *uint64
		lo, hi int
	}{{"minute", &c.min, 0, 59}, {"hour", &c.hour, 0, 23}, {"day-of-month", &c.dom, 1, 31}, {"month", &c.month, 1, 12}, {"day-of-week", &c.dow, 0, 7}} {
		mask, err := parseField(f[i], p.lo, p.hi)
		if err != nil {
			return nil, fmt.Errorf("cron: %s: %w", p.name, err)
		}
		*p.to = mask
	}
	if c.dow&(1<<7) != 0 { // 7 is Sunday too
		c.dow |= 1
	}
	c.dow &= 1<<7 - 1
	return c, nil
}

// parseField reads one field: items joined by commas, each `*`, n, a-b, or one of them with /step.
func parseField(s string, lo, hi int) (uint64, error) {
	var mask uint64
	for _, item := range strings.Split(s, ",") {
		span, stepText, hasStep := strings.Cut(item, "/")
		step := 1
		if hasStep {
			var err error
			if step, err = number(stepText); err != nil || step < 1 {
				return 0, errors.New("a step is a whole number from 1")
			}
		}
		var a, b int
		var err error
		switch from, to, isRange := strings.Cut(span, "-"); {
		case span == "*":
			a, b = lo, hi
		case isRange:
			if a, err = number(from); err == nil {
				b, err = number(to)
			}
		default:
			if a, err = number(span); err == nil {
				b = a
				if hasStep {
					b = hi
				}
			}
		}
		if err != nil || a < lo || b > hi || a > b {
			return 0, fmt.Errorf("allowed: * or numbers from %d to %d, ranges, lists and steps", lo, hi)
		}
		for i := a; i <= b; i += step {
			mask |= 1 << uint(i)
		}
	}
	return mask, nil
}

// number is a whole number of one to three digits.
func number(s string) (int, error) {
	if s == "" || len(s) > 3 {
		return 0, errors.New("not a number")
	}
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, errors.New("not a number")
		}
		n = n*10 + int(c-'0')
	}
	return n, nil
}

// dues are the due instants of one calendar day (cal, a date at 00:00 UTC used as a plain date), increasing, none twice.
func (c *cron) dues(loc *time.Location, cal time.Time) []time.Time {
	domOK, dowOK := c.dom>>uint(cal.Day())&1 == 1, c.dow>>uint(cal.Weekday())&1 == 1
	day := domOK && dowOK // a field that is `*` matches every day, so the other decides
	if !c.domStar && !c.dowStar {
		day = domOK || dowOK // both restricted: either matches (cron's rule)
	}
	if !day || c.month>>uint(cal.Month())&1 == 0 {
		return nil
	}
	var out []time.Time
	for h := range 24 {
		if c.hour>>uint(h)&1 == 0 {
			continue
		}
		for m := range 60 {
			if c.min>>uint(m)&1 == 0 {
				continue
			}
			if t := civil(loc, cal.Year(), cal.Month(), cal.Day(), h, m); len(out) == 0 || t.After(out[len(out)-1]) {
				out = append(out, t)
			}
		}
	}
	return out
}

// civil is the instant of a local time. One that does not exist (the clock jumped over it) is the instant of the jump; one that happens twice is the
// earlier.
func civil(loc *time.Location, y int, mo time.Month, d, h, mi int) time.Time {
	utc := time.Date(y, mo, d, h, mi, 0, 0, time.UTC).Unix()
	_, before := time.Unix(utc-86400, 0).In(loc).Zone()
	_, after := time.Unix(utc+86400, 0).In(loc).Zone()
	var best time.Time
	for _, off := range []int{before, after} {
		at := time.Unix(utc-int64(off), 0)
		if _, got := at.In(loc).Zone(); got == off && (best.IsZero() || at.Before(best)) {
			best = at
		}
	}
	if best.IsZero() { // a gap: the instant read with the offset before it is already past the jump, whose start is the zone's start
		at := time.Unix(utc-int64(before), 0).In(loc)
		if start, _ := at.ZoneBounds(); !start.IsZero() {
			return start.UTC()
		}
		return at.UTC()
	}
	return best.UTC()
}
