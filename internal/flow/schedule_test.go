// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"testing"
	"time"
)

func mustCron(t *testing.T, expr, tz string) Schedule {
	t.Helper()
	s, err := NewCron(expr, tz)
	if err != nil {
		t.Fatalf("%q in %s: %v", expr, tz, err)
	}
	return s
}

// TestCronThursday9Paris: 9:00 on Thursdays in Paris is 9:00 on the wall before and after both changes of a year, one due each week.
func TestCronThursday9Paris(t *testing.T) {
	t.Parallel()
	paris, _ := time.LoadLocation("Europe/Paris")
	s := mustCron(t, "0 9 * * 4", "Europe/Paris")
	var n int
	for at := time.Date(2025, 12, 31, 12, 0, 0, 0, time.UTC); ; n++ {
		d, ok := s.Next(at)
		if !ok {
			t.Fatal("no next due")
		}
		l := d.In(paris)
		if l.Year() >= 2027 {
			break
		}
		if l.Weekday() != time.Thursday || l.Hour() != 9 || l.Minute() != 0 || !d.After(at) {
			t.Fatalf("due %s after %s", l, at)
		}
		if got, ok := s.Latest(at, d); !ok || !got.Equal(d) {
			t.Fatalf("latest in (%s, %s] is %s", at, d, got)
		}
		at = d
	}
	if n < 52 || n > 53 {
		t.Errorf("%d dues in a year", n)
	}
	// the two instants of 9:00 Paris either side of the spring change (29 March 2026) differ by an hour of UTC
	before, _ := s.Next(time.Date(2026, 3, 22, 0, 0, 0, 0, time.UTC))
	after, _ := s.Next(time.Date(2026, 3, 27, 0, 0, 0, 0, time.UTC))
	if before.Hour() != 8 || after.Hour() != 7 { // CET (+1) then CEST (+2)
		t.Errorf("UTC hours %d then %d", before.Hour(), after.Hour())
	}
}

// TestCronGapAndRepeat: 02:30 does not exist on 29 March 2026 in Paris (the clock jumps from 02:00 to 03:00): the run is at the jump, once. 02:30 happens
// twice on 25 October: the run is at the first, once.
func TestCronGapAndRepeat(t *testing.T) {
	t.Parallel()
	s := mustCron(t, "30 2 * * *", "Europe/Paris")
	day := func(y int, m time.Month, d int) []time.Time {
		var out []time.Time
		for at := time.Date(y, m, d-1, 12, 0, 0, 0, time.UTC); ; {
			due, _ := s.Next(at)
			if !due.Before(time.Date(y, m, d+1, 0, 0, 0, 0, time.UTC)) {
				return out
			}
			out, at = append(out, due), due
		}
	}
	if got := day(2026, 3, 29); len(got) != 1 || !got[0].Equal(time.Date(2026, 3, 29, 1, 0, 0, 0, time.UTC)) {
		t.Errorf("spring: %v, want one at 01:00Z", got)
	}
	if got := day(2026, 10, 25); len(got) != 1 || !got[0].Equal(time.Date(2026, 10, 25, 0, 30, 0, 0, time.UTC)) {
		t.Errorf("autumn: %v, want one at 00:30Z", got)
	}
	// a window that holds both of the repeated minutes has one due
	if got, ok := s.Latest(time.Date(2026, 10, 25, 0, 0, 0, 0, time.UTC), time.Date(2026, 10, 25, 2, 0, 0, 0, time.UTC)); !ok || !got.Equal(time.Date(2026, 10, 25, 0, 30, 0, 0, time.UTC)) {
		t.Errorf("latest %v", got)
	}
}

