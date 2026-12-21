package agentrun

import (
	"context"
	"os"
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
		Schedule: &model.Schedule{Every: "5m", Session: model.SessionFresh}, Clock: clk, ControlPoll: 10 * time.Millisecond}
}

func runs(e *env) []transcript.Meta { return transcript.List(e.dir, 0) }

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
	stop, _, _ := startSup(t, schedOpts(e, drv, clk))
	// Runs at start, with no chat message and no first-task reply.
	waitFor(t, func() bool { return len(runs(e)) == 1 && runs(e)[0].Status == transcript.StatusCompleted })
	if r := runs(e)[0]; r.Kind != transcript.KindSchedule || r.Level != "ok" || r.Summary != "all fine" {
		t.Fatalf("%+v", r)
	}
	if msgs, _ := e.chat.After("ag_a", "", "agent"); len(msgs) != 0 {
		t.Fatalf("a scheduled reply reached the chat: %v", msgs)
	}
	// Inside the interval nothing runs; at the interval a run starts and sees the previous result.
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
	clk.armed(t)
	clk.Advance(5 * time.Minute)
	waitFor(t, func() bool { return len(runs(e)) == 3 && runs(e)[0].Status == transcript.StatusFailed })
	if runs(e)[0].Level != "" {
		t.Fatalf("failed run has level %q", runs(e)[0].Level)
	}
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
