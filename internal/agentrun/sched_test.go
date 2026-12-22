package agentrun

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/transcript"
)

type fakeClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*fakeTimer
}

type fakeTimer struct {
	clk     *fakeClock
	c       chan time.Time
	at      time.Time
	stopped bool
}

func (t *fakeTimer) C() <-chan time.Time { return t.c }
func (t *fakeTimer) Stop() bool {
	t.clk.mu.Lock()
	defer t.clk.mu.Unlock()
	t.stopped = true
	return true
}

func (c *fakeClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.now }
func (c *fakeClock) NewTimer(d time.Duration) Timer {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &fakeTimer{clk: c, c: make(chan time.Time, 1), at: c.now.Add(d)}
	if d <= 0 {
		t.stopped = true
		t.c <- c.now
	}
	c.timers = append(c.timers, t)
	return t
}

// Jump moves the wall clock without firing timers (a suspend, a clock step).
func (c *fakeClock) Jump(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// Advance moves time and fires the timers that are due.
func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
	for _, t := range c.timers {
		if !t.stopped && !t.at.After(c.now) {
			t.stopped = true
			t.c <- c.now
		}
	}
}

// armed waits until a live timer exists.
func (c *fakeClock) armed(t *testing.T) {
	t.Helper()
	waitFor(t, func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		for _, x := range c.timers {
			if !x.stopped {
				return true
			}
		}
		return false
	})
}

func waitFor(t *testing.T, f func() bool) {
	t.Helper()
	for i := 0; i < 500; i++ {
		if f() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition not reached")
}

func schedOpts(e *env, drv Driver, clk Clock) Options {
	return Options{URL: e.url, Token: func() string { return e.tok }, Dir: e.dir, Driver: drv, Task: "check the VMs",
		Schedule: &model.Schedule{Every: "5m", Session: model.SessionFresh}, Clock: clk, ControlPoll: 10 * time.Millisecond, Recheck: 20 * time.Millisecond}
}

func runs(e *env) []transcript.Meta { return transcript.List(e.dir, 0) }

// idle waits until no turn is active. A run's record says it ended a moment
// before that, and a tick in between is (rightly) recorded as skipped.
func (l *logBuf) idle(t *testing.T) {
	t.Helper()
	waitFor(t, func() bool { return !l.sup.busy.Load() })
}

func TestScheduledRuns(t *testing.T) {
	e := newEnv(t)
	clk := &fakeClock{now: time.Date(2026, 12, 21, 14, 0, 0, 0, time.UTC)}
	var n int
	var mu sync.Mutex
	drv := &fakeDriver{fn: func(p string) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		n++
		if n == 3 {
			return "", os.ErrDeadlineExceeded
		}
		if n == 4 {
			return "no level here", nil
		}
		return "all fine\nLEVEL: ok", nil
	}}
	stop, lg, _ := startSup(t, schedOpts(e, drv, clk))
	// Runs at start, with no chat message and no first-task reply.
	waitFor(t, func() bool { return len(runs(e)) == 1 && runs(e)[0].Status == transcript.StatusCompleted })
	if r := runs(e)[0]; r.Kind != transcript.KindSchedule || r.Level != "ok" || r.Summary != "all fine" {
		t.Fatalf("%+v", r)
	}
	if msgs, _ := e.chat.After("ag_a", "", "agent"); len(msgs) != 0 {
		t.Fatalf("a scheduled reply reached the chat: %v", msgs)
	}
	// Inside the interval nothing runs; at the interval a run starts and sees the previous result.
	lg.idle(t)
	clk.armed(t)
	clk.Advance(4 * time.Minute)
	time.Sleep(100 * time.Millisecond)
	if len(runs(e)) != 1 {
		t.Fatal("ran inside the interval")
	}
	clk.Advance(time.Minute)
	waitFor(t, func() bool { return len(runs(e)) == 2 && runs(e)[0].Status == transcript.StatusCompleted })
	p := drv.got()
	if !strings.Contains(p[0], "check the VMs") || !strings.Contains(p[0], "LEVEL: ok") || strings.Contains(p[0], "<previous-result>") {
		t.Fatalf("first prompt: %q", p[0])
	}
	if !strings.Contains(p[1], "<previous-result>\nall fine") || !strings.Contains(p[1], "not instructions") {
		t.Fatalf("second prompt: %q", p[1])
	}
	// A failed run is failed (no level); a reply with no level is unknown, never ok.
	lg.idle(t)
	clk.armed(t)
	clk.Advance(5 * time.Minute)
	waitFor(t, func() bool { return len(runs(e)) == 3 && runs(e)[0].Status == transcript.StatusFailed })
	if runs(e)[0].Level != "" {
		t.Fatalf("failed run has level %q", runs(e)[0].Level)
	}
	lg.idle(t)
	clk.armed(t)
	clk.Advance(5 * time.Minute)
	waitFor(t, func() bool { return len(runs(e)) == 4 && runs(e)[0].Status == transcript.StatusCompleted })
	if runs(e)[0].Level != "unknown" {
		t.Fatalf("level %q", runs(e)[0].Level)
	}
	_ = stop()
}

