package model

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Session modes of a scheduled run: fresh runs never touch the session used
// for chat; same continues it.
const (
	SessionFresh = "fresh"
	SessionSame  = "same"
)

// Bounds of an interval schedule.
const (
	MinEvery = time.Minute
	MaxEvery = 7 * 24 * time.Hour
)

var dayNames = []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"} // time.Weekday order

// Schedule makes a managed agent repeat its Task. Exactly one of Every (an
// interval, "5m", "1h", "1d") and At (a local time, "08:00") is set; Days
// (mon..sun) narrows At to some weekdays.
type Schedule struct {
	Every   string   `yaml:"every,omitempty" json:"every,omitempty"`
	At      string   `yaml:"at,omitempty" json:"at,omitempty"`
	Days    []string `yaml:"days,omitempty" json:"days,omitempty"`
	Session string   `yaml:"session,omitempty" json:"session,omitempty"` // fresh (default) or same
	Paused  bool     `yaml:"paused,omitempty" json:"paused,omitempty"`
}

// ParseEvery reads an interval: a Go duration or a whole number of days
// ("1d"), between MinEvery and MaxEvery.
func ParseEvery(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	var d time.Duration
	if n, ok := strings.CutSuffix(s, "d"); ok {
		days, err := strconv.Atoi(n)
		if err != nil || days < 0 {
			return 0, fmt.Errorf("every %q: use a duration such as 5m, 1h or 1d", s)
		}
		d = time.Duration(days) * 24 * time.Hour
	} else {
		var err error
		if d, err = time.ParseDuration(s); err != nil {
			return 0, fmt.Errorf("every %q: use a duration such as 5m, 1h or 1d", s)
		}
	}
	if d < MinEvery || d > MaxEvery {
		return 0, fmt.Errorf("every %q: between 1 minute and 7 days", s)
	}
	return d, nil
}

// parseAt reads HH:MM (24 hours).
func parseAt(s string) (h, m int, err error) {
	if len(s) != 5 || s[2] != ':' {
		return 0, 0, fmt.Errorf("at %q: use HH:MM, 24 hours, local time", s)
	}
	h, e1 := strconv.Atoi(s[:2])
	m, e2 := strconv.Atoi(s[3:])
	if e1 != nil || e2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, 0, fmt.Errorf("at %q: use HH:MM, 24 hours, local time", s)
	}
	return h, m, nil
}

// ParseDays turns "mon,wed", "weekdays", "weekends" or "daily" into sorted
// three-letter names ("daily" is no restriction: nil).
func ParseDays(s string) ([]string, error) {
	set := map[string]bool{}
	for _, p := range strings.Split(strings.ToLower(s), ",") {
		p = strings.TrimSpace(p)
		switch p {
		case "":
			continue
		case "daily", "everyday":
			return nil, nil
		case "weekdays":
			for _, d := range dayNames[1:6] {
				set[d] = true
			}
			continue
		case "weekends":
			set["sat"], set["sun"] = true, true
			continue
		}
		ok := false
		for _, d := range dayNames {
			if p == d || (len(p) > 3 && strings.HasPrefix(p, d) && strings.HasPrefix(fullDay[d], p)) {
				set[d], ok = true, true
			}
		}
		if !ok {
			return nil, fmt.Errorf("day %q: use mon, tue, wed, thu, fri, sat, sun, weekdays or weekends", p)
		}
	}
	var out []string
	for _, d := range append(dayNames[1:], dayNames[0]) { // Monday first
		if set[d] {
			out = append(out, d)
		}
	}
	return out, nil
}

var fullDay = map[string]string{"sun": "sunday", "mon": "monday", "tue": "tuesday", "wed": "wednesday", "thu": "thursday", "fri": "friday", "sat": "saturday"}

// Normalize fills the default session and normalizes the day names.
func (s *Schedule) Normalize() {
	s.Every, s.At = strings.TrimSpace(s.Every), strings.TrimSpace(s.At)
	if s.Session == "" {
		s.Session = SessionFresh
	}
	if len(s.Days) > 0 {
		if d, err := ParseDays(strings.Join(s.Days, ",")); err == nil {
			s.Days = d
		}
	}
}

// Validate checks the schedule.
func (s *Schedule) Validate() error {
	if (s.Every == "") == (s.At == "") {
		return errors.New("a schedule needs exactly one of --every and --at")
	}
	if s.Every != "" {
		if _, err := ParseEvery(s.Every); err != nil {
			return err
		}
		if len(s.Days) > 0 {
			return errors.New("--days only goes with --at")
		}
	} else if _, _, err := parseAt(s.At); err != nil {
		return err
	}
	for _, d := range s.Days {
		ok := false
		for _, n := range dayNames {
			ok = ok || d == n
		}
		if !ok {
			return fmt.Errorf("day %q: use mon, tue, wed, thu, fri, sat or sun", d)
		}
	}
	switch s.Session {
	case "", SessionFresh, SessionSame:
	default:
		return fmt.Errorf("session %q: use %s or %s", s.Session, SessionFresh, SessionSame)
	}
	return nil
}

