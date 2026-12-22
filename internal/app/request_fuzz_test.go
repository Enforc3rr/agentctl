package app

import (
	"context"
	"os/exec"
	goruntime "runtime"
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
		{"every day at noon", "at:12:00"},
		{"each morning check mail", "at:08:00"},
		{"every afternoon look at the queue", "at:14:00"},
		{"at 9 check the logs", "asks"},
		{"check the logs at 25:00", "asks"},
		{"every 5 minutes or every hour", "asks"},
		{"every 5 minutes and every hour", "asks"},
		{"every 5 mins check my vms but not at night", "asks"},
		{"check vms every 5 mins, except sunday", "asks"},
		{"check my vms every 10 minutes during office hours", "asks"},
		{"every 5 mins in the morning check vms", "asks"},
		{"run every 5 min for 2 days then stop", "asks"},
		{"check disk every hour starting tomorrow", "asks"},
		{"the job which runs every hour is failing, find out why", "none"},
		{"alert me if cpu is high for every 5 minutes", "asks"},
		{"every 5-10 minutes check vms", "asks"},
		{"check vms every 1.5 hours", "every:90m"},
		{"check vms every half hour", "every:30m"},
		{"every half an hour", "every:30m"},
		{"every quarter hour", "every:15m"},
		{"every hour and a half", "every:90m"},
		{"check vms every couple of minutes", "asks"},
		{"check vms with 5 mins gap", "every:5m"},
		{"har 5 minute me vms check karo", "asks"},
		{"check vms twice daily", "asks"},
		{"check vms after every 5 mins", "asks"},
		{"watch vms each 5 min, if down for 10 minutes tell me", "every:5m"},
		{"check every 5 minutes if any vm restarted in the last hour", "every:5m"},
		{"every 5 min for errors older than 2 hours", "every:5m"},
		{"look at errors from the last 3 hours every hour", "every:1h"},
		{"check logs from every pod every 15 minutes", "every:15m"},
		{"check each instance every 5 minutes", "every:5m"},
		{"every morning at 7:30 list my vms", "at:07:30"},
		{"at 8 in the evening check backups", "asks"},
		{"check at noon every day", "at:12:00"},
		{"at midnight every day", "at:00:00"},
		{"every noon", "at:12:00"},
		{"nightly backup check", "at:22:00"},
		{"every day 9pm", "at:21:00"},
		{"everyday at 6:30 pm", "at:18:30"},
		{"monday to friday at 8am", "at:08:00/weekdays"},
		{"mon-fri 9am", "at:09:00/weekdays"},
		{"on weekdays check each morning", "at:08:00/weekdays"},
		{"9am and 9pm daily", "asks"},
		{"run it daily at 9", "asks"},
		{"every sunday at 7", "asks"},
		{"every 5 mins but only on weekdays", "asks"},
		{"every 2 weeks", "asks"},
		{"once a week on friday at 5pm", "asks"},
		{"every 10 minuts", "asks"},
		{"evry 10 minutes", "asks"},
		{"every5minutes", "asks"},
		{"per 5 minutes", "asks"},
		{"kazda 5 minutes check", "asks"},
		{"in 5 minutes check the vm", "asks"},
		{"check the vm 5 minutes from now", "asks"},
		{"wait 5 minutes then check", "asks"},
		{"every 1 hour and 30 minutes", "asks"},
		{"every 5 to 10 minutes", "asks"},
		{"every 5 minutes please not every 5 hours", "asks"},
		{"run once every 5 minutes", "asks"},
		{"don't run it every minute, every 5 minutes is fine", "asks"},
		{"every 5 minutes (not every minute)", "asks"},
		{"monitor my VMs. every 5 minutes. no wait, every 10 minutes", "asks"},
		{"every 5 minutes, actually every 10", "asks"},
		{"every 24 hours", "every:1d"},
		{"every 100 minutes", "every:100m"},
		{"every 8 days", "asks"},
		{"every 30 sec", "asks"},
		{"daily at 9am utc check vms", "asks"},
		{"pls check my vms every 5 min, thanks", "every:5m"},
		{"i want agent check health of vm each 10 minutes", "every:10m"},
		{"agent for vm-5 every 5 minutes", "every:5m"},
		{"after every deploy check the vms", "none"},
		{"each time a vm goes down restart it", "none"},
		{"check it all the time", "none"},
		{"my cron runs every 5 minutes, check that it worked each morning", "asks"},
		{"every 5 mins or so check vms", "every:5m"},
		{"keep an eye on my gke cluster every 10 mins, use claude code", "every:10m"},
		{"every 5 minutes check vm-15 and vm-30 in project prod-7", "every:5m"},
		{"each hour look at disk usage above 80% and warn me", "every:1h"},
		{"every 10 min check logs of last 10 min", "every:10m"},
		{"every 15 minutes, weekends excluded, check my api", "asks"},
		{"check every 5 mins till friday", "asks"},
		{"check every 5 mins when market is open", "asks"},
		{"check every 20 mins from 9 to 6", "asks"},
		{"every 20 mins from 9 to 6", "asks"},
		{"every 5 mins on alternate days check vms", "asks"},
		{"every 5 mins check vms, skip holidays", "asks"},
		{"every 5 mins check vms, pause after midnight", "asks"},
		{"every 5 mins but slower after dinner", "asks"},
		{"tue-sat at 6pm rotate logs", "at:18:00/tue,wed,thu,fri,sat"},
		{"every 6 hours backup check", "every:6h"},
		{"every day at 9 am and pm", "asks"},
		{"daily 18:30 report on aws cost", "at:18:30"},
		{"first day of month at 9am check billing", "asks"},
		{"every month check billing", "asks"},
		{"check vms every 5 mins and restart after 3 failures", "every:5m"},
		{"check vms every 5 minutes with timeout of 30 seconds", "every:5m"},
		{"every 2 days at 5am clean up", "asks"},
		{"roz subah 9 baje vms check karo", "asks"},
		{"use claude code cli, 5 min interval, monitor vms", "every:5m"},
		{"every single minute check the api", "every:1m"},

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
		"do not run it now":                            true,
		"please don't start it yet":                    true,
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

func TestReviewQuotedTasks(t *testing.T) {
	for _, task := range []string{"line1\nline2 'q' \"dq\" $HOME `id` $(id) \\ ; & | > * ! #x", "-rf --x", "", "it's", "a\r\nb", "tab\there", "\u00e9 \u00fc \u65e5\u672c"} {
		if goruntime.GOOS == "windows" && strings.Contains(task, "\r") {
			continue // Git's bash drops the \r of a script it is given
		}
		q := quoteArgs([]string{task})[0]
		out, err := exec.Command("bash", "-c", "printf %s "+q).Output()
		if err != nil || string(out) != task {
			t.Errorf("quote %q -> %q got %q err=%v", task, q, out, err)
		}
	}
}

func TestFollowUpNamingARiskySetAsksIt(t *testing.T) {
	_, p, turn := fillPlan(t, "monitor my VMs every 5 minutes")
	answerUntilPlan(t, p, turn, map[string]string{"fillcloud.account": "dev", "fillcloud.role": "new"})
	turn, err := p.Ask(context.Background(), "also let it read serial logs")
	if err != nil {
		t.Fatal(err)
	}
	if turn.Question == nil || turn.Question.ID != "fillcloud.commands" || turn.Question.Default != "read-vms" || !strings.Contains(turn.Message, "not ticked") {
		t.Fatalf("%q %+v", turn.Message, turn.Question)
	}
	if turn.Question.Options[1].Warning == "" {
		t.Fatal("the warning is shown")
	}
}

func TestFollowUpThatChangesNothingSaysSo(t *testing.T) {
	_, p, turn := fillPlan(t, "monitor my VMs every 5 minutes")
	answerUntilPlan(t, p, turn, map[string]string{"fillcloud.account": "dev", "fillcloud.role": "new"})
	turn, err := p.Ask(context.Background(), "hmm ok")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(turn.Message, "did not change anything") {
		t.Fatalf("%q", turn.Message)
	}
}

func TestScheduleWordsSaysItAll(t *testing.T) {
	for _, c := range []struct {
		in, want string
	}{
		{"every 5 minutes", "every 5 minutes, all day, every day"},
		{"every hour", "every hour, all day, every day"},
		{"every weekday at 9am", "every weekday at 09:00"},
		{"every morning", "every day at 08:00"},
		{"every 2 days", "every 2 days"},
	} {
		r := ParseRequestSchedule(c.in)
		if r.Schedule == nil || ScheduleWords(r.Schedule) != c.want {
			t.Errorf("%q: %v %q", c.in, r.Schedule, ScheduleWords(r.Schedule))
		}
	}
}
