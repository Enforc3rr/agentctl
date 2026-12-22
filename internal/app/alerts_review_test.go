package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Enforc3rr/agentctl/internal/alerts"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/transcript"
)

func texts(f *alertFix, t *testing.T) []string {
	var out []string
	for _, m := range f.chat(t) {
		out = append(out, m.Text)
	}
	return out
}

func anyHas(list []string, sub string) bool {
	for _, s := range list {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

// 1. A real problem after a noisy hour is sent, not dropped: a step into alert
// may use the reserve beyond the hourly limit.
func TestReviewRealOutageAfterNoiseUsesTheReserve(t *testing.T) {
	f := newAlertFix(t)
	f.setRules(t, RuleChange{Routes: map[string]*model.AlertRoute{"alert": route(true, "slack-ops")}})
	f.cycle(t, alertBase)
	at := alertBase.Add(time.Minute)
	for i := 0; i < alerts.MaxPerHour; i++ { // ten messages: alert, ok, alert, ok, ...
		lv := "alert"
		if i%2 == 1 {
			lv = "ok"
		}
		f.run(t, at, "completed", lv, "flap")
		f.cycle(t, at.Add(30*time.Second))
		at = at.Add(time.Minute)
	}
	n0 := len(f.chat(t))
	if n0 != alerts.MaxPerHour {
		t.Fatalf("%d messages before the outage", n0)
	}
	f.run(t, at, "completed", "alert", "REAL OUTAGE")
	f.cycle(t, at.Add(30*time.Second))
	c := texts(f, t)
	if len(c) != n0+1 || !strings.Contains(c[n0], "REAL OUTAGE") {
		t.Fatalf("the real outage was not sent: %v", c[n0:])
	}
	if h := f.hook.got(); !strings.Contains(h[len(h)-1], "REAL OUTAGE") {
		t.Fatalf("the webhook did not get it: %v", h)
	}
}

// 1. What the limit holds back stays pending: the current state goes out when
// the window has room, says it is late, and the muted notice says when.
func TestReviewHeldBackStateIsSentWhenTheLimitAllows(t *testing.T) {
	f := newAlertFix(t)
	f.setRules(t, RuleChange{Routes: map[string]*model.AlertRoute{"warning": route(true, "slack-ops"), "alert": route(true, "slack-ops")}})
	f.cycle(t, alertBase)
	at := alertBase.Add(time.Minute)
	for i := 0; i < 30; i++ { // warning, ok, warning, ok ...: only the limit gets out
		lv := "warning"
		if i%2 == 1 {
			lv = "ok"
		}
		f.run(t, at, "completed", lv, "flap")
		f.cycle(t, at.Add(30*time.Second))
		at = at.Add(time.Minute)
	}
	c := texts(f, t)
	last := c[len(c)-1]
	if !strings.Contains(last, "held back") || !strings.Contains(last, "will be sent from") || !strings.Contains(last, "UTC") {
		t.Fatalf("the notice does not say when sending resumes: %q", last)
	}
	// the flapping is over and the agent stays at warning: the state held back
	// by the limit goes out when the window has room, as the state it has then
	f.run(t, at, "completed", "warning", "STILL BAD")
	f.cycle(t, at.Add(30*time.Second))
	n := len(f.chat(t))
	f.cycle(t, at.Add(10*time.Minute))
	if len(f.chat(t)) != n {
		t.Fatalf("sent over the limit: %v", texts(f, t)[n:])
	}
	f.span(t, at.Add(30*time.Minute), at.Add(90*time.Minute), time.Minute, func(*alertInput) {})
	c = texts(f, t)
	if len(c) != n+1 || !strings.Contains(c[n], "STILL BAD") || !strings.Contains(c[n], "late") {
		t.Fatalf("the held-back state did not go out when the window opened: %v", c[n:])
	}
}

// 2. A clock set back must not hide later runs.
func TestReviewClockStepBackDoesNotHideLaterRuns(t *testing.T) {
	f := newAlertFix(t)
	f.cycle(t, alertBase)
	f.run(t, alertBase.Add(time.Hour-time.Minute), "completed", "ok", "fine") // the clock was an hour ahead
	f.cycle(t, alertBase.Add(time.Hour))
	f.run(t, alertBase.Add(5*time.Minute), "failed", "", "down") // corrected: an earlier id
	f.cycle(t, alertBase.Add(6*time.Minute))
	if c := texts(f, t); len(c) != 1 || !strings.Contains(c[0], "failed") {
		t.Fatalf("a failed run after a clock correction was not announced: %v", c)
	}
}

// 2. An agent that writes "ok" records with ids ahead of the clock cannot hide
// its later real failure.
func TestReviewForgedAheadOKRecordsDoNotHideAFailure(t *testing.T) {
	f := newAlertFix(t)
	f.cycle(t, alertBase)
	now := alertBase
	for i := 0; i < 4; i++ { // a new process each time, as the supervisor is
		now = now.Add(time.Minute)
		f.run(t, now.Add(4*time.Minute), "completed", "ok", "all good")
		f.cycle(t, now)
	}
	now = now.Add(time.Minute)
	f.run(t, now, "failed", "", "the real failure")
	f.cycle(t, now.Add(10*time.Second))
	if c := texts(f, t); len(c) != 1 || !strings.Contains(c[0], "failed") {
		t.Fatalf("the real failure was hidden: %v", c)
	}
}

// 3. More runs than one batch between two passes: none is skipped, a failure
// among them is announced and so is the recovery.
func TestReviewFailureFollowedByManyOKRunsIsStillAnnounced(t *testing.T) {
	f := newAlertFix(t)
	f.cycle(t, alertBase)
	at := alertBase.Add(time.Minute)
	f.run(t, at, "failed", "", "one failed run")
	for i := 0; i < 39; i++ { // the process was down for three hours
		at = at.Add(5 * time.Minute)
		f.run(t, at, "completed", "ok", "fine")
	}
	f.cycle(t, at.Add(time.Minute))
	f.cycle(t, at.Add(2*time.Minute)) // the rest of the batches
	c := texts(f, t)
	if len(c) != 2 || !strings.Contains(c[0], "failed") || !strings.Contains(c[1], "back to ok") {
		t.Fatalf("want the failure and its recovery, got %v", c)
	}
	if af := f.a.readAlertFile(f.ag.ID); len(af.Handled) != 40 {
		t.Fatalf("%d runs handled, want 40", len(af.Handled))
	}
}

// 2 and 3. The handled set stays bounded, ids of deleted runs leave it, and a
// run that is not in it is new.
func TestReviewHandledSetIsBoundedAndPruned(t *testing.T) {
	f := newAlertFix(t)
	f.cycle(t, alertBase)
	tdir := filepath.Join(f.dir, "transcripts")
	_ = os.MkdirAll(tdir, 0o700)
	t0 := alertBase.Add(-24 * 30 * time.Hour)
	for i := 0; i < maxHandled+300; i++ {
		s := t0.Add(time.Duration(i) * time.Minute)
		id := fmt.Sprintf("%s-%06x", s.Format("20060102T150405Z"), i)
		b, _ := json.Marshal(transcript.Meta{ID: id, Kind: transcript.KindSchedule, Start: s, End: s, Status: transcript.StatusCompleted, Level: "ok"})
		if err := os.WriteFile(filepath.Join(tdir, id+".meta.json"), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 100; i++ { // 25 per pass
		f.cycle(t, alertBase.Add(time.Duration(i)*time.Minute))
	}
	af := f.a.readAlertFile(f.ag.ID)
	if len(af.Handled) > maxHandled || af.Floor == "" {
		t.Fatalf("%d ids kept, floor %q", len(af.Handled), af.Floor)
	}
	// nothing is looked at twice, and a deleted run leaves the set
	gone := af.Handled[len(af.Handled)-1]
	_ = os.Remove(filepath.Join(tdir, gone+".meta.json"))
	f.cycle(t, alertBase.Add(time.Hour))
	af = f.a.readAlertFile(f.ag.ID)
	for _, id := range af.Handled {
		if id == gone {
			t.Fatal("the id of a deleted run is still remembered")
		}
	}
	if b, _ := os.ReadFile(f.a.alertFilePath(f.ag.ID)); len(b) > 200<<10 {
		t.Fatalf("the state file is %d bytes", len(b))
	}
	if len(f.chat(t)) != 0 {
		t.Fatal("old ok runs caused messages")
	}
}

// 4. The mark counts a failed run on a webhook-only route, and on none.
func TestReviewMarkCountsRunsWhateverTheRoute(t *testing.T) {
	f := newAlertFix(t)
	f.setRules(t, RuleChange{Routes: map[string]*model.AlertRoute{"alert": route(false, "slack-ops"), "warning": route(false)}})
	f.run(t, alertBase, "failed", "", "down")
	f.run(t, alertBase.Add(5*time.Minute), "completed", "warning", "meh")
	m := f.a.AlertMarks(loadState(t, f.a))[f.ag.ID]
	if m.Count != 2 || m.Class != "alert" {
		t.Fatalf("mark %+v", m)
	}
}

// 4. An interrupted run counts as failed.
func TestReviewInterruptedRunIsFailed(t *testing.T) {
	f := newAlertFix(t)
	f.cycle(t, alertBase)
	f.run(t, alertBase.Add(time.Minute), transcript.StatusInterrupted, "", "the supervisor died")
	f.cycle(t, alertBase.Add(2*time.Minute))
	if c := texts(f, t); len(c) != 1 || !strings.Contains(c[0], "failed") {
		t.Fatalf("an interrupted run was not reported as failed: %v", c)
	}
}

// 5. A webhook that is down keeps the newest message, retries with a wait, says
// how late it is, never stores the URL, and shows in the agents list.
func TestReviewFailingWebhookQueuesNewestStateAndRetries(t *testing.T) {
	f := newAlertFix(t)
	f.setRules(t, RuleChange{Routes: map[string]*model.AlertRoute{"alert": route(false, "slack-ops"), "warning": route(false, "slack-ops")}})
	f.cycle(t, alertBase)
	f.hook.mu.Lock()
	f.hook.status = 500
	f.hook.mu.Unlock()
	at := alertBase.Add(time.Minute)
	f.run(t, at, "completed", "warning", "first state")
	f.cycle(t, at.Add(time.Minute))
	f.run(t, at.Add(2*time.Minute), "completed", "alert", "newest state")
	f.cycle(t, at.Add(3*time.Minute))
	af := f.a.readAlertFile(f.ag.ID)
	if len(af.Queue) != 1 || !strings.Contains(af.Queue["slack-ops"].Event.Body, "newest state") {
		t.Fatalf("queue %+v", af.Queue)
	}
	if m := f.a.AlertMarks(loadState(t, f.a))[f.ag.ID]; m.Hooks != 1 {
		t.Fatalf("a failing webhook is not in the list's mark: %+v", m)
	}
	b, _ := os.ReadFile(f.a.alertFilePath(f.ag.ID))
	if strings.Contains(string(b), "SECRETSECRET") || strings.Contains(string(b), f.hook.srv.URL) {
		t.Fatal("the URL is in the host file")
	}
	// the webhook comes back; the retry waits for its back-off, then sends only the newest state
	f.hook.mu.Lock()
	f.hook.status = 0
	n := len(f.hook.bodies)
	f.hook.mu.Unlock()
	f.cycle(t, at.Add(3*time.Minute+10*time.Second)) // too early
	if len(f.hook.got()) != n {
		t.Fatal("retried before the wait was over")
	}
	f.cycle(t, at.Add(3*time.Hour))
	g := f.hook.got()[n:]
	if len(g) != 1 || !strings.Contains(g[0], "newest state") || strings.Contains(g[0], "first state") || !strings.Contains(g[0], "late") {
		t.Fatalf("webhook got %v", g)
	}
	if af = f.a.readAlertFile(f.ag.ID); len(af.Queue) != 0 || !af.Webhooks["slack-ops"].OK {
		t.Fatalf("queue %+v status %+v", af.Queue, af.Webhooks)
	}
}

// 5. A webhook that stays down for 24 hours is given up on, and the status says so.
func TestReviewWebhookGivenUpAfter24Hours(t *testing.T) {
	f := newAlertFix(t)
	off := "0" // no reminders: each one would be a new message
	f.setRules(t, RuleChange{Routes: map[string]*model.AlertRoute{"alert": route(false, "slack-ops")}, Remind: &off})
	f.cycle(t, alertBase)
	f.hook.mu.Lock()
	f.hook.status = 500
	f.hook.mu.Unlock()
	f.run(t, alertBase.Add(time.Minute), "failed", "", "down")
	f.cycle(t, alertBase.Add(2*time.Minute))
	for h := 1; h <= 26; h++ {
		f.cycle(t, alertBase.Add(time.Duration(h)*time.Hour))
	}
	af := f.a.readAlertFile(f.ag.ID)
	if len(af.Queue) != 0 || af.Webhooks["slack-ops"].OK || !strings.Contains(af.Webhooks["slack-ops"].Error, "given up") {
		t.Fatalf("queue %+v status %+v", af.Queue, af.Webhooks)
	}
}

// span runs a pass every step from one time to another, as the host process does
// (a gap of minutes would look like the machine had slept).
func (f *alertFix) span(t *testing.T, from, to time.Time, step time.Duration, edit func(*alertInput)) {
	t.Helper()
	for at := from; !at.After(to); at = at.Add(step) {
		f.cycleWith(t, at, edit)
	}
}

func (f *alertFix) dog(every string, since time.Time) func(*alertInput) {
	return func(in *alertInput) {
		in.Schedule = &model.Schedule{Every: every}
		in.Since = since
	}
}

// 6. An agent that stops producing runs is reported once, then follows the
// reminder and recovery rules.
func TestReviewWatchdogReportsAScheduleThatStoppedAndItsRecovery(t *testing.T) {
	f := newAlertFix(t)
	d := f.dog("5m", alertBase)
	f.cycleWith(t, alertBase, d)
	f.run(t, alertBase.Add(time.Minute), "completed", "ok", "fine")
	f.span(t, alertBase.Add(2*time.Minute), alertBase.Add(25*time.Minute), 2*time.Minute, d) // still healthy: under 30 minutes since the last run
	if len(f.chat(t)) != 0 {
		t.Fatalf("an agent within its limit was reported: %v", texts(f, t))
	}
	f.span(t, alertBase.Add(26*time.Minute), alertBase.Add(120*time.Minute), 2*time.Minute, d) // nothing for 90 minutes: one message, not one per pass
	c := texts(f, t)
	if len(c) != 1 || !strings.Contains(c[0], "no completed run since 10:02 UTC") {
		t.Fatalf("want one watchdog alert, got %v", c)
	}
	// a skipped run does not count as completed
	f.run(t, alertBase.Add(125*time.Minute), transcript.StatusSkipped, "", "previous run still going")
	f.span(t, alertBase.Add(122*time.Minute), alertBase.Add(126*time.Minute), 2*time.Minute, d)
	if len(f.chat(t)) != 1 {
		t.Fatalf("a skipped run ended the alert: %v", texts(f, t))
	}
	// reminders follow the usual 6 hour rule
	f.span(t, alertBase.Add(128*time.Minute), alertBase.Add(7*time.Hour), 2*time.Minute, d)
	if c = texts(f, t); len(c) != 2 || !strings.Contains(c[1], "reminder") {
		t.Fatalf("no reminder: %v", c)
	}
	// a completed run: back to normal, one recovery message
	f.run(t, alertBase.Add(7*time.Hour+time.Minute), "completed", "ok", "fine again")
	f.span(t, alertBase.Add(7*time.Hour+2*time.Minute), alertBase.Add(7*time.Hour+4*time.Minute), 2*time.Minute, d)
	if c = texts(f, t); len(c) != 3 || !strings.Contains(c[2], "works again") {
		t.Fatalf("no recovery: %v", c)
	}
}

// 6. A machine that slept is not an agent that stopped: count from the wake.
func TestReviewWatchdogCountsFromWake(t *testing.T) {
	f := newAlertFix(t)
	d := f.dog("5m", alertBase)
	f.cycleWith(t, alertBase, d)
	f.run(t, alertBase.Add(time.Minute), "completed", "ok", "fine")
	f.cycleWith(t, alertBase.Add(time.Minute+30*time.Second), d)
	wake := alertBase.Add(8 * time.Hour) // the lid was closed all night
	f.span(t, wake, wake.Add(20*time.Second), 10*time.Second, d)
	if len(f.chat(t)) != 0 {
		t.Fatalf("a sleep was reported as a stopped schedule: %v", texts(f, t))
	}
	f.span(t, wake.Add(time.Minute), wake.Add(40*time.Minute), time.Minute, d) // and if it does not run after waking either, it is
	if c := texts(f, t); len(c) != 1 || !strings.Contains(c[0], "no completed run") {
		t.Fatalf("%v", c)
	}
}

// 6. A time of day that was missed by more than an hour.
func TestReviewWatchdogForATimeOfDay(t *testing.T) {
	f := newAlertFix(t)
	at := func(in *alertInput) {
		in.Schedule = &model.Schedule{At: "08:00"}
		in.Since = alertBase.Add(-5 * time.Hour) // started at 05:00
	}
	f.span(t, alertBase.Add(-2*time.Hour), alertBase.Add(-70*time.Minute), 2*time.Minute, at) // 08:00 to 08:50: due, within the hour
	if len(f.chat(t)) != 0 {
		t.Fatalf("reported too early: %v", texts(f, t))
	}
	f.span(t, alertBase.Add(-68*time.Minute), alertBase.Add(-50*time.Minute), 2*time.Minute, at) // 09:10, more than an hour late
	if c := texts(f, t); len(c) != 1 || !strings.Contains(c[0], "no completed run") {
		t.Fatalf("%v", c)
	}
	// it ran after all (late)
	f.run(t, alertBase.Add(-45*time.Minute), "completed", "ok", "done")
	f.span(t, alertBase.Add(-48*time.Minute), alertBase.Add(-44*time.Minute), 2*time.Minute, at)
	if c := texts(f, t); len(c) != 2 || !strings.Contains(c[1], "works again") {
		t.Fatalf("%v", c)
	}
}

// 7. The agents list's refresh must not read the run folders again when they did not change.
func TestReviewListRefreshReadsNothingWhenRunsDidNotChange(t *testing.T) {
	f := newAlertFix(t)
	tdir := filepath.Join(f.dir, "transcripts")
	_ = os.MkdirAll(tdir, 0o700)
	t0 := alertBase.Add(-30 * 24 * time.Hour)
	for i := 0; i < 5000; i++ {
		s := t0.Add(time.Duration(i) * time.Minute)
		id := fmt.Sprintf("%s-%06x", s.Format("20060102T150405Z"), i)
		lv := "ok"
		if i == 4990 {
			lv = "alert"
		}
		b, _ := json.Marshal(transcript.Meta{ID: id, Kind: transcript.KindSchedule, Start: s, End: s, Status: transcript.StatusCompleted, Level: lv})
		_ = os.WriteFile(filepath.Join(tdir, id+".meta.json"), b, 0o600)
	}
	old := time.Now().Add(-time.Minute)
	_ = os.Chtimes(tdir, old, old)
	st := loadState(t, f.a)
	if m := f.a.AlertMarks(st)[f.ag.ID]; m.Count != 1 {
		t.Fatalf("mark %+v", m)
	}
	f.a.LatestRuns(st)
	l0, r0 := transcript.CacheStats()
	start := time.Now()
	for i := 0; i < 10; i++ {
		f.a.AlertMarks(st)
		f.a.LatestRuns(st)
	}
	if l, r := transcript.CacheStats(); l != l0 || r != r0 {
		t.Fatalf("a refresh of unchanged runs listed %d times and read %d files", l-l0, r-r0)
	}
	if per := time.Since(start) / 10; per > 50*time.Millisecond { // the counts above are the real check; this only catches a blow-up
		t.Fatalf("%v per refresh for one agent with 5000 runs", per)
	}
}