// Next is the time the next run is due. For an interval it is last plus the
// interval, or now when there was no run yet; a time in the past means the run
// is overdue (one run is due now: missed ticks are never replayed). For a
// time of day it is the first matching local time strictly after now, in now's
// location (a time that does not exist on a DST change runs at the shifted
// time, one that exists twice runs once). The zero time means no schedule or
// an invalid one.
func (s *Schedule) Next(now, last time.Time) time.Time {
	return s.NextAfter(now, last, time.Time{})
}

// NextAfter is Next that also knows the last scheduled occurrence that ran
// (occ, kept by the supervisor; zero if none). A time of day is not run twice
// for the same local date, so a clock stepped back (or the repeated hour of a
// DST change) does not run it again. An occurrence on a later date than now
// is not believed (the clock was set back a long way, or the value is bogus)
// and is ignored, so it cannot stall the schedule. So is one that is not at
// this schedule's time of day: the time was changed since (or the time zone),
// and today's run at the new time is still due.
func (s *Schedule) NextAfter(now, last, occ time.Time) time.Time {
	if s == nil || s.Validate() != nil {
		return time.Time{}
	}
	if s.Every != "" {
		d, _ := ParseEvery(s.Every)
		if last.IsZero() {
			return now
		}
		if last.After(now) {
			last = now // a last start in the future is not believed
		}
		return last.Add(d)
	}
	h, m, _ := parseAt(s.At)
	y, mo, d := now.Date()
	var ran time.Time // local date of the occurrence that already ran
	if occ = occ.In(now.Location()); !occ.IsZero() && s.occursAt(occ) {
		oy, om, od := occ.Date()
		ran = time.Date(oy, om, od, 0, 0, 0, 0, time.UTC)
		if ran.After(time.Date(y, mo, d, 0, 0, 0, 0, time.UTC)) {
			ran = time.Time{}
		}
	}
	for i := 0; i < 9; i++ {
		c := atOn(y, mo, d+i, h, m, now.Location())
		if !c.After(now) {
			continue
		}
		if !ran.IsZero() && ran.Equal(time.Date(y, mo, d+i, 0, 0, 0, 0, time.UTC)) {
			continue
		}
		if len(s.Days) > 0 && !s.hasDay(time.Date(y, mo, d+i, 12, 0, 0, 0, time.UTC).Weekday()) {
			continue
		}
		return c
	}
	return time.Time{}
}

// LastDue is the latest time of day the schedule was due at or before now
// (looking back 8 days); zero for an interval schedule or when there was none.
func (s *Schedule) LastDue(now time.Time) time.Time {
	if s == nil || s.At == "" || s.Validate() != nil {
		return time.Time{}
	}
	h, m, _ := parseAt(s.At)
	y, mo, d := now.Date()
	for i := 0; i < 9; i++ {
		c := atOn(y, mo, d-i, h, m, now.Location())
		if c.After(now) {
			continue
		}
		if len(s.Days) > 0 && !s.hasDay(time.Date(y, mo, d-i, 12, 0, 0, 0, time.UTC).Weekday()) {
			continue
		}
		return c
	}
	return time.Time{}
}

// atOn is h:m on a date. When that time does not exist (the clock jumped
// forward) Go picks an hour too early, so it is right after the gap instead.
func atOn(y int, mo time.Month, d, h, m int, loc *time.Location) time.Time {
	c := time.Date(y, mo, d, h, m, 0, 0, loc)
	if c.Hour() != h || c.Minute() != m {
		c = c.Add(time.Hour)
	}
	return c
}

// occursAt reports whether t is at the schedule's time of day on its date.
func (s *Schedule) occursAt(t time.Time) bool {
	h, m, _ := parseAt(s.At)
	y, mo, d := t.Date()
	c := atOn(y, mo, d, h, m, t.Location())
	return c.Hour() == t.Hour() && c.Minute() == t.Minute()
}

func (s *Schedule) hasDay(w time.Weekday) bool {
	for _, d := range s.Days {
		if d == dayNames[w] {
			return true
		}
	}
	return false
}

// Describe is a short human form: "every 5 min", "daily at 08:00".
func (s *Schedule) Describe() string {
	if s == nil {
		return "none"
	}
	var out string
	if s.Every != "" {
		d, err := ParseEvery(s.Every)
		switch {
		case err != nil:
			out = "every " + s.Every
		case d%(24*time.Hour) == 0:
			out = fmt.Sprintf("every %d d", d/(24*time.Hour))
		case d%time.Hour == 0:
			out = fmt.Sprintf("every %d h", d/time.Hour)
		default:
			out = fmt.Sprintf("every %d min", d/time.Minute)
		}
	} else {
		days := "daily"
		if len(s.Days) > 0 {
			days = strings.Join(s.Days, ",")
		}
		out = days + " at " + s.At
	}
	if s.Paused {
		out += " (paused)"
	}
	return out
}
