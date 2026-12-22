package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Enforc3rr/agentctl/internal/agentrun"
	"github.com/Enforc3rr/agentctl/internal/keep"
	"github.com/Enforc3rr/agentctl/internal/model"
)

type keepFix struct {
	a   *App
	ag  *model.Agent
	now time.Time
}

func (k *keepFix) advance(d time.Duration) { k.now = k.now.Add(d) }

// newKeepFix starts a managed local agent with a fake supervisor and a clock
// the test moves.
func newKeepFix(t *testing.T) *keepFix {
	t.Helper()
	if goruntime.GOOS == "windows" {
		t.Skip("shell scripts")
	}
	t.Setenv("AGENTCTL_CONFIG_DIR", t.TempDir())
	a := shortApp(t)
	fakeSupervisor(t, filepath.Join(t.TempDir(), "sup"))
	oh, ob := KeepHost, KeepBoot
	KeepHost, KeepBoot = func() string { return "box-a" }, func() string { return "boot-1" }
	t.Cleanup(func() { KeepHost, KeepBoot = oh, ob })
	k := &keepFix{a: a, now: time.Now().Round(0)}
	a.Clock = func() time.Time { return k.now }
	ag, err := a.CreateAgent(CreateAgentOpts{Name: "mon", Kind: model.KindClaudeCode, Managed: &model.ManagedSpec{Task: "t"}})
	if err != nil {
		t.Fatal(err)
	}
	k.ag = ag
	if _, err := a.StartAgent("mon"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.StopAgent("mon") })
	return k
}

func (k *keepFix) pid(t *testing.T) int {
	t.Helper()
	st, _ := k.a.Load()
	ag, _ := st.Agent("mon")
	h := ag.Runtime.Handle
	n, err := strconv.Atoi(strings.SplitN(strings.TrimPrefix(h, "pid:"), ":", 2)[0])
	if err != nil {
		t.Fatalf("handle %q", h)
	}
	return n
}

