package model

import (
	"strings"
	"testing"
	"time"
	_ "time/tzdata"
)

func TestScheduleValidate(t *testing.T) {
	bad := []Schedule{
		{},
		{Every: "5m", At: "08:00"},
		{Every: "30s"},
		{Every: "8d"},
		{Every: "soon"},
		{Every: "5m", Days: []string{"mon"}},
		{At: "8:00"},
		{At: "24:00"},
		{At: "08:60"},
		{At: "08:00", Days: []string{"funday"}},
		{Every: "5m", Session: "both"},
	}
	for _, s := range bad {
		if err := s.Validate(); err == nil {
			t.Errorf("%+v: want an error", s)
		}
	}
	for _, s := range []Schedule{{Every: "1m"}, {Every: "7d"}, {Every: "1d"}, {Every: "90m", Session: "same"}, {At: "00:00"}, {At: "23:59", Days: []string{"mon", "fri"}}} {
		if err := s.Validate(); err != nil {
			t.Errorf("%+v: %v", s, err)
		}
	}
}

func TestScheduleNeedsTask(t *testing.T) {
	m := &ManagedSpec{Access: AccessEdit, Schedule: &Schedule{Every: "5m"}}
	err := ValidateManaged(KindCodex, "local", false, m)
	if err == nil || !strings.Contains(err.Error(), "needs a task") {
		t.Fatalf("got %v", err)
	}
	m.Task = "check the VMs"
	m.Normalize()
	if err := ValidateManaged(KindCodex, "local", false, m); err != nil || m.Schedule.Session != SessionFresh {
		t.Fatalf("got %v, session %q", err, m.Schedule.Session)
	}
}

func TestParseDays(t *testing.T) {
	d, err := ParseDays("fri, Monday,mon")
	if err != nil || strings.Join(d, ",") != "mon,fri" {
		t.Fatalf("%v %v", d, err)
	}
	if d, _ := ParseDays("weekdays"); strings.Join(d, ",") != "mon,tue,wed,thu,fri" {
		t.Fatalf("%v", d)
	}
	if d, _ := ParseDays("daily"); d != nil {
		t.Fatalf("%v", d)
	}
	if _, err := ParseDays("someday"); err == nil {
		t.Fatal("want an error")
	}
}

func TestNextEvery(t *testing.T) {
	now := time.Date(2026, 12, 21, 14, 0, 0, 0, time.UTC)
	s := &Schedule{Every: "5m"}
	if got := s.Next(now, time.Time{}); !got.Equal(now) {
		t.Errorf("first run: %v", got)
	}
	last := now.Add(-2 * time.Minute)
	if got := s.Next(now, last); !got.Equal(now.Add(3 * time.Minute)) {
		t.Errorf("inside the interval: %v", got)
	}
	// Overdue (downtime): due, once; never a series of catch-up times.
	if got := s.Next(now, now.Add(-3*time.Hour)); got.After(now) {
		t.Errorf("overdue: %v", got)
	}
	if got := (*Schedule)(nil).Next(now, last); !got.IsZero() {
		t.Errorf("nil: %v", got)
	}
}

