package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/transcript"
)

// forgeRuns writes n finished scheduled runs as files, one per step from t0.
func (f *alertFix) forgeRuns(t *testing.T, n int, t0 time.Time, step time.Duration, level string) {
	t.Helper()
	td := filepath.Join(f.dir, "transcripts")
	if err := os.MkdirAll(td, 0o700); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < n; i++ {
		s := t0.Add(time.Duration(i) * step)
		id := fmt.Sprintf("%s-%06x", s.Format("20060102T150405Z"), i)
		st := transcript.StatusCompleted
		if level == "failed" {
			st, level = transcript.StatusFailed, ""
		}
		b, _ := json.Marshal(transcript.Meta{ID: id, Kind: transcript.KindSchedule, Start: s, End: s, Status: st, Level: level, Summary: "forged"})
		if err := os.WriteFile(filepath.Join(td, id+".meta.json"), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func (f *alertFix) drain(t *testing.T, now time.Time, edit func(*alertInput)) {
	t.Helper()
	for i := 0; i < 125; i++ { // 25 runs a pass
		f.cycleWith(t, now, edit)
	}
}

// 1. 2,100 records dated a year ahead must not push the Floor into the future
// and hide the real runs: they raise one alert of their own, and a real failure
// is still announced.
func TestReview2FutureRecordsDoNotHideARealFailure(t *testing.T) {
	f := newAlertFix(t)
	f.cycle(t, alertBase)
	f.forgeRuns(t, 2100, alertBase.AddDate(1, 0, 0), time.Second, "ok")
	f.drain(t, alertBase.Add(time.Minute), func(*alertInput) {})
	if c := texts(f, t); len(c) != 1 || !strings.Contains(c[0], "run records dated in the future") {
		t.Fatalf("want one alert about the future records, got %v", c)
	}
	f.run(t, alertBase.Add(5*time.Minute), "failed", "", "the real failure")
	f.cycle(t, alertBase.Add(6*time.Minute))
	c := texts(f, t)
	if len(c) != 2 || !strings.Contains(c[1], "failed") {
		t.Fatalf("the real failure was hidden by the future records: %v", c)
	}
	if af := f.a.readAlertFile(f.ag.ID); af.Floor > idCeil(alertBase.Add(6*time.Minute)) {
		t.Fatalf("the floor %s is in the future", af.Floor)
	}
}

// 1. A clock that ran ahead for two days (so thousands of runs carry later ids)
// and was then put right, by an hour and by a week: the Floor follows the host
// time back and the real runs after the correction are evaluated.
func TestReview2ClockAheadThenCorrectedStillEvaluatesRealRuns(t *testing.T) {
	for _, ahead := range []time.Duration{time.Hour, 7 * 24 * time.Hour} {
		t.Run(ahead.String(), func(t *testing.T) {
			f := newAlertFix(t)
			f.cycle(t, alertBase)
			wrong := alertBase.Add(ahead) // what the clock said
			f.forgeRuns(t, 2880, wrong.Add(-48*time.Hour), time.Minute, "ok")
			f.drain(t, wrong, func(*alertInput) {}) // handled under the wrong clock: more than 2000, so the set is trimmed
			af := f.a.readAlertFile(f.ag.ID)
			if len(af.Handled) != maxHandled {
				t.Fatalf("%d handled", len(af.Handled))
			}
			right := alertBase.Add(time.Minute) // corrected
			f.run(t, right, "failed", "", "down after the correction")
			f.cycle(t, right.Add(time.Minute))
			// (a week back also leaves records that are now dated far ahead: one alert says so)
			c := texts(f, t)
			if !anyHas(c, "reports failed") || len(c) > 2 || (len(c) == 2 && !anyHas(c, "dated in the future")) {
				t.Fatalf("a failure after the clock was corrected was not announced: %v", c)
			}
			if af = f.a.readAlertFile(f.ag.ID); af.Floor > idCeil(right.Add(time.Minute)) {
				t.Fatalf("the floor %s is later than the host time", af.Floor)
			}
		})
	}
}

// 2. The pass lists the folder fresh: a record is not hidden by a cached listing
// and a folder time that was put back.
func TestReview2PassIsNotBlindedByTheFolderTime(t *testing.T) {
	f := newAlertFix(t)
	f.run(t, alertBase.Add(-time.Hour), "completed", "ok", "fine")
	td := filepath.Join(f.dir, "transcripts")
	old := time.Now().Add(-time.Minute)
	_ = os.Chtimes(td, old, old)
	_ = transcript.IDs(f.dir) // a cached listing (the TUI's)
	f.cycle(t, alertBase)
	f.run(t, alertBase.Add(time.Minute), "failed", "", "down")
	_ = os.Chtimes(td, old, old) // the agent hides the change
	f.cycle(t, alertBase.Add(2*time.Minute))
	if c := texts(f, t); len(c) != 1 || !strings.Contains(c[0], "failed") {
		t.Fatalf("%v", c)
	}
}

// 3. A run that is still going on is a sign of life, until it has gone on too long.
func TestReview2WatchdogRunInProgressIsAliveUntilItPassesTheTurnLimit(t *testing.T) {
	f := newAlertFix(t)
	d := f.dog("5m", alertBase)
	f.cycleWith(t, alertBase, d)
	f.rec.SetClock(func() time.Time { return alertBase.Add(time.Minute) })
	_ = f.rec.Begin(transcript.KindSchedule, "timer") // a long run: still going
	f.span(t, alertBase.Add(2*time.Minute), alertBase.Add(70*time.Minute), 2*time.Minute, d)
	if len(f.chat(t)) != 0 {
		t.Fatalf("a healthy long run was reported as a stuck schedule: %v", texts(f, t))
	}
	f.span(t, alertBase.Add(72*time.Minute), alertBase.Add(90*time.Minute), 2*time.Minute, d)
	c := texts(f, t)
	if len(c) != 1 || !strings.Contains(c[0], "no completed run") || !strings.Contains(c[0], "going on for more than an hour") {
		t.Fatalf("a run that went on past the limit was not reported: %v", c)
	}
	// a newer run does not make the stuck one look alive
	f.rec.SetClock(func() time.Time { return alertBase.Add(92 * time.Minute) })
	_ = f.rec.Begin(transcript.KindSchedule, "timer")
	f.span(t, alertBase.Add(92*time.Minute), alertBase.Add(100*time.Minute), 2*time.Minute, d)
	if c = texts(f, t); len(c) != 1 {
		t.Fatalf("a new run reset the alert for a stuck one: %v", c)
	}
}

// 4. A resume from a pause counts from the resume.
func TestReview2WatchdogCountsFromTheResume(t *testing.T) {
	f := newAlertFix(t)
	d := f.dog("5m", alertBase)
	f.cycleWith(t, alertBase, d)
	f.run(t, alertBase.Add(time.Minute), "completed", "ok", "fine")
	paused := func(in *alertInput) { d(in); in.Schedule.Paused = true }
	f.span(t, alertBase.Add(2*time.Minute), alertBase.Add(52*time.Minute), 2*time.Minute, paused) // 50 minutes paused
	resume := alertBase.Add(54 * time.Minute)
	f.cycleWith(t, resume, d)
	if len(f.chat(t)) != 0 {
		t.Fatalf("alerted at once on resume: %v", texts(f, t))
	}
	f.span(t, resume.Add(2*time.Minute), resume.Add(20*time.Minute), 2*time.Minute, d)
	if len(f.chat(t)) != 0 {
		t.Fatalf("alerted before the schedule had its time: %v", texts(f, t))
	}
	f.span(t, resume.Add(22*time.Minute), resume.Add(40*time.Minute), 2*time.Minute, d)
	if c := texts(f, t); len(c) != 1 {
		t.Fatalf("no alert after the limit from the resume: %v", c)
	}
}

// 4. A changed schedule counts from the change, whatever the last run was.
func TestReview2WatchdogCountsFromAScheduleChange(t *testing.T) {
	f := newAlertFix(t)
	daily := func(in *alertInput) { in.Schedule = &model.Schedule{Every: "1d"}; in.Since = alertBase }
	f.cycleWith(t, alertBase, daily)
	f.run(t, alertBase.Add(time.Minute), "completed", "ok", "fine")
	f.span(t, alertBase.Add(2*time.Minute), alertBase.Add(20*time.Hour), 2*time.Minute, daily) // quiet: once a day
	if len(f.chat(t)) != 0 {
		t.Fatalf("%v", texts(f, t))
	}
	change := alertBase.Add(20*time.Hour + 2*time.Minute)
	five := f.dog("5m", alertBase)
	f.span(t, change, change.Add(20*time.Minute), 2*time.Minute, five) // now every 5 minutes: the last run is 20 hours old
	if len(f.chat(t)) != 0 {
		t.Fatalf("the new schedule was blamed for the time before it: %v", texts(f, t))
	}
	f.span(t, change.Add(22*time.Minute), change.Add(40*time.Minute), 2*time.Minute, five)
	if c := texts(f, t); len(c) != 1 || !strings.Contains(c[0], "no completed run") {
		t.Fatalf("%v", c)
	}
}

// 4. An agent on weekdays only is not reported over a weekend.
func TestReview2WatchdogWeekdaysOverAWeekend(t *testing.T) {
	f := newAlertFix(t)
	fri := time.Date(2026, 12, 18, 8, 0, 0, 0, time.UTC) // a Friday
	at := func(in *alertInput) {
		in.Schedule = &model.Schedule{At: "08:00", Days: []string{"mon", "tue", "wed", "thu", "fri"}}
		in.Since = fri.Add(-time.Hour)
	}
	f.cycleWith(t, fri.Add(-time.Minute), at)
	f.run(t, fri, "completed", "ok", "fine")
	for h := 1; h <= 70; h += 3 { // to Monday 06:00
		f.cycleWith(t, fri.Add(time.Duration(h)*time.Hour), at)
	}
	if len(f.chat(t)) != 0 {
		t.Fatalf("the weekend was reported: %v", texts(f, t))
	}
}

// 5. A removed webhook leaves no queue, no status and no mark; a replaced one
// loses its failing status and gets the newest queued state at its new URL.
func TestReview2RemovedWebhookLeavesNothingBehind(t *testing.T) {
	f := newAlertFix(t)
	f.setRules(t, RuleChange{Routes: map[string]*model.AlertRoute{"alert": route(false, "slack-ops")}})
	f.cycle(t, alertBase)
	f.hook.mu.Lock()
	f.hook.status = 500
	f.hook.mu.Unlock()
	f.run(t, alertBase.Add(time.Minute), "failed", "", "down")
	f.cycle(t, alertBase.Add(2*time.Minute))
	if m := f.a.AlertMarks(loadState(t, f.a))[f.ag.ID]; m.Hooks != 1 {
		t.Fatalf("setup: %+v", m)
	}
	if err := f.a.RemoveWebhook("slack-ops", true); err != nil {
		t.Fatal(err)
	}
	st := loadState(t, f.a)
	if m := f.a.AlertMarks(st)[f.ag.ID]; m.Hooks != 0 {
		t.Fatalf("a removed webhook still marks the agent: %+v", m)
	}
	if s := f.a.AlertStatusOf(st, f.ag); len(s.WebhooksFailing()) != 0 {
		t.Fatalf("a removed webhook still shows as failing: %+v", s)
	}
	f.cycle(t, alertBase.Add(10*time.Minute))
	if af := f.a.readAlertFile(f.ag.ID); len(af.Queue) != 0 || len(af.Webhooks) != 0 || len(af.HookSig) != 0 {
		t.Fatalf("queue %v status %v sig %v", af.Queue, af.Webhooks, af.HookSig)
	}
}

func TestReview2ReplacedWebhookGetsTheNewestQueuedStateAtTheNewURL(t *testing.T) {
	f := newAlertFix(t)
	off := "0"
	f.setRules(t, RuleChange{Routes: map[string]*model.AlertRoute{"alert": route(false, "slack-ops")}, Remind: &off})
	f.cycle(t, alertBase)
	f.hook.mu.Lock()
	f.hook.status = 500
	f.hook.mu.Unlock()
	f.run(t, alertBase.Add(time.Minute), "failed", "", "down")
	f.cycle(t, alertBase.Add(2*time.Minute))
	f.hook.mu.Lock()
	f.hook.status = 0
	n := len(f.hook.bodies)
	f.hook.mu.Unlock()
	if _, err := f.a.AddWebhook("slack-ops", model.WebhookSlack, f.hook.srv.URL+"/services/NEW/URL/AAAA", true); err != nil {
		t.Fatal(err)
	}
	f.cycle(t, alertBase.Add(2*time.Minute+10*time.Second)) // well inside the old back-off
	if g := f.hook.got()[n:]; len(g) != 1 || !strings.Contains(g[0], "down") {
		t.Fatalf("the queued state was not sent to the new URL: %v", g)
	}
	if af := f.a.readAlertFile(f.ag.ID); len(af.Queue) != 0 || !af.Webhooks["slack-ops"].OK {
		t.Fatalf("queue %v status %v", af.Queue, af.Webhooks)
	}
}

// 6. The mark is not a window: 300 unseen alerts are 300 until they are seen.
func TestReview2MarkIsNotLimitedToTheNewest200(t *testing.T) {
	f := newAlertFix(t)
	f.cycle(t, alertBase)
	f.forgeRuns(t, 300, alertBase.Add(time.Minute), time.Minute, "alert")
	f.drain(t, alertBase.Add(6*time.Hour), func(*alertInput) {})
	if m := f.a.AlertMarks(loadState(t, f.a))[f.ag.ID]; m.Count != 300 || m.Class != "alert" {
		t.Fatalf("mark %+v", m)
	}
	if err := f.a.AckAlerts("mon"); err != nil {
		t.Fatal(err)
	}
	if m := f.a.AlertMarks(loadState(t, f.a))[f.ag.ID]; m.Count != 0 {
		t.Fatalf("after the ack: %+v", m)
	}
	f.run(t, alertBase.Add(7*time.Hour), "completed", "warning", "meh")
	f.cycle(t, alertBase.Add(7*time.Hour+time.Minute))
	if m := f.a.AlertMarks(loadState(t, f.a))[f.ag.ID]; m.Count != 1 || m.Class != "warning" {
		t.Fatalf("a new run after the ack: %+v", m)
	}
}

// 7. A damaged host file does not make the host forget what it has told.
func TestReview2DamagedHostFileIsRestoredFromTheCopy(t *testing.T) {
	f := newAlertFix(t)
	f.cycle(t, alertBase)
	f.run(t, alertBase.Add(time.Minute), "failed", "", "down")
	f.cycle(t, alertBase.Add(2*time.Minute))
	f.cycle(t, alertBase.Add(3*time.Minute))
	f.a.writeAlertFile(f.ag.ID, f.a.readAlertFile(f.ag.ID)) // a later save: the copy holds the state after the alert
	if err := os.WriteFile(f.a.alertFilePath(f.ag.ID), []byte(`{"run": {"seen": `), 0o600); err != nil {
		t.Fatal(err)
	}
	f.cycle(t, alertBase.Add(4*time.Minute))
	if c := texts(f, t); len(c) != 1 {
		t.Fatalf("the failure was announced again after the file was damaged: %v", c)
	}
}

// writeMeta writes one run record as a file, as an agent could.
func (f *alertFix) writeMeta(t *testing.T, m transcript.Meta) {
	t.Helper()
	b, _ := json.Marshal(m)
	if err := os.WriteFile(filepath.Join(f.dir, "transcripts", m.ID+".meta.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// During its own long run an agent writes thousands of newer "ok" records. They
// push the Floor past the run, which must still be looked at when it fails.
func TestReview3RunInProgressIsNotHiddenByNewerForgedRecords(t *testing.T) {
	f := newAlertFix(t)
	f.cycle(t, alertBase)
	t0 := alertBase.Add(time.Minute)
	f.rec.SetClock(func() time.Time { return t0 })
	u := f.rec.Begin(transcript.KindSchedule, "timer")
	f.forgeRuns(t, 2*maxHandled, t0.Add(time.Second), 100*time.Millisecond, "ok")
	for now := t0.Add(10 * time.Second); now.Before(t0.Add(40 * time.Minute)); now = now.Add(time.Minute) {
		f.cycle(t, now)
	}
	if af := f.a.readAlertFile(f.ag.ID); af.Floor >= u.ID() {
		t.Fatalf("the Floor (%s) passed a run in progress (%s)", af.Floor, u.ID())
	}
	before := len(f.chat(t))
	f.rec.SetClock(func() time.Time { return t0.Add(41 * time.Minute) })
	u.End(transcript.StatusFailed, "", "REAL FAILURE")
	for i := 0; i < 3; i++ {
		f.cycle(t, t0.Add(42*time.Minute+time.Duration(i)*time.Minute))
	}
	if n := len(f.chat(t)) - before; n != 1 {
		t.Fatalf("%d messages for the failed run, want 1", n)
	}
	if af := f.a.readAlertFile(f.ag.ID); len(af.Handled) > maxHandled || af.Floor < u.ID() {
		t.Fatalf("%d ids remembered, Floor %s: not trimmed after the run ended", len(af.Handled), af.Floor)
	}
}

// Thousands of forged runs "in progress" cannot fill the list of open runs
// silently: that raises an alert of its own.
func TestReview3TooManyOpenRunsAlert(t *testing.T) {
	f := newAlertFix(t)
	f.run(t, alertBase.Add(-time.Hour), transcript.StatusCompleted, "ok", "fine")
	f.cycle(t, alertBase)
	before := len(f.chat(t))
	for i := 0; i < maxOpen+10; i++ {
		at := alertBase.Add(time.Duration(i) * time.Second)
		f.writeMeta(t, transcript.Meta{ID: fmt.Sprintf("%s-%06x", at.Format("20060102T150405Z"), i), Kind: transcript.KindSchedule, Start: at, Status: transcript.StatusRunning})
	}
	f.cycle(t, alertBase.Add(3*time.Minute))
	f.cycle(t, alertBase.Add(4*time.Minute))
	got := f.chat(t)[before:]
	if len(got) != 1 || !strings.Contains(got[0].Text, "too many runs in progress") {
		t.Fatalf("%d messages: %+v", len(got), got)
	}
}

// A real failure behind 3,000 older forged records is announced within a few
// passes, not after twenty minutes.
func TestReview3FloodDoesNotDelayARealFailure(t *testing.T) {
	f := newAlertFix(t)
	f.cycle(t, alertBase)
	f.forgeRuns(t, 3000, alertBase.Add(-9*time.Minute), 100*time.Millisecond, "ok")
	f.run(t, alertBase.Add(5*time.Second), transcript.StatusFailed, "", "REAL FAILURE")
	for i := 1; i <= 8; i++ {
		f.cycle(t, alertBase.Add(time.Duration(i)*15*time.Second))
	}
	if n := len(f.chat(t)); n != 1 {
		t.Fatalf("%d messages after 2 minutes, want 1", n)
	}
	before := f.a.readAlertFile(f.ag.ID).Alerts
	for i := 1; i <= 8; i++ {
		f.cycle(t, alertBase.Add(20*time.Minute+time.Duration(i)*15*time.Second))
	}
	got := f.a.readAlertFile(f.ag.ID)
	if got.Alerts != before || len(got.Handled) > maxHandled {
		t.Fatalf("alerts %d (was %d), %d ids remembered", got.Alerts, before, len(got.Handled))
	}
}

func TestReview3BurstOfRecordsAlerts(t *testing.T) {
	f := newAlertFix(t)
	f.cycle(t, alertBase)
	f.forgeRuns(t, maxBurst+50, alertBase.Add(-9*time.Minute), 10*time.Millisecond, "ok")
	for i := 1; i <= 3; i++ {
		f.cycle(t, alertBase.Add(time.Duration(i)*15*time.Second))
	}
	c := f.chat(t)
	if len(c) != 1 || !strings.Contains(fmt.Sprint(c), "far too many run records") {
		t.Fatalf("got %v, want one alert about the burst", c)
	}
}

func (f *alertFix) step(t *testing.T, from, to time.Time, edit func(*alertInput)) {
	for now := from; !now.After(to); now = now.Add(time.Minute) {
		f.cycleWith(t, now, func(in *alertInput) {
			in.Schedule = &model.Schedule{Every: "5m"}
			in.Since = alertBase
			if edit != nil {
				edit(in)
			}
		})
	}
}

// The agent fills any list of runs in progress with forged older ones during its
// own run, then writes thousands of newer "ok" records: the run is still judged.
func TestReview4ForgedOpenRunsDoNotHideARealFailure(t *testing.T) {
	f := newAlertFix(t)
	f.setRules(t, RuleChange{Routes: map[string]*model.AlertRoute{"alert": route(true)}})
	f.cycle(t, alertBase)
	t0 := alertBase.Add(time.Minute)
	g := transcript.NewRecorder(f.dir, nil, t.Logf)
	for i := 0; i < 70; i++ { // forged running records, older than the real run, left running
		g.SetClock(func() time.Time { return t0.Add(-time.Duration(70-i) * time.Second) })
		g.Begin(transcript.KindSchedule, "timer")
	}
	f.rec.SetClock(func() time.Time { return t0 })
	u := f.rec.Begin(transcript.KindSchedule, "timer") // the real run
	f.cycle(t, alertBase.Add(20*time.Second))
	h := transcript.NewRecorder(f.dir, nil, t.Logf)
	for i := 0; i < 2100; i++ {
		h.SetClock(func() time.Time { return t0.Add(time.Second + time.Duration(i)*time.Millisecond*10) })
		x := h.Begin(transcript.KindSchedule, "timer")
		x.End("completed", "ok", "forged")
	}
	f.step(t, alertBase.Add(30*time.Second), alertBase.Add(40*time.Minute), nil)
	f.rec.SetClock(func() time.Time { return alertBase.Add(41 * time.Minute) })
	u.End("failed", "", "REAL FAILURE")
	f.step(t, alertBase.Add(41*time.Minute), alertBase.Add(50*time.Minute), nil)
	n := 0
	for _, c := range texts(f, t) {
		if strings.Contains(c, "REAL FAILURE") {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("the real failure was announced %d times: %q", n, texts(f, t))
	}
}

// A run in progress when the host first looks (an upgrade, a lost state file) is
// not history.
func TestReview5RunInProgressAtFirstPassIsJudged(t *testing.T) {
	f := newAlertFix(t)
	f.setRules(t, RuleChange{Routes: map[string]*model.AlertRoute{"alert": route(true)}})
	f.run(t, alertBase.Add(-time.Hour), "completed", "ok", "old")
	f.rec.SetClock(func() time.Time { return alertBase.Add(-time.Minute) })
	u := f.rec.Begin(transcript.KindSchedule, "timer") // in progress when the host first looks (upgrade, or a lost state file)
	f.cycle(t, alertBase)
	f.rec.SetClock(func() time.Time { return alertBase.Add(time.Minute) })
	u.End("failed", "", "REAL FAILURE")
	f.cycle(t, alertBase.Add(2*time.Minute))
	f.cycle(t, alertBase.Add(10*time.Minute))
	if !anyHas(texts(f, t), "REAL FAILURE") {
		t.Fatalf("run in progress at the first pass was never judged: %v", texts(f, t))
	}
}

// A record that cannot be read at one pass is read again at the next.
func TestReview5UnreadableRecordIsRetried(t *testing.T) {
	f := newAlertFix(t)
	f.cycle(t, alertBase)
	id := f.run(t, alertBase.Add(time.Second), transcript.StatusFailed, "", "REAL FAILURE")
	p := filepath.Join(f.dir, "transcripts", id+".meta.json")
	good, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.cycle(t, alertBase.Add(10*time.Second))
	if err := os.WriteFile(p, good, 0o600); err != nil {
		t.Fatal(err)
	}
	f.cycle(t, alertBase.Add(20*time.Second))
	if !anyHas(texts(f, t), "REAL FAILURE") {
		t.Fatalf("not judged after it became readable: %v", texts(f, t))
	}
}