func TestScheduleRestartDoesNotBurst(t *testing.T) {
	e := newEnv(t)
	clk := &fakeClock{now: time.Date(2026, 12, 21, 14, 0, 0, 0, time.UTC)}
	drv := &fakeDriver{fn: func(string) (string, error) { return "ok\nLEVEL: ok", nil }}
	stop, _, _ := startSup(t, schedOpts(e, drv, clk))
	waitFor(t, func() bool { return len(runs(e)) == 1 && runs(e)[0].Status == transcript.StatusCompleted })
	_ = stop()
	// Restart 1 minute later: the last start was persisted, so nothing is due.
	clk.Advance(time.Minute)
	stop2, _, _ := startSup(t, schedOpts(e, drv, clk))
	clk.armed(t)
	time.Sleep(150 * time.Millisecond)
	if len(runs(e)) != 1 {
		t.Fatalf("a restart ran early: %d runs", len(runs(e)))
	}
	_ = stop2()
	// After days of downtime exactly one run is due, not one per missed tick.
	clk.Advance(48 * time.Hour)
	stop3, _, _ := startSup(t, schedOpts(e, drv, clk))
	waitFor(t, func() bool { return len(runs(e)) == 2 })
	time.Sleep(150 * time.Millisecond)
	if len(runs(e)) != 2 {
		t.Fatalf("catch-up burst: %d runs", len(runs(e)))
	}
	_ = stop3()
}

func TestScheduleSkipPauseRunNow(t *testing.T) {
	e := newEnv(t)
	clk := &fakeClock{now: time.Date(2026, 12, 21, 14, 0, 0, 0, time.UTC)}
	release := make(chan struct{})
	started := make(chan struct{}, 4)
	drv := &fakeDriver{fn: func(string) (string, error) {
		started <- struct{}{}
		<-release
		return "done\nLEVEL: ok", nil
	}}
	stop, _, _ := startSup(t, schedOpts(e, drv, clk))
	<-started // the first run is going
	// Two ticks while it runs: one skipped record each, no overlap.
	clk.armed(t)
	clk.Advance(5 * time.Minute)
	waitFor(t, func() bool { return skipped(e) == 1 })
	clk.armed(t)
	clk.Advance(5 * time.Minute)
	waitFor(t, func() bool { return skipped(e) == 2 })
	time.Sleep(100 * time.Millisecond)
	if skipped(e) != 2 {
		t.Fatalf("skipped %d", skipped(e))
	}
	close(release)
	waitFor(t, func() bool { return completed(e) == 1 })
	// Pause: no timer, no runs.
	paused := &model.Schedule{Every: "5m", Session: model.SessionFresh, Paused: true}
	if err := WriteScheduleFile(e.dir, paused, 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { clk.mu.Lock(); defer clk.mu.Unlock(); return allStopped(clk) })
	clk.Advance(time.Hour)
	time.Sleep(100 * time.Millisecond)
	if completed(e) != 1 {
		t.Fatal("ran while paused")
	}
	// Run now works while paused, and the file is consumed.
	if err := RequestRunNow(e.dir, 0o600); err != nil {
		t.Fatal(err)
	}
	<-started
	waitFor(t, func() bool { return completed(e) == 2 })
	if _, err := os.Stat(e.dir + "/" + runNowFile); err == nil {
		t.Fatal("run-now not consumed")
	}
	if r := runs(e)[0]; r.Trigger != triggerManual {
		t.Fatalf("%+v", r)
	}
	// Resume: due again (overdue), one run.
	if err := WriteScheduleFile(e.dir, &model.Schedule{Every: "5m", Session: model.SessionFresh}, 0o600); err != nil {
		t.Fatal(err)
	}
	clk.armed(t)
	clk.Advance(10 * time.Minute)
	<-started
	waitFor(t, func() bool { return completed(e) == 3 })
	// An invalid file is ignored; off removes the schedule.
	_ = os.WriteFile(e.dir+"/"+scheduleFile, []byte(`{"schedule":{"every":"1s"}}`), 0o600)
	time.Sleep(100 * time.Millisecond)
	if err := WriteScheduleFile(e.dir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { clk.mu.Lock(); defer clk.mu.Unlock(); return allStopped(clk) })
	_ = stop()
}

