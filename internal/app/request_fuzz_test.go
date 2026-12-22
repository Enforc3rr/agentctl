package app

import (
	"strings"
	"testing"
)

// Sentences written from what the words mean, not from what the code does.
// want: "asks" (a question), "none" (no schedule, no question), or the
// schedule as Describe-free form: "every:5m" or "at:09:00" (days after "/").
func TestRequestScheduleFuzz(t *testing.T) {
	cases := []struct{ in, want string }{
		{"assign it to a agent, work of that agent would be to keep on monitor health of my VMs every 5 mins in prateek-devbox, use claude code cli for it.", "every:5m"},
		{"check my VMs every 5 minutes", "every:5m"},
		{"check my VMs every five minutes", "every:5m"},
		{"every 15 minutes look at the disk usage", "every:15m"},
		{"run every 30 min", "every:30m"},
		{"every hour summarize the logs", "every:1h"},
		{"every 2 hours check the backups", "every:2h"},
		{"hourly check of the queue", "every:1h"},
		{"every minute ping the service", "every:1m"},
		{"run every 3 days", "every:3d"},
		{"every day at 9am check sales", "at:09:00"},
		{"every morning check the dashboards", "at:08:00"},
		{"every evening send a summary", "at:18:00"},
		{"every night clean up temp files", "at:22:00"},
		{"every weekday morning check the build", "at:08:00/weekdays"},
		{"at 14:30 every day check the logs", "at:14:30"},
		{"check disk at 6pm daily", "at:18:00"},
		{"every weekday at 9am look at the inbox", "at:09:00/weekdays"},
		{"on weekends at 10:00 check the cameras", "at:10:00/weekends"},
		{"every monday at 9am send the report", "at:09:00/mon"},
		{"do not run it every 5 minutes, just once", "asks"},
		{"not every 5 minutes", "asks"},
		{"never every 5 mins", "asks"},
		{"don't check every minute", "asks"},
		{"without checking every hour", "asks"},
		{"instead of every 5 minutes use every hour", "asks"},
		{"run at 9am and 5pm", "asks"},
		{"check at 8am and at 8pm", "asks"},
		{"every day at 9am and 3pm", "asks"},
		{"every 5 minutes on weekdays", "asks"},
		{"check errors on weekends every 5 minutes", "asks"},
		{"every hour on mondays", "asks"},
		{"every 5 minutes until 6pm", "asks"},
		{"between 9 and 5 every 5 minutes", "asks"},
		{"every 10 minutes except during lunch", "asks"},
		{"only every 10 minutes after the deploy", "asks"},
		{"every hour for the next 3 days", "asks"},
		{"every other day check the cache", "asks"},
		{"every second day clean up", "asks"},
		{"every third hour check", "asks"},
		{"weekly check the invoices", "asks"},
		{"monthly report of costs", "asks"},
		{"every week check the certs", "asks"},
		{"every 5 minuts", "asks"},
		{"every 2 hurs check it", "asks"},
		{"every 10 secs poll", "asks"},
		{"every 30 seconds poll the api", "asks"},
		{"every 10 days and 2 hours", "asks"},
		{"every 30 days run it", "asks"},
		{"twice a day check the site", "asks"},
		{"3 times an hour look at the queue", "asks"},
		{"check regularly that the service is up", "asks"},
		{"periodically look at the disk", "asks"},
		{"daily check of the sales", "asks"},
		{"on weekdays check the sales", "asks"},
		{"summarize errors for each hour", "none"},
		{"limit 100 requests per hour", "none"},
		{"the api allows 60 calls per minute so be careful", "none"},
		{"look at the last 24 hours of logs", "none"},
		{"show me the data for each day of last week", "none"},
		{"list my VMs", "none"},
		{"write a script that lists buckets", "none"},
		{"explain the retry every time it fails", "none"},
		{"check every VM in the project", "none"},
		{"look at every file in the folder", "none"},
		{"check every region", "none"},
		{"summarise the weekly sales numbers once", "none"},
		{"run it once", "none"},
		{"just run it one time", "none"},
		{"every error should be reported in the log", "none"},
		{"read the readme", "none"},
		{"fix the scheduler bug", "none"},
		{"I need a monitor for my desk", "none"},
		{"check the VMs, do not reboot them, every 10 minutes", "every:10m"},
		{"don't touch anything and check every 5 minutes", "every:5m"},
		{"check every 5 minutes and don't change anything", "every:5m"},
		{"list instances every 20 minutes, never delete", "every:20m"},
		{"keep an eye on the servers every 10 minutes", "every:10m"},
		{"every 45 minutes pull the metrics", "every:45m"},
		{"every 1 hour check", "every:1h"},
		{"every day at 07:00 look at the news", "at:07:00"},
		{"every day at 7:15am look at the news", "at:07:15"},
		{"every day at noon", "asks"},
		{"each morning check mail", "at:08:00"},
		{"every afternoon look at the queue", "at:14:00"},
		{"at 9 check the logs", "asks"},
		{"check the logs at 25:00", "asks"},
		{"every 5 minutes or every hour", "asks"},
		{"every 5 minutes and every hour", "asks"},
		{"check it every 5 minutes, and every day at 9am send a summary", "asks"},
	}
	if len(cases) < 80 {
		t.Fatalf("only %d cases", len(cases))
	}
	for _, c := range cases {
		r := ParseRequestSchedule(c.in)
		got := "none"
		switch {
		case r.Unclear != "":
			got = "asks"
		case r.Schedule != nil:
			s := r.Schedule
			if s.Every != "" {
				got = "every:" + s.Every
			} else {
				got = "at:" + s.At
				if len(s.Days) > 0 {
					d := strings.Join(s.Days, ",")
					switch d {
					case "mon,tue,wed,thu,fri":
						d = "weekdays"
					case "sat,sun":
						d = "weekends"
					}
					got += "/" + d
				}
			}
		}
		if got != c.want {
			t.Errorf("%q: got %s (%q), want %s", c.in, got, r.Unclear, c.want)
		}
	}
}

