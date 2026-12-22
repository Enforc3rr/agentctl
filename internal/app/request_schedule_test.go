package app

import (
	"strings"
	"testing"
)

func TestParseRequestSchedule(t *testing.T) {
	cases := []struct {
		in      string
		every   string
		at      string
		days    string
		session string
		unclear bool
		none    bool
	}{
		{in: "assign it to a agent, work of that agent would be to keep on monitor health of my VMs every 5 mins in prateek-devbox, use claude code cli for it.", every: "5m"},
		{in: "check each 10 min", every: "10m"},
		{in: "every minute please", every: "1m"},
		{in: "run hourly", every: "1h"},
		{in: "every 2 hours", every: "2h"},
		{in: "every two hours", every: "2h"},
		{in: "every 3 days", every: "3d"},
		{in: "every morning", at: "08:00"},
		{in: "each night", at: "22:00"},
		{in: "every weekday morning", at: "08:00", days: "mon,tue,wed,thu,fri"},
		{in: "at 9am", at: "09:00"},
		{in: "at 9:30 pm on mondays and fridays", at: "21:30", days: "mon,fri"},
		{in: "every monday at 14:00", at: "14:00", days: "mon"},
		{in: "twice an hour", unclear: true},
		{in: "every 30 seconds", unclear: true},
		{in: "every 8 days", unclear: true},
		{in: "daily", unclear: true},
		{in: "check regularly", unclear: true},
		{in: "every 5 minutes and every morning", unclear: true},
		{in: "every 5 minutes, keep one session", every: "5m", session: "same"},
		{in: "every 5 minutes in a fresh session", every: "5m"},
		{in: "deploy an agent with AWS read access", none: true},
		{in: "review every file in the repo", none: true},
	}
	for _, c := range cases {
		r := ParseRequestSchedule(c.in)
		if c.unclear {
			if r.Schedule != nil || r.Unclear == "" {
				t.Errorf("%q: want unclear, got %+v", c.in, r)
			}
			continue
		}
		if c.none {
			if r.Schedule != nil || r.Unclear != "" {
				t.Errorf("%q: want nothing, got %+v", c.in, r)
			}
			continue
		}
		if r.Schedule == nil {
			t.Errorf("%q: no schedule (%+v)", c.in, r)
			continue
		}
		if r.Schedule.Every != c.every || r.Schedule.At != c.at || strings.Join(r.Schedule.Days, ",") != c.days {
			t.Errorf("%q: got every=%q at=%q days=%v", c.in, r.Schedule.Every, r.Schedule.At, r.Schedule.Days)
		}
		if r.Session != c.session {
			t.Errorf("%q: session %q, want %q", c.in, r.Session, c.session)
		}
	}
}