func TestNextAt(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip(err)
	}
	s := &Schedule{At: "08:00"}
	cases := []struct {
		name string
		s    *Schedule
		now  time.Time
		want time.Time
	}{
		{"before", s, time.Date(2026, 12, 21, 7, 0, 0, 0, time.UTC), time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC)},
		{"at the time is not later", s, time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC), time.Date(2026, 12, 22, 8, 0, 0, 0, time.UTC)},
		{"after", s, time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC), time.Date(2026, 12, 22, 8, 0, 0, 0, time.UTC)},
		{"midnight", &Schedule{At: "00:00"}, time.Date(2026, 12, 31, 23, 59, 0, 0, time.UTC), time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)},
		{"end of month", &Schedule{At: "23:30"}, time.Date(2026, 12, 31, 23, 45, 0, 0, time.UTC), time.Date(2027, 1, 1, 23, 30, 0, 0, time.UTC)},
		// 2026-12-21 is a Monday.
		{"weekday skip weekend", &Schedule{At: "08:00", Days: []string{"mon", "fri"}}, time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC), time.Date(2026, 12, 25, 8, 0, 0, 0, time.UTC)},
		{"same week day again", &Schedule{At: "08:00", Days: []string{"mon"}}, time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC), time.Date(2026, 12, 28, 8, 0, 0, 0, time.UTC)},
		// DST starts 2026-03-08 in New York: 02:30 does not exist; it runs once, shifted.
		{"spring forward", &Schedule{At: "02:30"}, time.Date(2026, 3, 7, 3, 0, 0, 0, ny), time.Date(2026, 3, 8, 3, 30, 0, 0, ny)},
		{"day before spring forward", &Schedule{At: "02:30"}, time.Date(2026, 3, 8, 3, 30, 0, 0, ny), time.Date(2026, 3, 9, 2, 30, 0, 0, ny)},
		// DST ends 2026-11-01: 01:30 happens twice; once.
		{"fall back, first", &Schedule{At: "01:30"}, time.Date(2026, 11, 1, 0, 0, 0, 0, ny), time.Date(2026, 11, 1, 1, 30, 0, 0, ny)},
		{"fall back, second pass", &Schedule{At: "01:30"}, time.Date(2026, 11, 1, 1, 30, 0, 0, ny).Add(time.Hour), time.Date(2026, 11, 2, 1, 30, 0, 0, ny)},
		{"daily across DST", s, time.Date(2026, 3, 7, 9, 0, 0, 0, ny), time.Date(2026, 3, 8, 8, 0, 0, 0, ny)},
	}
	for _, c := range cases {
		if got := c.s.Next(c.now, time.Time{}); !got.Equal(c.want) {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestDescribe(t *testing.T) {
	for _, c := range []struct {
		s    Schedule
		want string
	}{
		{Schedule{Every: "5m"}, "every 5 min"},
		{Schedule{Every: "2h"}, "every 2 h"},
		{Schedule{Every: "1d"}, "every 1 d"},
		{Schedule{At: "08:00"}, "daily at 08:00"},
		{Schedule{At: "08:00", Days: []string{"mon", "fri"}, Paused: true}, "mon,fri at 08:00 (paused)"},
	} {
		if got := c.s.Describe(); got != c.want {
			t.Errorf("got %q want %q", got, c.want)
		}
	}
}

// A last start in the future (clock set back) is not believed.
func TestNextEveryIgnoresFutureLast(t *testing.T) {
	now := time.Date(2026, 12, 21, 14, 0, 0, 0, time.UTC)
	s := &Schedule{Every: "5m"}
	if got := s.Next(now, now.Add(24*time.Hour)); !got.Equal(now.Add(5 * time.Minute)) {
		t.Fatalf("got %v", got)
	}
}

// Re-review N1: a time of day does not run twice for one local date.
func TestAtNotRunTwiceSameDate(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip("no tzdata")
	}
	s := &Schedule{At: "08:00"}
	ran := time.Date(2026, 12, 21, 8, 0, 0, 0, ny)

	// The clock steps back one hour after the run: tomorrow, not 08:00 again.
	back := time.Date(2026, 12, 21, 7, 30, 0, 0, ny)
	if got, want := s.NextAfter(back, ran, ran), time.Date(2026, 12, 22, 8, 0, 0, 0, ny); !got.Equal(want) {
		t.Fatalf("step back: %v want %v", got, want)
	}
	// Without the record it would run again (the bug).
	if got := s.NextAfter(back, ran, time.Time{}); !got.Equal(ran) {
		t.Fatalf("control: %v", got)
	}
	// A normal day: the next day's occurrence is due.
	next := time.Date(2026, 12, 22, 7, 0, 0, 0, ny)
	if got, want := s.NextAfter(next, ran, ran), time.Date(2026, 12, 22, 8, 0, 0, 0, ny); !got.Equal(want) {
		t.Fatalf("next day: %v want %v", got, want)
	}
	// A bogus occurrence on a later date is ignored: today still runs.
	bogus := time.Date(2027, 6, 1, 8, 0, 0, 0, ny)
	if got, want := s.NextAfter(next, ran, bogus), time.Date(2026, 12, 22, 8, 0, 0, 0, ny); !got.Equal(want) {
		t.Fatalf("future occurrence stalled it: %v want %v", got, want)
	}

	// DST fall back (2026-11-01 01:00-02:00 happens twice): 01:30 runs once.
	f := &Schedule{At: "01:30"}
	first := time.Date(2026, 11, 1, 1, 30, 0, 0, ny) // first 01:30 (EDT)
	again := first.Add(30 * time.Minute)             // 01:00 EST, the repeated hour begins
	if again.Hour() != 1 {
		t.Fatalf("setup: %v", again)
	}
	if got, want := f.NextAfter(again, first, first), time.Date(2026, 11, 2, 1, 30, 0, 0, ny); !got.Equal(want) {
		t.Fatalf("fall back ran twice: %v want %v", got, want)
	}

	// DST spring forward (2026-03-08 02:00 -> 03:00): 02:30 does not exist,
	// runs once after the gap, and not again that date.
	g := &Schedule{At: "02:30"}
	before := time.Date(2026, 3, 8, 1, 0, 0, 0, ny)
	run := g.NextAfter(before, time.Time{}, time.Time{})
	if run.Day() != 8 || run.Hour() != 3 {
		t.Fatalf("spring forward: %v", run)
	}
	if got := g.NextAfter(run.Add(-30*time.Minute), run, run); got.Day() != 9 {
		t.Fatalf("spring forward ran twice: %v", got)
	}
}

// Changing --at (or the time zone) after today's run must not skip today's run
// at the new time; the same time is still not run twice.
func TestNextAfterChangedTime(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip(err)
	}
	ran := time.Date(2026, 12, 21, 8, 0, 0, 0, ny)
	now := time.Date(2026, 12, 21, 9, 0, 0, 0, ny)
	s := &Schedule{At: "18:00"}
	if got, want := s.NextAfter(now, ran, ran), time.Date(2026, 12, 21, 18, 0, 0, 0, ny); !got.Equal(want) {
		t.Errorf("changed time: got %v, want %v", got, want)
	}
	s.At = "08:00"
	tokyo := time.FixedZone("JST", 9*3600)
	ran = time.Date(2026, 12, 21, 18, 0, 0, 0, time.UTC) // 03:00 on the 22nd in Tokyo
	now = time.Date(2026, 12, 22, 7, 0, 0, 0, tokyo)
	if got, want := s.NextAfter(now, ran, ran), time.Date(2026, 12, 22, 8, 0, 0, 0, tokyo); !got.Equal(want) {
		t.Errorf("changed zone: got %v, want %v", got, want)
	}
	// 02:30 does not exist on 8 March 2026, so it runs at 03:30; not twice.
	s.At = "02:30"
	ran = s.NextAfter(time.Date(2026, 3, 8, 1, 0, 0, 0, ny), time.Time{}, time.Time{})
	if got := s.NextAfter(ran.Add(-10*time.Minute), ran, ran); got.In(ny).Day() != 9 {
		t.Errorf("shifted time ran twice: %v", got)
	}
}

func TestScheduleLastDue(t *testing.T) {
	loc := time.UTC
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, loc) // a Tuesday
	if got := (&Schedule{At: "08:00"}).LastDue(now); !got.Equal(time.Date(2026, 12, 22, 8, 0, 0, 0, loc)) {
		t.Fatalf("today: %v", got)
	}
	if got := (&Schedule{At: "11:00"}).LastDue(now); !got.Equal(time.Date(2026, 12, 21, 11, 0, 0, 0, loc)) {
		t.Fatalf("yesterday: %v", got)
	}
	if got := (&Schedule{At: "08:00", Days: []string{"fri"}}).LastDue(now); !got.Equal(time.Date(2026, 12, 18, 8, 0, 0, 0, loc)) {
		t.Fatalf("friday: %v", got)
	}
	if !(&Schedule{Every: "5m"}).LastDue(now).IsZero() {
		t.Fatal("an interval has no time of day")
	}
}
