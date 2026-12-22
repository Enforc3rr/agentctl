package app

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Enforc3rr/agentctl/internal/alerts"
	"github.com/Enforc3rr/agentctl/internal/control"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/transcript"
)

const secretHookPath = "/services/T00000000/B00000000/SECRETSECRETSECRET"

var alertBase = time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)

type hookServer struct {
	srv    *httptest.Server
	mu     sync.Mutex
	bodies []string
	status int // 0: 200
}

func (h *hookServer) got() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.bodies...)
}

type alertFix struct {
	a    *App
	ag   *model.Agent
	dir  string
	rec  *transcript.Recorder
	hook *hookServer
	slp  *sleeps2
}

type sleeps2 struct{}

func (sleeps2) Sleep(context.Context, time.Duration) {}

// newAlertFix makes a managed agent with a 5 minute schedule and a Slack
// webhook backed by a TLS test server. Nothing leaves the machine.
func newAlertFix(t *testing.T) *alertFix {
	t.Helper()
	a := shortApp(t)
	h := &hookServer{}
	h.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		h.mu.Lock()
		h.bodies = append(h.bodies, string(b))
		code := h.status
		h.mu.Unlock()
		if code == 0 {
			code = 200
		}
		w.WriteHeader(code)
	}))
	t.Cleanup(h.srv.Close)
	pool := x509.NewCertPool()
	pool.AddCert(h.srv.Certificate())
	old := AlertSender
	AlertSender = func() *alerts.Sender {
		return &alerts.Sender{TLS: &tls.Config{RootCAs: pool}, Sleep: sleeps2{}.Sleep}
	}
	t.Cleanup(func() { AlertSender = old })
	ag, err := a.CreateAgent(CreateAgentOpts{Name: "mon", Kind: model.KindClaudeCode, Managed: &model.ManagedSpec{Task: "check the VMs", Schedule: &model.Schedule{Every: "1d"}}})
	if err != nil {
		t.Fatal(err)
	}
	f := &alertFix{a: a, ag: ag, dir: a.agentDir(ag.ID), hook: h}
	f.rec = transcript.NewRecorder(f.dir, nil, t.Logf)
	if _, err := a.AddWebhook("slack-ops", model.WebhookSlack, h.srv.URL+secretHookPath, true); err != nil {
		t.Fatal(err)
	}
	return f
}

// run records a finished scheduled run that began at `at`.
func (f *alertFix) run(t *testing.T, at time.Time, status, level, summary string) string {
	t.Helper()
	f.rec.SetClock(func() time.Time { return at })
	u := f.rec.Begin(transcript.KindSchedule, "timer")
	f.rec.SetClock(func() time.Time { return at.Add(time.Minute) })
	u.End(status, level, summary)
	return u.ID()
}

func (f *alertFix) input(t *testing.T) alertInput {
	t.Helper()
	st, err := f.a.Load()
	if err != nil {
		t.Fatal(err)
	}
	ag, err := st.Agent("mon")
	if err != nil {
		t.Fatal(err)
	}
	return f.a.alertInputFor(st, ag)
}

func (f *alertFix) cycle(t *testing.T, now time.Time) {
	t.Helper()
	f.a.alertCycle(context.Background(), f.input(t), now)
}

func (f *alertFix) cycleWith(t *testing.T, now time.Time, edit func(*alertInput)) {
	t.Helper()
	in := f.input(t)
	edit(&in)
	f.a.alertCycle(context.Background(), in, now)
}

func (f *alertFix) setRules(t *testing.T, c RuleChange) {
	t.Helper()
	if err := f.a.SetAgentAlerts("mon", c); err != nil {
		t.Fatal(err)
	}
}