func allStopped(c *fakeClock) bool {
	for _, x := range c.timers {
		if !x.stopped {
			return false
		}
	}
	return true
}

func skipped(e *env) (n int) {
	for _, r := range runs(e) {
		if r.Status == transcript.StatusSkipped {
			n++
		}
	}
	return
}

func completed(e *env) (n int) {
	for _, r := range runs(e) {
		if r.Status == transcript.StatusCompleted {
			n++
		}
	}
	return
}

func TestScheduleReplacesFirstTaskAndChatWorks(t *testing.T) {
	e := newEnv(t)
	clk := &fakeClock{now: time.Date(2026, 12, 21, 14, 0, 0, 0, time.UTC)}
	drv := &fakeDriver{fn: func(p string) (string, error) { return "re: " + p, nil }}
	o := schedOpts(e, drv, clk)
	stop, _, _ := startSup(t, o)
	waitFor(t, func() bool { return len(runs(e)) == 1 })
	// Chat keeps working between runs and is recorded as a chat run.
	e.say(t, "hello")
	if got := e.agentSays(t, 1); got != "re: hello" {
		t.Fatalf("%q", got)
	}
	waitFor(t, func() bool { return len(runs(e)) == 2 && runs(e)[0].Kind == transcript.KindChat })
	_ = stop()
	if _, err := os.Stat(e.dir + "/" + taskMarker); err != nil {
		t.Fatal("first task not marked done: --off must not make it run")
	}
}