func TestOngoingWorkWords(t *testing.T) {
	for in, want := range map[string]bool{
		"keep watching my VMs":                        true,
		"monitor the servers":                         true,
		"monitor my VMs every 5 minutes":              true,
		"keep an eye on the queue":                    true,
		"I want an agent to monitor health of my VMs": true,
		"a monitor for my desk":                       false,
		"I need a new monitor":                        false,
		"write a script that watches a folder":        false,
		"review the daily report":                     false,
		"create an agent to review the daily report":  false,
		"fix the scheduler bug":                       false,
		"summarise the weekly sales numbers once":     false,
		"list my VMs":                                 false,
	} {
		if got := AsksOngoingWork(in); got != want {
			t.Errorf("AsksOngoingWork(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestNoStartWords(t *testing.T) {
	for in, want := range map[string]bool{
		"don't run any delete commands, just list VMs": false,
		"do not run it every 5 minutes":                false,
		"do not start it yet":                          true,
		"don't start it":                               true,
		"create it but do not start":                   true,
		"leave it stopped":                             true,
	} {
		if got := noStartRe.MatchString(in); got != want {
			t.Errorf("noStartRe(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestWordHitPerClause(t *testing.T) {
	for _, c := range []struct {
		text  string
		words []string
		want  int
	}{
		{"do not under any circumstances restart", []string{"restart"}, -1},
		{"monitor vms, do not reboot them but read serial logs", []string{"serial logs"}, 1},
		{"monitor vms, do not reboot them but read serial logs", []string{"reboot"}, -1},
		{"read serial logs but never restart", []string{"restart"}, -1},
		{"read serial logs but never restart", []string{"serial logs"}, 1},
		{"let it restart vms", []string{"restart"}, 1},
		{"nothing to do", []string{"vm"}, 0},
	} {
		if got := wordHit(c.text, c.words); got != c.want {
			t.Errorf("wordHit(%q, %v) = %d, want %d", c.text, c.words, got, c.want)
		}
	}
}

func TestAlertHitNeedsAlertWords(t *testing.T) {
	for in, want := range map[string]bool{
		"alert me on slack":                true,
		"tell me on discord when it fails": true,
		"notify slack":                     true,
		"monitor the VMs behind our slack bot every 5 minutes": false,
		"summarise the slack channel":                          false,
	} {
		if got := alertHit(in, "slack") || alertHit(in, "discord"); got != want {
			t.Errorf("alertHit(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestAccessTextIsTrue(t *testing.T) {
	if s := accessText("claude-code"); !strings.Contains(s, "read files in its own folder") || strings.Contains(s, "nothing else") {
		t.Fatal(s)
	}
}