func (k *keepFix) crash(t *testing.T) {
	t.Helper()
	p := k.pid(t)
	killProc(p)
	for i := 0; i < 200; i++ {
		st, _ := k.a.Load()
		k.a.RefreshStatus(st)
		if ag, _ := st.Agent("mon"); ag.Status != model.StatusRunning {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("agent did not die")
}

func (k *keepFix) audits(t *testing.T) string {
	st, _ := k.a.Load()
	var b strings.Builder
	for _, e := range st.Audit {
		b.WriteString(e.Action + " ")
	}
	return b.String()
}

func TestKeepRestartsACrashedAgentWithBackoff(t *testing.T) {
	k := newKeepFix(t)
	if r := k.a.KeepStep(k.ag.ID); r != KeepUp {
		t.Fatalf("running agent: %s", r)
	}
	old := k.pid(t)
	k.crash(t)
	if r := k.a.KeepStep(k.ag.ID); r != KeepWaiting {
		t.Fatalf("first look: %s", r)
	}
	k.advance(5 * time.Second)
	if r := k.a.KeepStep(k.ag.ID); r != KeepWaiting {
		t.Fatalf("before the 10 s wait is over: %s", r)
	}
	k.advance(6 * time.Second)
	if r := k.a.KeepStep(k.ag.ID); r != KeepRestarted {
		t.Fatalf("after the wait: %s", r)
	}
	if k.pid(t) == old {
		t.Fatal("same process")
	}
	st, _ := k.a.Load()
	k.a.RefreshStatus(st)
	if ag, _ := st.Agent("mon"); ag.Status != model.StatusRunning {
		t.Fatal(ag.Status)
	}
	if !strings.Contains(k.audits(t), "agent.restart") {
		t.Fatal(k.audits(t))
	}
	ks := k.a.Keep(st, k.ag)
	if len(ks.History) != 1 || !ks.History[0].OK || ks.History[0].Reason != keep.ReasonCrash {
		t.Fatalf("%+v", ks.History)
	}
}

func TestKeepCallsARebootAReboot(t *testing.T) {
	k := newKeepFix(t)
	k.crash(t)
	KeepBoot = func() string { return "boot-2" }
	k.a.KeepStep(k.ag.ID)
	k.advance(11 * time.Second)
	if r := k.a.KeepStep(k.ag.ID); r != KeepRestarted {
		t.Fatal(r)
	}
	st, _ := k.a.Load()
	if h := k.a.Keep(st, k.ag).History; h[0].Reason != keep.ReasonReboot {
		t.Fatalf("%+v", h)
	}
}

func TestKeepStopIsNeverUndone(t *testing.T) {
	k := newKeepFix(t)
	k.crash(t)
	if err := k.a.StopAgent("mon"); err != nil {
		t.Fatal(err)
	}
	k.advance(time.Hour)
	if r := k.a.KeepStep(k.ag.ID); r != KeepNone {
		t.Fatalf("a stopped agent must not come back: %s", r)
	}
	if k.a.readKeep(k.ag.ID) != nil {
		t.Fatal("wish file left")
	}
}

func TestKeepStopRacingARestartWins(t *testing.T) {
	k := newKeepFix(t)
	k.crash(t)
	k.a.KeepStep(k.ag.ID)
	k.advance(11 * time.Second)
	// the stop arrives after the restarter decided and before the sandbox starts
	f := k.a.readKeep(k.ag.ID)
	k.a.keepClear(k.ag.ID)
	st, _ := k.a.Load()
	ag, _ := st.Agent("mon")
	unlock, _ := k.a.WS.LocalLock(keepLockName(ag.ID))
	_ = f
	// keepRestart reads the (now missing) wish: its guard refuses
	r := k.a.keepRestart(ag, st, keep.ReasonCrash)
	unlock()
	if r != KeepStopped {
		t.Fatalf("%s", r)
	}
	st, _ = k.a.Load()
	k.a.RefreshStatus(st)
	if a, _ := st.Agent("mon"); a.Status == model.StatusRunning {
		t.Fatal("the agent was started after the stop")
	}
}

func TestKeepSwitchOffAndOtherMachine(t *testing.T) {
	k := newKeepFix(t)
	k.crash(t)
	if err := k.a.SetKeepRunning("mon", false); err != nil {
		t.Fatal(err)
	}
	if r := k.a.KeepStep(k.ag.ID); r != KeepNone {
		t.Fatalf("switch off: %s", r)
	}
	if v := loadState(t, k.a).FormatVersion(); v != 8 {
		t.Fatalf("format %d", v)
	}
	_ = k.a.SetKeepRunning("mon", true)
	KeepHost = func() string { return "box-b" }
	k.advance(time.Minute)
	if r := k.a.KeepStep(k.ag.ID); r != KeepNone {
		t.Fatalf("another machine must not restart it: %s", r)
	}
	st, _ := k.a.Load()
	if s := k.a.Keep(st, k.ag); s.State != "other-machine" || !strings.Contains(s.Message, "box-a") {
		t.Fatalf("%+v", s)
	}
}

func TestKeepAgentThatEndedOnPurposeIsLeftAlone(t *testing.T) {
	k := newKeepFix(t)
	dir := k.a.agentDir(k.ag.ID)
	k.crash(t)
	if err := agentrun.WriteExit(dir, agentrun.ExitDone); err != nil {
		t.Fatal(err)
	}
	if r := k.a.KeepStep(k.ag.ID); r != KeepEnded {
		t.Fatalf("%s", r)
	}
	k.advance(time.Hour)
	if r := k.a.KeepStep(k.ag.ID); r != KeepNone {
		t.Fatalf("%s", r)
	}
	st, _ := k.a.Load()
	if s := k.a.Keep(st, k.ag); s.State != "ended" {
		t.Fatalf("%+v", s)
	}
}

func TestKeepASignalIsACrash(t *testing.T) {
	k := newKeepFix(t)
	dir := k.a.agentDir(k.ag.ID)
	k.crash(t)
	_ = agentrun.WriteExit(dir, agentrun.ExitSignal) // a shutdown
	k.a.KeepStep(k.ag.ID)
	k.advance(11 * time.Second)
	if r := k.a.KeepStep(k.ag.ID); r != KeepRestarted {
		t.Fatalf("%s", r)
	}
}

func TestKeepFailingStartsBecomeDownAndAreAudited(t *testing.T) {
	k := newKeepFix(t)
	k.crash(t)
	// no claude on PATH any more: every start fails
	t.Setenv("PATH", t.TempDir())
	k.a.KeepStep(k.ag.ID)
	var last KeepResult
	for i := 0; i < 3; i++ {
		k.advance(20 * time.Minute)
		last = k.a.KeepStep(k.ag.ID)
	}
	if last != KeepFailed {
		t.Fatalf("%s", last)
	}
	st, _ := k.a.Load()
	s := k.a.Keep(st, k.ag)
	if s.State != "down" || s.Tries != 3 {
		t.Fatalf("%+v", s)
	}
	au := k.audits(t)
	if strings.Count(au, "agent.down") != 1 || strings.Count(au, "agent.restart-failed") != 3 {
		t.Fatalf("audit: %s", au)
	}
	// it goes on, slowly: not before the 15 minutes
	k.advance(time.Minute)
	if r := k.a.KeepStep(k.ag.ID); r != KeepWaiting {
		t.Fatalf("%s", r)
	}
	in := k.a.alertInputFor(st, st.Agents[0])
	if !in.KeepDown || in.KeepMessage == "" {
		t.Fatalf("no alert input: %+v", in)
	}
}

func TestKeepRestartKeepsTheScheduleMemory(t *testing.T) {
	k := newKeepFix(t)
	dir := k.a.agentDir(k.ag.ID)
	// the supervisor's record of the last scheduled run
	last := time.Now().Add(-2 * time.Minute).UTC().Truncate(time.Second)
	if err := os.WriteFile(filepath.Join(dir, "schedule-state.json"), []byte(`{"last_start":"`+last.Format(time.RFC3339)+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	k.crash(t)
	k.a.KeepStep(k.ag.ID)
	k.advance(11 * time.Second)
	if r := k.a.KeepStep(k.ag.ID); r != KeepRestarted {
		t.Fatal(r)
	}
	if got := agentrun.ReadLastStart(dir); !got.Equal(last) {
		t.Fatalf("a restart must not touch the last scheduled start: %v vs %v", got, last)
	}
}

func TestKeepCrashLoopIsCapped(t *testing.T) {
	k := newKeepFix(t)
	for i := 0; i < keep.MaxPerDay; i++ {
		k.crash(t)
		k.a.KeepStep(k.ag.ID)
		k.advance(20 * time.Minute)
		if r := k.a.KeepStep(k.ag.ID); r != KeepRestarted {
			t.Fatalf("restart %d: %s", i, r)
		}
		k.advance(time.Second)
	}
	k.crash(t)
	k.a.KeepStep(k.ag.ID)
	k.advance(20 * time.Minute)
	if r := k.a.KeepStep(k.ag.ID); r == KeepRestarted {
		t.Fatal("more than the daily cap")
	}
	st, _ := k.a.Load()
	if s := k.a.Keep(st, k.ag); s.State != "down" || !strings.Contains(s.Message, "AI usage") {
		t.Fatalf("%+v", s)
	}
}

// The host process stays when the agent dies, brings it back, and hands over
// to the process of the new run.
func TestKeepHostProcessRestartsAndHandsOver(t *testing.T) {
	t.Setenv("AGENTCTL_CONFIG_DIR", t.TempDir())
	oh, ob := KeepHost, KeepBoot
	KeepHost, KeepBoot = func() string { return "box-a" }, func() string { return "b" }
	t.Cleanup(func() { KeepHost, KeepBoot = oh, ob })
	f := newRenewFix(t, time.Hour)
	f.a.Clock = f.clk.Now
	k := &keepFix{a: f.a, ag: f.ag, now: f.clk.Now()}
	k.crash(t)
	// the restart runs in its own goroutine: give it real time at each fake step
	_ = f.runUntil(t, 2*time.Minute, func(*rclock) { time.Sleep(15 * time.Millisecond) })
	if sp := f.spawned(); len(sp) != 2 {
		t.Fatalf("a new host process must be spawned by the restart: %v", sp)
	}
	st, _ := f.a.Load()
	f.a.RefreshStatus(st)
	if ag, _ := st.Agent("mon"); ag.Status != model.StatusRunning {
		t.Fatalf("not restarted: %s", ag.Status)
	}
}

func TestKeepHostProcessEndsWhenSwitchIsOff(t *testing.T) {
	t.Setenv("AGENTCTL_CONFIG_DIR", t.TempDir())
	oh := KeepHost
	KeepHost = func() string { return "box-a" }
	t.Cleanup(func() { KeepHost = oh })
	f := newRenewFix(t, time.Hour)
	f.a.Clock = f.clk.Now
	_ = f.a.SetKeepRunning("mon", false)
	(&keepFix{a: f.a, ag: f.ag, now: f.clk.Now()}).crash(t)
	if err := f.runUntil(t, 5*time.Minute, nil); err != nil {
		t.Fatal(err)
	}
	if f.clk.Now().Sub(f.start) > 90*time.Second {
		t.Fatal("the process should have ended at its first look at the state")
	}
}

func TestKeepWatchWithoutTheWorkspaceKey(t *testing.T) {
	k := newKeepFix(t)
	k.crash(t)
	if ws := KeepWorkspaces(); len(ws) != 1 {
		t.Fatalf("the workspace must be registered by the start: %v", ws)
	}
	probs := KeepWatch(context.Background(), func(string) (*App, error) {
		return nil, errors.New("no identity at /mnt/keys/id.txt: run `agentctl init` or `agentctl keygen`")
	})
	if len(probs) != 1 || !strings.Contains(probs[0], "workspace key is not available") {
		t.Fatalf("%v", probs)
	}
	st, _ := k.a.Load()
	s := k.a.Keep(st, k.ag)
	if s.State != "down" || !strings.Contains(s.Message, "workspace key not available at boot") || !strings.Contains(s.Message, "agentctl agent start mon") {
		t.Fatalf("%+v", s)
	}
	// the key shows up: the next round clears it and makes sure a host process looks after the agent
	if probs := KeepWatch(context.Background(), func(string) (*App, error) { return k.a, nil }); len(probs) != 0 {
		t.Fatal(probs)
	}
	if s := k.a.Keep(st, k.ag); s.Blocked != "" {
		t.Fatalf("%+v", s)
	}
}