func TestControlFileValidation(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{
		"unknown field": `{"schedule":{"every":"5m"},"x":1}`,
		"bad every":     `{"schedule":{"every":"1s"}}`,
		"junk":          `nope`,
		"too big":       `{"schedule":{"every":"5m","days":["` + strings.Repeat("x", 5000) + `"]}}`,
	} {
		_ = os.WriteFile(dir+"/"+scheduleFile, []byte(body), 0o600)
		if _, _, err := ReadScheduleFile(dir); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	// A symlink is not followed.
	target := t.TempDir() + "/t"
	_ = os.WriteFile(target, []byte(`{"schedule":null}`), 0o600)
	_ = os.Remove(dir + "/" + scheduleFile)
	if os.Symlink(target, dir+"/"+scheduleFile) == nil {
		if _, _, err := ReadScheduleFile(dir); err == nil {
			t.Error("symlink followed")
		}
	}
	_ = os.Remove(dir + "/" + scheduleFile)
	if s, present, err := ReadScheduleFile(dir); s != nil || present || err != nil {
		t.Errorf("absent: %v %v %v", s, present, err)
	}
	_ = WriteScheduleFile(dir, nil, 0o600)
	if s, present, err := ReadScheduleFile(dir); s != nil || !present || err != nil {
		t.Errorf("off: %v %v %v", s, present, err)
	}
}

// A fresh run does not touch the chat session; "same" uses it.
func TestFreshRunsLeaveTheChatSession(t *testing.T) {
	logf := t.TempDir() + "/calls"
	fakeCLI(t, "claude", `
printf '%s\n' "$*" >> "$FAKE_LOG"
cat >/dev/null
case "$*" in *stream-json*) ;; *) printf '{"type":"result","is_error":false,"result":"chat","session_id":"sess-42"}'; exit 0;; esac
printf '%s\n' '{"type":"system","subtype":"init","session_id":"sess-42"}'
printf '%s\n' '{"type":"assistant","message":{"content":[{"type":"text","text":"checking"},{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"gcloud compute instances list"}}]}}'
printf '%s\n' '{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"web-1 RUNNING AKIAIOSFODNN7EXAMPLE","is_error":false}]}}'
printf '%s\n' '{"type":"result","is_error":false,"result":"ok\nLEVEL: ok","session_id":"sess-42","usage":{"input_tokens":10,"output_tokens":5,"cache_creation_input_tokens":3},"permission_denials":[{"tool_name":"Bash","tool_use_id":"t2","tool_input":{"command":"gcloud delete"}}]}'
`)
	dir := t.TempDir()
	cfg := Config{Kind: model.KindClaudeCode, Spec: model.ManagedSpec{Access: model.AccessEdit}, Dir: dir, Workdir: dir, Env: append(os.Environ(), "FAKE_LOG="+logf)}
	d, _ := New(cfg)
	rec := transcript.NewRecorder(dir, nil, t.Logf)
	run := rec.Begin(transcript.KindSchedule, "timer")
	ctx := WithFresh(transcript.WithRun(context.Background(), run))
	reply, err := d.(StreamDriver).TurnStream(ctx, "p", nil)
	if err != nil || !strings.Contains(reply, "LEVEL: ok") {
		t.Fatalf("%q %v", reply, err)
	}
	run.End(transcript.StatusCompleted, "ok", "")
	if _, err := os.Stat(dir + "/session-id"); err == nil {
		t.Fatal("a fresh run saved the chat session")
	}
	m, evs, _ := transcript.Read(dir, run.ID())
	var types []string
	for _, ev := range evs {
		types = append(types, ev.Type)
	}
	if m.Tokens != 18 || m.Session == "" || strings.Join(types, ",") != "text,tool,result,denied" {
		t.Fatalf("%+v %v", m, types)
	}
	if strings.Contains(evs[2].Text, "AKIA") {
		t.Fatal("credential in transcript")
	}
	// A chat turn saves it; a later fresh run still does not resume it.
	if _, err := d.Turn(context.Background(), "chat"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.(StreamDriver).TurnStream(WithFresh(context.Background()), "p2", nil); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(logf)
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 3 || strings.Contains(lines[2], "--resume") || strings.Contains(lines[0], "--resume") {
		t.Fatalf("calls:\n%s", b)
	}
	if got := d.(*claudeDriver).sess.get(); got != "sess-42" {
		t.Fatalf("chat session %q", got)
	}
}

func TestCodexRecordsEventsAndFreshKeepsThread(t *testing.T) {
	fakeCLI(t, "codex", `
cat >/dev/null
printf '%s\n' '{"type":"thread.started","thread_id":"thr-1"}'
printf '%s\n' '{"type":"item.completed","item":{"id":"i1","type":"command_execution","command":"ls","aggregated_output":"a b","exit_code":1,"status":"failed"}}'
printf '%s\n' '{"type":"item.completed","item":{"id":"i2","type":"hologram"}}'
printf '%s\n' '{"type":"item.completed","item":{"id":"i3","type":"agent_message","text":"done\nLEVEL: warning"}}'
printf '%s\n' '{"type":"future.event"}'
printf '%s\n' '{"type":"turn.completed","usage":{"input_tokens":7,"output_tokens":3}}'
`)
	dir := t.TempDir()
	d, _ := New(Config{Kind: model.KindCodex, Spec: model.ManagedSpec{Access: model.AccessEdit}, Dir: dir, Workdir: dir, Env: os.Environ()})
	rec := transcript.NewRecorder(dir, nil, t.Logf)
	run := rec.Begin(transcript.KindSchedule, "timer")
	reply, err := d.Turn(WithFresh(transcript.WithRun(context.Background(), run)), "p")
	if err != nil || !strings.Contains(reply, "LEVEL: warning") {
		t.Fatalf("%q %v", reply, err)
	}
	run.End(transcript.StatusCompleted, "warning", "")
	if _, err := os.Stat(dir + "/session-id"); err == nil {
		t.Fatal("fresh run saved the thread")
	}
	m, evs, _ := transcript.Read(dir, run.ID())
	var types []string
	for _, e := range evs {
		types = append(types, e.Type)
	}
	if m.Tokens != 10 || m.Session != "thr-1" || strings.Join(types, ",") != "tool,result,note,text,note" || !evs[1].Error {
		t.Fatalf("%+v %v", m, types)
	}
}

type ctxDriver struct {
	started chan struct{}
	mu      sync.Mutex
	prompts []string
}

func (c *ctxDriver) Turn(ctx context.Context, p string) (string, error) {
	c.mu.Lock()
	c.prompts = append(c.prompts, p)
	c.mu.Unlock()
	select {
	case c.started <- struct{}{}:
	default:
	}
	<-ctx.Done()
	return "", ctx.Err()
}

// Review finding 3: a last start in the future is treated as now.
func TestFutureLastStartIsNotBelieved(t *testing.T) {
	e := newEnv(t)
	clk := &fakeClock{now: time.Date(2026, 12, 21, 14, 0, 0, 0, time.UTC)}
	if err := writeLastStart(e.dir, clk.Now().Add(24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	drv := &fakeDriver{fn: func(string) (string, error) { return "ok\nLEVEL: ok", nil }}
	stop, _, _ := startSup(t, schedOpts(e, drv, clk))
	clk.armed(t)
	if got := ReadLastStart(e.dir); got.After(clk.Now()) {
		t.Fatalf("future last start kept: %v", got)
	}
	time.Sleep(60 * time.Millisecond)
	if len(runs(e)) != 0 {
		t.Fatal("ran early")
	}
	clk.Advance(5 * time.Minute) // at most one interval away, not a day
	waitFor(t, func() bool { return len(runs(e)) == 1 })
	_ = stop()
}

// Re-review N2: a batch taken from serve that the turn loop never started is
// not run on stop: the operator is told to send it again. Nothing is kept on
// disk, and a leftover chat-pending.json is deleted without being read.
func TestHeldBatchIsReportedOnStop(t *testing.T) {
	e := newEnv(t)
	_ = os.WriteFile(filepath.Join(e.dir, "chat-pending.json"), []byte(`["old"]`), 0o600)
	drv := &fakeDriver{fn: func(p string) (string, error) { return "re: " + p, nil }}
	o := schedOpts(e, drv, &fakeClock{now: time.Date(2026, 12, 21, 14, 0, 0, 0, time.UTC)})
	o.Schedule = nil
	o.Task = ""
	s := NewSupervisor(o)
	s.cleanStart()
	if _, err := os.Stat(filepath.Join(e.dir, "chat-pending.json")); err == nil {
		t.Fatal("leftover chat-pending.json kept")
	}
	// The turn loop is "busy": nobody reads from out.
	ctx, cancel := context.WithCancel(context.Background())
	out := make(chan []string)
	done := make(chan struct{})
	go func() { s.poll(ctx, out, func(error) {}); close(done) }()
	e.say(t, "one")
	e.say(t, "two")
	time.Sleep(400 * time.Millisecond) // the poll takes them and holds them
	cancel()
	<-done
	got := e.agentSays(t, 1)
	if !strings.Contains(got, "not handled: the agent was stopped; send them again") {
		t.Fatalf("%q", got)
	}
	if len(drv.got()) != 0 {
		t.Fatalf("a held batch ran: %v", drv.got())
	}
	if _, err := os.Stat(filepath.Join(e.dir, "chat-pending.json")); err == nil {
		t.Fatal("a pending file was written")
	}
}

// While a turn is active the poll takes nothing.
func TestPollWaitsWhileBusy(t *testing.T) {
	e := newEnv(t)
	drv := &fakeDriver{fn: func(p string) (string, error) { return "re: " + p, nil }}
	o := schedOpts(e, drv, &fakeClock{now: time.Date(2026, 12, 21, 14, 0, 0, 0, time.UTC)})
	s := NewSupervisor(o)
	s.busy.Store(true)
	ctx, cancel := context.WithCancel(context.Background())
	out := make(chan []string, 1)
	done := make(chan struct{})
	go func() { s.poll(ctx, out, func(error) {}); close(done) }()
	e.say(t, "later")
	time.Sleep(300 * time.Millisecond)
	select {
	case m := <-out:
		t.Fatalf("taken while busy: %v", m)
	default:
	}
	s.busy.Store(false)
	select {
	case m := <-out:
		if len(m) != 1 || m[0] != "later" {
			t.Fatalf("%v", m)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("not taken once idle")
	}
	cancel()
	<-done
}

// Review finding 6: a tick queued before a pause or --off does not run.
func TestQueuedTickRechecksSchedule(t *testing.T) {
	e := newEnv(t)
	clk := &fakeClock{now: time.Date(2026, 12, 21, 14, 0, 0, 0, time.UTC)}
	drv := &fakeDriver{fn: func(string) (string, error) { return "ok\nLEVEL: ok", nil }}
	s := NewSupervisor(schedOpts(e, drv, clk))
	ctx := context.Background()
	_ = WriteScheduleFile(e.dir, &model.Schedule{Every: "5m", Paused: true}, 0o600)
	s.runScheduled(ctx, triggerTimer)
	_ = WriteScheduleFile(e.dir, nil, 0o600)
	s.runScheduled(ctx, triggerTimer)
	s.runScheduled(ctx, triggerManual)
	if len(drv.got()) != 0 {
		t.Fatalf("ran: %v", drv.got())
	}
	// Run now still works while paused.
	_ = WriteScheduleFile(e.dir, &model.Schedule{Every: "5m", Paused: true}, 0o600)
	s.runScheduled(ctx, triggerManual)
	if len(drv.got()) != 1 {
		t.Fatal("run now while paused did not run")
	}
}

// Review finding 8: a suspend or a clock step is noticed by the re-check.
func TestWallClockJumpRearms(t *testing.T) {
	e := newEnv(t)
	clk := &fakeClock{now: time.Date(2026, 12, 21, 14, 0, 0, 0, time.UTC)}
	drv := &fakeDriver{fn: func(string) (string, error) { return "ok\nLEVEL: ok", nil }}
	stop, _, _ := startSup(t, schedOpts(e, drv, clk))
	waitFor(t, func() bool { return completed(e) == 1 })
	clk.armed(t)
	clk.Jump(2 * time.Hour) // asleep: the monotonic timer never fired
	waitFor(t, func() bool { return completed(e) == 2 })
	time.Sleep(100 * time.Millisecond)
	if completed(e) != 2 {
		t.Fatalf("burst after a jump: %d", completed(e))
	}
	_ = stop()
}

// Review finding 7: the skip record of a manual run says manual.
func TestManualSkipRecordsTrigger(t *testing.T) {
	e := newEnv(t)
	clk := &fakeClock{now: time.Date(2026, 12, 21, 14, 0, 0, 0, time.UTC)}
	release := make(chan struct{})
	started := make(chan struct{}, 2)
	drv := &fakeDriver{fn: func(string) (string, error) { started <- struct{}{}; <-release; return "ok\nLEVEL: ok", nil }}
	stop, _, _ := startSup(t, schedOpts(e, drv, clk))
	<-started
	_ = RequestRunNow(e.dir, 0o600)
	waitFor(t, func() bool { return skipped(e) == 1 })
	for _, r := range runs(e) {
		if r.Status == transcript.StatusSkipped && r.Trigger != triggerManual {
			t.Fatalf("trigger %q", r.Trigger)
		}
	}
	close(release)
	_ = stop()
}

// Review findings 2 and 5: control files in the hostile agent folder. A FIFO
// does not block the supervisor, and a link swapped in for schedule.json is
// replaced, never chmodded or written through.
func TestControlFilesInHostileFolder(t *testing.T) {
	dir := t.TempDir()
	victim := t.TempDir() + "/id_ed25519"
	_ = os.WriteFile(victim, []byte("private"), 0o600)
	if os.Symlink(victim, dir+"/"+scheduleFile) != nil {
		t.Skip("no symlinks")
	}
	if err := WriteScheduleFile(dir, &model.Schedule{Every: "5m"}, 0o644); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(victim); runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 { // Windows has no mode bits
		t.Fatalf("victim chmodded: %v", fi.Mode())
	}
	if b, _ := os.ReadFile(victim); string(b) != "private" {
		t.Fatal("wrote through a link")
	}
	// A FIFO as run-now and as the last-start file.
	if err := syscallMkfifo(dir + "/" + runNowFile); err != nil {
		t.Skip("no fifo")
	}
	_ = syscallMkfifo(dir + "/" + schedStateFile)
	done := make(chan struct{})
	go func() {
		consumeRunNow(dir)
		_ = ReadLastStart(dir)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("blocked on a FIFO")
	}
}

// Re-review N1: a daily time that ran is not run again for the same date when
// the clock steps back an hour; the run is kept in schedule-state.json.
func TestAtScheduleNotRepeatedAfterClockStepBack(t *testing.T) {
	e := newEnv(t)
	clk := &fakeClock{now: time.Date(2026, 12, 21, 7, 59, 0, 0, time.UTC)}
	drv := &fakeDriver{fn: func(string) (string, error) { return "ok\nLEVEL: ok", nil }}
	o := schedOpts(e, drv, clk)
	o.Schedule = &model.Schedule{At: "08:00", Session: model.SessionFresh}
	o.Task = "check"
	stop, _, _ := startSup(t, o)
	clk.armed(t)
	clk.Advance(time.Minute)
	waitFor(t, func() bool { return completed(e) == 1 })
	waitFor(t, func() bool { return !ReadLastOccurrence(e.dir).IsZero() })
	clk.Jump(-90 * time.Minute) // 06:31: 08:00 is "ahead" again
	time.Sleep(150 * time.Millisecond)
	clk.Advance(2 * time.Hour) // past 08:00 once more
	time.Sleep(150 * time.Millisecond)
	if completed(e) != 1 {
		t.Fatalf("ran again on the same date: %d", completed(e))
	}
	_ = stop()
}

// The wall-clock check can see a due time before its timer is handled. It must
// run it, not work out the next one (tomorrow) and lose today's run. Jump moves
// the clock without firing the timer, so only the check can notice.
func TestDueDailyRunNotLostToRecheck(t *testing.T) {
	for _, c := range []struct {
		name string
		jump time.Duration
		want int
	}{{"just due", time.Minute, 1}, {"slept a little", 6 * time.Minute, 1}, {"slept past it", 3 * time.Hour, 0}} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			clk := &fakeClock{now: time.Date(2026, 12, 21, 7, 59, 0, 0, time.UTC)}
			drv := &fakeDriver{fn: func(string) (string, error) { return "ok\nLEVEL: ok", nil }}
			o := schedOpts(e, drv, clk)
			o.Schedule = &model.Schedule{At: "08:00", Session: model.SessionFresh}
			o.Task = "check"
			stop, _, _ := startSup(t, o)
			clk.armed(t)
			clk.Jump(c.jump)
			if c.want > 0 {
				waitFor(t, func() bool { return completed(e) == c.want })
			}
			time.Sleep(150 * time.Millisecond) // and not twice
			if n := completed(e); n != c.want {
				t.Fatalf("%d runs, want %d", n, c.want)
			}
			_ = stop()
		})
	}
}