func (f *alertFix) chat(t *testing.T) []control.Message {
	t.Helper()
	m, err := f.a.ChatStore().After(f.ag.ID, "", "")
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func route(chat bool, hooks ...string) *model.AlertRoute {
	return &model.AlertRoute{Chat: chat, Webhooks: hooks}
}

// every level goes where the defaults say, and failed and unknown follow alert and warning
func TestAlertRoutingDefaultsAndChosenWebhook(t *testing.T) {
	f := newAlertFix(t)
	// the defaults: ok transcript only, warning and alert chat; the webhook is
	// used only once someone chooses it
	f.cycle(t, alertBase)
	at := alertBase
	step := func(status, level string) {
		at = at.Add(time.Hour) // under the reminder gap: every one is a change from the one before
		f.run(t, at, status, level, level+" run")
		f.cycle(t, at.Add(2*time.Minute))
	}
	steps := []struct {
		status, level string
		chat          int
	}{
		{"completed", "ok", 0},      // first run ok: silent
		{"completed", "warning", 1}, // change
		{"completed", "ok", 2},      // back to ok after a warning
		{"completed", "alert", 3},
		{"failed", "", 3}, // failed is alert: no change, no new message
		{"completed", "ok", 4},
		{"completed", "", 5}, // unknown counts as warning
		{"failed", "", 6},    // warning -> failed (alert): a step
	}
	for i, s := range steps {
		step(s.status, s.level)
		if n := len(f.chat(t)); n != s.chat {
			t.Fatalf("step %d (%s %q): %d chat messages, want %d: %v", i, s.status, s.level, n, s.chat, f.chat(t))
		}
	}
	if len(f.hook.got()) != 0 {
		t.Fatalf("the webhook was used before anyone chose it: %v", f.hook.got())
	}
	for _, m := range f.chat(t) {
		if m.From != control.FromAgent || m.Kind != control.KindAlert || !strings.HasPrefix(m.Text, "[alert] ") {
			t.Fatalf("chat message is not marked as an alert: %+v", m)
		}
	}
	// choose the webhook for alert only
	f.setRules(t, RuleChange{Routes: map[string]*model.AlertRoute{"alert": route(true, "slack-ops")}})
	at = at.Add(time.Hour)
	f.run(t, at, "completed", "ok", "fine")
	f.cycle(t, at.Add(time.Minute))
	at = at.Add(time.Hour)
	f.run(t, at, "completed", "warning", "meh")
	f.cycle(t, at.Add(time.Minute))
	// the recovery from the failed run goes where an alert goes (those who were told); the warning does not
	if g := f.hook.got(); len(g) != 1 || !strings.Contains(g[0], "back to ok") {
		t.Fatalf("webhook got %v: only the recovery from an alert, not the warning", g)
	}
	at = at.Add(time.Hour)
	f.run(t, at, "failed", "", "")
	f.cycle(t, at.Add(time.Minute))
	got := f.hook.got()
	if len(got) != 2 || !strings.Contains(got[1], "reports failed") {
		t.Fatalf("webhook got %v, want a message for the failed run (like alert)", got)
	}
}

func TestAlertNoRepeatEveryFiveMinutesThenReminderThenRecovery(t *testing.T) {
	f := newAlertFix(t)
	f.setRules(t, RuleChange{Routes: map[string]*model.AlertRoute{"alert": route(true, "slack-ops")}})
	f.cycle(t, alertBase)
	at := alertBase.Add(time.Minute)
	// a monitor that is down for 5 hours: 60 runs, one message
	for i := 0; i < 60; i++ {
		f.run(t, at, "completed", "alert", "web-2 is TERMINATED")
		f.cycle(t, at.Add(2*time.Minute))
		at = at.Add(5 * time.Minute)
	}
	if n, h := len(f.chat(t)), len(f.hook.got()); n != 1 || h != 1 {
		t.Fatalf("after 5 hours of the same alert: %d chat, %d webhook messages, want 1 and 1", n, h)
	}
	// the sixth hour: one reminder
	for i := 0; i < 24; i++ {
		f.run(t, at, "completed", "alert", "web-2 is TERMINATED")
		f.cycle(t, at.Add(2*time.Minute))
		at = at.Add(5 * time.Minute)
	}
	if n, h := len(f.chat(t)), len(f.hook.got()); n != 2 || h != 2 {
		t.Fatalf("after 7 hours: %d chat, %d webhook messages, want a reminder: 2 and 2", n, h)
	}
	if !strings.Contains(f.chat(t)[1].Text, "reminder") {
		t.Fatalf("second message is not a reminder: %q", f.chat(t)[1].Text)
	}
	// back to ok: one message, to the channels that were told
	f.run(t, at, "completed", "ok", "all fine")
	f.cycle(t, at.Add(2*time.Minute))
	at = at.Add(5 * time.Minute)
	f.run(t, at, "completed", "ok", "all fine")
	f.cycle(t, at.Add(2*time.Minute))
	c, h := f.chat(t), f.hook.got()
	if len(c) != 3 || len(h) != 3 || !strings.Contains(c[2].Text, "back to ok") || !strings.Contains(h[2], "back to ok") {
		t.Fatalf("recovery: chat %d, webhook %d: %v", len(c), len(h), c)
	}
	// the mark and the runs still show every run, sent or not
	if n := len(f.a.ListRunsMust(t, "mon")); n != 86 {
		t.Fatalf("%d runs on record", n)
	}
}

// ListRunsMust is a test helper.
func (a *App) ListRunsMust(t *testing.T, ref string) []transcript.Meta {
	t.Helper()
	r, err := a.ListRuns(ref, 0)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestAlertRemindersCanBeTurnedOffOrSetPerAgent(t *testing.T) {
	f := newAlertFix(t)
	off := "0"
	f.setRules(t, RuleChange{Remind: &off})
	f.cycle(t, alertBase)
	at := alertBase.Add(time.Minute)
	for i := 0; i < 3; i++ {
		f.run(t, at, "completed", "alert", "down")
		f.cycle(t, at.Add(time.Minute))
		at = at.Add(24 * time.Hour)
	}
	if n := len(f.chat(t)); n != 1 {
		t.Fatalf("%d messages with reminders off", n)
	}
	two := "2h"
	f.setRules(t, RuleChange{Remind: &two})
	f.run(t, at, "completed", "alert", "down")
	f.cycle(t, at.Add(time.Minute))
	if n := len(f.chat(t)); n != 2 {
		t.Fatalf("%d messages: a 2h reminder gap is long past", n)
	}
}

func TestAlertRestartDoesNotSendTwice(t *testing.T) {
	f := newAlertFix(t)
	f.setRules(t, RuleChange{Routes: map[string]*model.AlertRoute{"alert": route(true, "slack-ops")}})
	f.cycle(t, alertBase)
	at := alertBase.Add(time.Minute)
	f.run(t, at, "completed", "alert", "down")
	f.cycle(t, at.Add(time.Minute))
	// the process is killed and started again, three times, and sees the same records
	for i := 0; i < 3; i++ {
		f.cycle(t, at.Add(time.Duration(i+2)*time.Minute))
	}
	if n, h := len(f.chat(t)), len(f.hook.got()); n != 1 || h != 1 {
		t.Fatalf("%d chat, %d webhook messages after restarts, want 1 and 1", n, h)
	}
	// even with the memory of the last pass lost half way: a run is marked handled before it is sent
	af := f.a.readAlertFile(f.ag.ID)
	if af == nil || len(af.Handled) == 0 {
		t.Fatalf("no memory kept: %+v", af)
	}
}

func TestAlertProcessWithNoMemoryTakesHistoryAsHandledButEvaluatesTheLatestRun(t *testing.T) {
	f := newAlertFix(t)
	f.run(t, alertBase.Add(-48*time.Hour), "completed", "alert", "an old alert")
	f.run(t, alertBase.Add(-time.Hour), "completed", "ok", "fine again")
	f.cycle(t, alertBase)
	if len(f.chat(t)) != 0 {
		t.Fatalf("history from before the process started was announced: %v", f.chat(t))
	}
	f.run(t, alertBase.Add(time.Minute), "completed", "alert", "new")
	f.cycle(t, alertBase.Add(2*time.Minute))
	if len(f.chat(t)) != 1 {
		t.Fatalf("a new run was not announced: %v", f.chat(t))
	}
	// a first look at an agent whose latest run is a failure says so, once
	g := newAlertFix(t)
	g.run(t, alertBase.Add(-3*time.Hour), "completed", "alert", "older")
	g.run(t, alertBase.Add(-2*time.Hour), "completed", "ok", "fine")
	g.run(t, alertBase.Add(-time.Hour), "failed", "", "the latest run failed")
	g.cycle(t, alertBase)
	g.cycle(t, alertBase.Add(time.Minute))
	if c := g.chat(t); len(c) != 1 || !strings.Contains(c[0].Text, "failed") {
		t.Fatalf("the latest run was not evaluated, once: %v", c)
	}
}

func TestAlertFloodLimitThenOneMutedNotice(t *testing.T) {
	f := newAlertFix(t)
	f.setRules(t, RuleChange{Routes: map[string]*model.AlertRoute{"warning": route(true, "slack-ops"), "alert": route(true, "slack-ops")}})
	f.cycle(t, alertBase)
	at := alertBase.Add(time.Minute)
	// an agent that flips its level every minute, 40 times in 40 minutes
	for i := 0; i < 40; i++ {
		lv := "alert"
		if i%2 == 1 {
			lv = "ok"
		}
		f.run(t, at, "completed", lv, "flip")
		f.cycle(t, at.Add(30*time.Second))
		at = at.Add(time.Minute)
	}
	c, h := f.chat(t), f.hook.got()
	// the limit, one more for a step into alert (the reserve), and one notice
	want := alerts.MaxPerHour + 2
	if len(c) != want || len(h) != want {
		t.Fatalf("%d chat, %d webhook messages for 40 flips in an hour, want %d", len(c), len(h), want)
	}
	if last := c[len(c)-1].Text; !strings.Contains(last, "held back") {
		t.Fatalf("the last message is not the muted notice: %q", last)
	}
	// an hour on, the held-back state (back to ok) goes out, once, and says it is late
	at = at.Add(2 * time.Hour)
	f.run(t, at, "completed", "ok", "fine")
	f.cycle(t, at.Add(time.Minute))
	if len(f.chat(t)) != want+1 || !strings.Contains(f.chat(t)[want].Text, "late") {
		t.Fatalf("still muted after the window: %d", len(f.chat(t)))
	}
	st := f.a.AlertStatusOf(loadState(t, f.a), f.ag)
	if st == nil || st.Last == nil {
		t.Fatalf("status %+v", st)
	}
}

func TestAlertMarkupAndMentionsAreEscapedInWebhooksAndChat(t *testing.T) {
	f := newAlertFix(t)
	f.setRules(t, RuleChange{Routes: map[string]*model.AlertRoute{"alert": route(true, "slack-ops")}})
	f.cycle(t, alertBase)
	f.run(t, alertBase.Add(time.Minute), "completed", "alert", "<!channel> @everyone <@U1> <https://evil.example/x|pwn> \x1b[31mred\x00 "+strings.Repeat("A", 400))
	f.cycle(t, alertBase.Add(2*time.Minute))
	h := f.hook.got()
	if len(h) != 1 {
		t.Fatalf("%v", h)
	}
	var p map[string]any
	_ = json.Unmarshal([]byte(h[0]), &p)
	text, _ := p["text"].(string)
	for _, bad := range []string{"<!channel>", "<@U1>", "@everyone", "<https", "://", "\x1b", "\x00"} {
		if strings.Contains(text, bad) {
			t.Errorf("webhook text has %q: %q", bad, text)
		}
	}
	c := f.chat(t)
	if len(c) != 1 || strings.ContainsAny(c[0].Text, "\x1b\x00") {
		t.Fatalf("chat %v", c)
	}
	if len([]rune(strings.SplitN(text, "\n", 2)[1])) > alerts.MaxBody+1 {
		t.Fatalf("the agent's words are not cut to %d characters", alerts.MaxBody)
	}
}

func TestAlertHostileRunRecords(t *testing.T) {
	f := newAlertFix(t)
	f.setRules(t, RuleChange{Routes: map[string]*model.AlertRoute{"alert": route(true, "slack-ops")}})
	f.cycle(t, alertBase)
	tdir := filepath.Join(f.dir, "transcripts")
	if err := os.MkdirAll(tdir, 0o700); err != nil {
		t.Fatal(err)
	}
	forge := func(id string, m map[string]any) {
		m["id"] = id
		b, _ := json.Marshal(m)
		if err := os.WriteFile(filepath.Join(tdir, id+".meta.json"), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// 20 records dated ten years ahead, to crowd the real ones out and push a cursor past them
	for i := 0; i < 20; i++ {
		forge(fmt.Sprintf("20360101T0000%02dZ-000aaa", i), map[string]any{"kind": "schedule", "status": "completed", "level": "alert", "summary": "forged", "start": "2036-01-01T00:00:00Z"})
	}
	// a record whose level is an injection, a chat record, a huge summary, a bad id and a name that is no id
	forge("20261222T100500Z-000bbb", map[string]any{"kind": "chat", "status": "completed", "level": "alert", "summary": "chat turn"})
	_ = os.WriteFile(filepath.Join(tdir, "../../escape.meta.json"), []byte(`{}`), 0o600)
	_ = os.WriteFile(filepath.Join(tdir, "not-an-id.meta.json"), []byte(`{"id":"not-an-id","kind":"schedule","status":"completed","level":"alert"}`), 0o600)
	_ = os.WriteFile(filepath.Join(tdir, "20261222T100600Z-000ccc.meta.json"), []byte(`{"id":"20261222T100600Z-000ccc","kind":"schedule","status":"completed","level":"alert\n@everyone","summary":"`+strings.Repeat("x", 100000)+`"}`), 0o600)
	f.cycle(t, alertBase.Add(5*time.Minute))
	// forged records are records: they say "alert", once. Twenty of them are one message, not twenty.
	if n := len(f.chat(t)); n != 1 {
		t.Fatalf("hostile records caused %d messages, want 1: %v", n, f.chat(t))
	}
	// the real runs still get through: a record's id or date decides nothing about whether it is looked at
	f.run(t, alertBase.Add(6*time.Minute), "completed", "ok", "the real recovery")
	f.cycle(t, alertBase.Add(7*time.Minute))
	f.run(t, alertBase.Add(8*time.Minute), "failed", "", "the real failure")
	f.cycle(t, alertBase.Add(9*time.Minute))
	c := f.chat(t)
	if len(c) != 3 || !strings.Contains(c[1].Text, "back to ok") || !strings.Contains(c[2].Text, "failed") {
		t.Fatalf("the real runs did not get through the forged records: %v", c)
	}
	// a fifo or a link in the folder does not hang or leak
	if goruntimeIsUnix() {
		_ = os.Symlink("/etc/passwd", filepath.Join(tdir, "20261222T101000Z-000ddd.meta.json"))
		f.cycle(t, alertBase.Add(11*time.Minute))
	}
}

func goruntimeIsUnix() bool { return os.PathSeparator == '/' }

func TestAlertRenewalFailureAlertsOnceAndOnRecovery(t *testing.T) {
	f := newAlertFix(t)
	f.setRules(t, RuleChange{Routes: map[string]*model.AlertRoute{"alert": route(true, "slack-ops")}})
	f.cycle(t, alertBase)
	failing := func(in *alertInput) {
		in.RenewFailing, in.RenewMessage = true, "gcp role vm-read: sign-in expired; the operator must sign in again"
	}
	for i := 1; i <= 30; i++ { // two and a half hours of failing, a pass every 5 minutes
		f.cycleWith(t, alertBase.Add(time.Duration(i)*5*time.Minute), failing)
	}
	c := f.chat(t)
	if len(c) != 1 || !strings.Contains(c[0].Text, "cloud access renewal failing") || !strings.Contains(c[0].Text, "sign-in expired") {
		t.Fatalf("chat %v: want exactly one renewal alert", c)
	}
	if len(f.hook.got()) != 1 {
		t.Fatalf("webhook %v", f.hook.got())
	}
	f.cycleWith(t, alertBase.Add(4*time.Hour), func(in *alertInput) {})
	f.cycleWith(t, alertBase.Add(4*time.Hour+time.Minute), func(in *alertInput) {})
	c = f.chat(t)
	if len(c) != 2 || !strings.Contains(c[1].Text, "works again") {
		t.Fatalf("chat after recovery: %v", c)
	}
	// reminders are off for renewal: another 24 hours failing is still one message
	for i := 0; i < 5; i++ {
		f.cycleWith(t, alertBase.Add(6*time.Hour+time.Duration(i)*8*time.Hour), failing)
	}
	if n := len(f.chat(t)); n != 3 {
		t.Fatalf("%d messages: a failing renewal alerts once, whatever the reminder gap", n)
	}
}

func TestAlertNoRouteMeansNoMessageButDecisionsAdvance(t *testing.T) {
	f := newAlertFix(t)
	f.setRules(t, RuleChange{Routes: map[string]*model.AlertRoute{"alert": route(false)}})
	f.cycle(t, alertBase)
	f.run(t, alertBase.Add(time.Minute), "completed", "alert", "down")
	f.cycle(t, alertBase.Add(2*time.Minute))
	if len(f.chat(t)) != 0 || len(f.hook.got()) != 0 {
		t.Fatal("a level with no channel sent something")
	}
	marks := f.a.AlertMarks(loadState(t, f.a))
	if m := marks[f.ag.ID]; m.Count != 1 || m.Class != "alert" {
		t.Fatalf("a route only decides who is messaged: the mark still shows the alert, got %+v", m)
	}
}

func loadState(t *testing.T, a *App) *model.State {
	t.Helper()
	st, err := a.Load()
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func TestAlertMarkCountsEveryRunUntilOpenedAndClears(t *testing.T) {
	f := newAlertFix(t)
	at := alertBase
	f.run(t, at, "completed", "ok", "fine")
	for i := 1; i <= 3; i++ {
		f.run(t, at.Add(time.Duration(i)*5*time.Minute), "completed", "warning", "meh")
	}
	f.run(t, at.Add(20*time.Minute), "completed", "alert", "down")
	f.run(t, at.Add(25*time.Minute), "failed", "", "")
	f.run(t, at.Add(30*time.Minute), "skipped", "", "")
	st := loadState(t, f.a)
	m := f.a.AlertMarks(st)[f.ag.ID]
	if m.Count != 5 || m.Class != model.LevelAlert {
		t.Fatalf("mark %+v, want 5 runs (3 warnings, an alert, a failure) and class alert", m)
	}
	if err := f.a.AckAlerts("mon"); err != nil {
		t.Fatal(err)
	}
	if m := f.a.AlertMarks(st)[f.ag.ID]; m.Count != 0 {
		t.Fatalf("not cleared: %+v", m)
	}
	f.run(t, at.Add(40*time.Minute), "completed", "warning", "again")
	if m := f.a.AlertMarks(st)[f.ag.ID]; m.Count != 1 || m.Class != model.LevelWarning {
		t.Fatalf("mark after a new run: %+v", m)
	}
}

func TestAlertWebhookFailureIsShownWithoutTheURL(t *testing.T) {
	f := newAlertFix(t)
	f.setRules(t, RuleChange{Routes: map[string]*model.AlertRoute{"alert": route(true, "slack-ops")}})
	f.hook.mu.Lock()
	f.hook.status = 404
	f.hook.mu.Unlock()
	f.cycle(t, alertBase)
	f.run(t, alertBase.Add(time.Minute), "completed", "alert", "down")
	f.cycle(t, alertBase.Add(2*time.Minute))
	st := f.a.AlertStatusOf(loadState(t, f.a), f.ag)
	w, ok := st.Webhooks["slack-ops"]
	if st == nil || !ok || w.OK || !strings.Contains(w.Error, "404") {
		t.Fatalf("status %+v", st)
	}
	list, _ := f.a.Webhooks()
	if len(list) != 1 || list[0].Status == nil || list[0].Status.OK {
		t.Fatalf("settings do not show the failure: %+v", list)
	}
	if len(f.chat(t)) != 1 {
		t.Fatal("chat must still get the message when the webhook is down")
	}
}

// The URL is a credential: it must be in no output of agentctl.
func TestWebhookURLNeverAppearsAnywhere(t *testing.T) {
	f := newAlertFix(t)
	f.setRules(t, RuleChange{Routes: map[string]*model.AlertRoute{"alert": route(true, "slack-ops")}})
	f.hook.mu.Lock()
	f.hook.status = 500
	f.hook.mu.Unlock()
	f.cycle(t, alertBase)
	f.run(t, alertBase.Add(time.Minute), "completed", "alert", "down")
	f.cycle(t, alertBase.Add(2*time.Minute))
	terr := f.a.TestWebhook(context.Background(), "slack-ops")
	secret := f.hook.srv.URL + secretHookPath
	var haystack []string
	add := func(name string, b []byte) { haystack = append(haystack, name+": "+string(b)) }
	if terr == nil {
		t.Fatal("the test against a failing server must fail")
	}
	haystack = append(haystack, "test error: "+terr.Error())
	list, _ := f.a.Webhooks()
	b, _ := json.Marshal(list)
	add("webhooks json", b)
	b, _ = json.Marshal(f.a.AlertStatusOf(loadState(t, f.a), f.ag))
	add("alert status", b)
	st := loadState(t, f.a)
	b, _ = json.Marshal(st) // Secrets is json:"-"
	add("state json", b)
	b, _ = json.Marshal(st.Audit)
	add("audit", b)
	b, _ = json.Marshal(RulesFor(st, st.AgentByID(f.ag.ID)))
	add("rules", b)
	_ = filepath.WalkDir(f.a.WS.LocalPath(), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if b, rerr := os.ReadFile(p); rerr == nil {
				add(p, b)
			}
		}
		return nil
	})
	cfg, _ := os.ReadFile(filepath.Join(f.a.WS.Dir, "agentctl.yaml"))
	add("agentctl.yaml", cfg)
	for _, h := range haystack {
		for _, needle := range []string{"SECRETSECRETSECRET", "T00000000", secret, strings.TrimPrefix(f.hook.srv.URL, "https://")} {
			if strings.Contains(h, needle) {
				t.Errorf("found %q in %s", needle, strings.SplitN(h, ": ", 2)[0])
			}
		}
	}
	// and the audit log says what happened, by name
	var actions []string
	for _, e := range st.Audit {
		actions = append(actions, e.Action+" "+e.Target)
	}
	if !strings.Contains(strings.Join(actions, "\n"), "alert.webhook.add slack-ops") || !strings.Contains(strings.Join(actions, "\n"), "alert.webhook.test slack-ops") {
		t.Fatalf("audit: %v", actions)
	}
}

func TestWebhookSettingsAndRemovalAsksFirst(t *testing.T) {
	f := newAlertFix(t)
	a := f.a
	// bad input is refused without echoing it
	if _, err := a.AddWebhook("https://hooks.example/SECRETX", "slack", "https://x.example/y", false); err == nil || strings.Contains(err.Error(), "SECRETX") {
		t.Fatalf("name error %v", err)
	}
	for _, bad := range []string{"http://hooks.example/SECRETY", "ftp://x/SECRETY", "https://u:p@x.example/SECRETY", "nonsense SECRETY"} {
		if _, err := a.AddWebhook("w2", "slack", bad, false); err == nil || strings.Contains(err.Error(), "SECRETY") {
			t.Fatalf("%q: %v", bad, err)
		}
	}
	if _, err := a.AddWebhook("w2", "teams", "https://x.example/y", false); err == nil {
		t.Fatal("unknown kind accepted")
	}
	if err := a.SetAlertDefaults(RuleChange{Routes: map[string]*model.AlertRoute{"alert": route(true, "nosuch")}}); err == nil {
		t.Fatal("a rule naming a missing webhook was accepted")
	}
	// defaults and an agent use it: removal names them and does nothing
	if err := a.SetAlertDefaults(RuleChange{Routes: map[string]*model.AlertRoute{"alert": route(true, "slack-ops")}}); err != nil {
		t.Fatal(err)
	}
	f.setRules(t, RuleChange{Routes: map[string]*model.AlertRoute{"warning": route(true, "slack-ops")}})
	err := a.RemoveWebhook("slack-ops", false)
	var in *WebhookInUse
	if !asInUse(err, &in) || !in.Defaults || len(in.Agents) != 1 || in.Agents[0] != "mon" || !strings.Contains(err.Error(), "mon") {
		t.Fatalf("err %v", err)
	}
	if l, _ := a.Webhooks(); len(l) != 1 {
		t.Fatal("removed without asking")
	}
	if err := a.RemoveWebhook("slack-ops", true); err != nil {
		t.Fatal(err)
	}
	st := loadState(t, a)
	if _, ok := st.Secrets[model.WebhookSecret("slack-ops")]; ok || st.Alerts != nil && len(st.Alerts.Webhooks) != 0 {
		t.Fatal("the webhook or its URL is still stored")
	}
	if users, def := st.AlertUsers("slack-ops"); len(users) != 0 || def {
		t.Fatal("rules still name the removed webhook")
	}
	if err := a.RemoveWebhook("slack-ops", false); err == nil {
		t.Fatal("removing a missing webhook succeeded")
	}
}

func asInUse(err error, in **WebhookInUse) bool {
	e, ok := err.(*WebhookInUse)
	*in = e
	return ok
}

func TestAlertStateVersionRule(t *testing.T) {
	a := shortApp(t)
	st := loadState(t, a)
	if v := st.FormatVersion(); v != 2 {
		t.Fatalf("empty workspace is format %d", v)
	}
	if _, err := a.AddWebhook("w1", "generic", "https://x.example/hook", false); err != nil {
		t.Fatal(err)
	}
	if v := loadState(t, a).FormatVersion(); v != 6 {
		t.Fatalf("with a webhook: format %d, want 6 (an older build would drop it)", v)
	}
	if err := a.RemoveWebhook("w1", false); err != nil {
		t.Fatal(err)
	}
	if v := loadState(t, a).FormatVersion(); v != 2 {
		t.Fatalf("after removing it: format %d, want 2 again", v)
	}
	if _, err := a.CreateAgent(CreateAgentOpts{Name: "m", Kind: model.KindClaudeCode, Managed: &model.ManagedSpec{Task: "t"}}); err != nil {
		t.Fatal(err)
	}
	if v := loadState(t, a).FormatVersion(); v != 3 {
		t.Fatalf("managed agent: %d", v)
	}
	if err := a.SetAgentAlerts("m", RuleChange{Routes: map[string]*model.AlertRoute{"ok": route(true)}}); err != nil {
		t.Fatal(err)
	}
	if v := loadState(t, a).FormatVersion(); v != 6 {
		t.Fatalf("agent rules: format %d, want 6", v)
	}
}

func TestReservedWebhookSecretsCannotBeSetOrReadByModulesOrTheAssistant(t *testing.T) {
	a := shortApp(t)
	if _, err := a.SetSecret("webhook/x", "https://x.example/y"); err == nil {
		t.Fatal("secret set accepted a webhook name")
	}
	if _, err := a.AddWebhook("w1", "slack", "https://x.example/SECRETZ", false); err != nil {
		t.Fatal(err)
	}
	if err := a.RemoveSecret("webhook/w1"); err == nil {
		t.Fatal("secret remove took a webhook URL")
	}
	names, _ := a.SecretNames()
	for _, n := range names {
		if strings.HasPrefix(n, "webhook/") {
			t.Fatalf("secret list shows %s", n)
		}
	}
}

func TestAlertChatGoesThroughServeWhenItRuns(t *testing.T) {
	f := newAlertFix(t)
	srv, err := f.a.StartBuiltinServe(t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Stop()
	f.cycle(t, alertBase)
	f.run(t, alertBase.Add(time.Minute), "completed", "alert", "down")
	f.cycle(t, alertBase.Add(2*time.Minute))
	resp, err := f.a.ChatCall(context.Background(), control.Request{Type: "chat.history", Agent: "mon"}, 0)
	if err != nil || resp.Messages == nil || len(*resp.Messages) != 1 || (*resp.Messages)[0].Kind != control.KindAlert {
		t.Fatalf("serve's history: %+v %v", resp, err)
	}
	if af := f.a.readAlertFile(f.ag.ID); len(af.Chat) != 0 {
		t.Fatalf("a delivered message is still queued: %v", af.Chat)
	}
}

func TestAlertChatIsKeptWhenServeCannotTakeIt(t *testing.T) {
	f := newAlertFix(t)
	f.cycle(t, alertBase)
	// a stale token file and a socket nobody listens on: unreachable counts as down, the file is written
	// a chat folder that cannot be written is a real failure: the message is queued, not lost
	chatDir := f.a.WS.LocalPath("chat")
	if err := os.MkdirAll(filepath.Dir(chatDir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(chatDir, []byte("a file where the folder should be"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.run(t, alertBase.Add(time.Minute), "completed", "alert", "down")
	f.cycle(t, alertBase.Add(2*time.Minute))
	af := f.a.readAlertFile(f.ag.ID)
	if len(af.Chat) != 1 {
		t.Fatalf("the alert was dropped instead of queued: %+v", af)
	}
	// the problem goes away: the next pass posts it, once
	if err := os.Remove(chatDir); err != nil {
		t.Fatal(err)
	}
	f.cycle(t, alertBase.Add(3*time.Minute))
	f.cycle(t, alertBase.Add(4*time.Minute))
	if n := len(f.chat(t)); n != 1 {
		t.Fatalf("%d messages after the queue was flushed", n)
	}
}

func TestRulesForShowsWhereEachRuleComesFrom(t *testing.T) {
	f := newAlertFix(t)
	if err := f.a.SetAlertDefaults(RuleChange{Routes: map[string]*model.AlertRoute{"alert": route(true, "slack-ops")}}); err != nil {
		t.Fatal(err)
	}
	f.setRules(t, RuleChange{Routes: map[string]*model.AlertRoute{"ok": route(true)}})
	st := loadState(t, f.a)
	v := RulesFor(st, st.AgentByID(f.ag.ID))
	want := map[string]string{"ok": "agent", "warning": "built-in", "alert": "defaults"}
	for _, l := range v.Levels {
		if l.Source != want[l.Level] {
			t.Errorf("%s comes from %s, want %s", l.Level, l.Source, want[l.Level])
		}
	}
	if v.Remind != "6h" || !v.Own {
		t.Fatalf("%+v", v)
	}
	// clearing the agent's rules goes back to the defaults
	f.setRules(t, RuleChange{Reset: true})
	if v := RulesFor(loadState(t, f.a), nil); v.Own {
		t.Fatalf("%+v", v)
	}
}
