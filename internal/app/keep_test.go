package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Enforc3rr/agentctl/internal/agentrun"
	"github.com/Enforc3rr/agentctl/internal/keep"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/workspace"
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
	KeepHost, KeepBoot = func() string { return "box-a|id-a" }, func() string { return "boot-1" }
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
	if f := k.a.readKeep(k.ag.ID); f == nil || f.Want {
		t.Fatalf("stop must leave a do-not-run mark: %+v", f)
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
	KeepHost = func() string { return "box-b|id-b" }
	k.advance(time.Minute)
	if r := k.a.KeepStep(k.ag.ID); r != KeepNone {
		t.Fatalf("another machine must not restart it: %s", r)
	}
	st, _ := k.a.Load()
	if s := k.a.Keep(st, k.ag); s.State != "other-machine" || !strings.Contains(s.Message, "box-a") {
		t.Fatalf("%+v", s)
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

// The host process stays when the agent dies, brings it back, and hands over
// to the process of the new run.
func TestKeepHostProcessRestartsAndHandsOver(t *testing.T) {
	t.Setenv("AGENTCTL_CONFIG_DIR", t.TempDir())
	oh, ob := KeepHost, KeepBoot
	KeepHost, KeepBoot = func() string { return "box-a|id-a" }, func() string { return "b" }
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
	KeepHost = func() string { return "box-a|id-a" }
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

func (k *keepFix) restartedWithin(t *testing.T, step time.Duration, n int) bool {
	t.Helper()
	for i := 0; i < n; i++ {
		k.advance(step)
		if k.a.KeepStep(k.ag.ID) == KeepRestarted {
			return true
		}
	}
	return false
}

// The agent's own words never decide anything.
func TestKeepBenignLogTextDoesNotStopRetries(t *testing.T) {
	k := newKeepFix(t)
	k.crash(t)
	f, _ := os.OpenFile(filepath.Join(k.a.agentDir(k.ag.ID), "agent.log"), os.O_APPEND|os.O_WRONLY, 0o600)
	f.WriteString("handled an unauthorized response from the wiki, retrying\nPlease run /login\nsegfault\n")
	f.Close()
	k.a.KeepStep(k.ag.ID)
	if !k.restartedWithin(t, time.Minute, 5) {
		st, _ := k.a.Load()
		t.Fatalf("not restarted: %+v", k.a.Keep(st, k.ag))
	}
}

// A class the supervisor reports, signed, changes the wait and the words only.
func TestKeepSignedReportChangesWaitAndWordsButNeverStops(t *testing.T) {
	k := newKeepFix(t)
	dir := k.a.agentDir(k.ag.ID)
	key := k.a.readKeep(k.ag.ID).Key
	if key == "" {
		t.Fatal("no signing key kept for the host")
	}
	k.crash(t)
	agentrun.ReportFailure(dir, key, "Failed to authenticate: OAuth session expired and could not be refreshed", k.now)
	k.a.KeepStep(k.ag.ID)
	st, _ := k.a.Load()
	s := k.a.Keep(st, k.ag)
	if s.State != "down" || !strings.Contains(s.Message, "refused the sign-in") || s.Next.IsZero() {
		t.Fatalf("%+v", s)
	}
	if got := s.Next.Sub(k.now); got < 30*time.Minute || got > time.Hour {
		t.Fatalf("hourly: %v", got)
	}
	if !k.restartedWithin(t, 10*time.Minute, 8) {
		t.Fatal("a sign-in failure must still be retried, hourly")
	}
}

func TestKeepForgedReportIsIgnored(t *testing.T) {
	k := newKeepFix(t)
	dir := k.a.agentDir(k.ag.ID)
	k.crash(t)
	agentrun.ReportFailure(dir, "a key the agent made up", "Credit balance is too low", k.now)
	k.a.KeepStep(k.ag.ID)
	st, _ := k.a.Load()
	if s := k.a.Keep(st, k.ag); strings.Contains(s.Message, "credit") {
		t.Fatalf("%+v", s)
	}
	if !k.restartedWithin(t, 15*time.Second, 3) {
		t.Fatal("a plain crash restarts after the first wait")
	}
}

// 12 restarts in 24 hours hold the agent; the window slides and it lifts by itself.
func TestKeepCapLiftsByItself(t *testing.T) {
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
		t.Fatal("more than the daily limit")
	}
	st, _ := k.a.Load()
	if s := k.a.Keep(st, k.ag); s.State != "down" || !strings.Contains(s.Message, "AI usage") || s.Next.IsZero() {
		t.Fatalf("%+v", s)
	}
	if !k.restartedWithin(t, 2*time.Hour, 20) {
		t.Fatal("the hold must lift by itself")
	}
}

func TestKeepClockWasAheadThenBack(t *testing.T) {
	k := newKeepFix(t)
	k.crash(t)
	back := k.now
	k.now = k.now.Add(5 * 365 * 24 * time.Hour)
	k.a.KeepStep(k.ag.ID)
	k.now = back
	if !k.restartedWithin(t, time.Hour, 30) {
		t.Fatal("not restarted in 30 h after the clock was corrected")
	}
}

// A stop that lands after the last look and before the sandbox starts wins:
// the sandbox is stopped again and the wish is not created anew.
func TestKeepStopBetweenCheckAndStartWins(t *testing.T) {
	k := newKeepFix(t)
	k.crash(t)
	gen := k.a.readKeep(k.ag.ID).Gen
	_, err := k.a.startAgent(k.ag.ID, startOpts{restart: true, locked: true, gen: gen, beforeStart: func() { k.a.keepStop(k.ag.ID, false) }})
	if err == nil {
		t.Fatal("the stop was ignored")
	}
	if f := k.a.readKeep(k.ag.ID); f == nil || f.Want {
		t.Fatalf("a stopped agent is wished again: %+v", f)
	}
	st, _ := k.a.Load()
	k.a.RefreshStatus(st)
	if a, _ := st.Agent("mon"); a.Status == model.StatusRunning {
		t.Fatal("the agent runs after the stop")
	}
}

// A stop that lands after the sandbox started stops it again.
func TestKeepStopAfterStartStopsItAgain(t *testing.T) {
	k := newKeepFix(t)
	k.crash(t)
	gen := k.a.readKeep(k.ag.ID).Gen
	_, err := k.a.startAgent(k.ag.ID, startOpts{restart: true, locked: true, gen: gen, afterStart: func() { k.a.keepStop(k.ag.ID, false) }})
	if !errors.Is(err, errKeepStopped) {
		t.Fatalf("%v", err)
	}
	st, _ := k.a.Load()
	k.a.RefreshStatus(st)
	if a, _ := st.Agent("mon"); a.Status == model.StatusRunning {
		t.Fatal("the agent runs after the stop")
	}
	if f := k.a.readKeep(k.ag.ID); f == nil || f.Want {
		t.Fatalf("the wish came back: %+v", f)
	}
}

func TestKeepDeleteDuringRestartLeavesNothingRunning(t *testing.T) {
	k := newKeepFix(t)
	k.crash(t)
	gen := k.a.readKeep(k.ag.ID).Gen
	// the delete's first step lands between the restart's decision and its start
	_, err := k.a.startAgent(k.ag.ID, startOpts{restart: true, locked: true, gen: gen, beforeStart: func() { k.a.keepStop(k.ag.ID, false) }})
	if err == nil {
		t.Fatal("started for an agent that is going away")
	}
	if err := k.a.DeleteAgent("mon", ModeKeep); err != nil {
		t.Fatal(err)
	}
	if f := k.a.readKeep(k.ag.ID); f != nil {
		t.Fatalf("wish file left after delete: %+v", f)
	}
}

// A start whose final state update fails (the agent was deleted meanwhile)
// stops the sandbox it started.
func TestKeepStartThatCannotRecordItselfStopsTheSandbox(t *testing.T) {
	if goruntime.GOOS != "linux" {
		t.Skip("reads /proc")
	}
	k := newKeepFix(t)
	pidFile := filepath.Join(t.TempDir(), "pid")
	exe := filepath.Join(t.TempDir(), "agentctl")
	_ = os.WriteFile(exe, []byte("#!/bin/sh\necho $$ > '"+pidFile+"'\nexec sleep 30\n"), 0o755)
	old := Executable
	Executable = func() (string, error) { return exe, nil }
	t.Cleanup(func() { Executable = old })
	k.crash(t)
	st, _ := k.a.Load()
	ag, _ := st.Agent("mon")
	gen := k.a.readKeep(k.ag.ID).Gen
	_, err := k.a.startAgent(ag.ID, startOpts{restart: true, locked: true, gen: gen, beforeStart: func() {
		// the agent vanishes from the state just before the sandbox starts
		_ = k.a.WS.Update(func(s *model.State) error { s.RemoveAgent(ag.ID); return nil })
	}})
	if err == nil {
		t.Fatal("no error for an agent that is gone")
	}
	time.Sleep(500 * time.Millisecond)
	b, rerr := os.ReadFile(pidFile)
	if rerr != nil {
		return // stopped before the script wrote its pid: nothing runs
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	for i := 0; i < 200; i++ {
		stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
		if err != nil || strings.Contains(string(stat), ") Z ") {
			return // gone, or a zombie waiting to be reaped
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("the sandbox of a deleted agent is still running (pid %d)", pid)
}

func TestKeepChangedCredentialsOrSettingsTryAtOnce(t *testing.T) {
	k := newKeepFix(t)
	t.Setenv("PATH", t.TempDir()) // starts fail
	k.crash(t)
	k.a.KeepStep(k.ag.ID)
	for i := 0; i < 3; i++ {
		k.advance(20 * time.Minute)
		k.a.KeepStep(k.ag.ID)
	}
	st, _ := k.a.Load()
	s := k.a.Keep(st, k.ag)
	if s.State != "down" || s.Next.IsZero() {
		t.Fatalf("%+v", s)
	}
	n := len(k.a.readKeep(k.ag.ID).History)
	// a secret the agent signs in with changes: the next look tries at once
	_ = k.a.WS.Update(func(s *model.State) error { s.Secrets[model.ClaudeTokenSecret] = "changed"; return nil })
	k.advance(time.Second)
	k.a.KeepStep(k.ag.ID)
	if got := len(k.a.readKeep(k.ag.ID).History); got != n+1 {
		t.Fatalf("no try after the credential changed (history %d -> %d)", n, got)
	}
	// the same for the agent's settings
	k.advance(time.Second)
	k.a.KeepStep(k.ag.ID)
	n = len(k.a.readKeep(k.ag.ID).History)
	_ = k.a.WS.Update(func(s *model.State) error { a, _ := s.Agent("mon"); a.Managed.Task = "another task"; return nil })
	k.advance(time.Second)
	k.a.KeepStep(k.ag.ID)
	if got := len(k.a.readKeep(k.ag.ID).History); got != n+1 {
		t.Fatalf("no try after the settings changed (%d -> %d)", n, got)
	}
}

func TestKeepAnotherMachineWithTheSameNameOrACopiedWorkspace(t *testing.T) {
	k := newKeepFix(t)
	k.crash(t)
	// a cloned VM: same host name, another machine id
	KeepHost = func() string { return "box-a|id-CLONE" }
	k.advance(time.Minute)
	if r := k.a.KeepStep(k.ag.ID); r != KeepNone {
		t.Fatalf("a clone restarted the agent: %s", r)
	}
	// the same machine, but the workspace folder is at another path: "moved"
	KeepHost = func() string { return "box-a|id-a" }
	f := k.a.readKeep(k.ag.ID)
	f.Host = "box-a|id-a|/some/other/copy/of/the/workspace"
	b, _ := json.Marshal(f)
	_ = os.WriteFile(k.a.keepPath(k.ag.ID), b, 0o600)
	if r := k.a.KeepStep(k.ag.ID); r != KeepNone {
		t.Fatalf("a copied workspace restarted the agent: %s", r)
	}
	st, _ := k.a.Load()
	if s := k.a.Keep(st, k.ag); s.State != "moved" {
		t.Fatalf("%+v", s)
	}
}

func TestKeepStopDoesNotWaitLongForARestart(t *testing.T) {
	k := newKeepFix(t)
	old := keepLockWait
	keepLockWait = 300 * time.Millisecond
	t.Cleanup(func() { keepLockWait = old })
	unlock, err := k.a.WS.LocalLock(keepLockName(k.ag.ID)) // a restart that is busy building
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	t0 := time.Now()
	if err := k.a.StopAgent("mon"); err != nil {
		t.Fatal(err)
	}
	if time.Since(t0) > 5*time.Second {
		t.Fatal("stop waited for the restart")
	}
	st, _ := k.a.Load()
	k.a.RefreshStatus(st)
	if a, _ := st.Agent("mon"); a.Status == model.StatusRunning {
		t.Fatal("not stopped")
	}
}

// Docker: a daemon that cannot be asked is its own state, a paused container is left alone.
func dockerKeepFix(t *testing.T, script string) *keepFix {
	t.Helper()
	if goruntime.GOOS == "windows" {
		t.Skip("shell scripts")
	}
	t.Setenv("AGENTCTL_CONFIG_DIR", t.TempDir())
	a := shortApp(t)
	oh, ob := KeepHost, KeepBoot
	KeepHost, KeepBoot = func() string { return "box-a|id-a" }, func() string { return "boot-1" }
	t.Cleanup(func() { KeepHost, KeepBoot = oh, ob })
	bin := filepath.Join(t.TempDir(), "docker")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENTCTL_DOCKER", bin)
	k := &keepFix{a: a, now: time.Now().Round(0)}
	a.Clock = func() time.Time { return k.now }
	if err := a.WS.UpdateControl(func(c *workspace.ControlConfig) error { c.Listen = ":7443"; return nil }); err != nil {
		t.Fatal(err)
	}
	ag, err := a.CreateAgent(CreateAgentOpts{Name: "mon", Kind: model.KindClaudeCode, Runtime: model.Runtime{Type: "docker", Image: "busybox"}, Managed: &model.ManagedSpec{Task: "t"}})
	if err != nil {
		t.Fatal(err)
	}
	k.ag = ag
	_ = a.WS.Update(func(s *model.State) error {
		x, _ := s.Agent("mon")
		x.Runtime.Handle, x.Status = "c1", model.StatusRunning
		return nil
	})
	b, _ := json.Marshal(&keepFile{Want: true, Name: "mon", Host: keepIdent(a.workspaceKey()), Gen: "g1", Rt: "docker", Kind: ag.Kind, Since: k.now})
	_ = os.MkdirAll(a.keepDir(), 0o700)
	if err := os.WriteFile(a.keepPath(ag.ID), b, 0o600); err != nil {
		t.Fatal(err)
	}
	return k
}

func TestKeepDockerDaemonDownIsVisibleAndNeverRunning(t *testing.T) {
	k := dockerKeepFix(t, `echo "Cannot connect to the Docker daemon at unix:///var/run/docker.sock. Is the docker daemon running?" >&2; exit 1`)
	if r := k.a.KeepStep(k.ag.ID); r != KeepUnknown {
		t.Fatalf("%s", r)
	}
	st, _ := k.a.Load()
	if s := k.a.Keep(st, k.ag); s.State == "unreachable" {
		t.Fatal("shown at the first failed look: a blip must not alarm")
	}
	k.advance(5 * time.Minute)
	k.a.KeepStep(k.ag.ID)
	s := k.a.Keep(st, k.ag)
	if s.State != "unreachable" || !strings.Contains(s.Message, "Docker daemon cannot be reached") || s.Next.IsZero() {
		t.Fatalf("%+v", s)
	}
	if in := k.a.alertInputFor(st, st.Agents[0]); !in.KeepDown {
		t.Fatal("not alerted like down")
	}
	// the same words with "no such file" in them (a missing socket) behave the same
	k2 := dockerKeepFix(t, `echo "dial unix /var/run/docker.sock: connect: no such file or directory" >&2; exit 1`)
	k2.a.KeepStep(k2.ag.ID)
	k2.advance(5 * time.Minute)
	k2.a.KeepStep(k2.ag.ID)
	st2, _ := k2.a.Load()
	if s := k2.a.Keep(st2, k2.ag); s.State != "unreachable" {
		t.Fatalf("%+v", s)
	}
}

func TestKeepPausedContainerIsLeftAlone(t *testing.T) {
	k := dockerKeepFix(t, `case "$1" in inspect) echo paused;; *) echo "UNEXPECTED $*" >> /dev/stderr; exit 9;; esac`)
	for i := 0; i < 5; i++ {
		k.advance(time.Hour)
		if r := k.a.KeepStep(k.ag.ID); r != KeepPaused {
			t.Fatalf("%s", r)
		}
	}
	st, _ := k.a.Load()
	if s := k.a.Keep(st, k.ag); s.State != "paused" {
		t.Fatalf("%+v", s)
	}
}

func TestKeepUnpausedContainerShowsRunningAgain(t *testing.T) {
	sf := filepath.Join(t.TempDir(), "state")
	_ = os.WriteFile(sf, []byte("paused"), 0o644)
	k := dockerKeepFix(t, `case "$1" in inspect) cat `+sf+`;; *) exit 9;; esac`)
	k.a.KeepStep(k.ag.ID)
	st, _ := k.a.Load()
	if s := k.a.Keep(st, k.ag); s.State != "paused" {
		t.Fatalf("%+v", s)
	}
	_ = os.WriteFile(sf, []byte("running"), 0o644)
	k.advance(time.Minute)
	if r := k.a.KeepStep(k.ag.ID); r != KeepUp {
		t.Fatalf("%s", r)
	}
	if s := k.a.Keep(st, k.ag); s.State == "paused" || s.State == "unreachable" {
		t.Fatalf("stale: %+v", s)
	}
}

// A damaged wish file: the last good copy is used; with both damaged the page and
// the list say so.
func TestKeepDamagedWishUsesTheLastGoodCopy(t *testing.T) {
	k := newKeepFix(t)
	_ = os.WriteFile(k.a.keepPath(k.ag.ID), []byte("{garbage"), 0o600)
	k.crash(t)
	if !k.restartedWithin(t, time.Hour, 5) {
		st, _ := k.a.Load()
		t.Fatalf("never restarted; the page says %+v", k.a.Keep(st, k.ag))
	}
}

func TestKeepBothCopiesDamagedIsShownAndAlerted(t *testing.T) {
	k := newKeepFix(t)
	_ = os.WriteFile(k.a.keepPath(k.ag.ID), []byte("{garbage"), 0o600)
	_ = os.WriteFile(k.a.keepPath(k.ag.ID)+".bak", []byte("{garbage"), 0o600)
	st, _ := k.a.Load()
	s := k.a.Keep(st, k.ag)
	if s.State != "damaged" || !strings.Contains(s.Fix, "agent start") {
		t.Fatalf("%+v", s)
	}
	if in := k.a.alertInputFor(st, st.Agents[0]); !in.KeepDown {
		t.Fatal("not alerted")
	}
	// agent start writes it again
	k.a.StopAgent("mon")
	if _, err := k.a.StartAgent("mon"); err != nil {
		t.Fatal(err)
	}
	if s := k.a.Keep(st, k.ag); s.State == "damaged" {
		t.Fatalf("%+v", s)
	}
}

// A start that fails after the wish was written undoes it.
func TestKeepFailedStartUndoesTheWish(t *testing.T) {
	k := newKeepFix(t)
	k.a.StopAgent("mon")
	old := Executable
	Executable = func() (string, error) { return "/nonexistent/agentctl", nil }
	t.Cleanup(func() { Executable = old })
	if _, err := k.a.StartAgent("mon"); err == nil {
		t.Fatal("start worked")
	}
	if f := k.a.readKeep(k.ag.ID); f != nil && f.Want {
		t.Fatalf("a failed start left a wish: %+v", f)
	}
}

// The wish exists before the sandbox does.
func TestKeepWishIsWrittenBeforeTheSandboxStarts(t *testing.T) {
	k := newKeepFix(t)
	k.a.StopAgent("mon")
	old := Executable
	var seen bool
	Executable = func() (string, error) {
		if f := k.a.readKeep(k.ag.ID); f != nil && f.Want {
			seen = true
		}
		return old()
	}
	t.Cleanup(func() { Executable = old })
	_, _ = k.a.startAgent(k.ag.ID, startOpts{beforeStart: func() {
		if f := k.a.readKeep(k.ag.ID); f == nil || !f.Want {
			t.Error("no wish before the sandbox started")
		}
	}})
	_ = seen
}

func TestKeepRegistrySurvivesUninstallAndInstallRebuildsIt(t *testing.T) {
	k := newKeepFix(t) // its own workspace and config folder
	svcGOOS0 := svcGOOS
	svcGOOS = "linux"
	t.Cleanup(func() { svcGOOS = svcGOOS0 })
	fakeTools(t, nil, "systemctl", "loginctl")
	ws1, ws2 := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(ws1, "agentctl.yaml"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(ws2, "agentctl.yaml"), []byte("x"), 0o644)
	updateKeepRegistry(func(r *keepRegistry) { r.Workspaces = []string{ws1, ws2, "/gone/folder"} })
	if _, err := RemoveRebootService(); err != nil {
		t.Fatal(err)
	}
	if got := KeepWorkspaces(); len(got) < 3 {
		t.Fatalf("uninstall dropped the list: %v", got)
	}
	k.a.RegisterKeepWorkspaces()
	got := strings.Join(KeepWorkspaces(), ",")
	if strings.Contains(got, "/gone/folder") || !strings.Contains(got, ws1) || !strings.Contains(got, ws2) || !strings.Contains(got, k.a.workspaceKey()) {
		t.Fatalf("install must keep the known ones that exist, add the current one and drop the rest: %s", got)
	}
}

func TestKeepRegistryUpdatesDoNotDropEntries(t *testing.T) {
	t.Setenv("AGENTCTL_CONFIG_DIR", t.TempDir())
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			updateKeepRegistry(func(r *keepRegistry) { r.Workspaces = append(r.Workspaces, fmt.Sprintf("/w/%02d", i)) })
		}(i)
	}
	wg.Wait()
	if got := KeepWorkspaces(); len(got) != 20 {
		t.Fatalf("%d of 20: %v", len(got), got)
	}
}

// A moved workspace folder on the same machine: shown, then taken over.
func TestKeepMovedWorkspaceIsShownThenAdopted(t *testing.T) {
	k := newKeepFix(t)
	f := k.a.readKeep(k.ag.ID)
	f.Host = "box-a|id-a|/old/place/of/the/workspace"
	b, _ := json.Marshal(f)
	_ = os.WriteFile(k.a.keepPath(k.ag.ID), b, 0o600)
	_ = os.Remove(k.a.keepPath(k.ag.ID) + ".bak")
	st, _ := k.a.Load()
	if s := k.a.Keep(st, k.ag); s.State != "moved" || !strings.Contains(s.Fix, "keep-running install") {
		t.Fatalf("%+v", s)
	}
	if n := k.a.AdoptKeepWishes(); n != 1 {
		t.Fatalf("adopted %d", n)
	}
	if s := k.a.Keep(st, k.ag); s.State == "moved" || s.State == "other-machine" {
		t.Fatalf("%+v", s)
	}
	// another machine is never adopted
	f = k.a.readKeep(k.ag.ID)
	f.Host = "box-z|id-z|/x"
	b, _ = json.Marshal(f)
	_ = os.WriteFile(k.a.keepPath(k.ag.ID), b, 0o600)
	if n := k.a.AdoptKeepWishes(); n != 0 {
		t.Fatal("took over another machine's wish")
	}
}

// A copy of the workspace on the same machine is not a move: while the original
// is there the copy takes nothing over, so the agent does not run twice.
func TestKeepCopiedWorkspaceIsNotAdopted(t *testing.T) {
	k := newKeepFix(t)
	orig := t.TempDir()
	yaml := filepath.Join(orig, "agentctl.yaml")
	if err := os.WriteFile(yaml, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	me := keepIdent(k.a.workspaceKey())
	_ = k.a.updateKeep(k.ag.ID, func(f *keepFile) *keepFile {
		f.Host = me[:strings.LastIndex(me, "|")+1] + orig
		return f
	})
	if n := k.a.AdoptKeepWishes(); n != 0 {
		t.Fatalf("took over %d from a workspace that is still there", n)
	}
	st, _ := k.a.Load()
	if s := k.a.Keep(st, k.ag); s.State != "other-machine" || !strings.Contains(s.Message, "another copy") {
		t.Fatalf("%+v", s)
	}
	if err := os.Remove(yaml); err != nil {
		t.Fatal(err)
	}
	if n := k.a.AdoptKeepWishes(); n != 1 {
		t.Fatalf("the original is gone: adopted %d", n)
	}
}

// Noting that the key is missing never undoes a stop.
func TestKeepBlockedNoteKeepsAStop(t *testing.T) {
	k := newKeepFix(t)
	k.a.keepStop(k.ag.ID, false)
	markKeepBlocked(k.a.WS.Dir, map[string]string{k.ag.ID: "mon"}, "no key for NAME")
	if f := k.a.readKeep(k.ag.ID); f == nil || f.Want || f.Blocked != "no key for mon" {
		t.Fatalf("%+v", f)
	}
}