// TestEveryIsOneSequence: the dues are the multiples of the interval from the Unix epoch, whoever asks and from whenever.
func TestEveryIsOneSequence(t *testing.T) {
	t.Parallel()
	s, err := NewEvery(7 * time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := s.Next(time.Date(2026, 5, 1, 3, 0, 0, 0, time.UTC))
	b, _ := s.Next(time.Date(2026, 5, 1, 3, 59, 0, 0, time.UTC))
	if !a.Equal(b) || a.UnixNano()%int64(7*time.Hour) != 0 {
		t.Fatalf("%s %s", a, b)
	}
	if got, ok := s.Latest(a.Add(-time.Hour), a.Add(time.Hour)); !ok || !got.Equal(a) {
		t.Errorf("latest %s", got)
	}
	if _, ok := s.Latest(a, a.Add(6*time.Hour)); ok { // the due itself is not after itself
		t.Error("a due is not due twice")
	}
	if got, _ := s.Latest(a, a.Add(100*time.Hour)); !got.Equal(a.Add(98 * time.Hour)) {
		t.Errorf("a long window runs its last due: %s", got)
	}
}

func TestCronRefusals(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ expr, tz string }{
		{"", "UTC"}, {"* * * *", "UTC"}, {"* * * * * *", "UTC"}, {"60 * * * *", "UTC"}, {"* 24 * * *", "UTC"}, {"* * 0 * *", "UTC"}, {"* * * 13 *", "UTC"},
		{"* * * * 8", "UTC"}, {"5-1 * * * *", "UTC"}, {"*/0 * * * *", "UTC"}, {"a * * * *", "UTC"}, {"+5 * * * *", "UTC"}, {"1,,2 * * * *", "UTC"},
		{"0 0 30 2 *", "UTC"}, {"0 0 29 2 *", "UTC"}, {"0 0 31 4 *", "UTC"}, {"* * * * *", ""}, {"* * * * *", "Local"}, {"* * * * *", "Mars/Olympus"},
	} {
		if _, err := NewCron(c.expr, c.tz); err == nil {
			t.Errorf("%q in %q was accepted", c.expr, c.tz)
		}
	}
	for _, expr := range []string{"* * * * *", "*/15 9-17 * * 1-5", "0 0 1,15 * *", "5/10 * * * 7", "0 0 31 * 1"} {
		if _, err := NewCron(expr, "UTC"); err != nil {
			t.Errorf("%q: %v", expr, err)
		}
	}
	if _, err := NewEvery(30 * time.Second); err == nil {
		t.Error("30s was accepted")
	}
}

// TestCronDayFields: both day fields restricted, a day matches if either does; a `*` field leaves the other to decide.
func TestCronDayFields(t *testing.T) {
	t.Parallel()
	either := mustCron(t, "0 0 13 * 5", "UTC") // the 13th, or a Friday
	var days []int
	for at := time.Date(2026, 2, 28, 12, 0, 0, 0, time.UTC); ; {
		d, _ := either.Next(at)
		if d.Month() != time.March {
			break
		}
		days, at = append(days, d.Day()), d
	}
	if want := []int{6, 13, 20, 27}; len(days) != len(want) || days[0] != 6 || days[1] != 13 || days[3] != 27 {
		t.Errorf("march 2026: %v, want %v", days, want)
	}
	if d, _ := mustCron(t, "0 0 13 * *", "UTC").Next(time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)); d.Day() != 13 {
		t.Errorf("%s", d)
	}
}

// FuzzCron: no expression panics; an accepted one has a next due within 366 days of the reference date, each due is after the one before, and the
// last due of a window ending at a due is that due.
func FuzzCron(f *testing.F) {
	for _, s := range []string{"0 9 * * 4", "*/5 * * * *", "30 2 * * *", "0 0 29 2 *", "0 0 31 * *", "5-10/2,20 1,3 1-15 */2 0-6", "* * * * 7", "a b c d e"} {
		f.Add(s, "Europe/Paris")
	}
	f.Add("0 0 * * *", "Pacific/Apia")
	f.Fuzz(func(t *testing.T, expr, tz string) {
		s, err := NewCron(expr, tz)
		if err != nil {
			return
		}
		ref := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
		d, ok := s.Next(ref)
		if !ok || d.After(ref.AddDate(0, 0, 367)) || !d.After(ref) {
			t.Fatalf("%q %s: next %v %v", expr, tz, d, ok)
		}
		e, ok := s.Next(d)
		if !ok || !e.After(d) {
			t.Fatalf("%q %s: %s then %s", expr, tz, d, e)
		}
		if got, ok := s.Latest(d.Add(-time.Second), e); !ok || !got.Equal(e) {
			t.Fatalf("%q %s: latest (%s, %s] is %s", expr, tz, d, e, got)
		}
	})
}
