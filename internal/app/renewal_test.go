package app

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Enforc3rr/agentctl/internal/agentrun"
	"github.com/Enforc3rr/agentctl/internal/model"
)

// rclock is the renewer's clock: Sleep moves time forward at once, so hours of
// renewals take milliseconds. hook runs after each sleep.
type rclock struct {
	mu     sync.Mutex
	t      time.Time
	sleeps int
	hook   func(c *rclock)
	cancel context.CancelFunc
}

func (c *rclock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *rclock) Jump(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}
func (c *rclock) Sleep(ctx context.Context, d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.sleeps++
	hook := c.hook
	c.mu.Unlock()
	if hook != nil {
		hook(c)
	}
}

type renewFix struct {
	a     *App
	ag    *model.Agent
	clk   *rclock
	start time.Time
	run   string
	smu   sync.Mutex
	spawn []string // agent ids the start spawned a renewer for
	after func(time.Duration) <-chan time.Time
}

// newRenewFix starts a managed local agent with one role whose credentials live
// ttl (0: never expire), and records instead of spawning the renewal process.
func newRenewFix(t *testing.T, ttl time.Duration) *renewFix {
	t.Helper()
	if goruntime.GOOS == "windows" {
		t.Skip("shell scripts")
	}
	a := shortApp(t)
	fakeSupervisor(t, filepath.Join(t.TempDir(), "sup"))
	f := &renewFix{a: a}
	f.clk = &rclock{t: time.Now().Round(0)}
	f.start = f.clk.t
	fake.mu.Lock()
	fake.ttl, fake.now, fake.credErr, fake.credHook, fake.credCalls = ttl, f.clk.Now, "", nil, 0
	fake.failRole, fake.hangRole, fake.hang, fake.roleCalls = "", "", nil, map[string]int{}
	fake.mu.Unlock()
	oldSpawn := SpawnRenewer
	SpawnRenewer = func(_ *App, _, id, run string) error {
		f.smu.Lock()
		f.spawn, f.run = append(f.spawn, id), run
		f.smu.Unlock()
		return nil
	}
	t.Cleanup(func() {
		SpawnRenewer = oldSpawn
		fake.mu.Lock()
		fake.ttl, fake.now, fake.credErr, fake.credHook = 0, nil, "", nil
		fake.failRole, fake.hangRole, fake.hang, fake.roleCalls = "", "", nil, nil
		fake.mu.Unlock()
	})
	var err error
	if f.ag, err = a.CreateAgent(CreateAgentOpts{Name: "mon", Kind: model.KindClaudeCode, Managed: &model.ManagedSpec{Task: "t"}}); err != nil {
		t.Fatal(err)
	}
	for _, r := range []string{"r1", "r2"} {
		if _, err := a.CreateRole(r, "fake", "", map[string]any{"perms": "read"}); err != nil {
			t.Fatal(err)
		}
		if _, err := a.Bind("mon", r, ""); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := a.StartAgent("mon"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.StopAgent("mon") })
	if sp := f.spawned(); len(sp) != 1 || sp[0] != f.ag.ID || f.run == "" {
		t.Fatalf("start spawned %v run %q", sp, f.run)
	}
	fake.mu.Lock()
	fake.credCalls, fake.roleCalls = 0, map[string]int{} // the start's own issue is not the renewal's
	fake.mu.Unlock()
	return f
}

func (f *renewFix) opts() RenewOpts {
	return RenewOpts{AgentID: f.ag.ID, Run: f.run, Now: f.clk.Now, Sleep: f.clk.Sleep, After: f.after, Jitter: func() float64 { return 0.5 }, WaitLock: time.Second}
}

// runUntil runs the renewer until the fake clock reaches start+d.
func (f *renewFix) runUntil(t *testing.T, d time.Duration, each func(c *rclock)) error {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.clk.hook = func(c *rclock) {
		if each != nil {
			each(c)
		}
		if !c.Now().Before(f.start.Add(d)) {
			cancel()
		}
	}
	return f.a.RunRenewal(ctx, f.opts())
}

func (f *renewFix) calls() int {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	return fake.credCalls
}

func (f *renewFix) credPath(name string) string {
	return filepath.Join(f.a.WS.LocalPath("agents", f.ag.ID, "credentials"), name)
}

func TestRenewalRenewsBeforeExpiryAndReadsOnly(t *testing.T) {
	f := newRenewFix(t, time.Hour)
	// the start wrote the expiry for the supervisor and for the renewer
	if _, err := os.Stat(f.credPath(agentrun.ExpiryFile)); err != nil {
		t.Fatal(err)
	}
	before := f.calls()
	stateBefore, _ := os.ReadFile(filepath.Join(f.a.WS.Dir, "state.age"))
	if err := f.runUntil(t, 3*time.Hour, nil); err != nil {
		t.Fatal(err)
	}
	// two bindings, so two Credentials calls per round: one at the start of the
	// process and renewals at 40, 80, 120 and 160 minutes
	if got := (f.calls() - before) / 2; got != 5 {
		t.Fatalf("rounds = %d, want 5", got)
	}
	b, err := os.ReadFile(f.credPath(agentrun.ExpiryFile))
	if err != nil {
		t.Fatal(err)
	}
	exp, err := time.Parse(time.RFC3339, strings.TrimSpace(string(b)))
	if err != nil || exp.Before(f.start.Add(3*time.Hour)) {
		t.Fatalf("expiry file %q (%v) was not renewed", b, err)
	}
	if stateAfter, _ := os.ReadFile(filepath.Join(f.a.WS.Dir, "state.age")); !bytes.Equal(stateBefore, stateAfter) {
		t.Fatal("renewal rewrote the encrypted state (audit entry per renewal?)")
	}
	if n := len(auditActions(t, f.a, "agent.renewal.failing")) + len(auditActions(t, f.a, "agent.renewal.recovered")); n != 0 {
		t.Fatalf("%d audit entries for working renewals", n)
	}
	if rn := f.a.Renewal(loadRefreshed(t, f.a), agentNow(t, f.a, "mon")); rn == nil || rn.State != RenewalStopped {
		// nobody holds the lock any more: this is how a dead renewer shows
		t.Fatalf("status after the renewer ended = %+v", rn)
	}
}

func loadRefreshed(t *testing.T, a *App) *model.State {
	t.Helper()
	st, err := a.Load()
	if err != nil {
		t.Fatal(err)
	}
	a.RefreshStatus(st)
	return st
}

func agentNow(t *testing.T, a *App, name string) *model.Agent {
	t.Helper()
	ag, err := loadRefreshed(t, a).Agent(name)
	if err != nil {
		t.Fatal(err)
	}
	return ag
}

func TestRenewalFailsThenRecovers(t *testing.T) {
	f := newRenewFix(t, time.Hour)
	var midState *RenewalStatus
	var calls []int
	err := f.runUntil(t, 3*time.Hour, func(c *rclock) {
		el := c.Now().Sub(f.start)
		fake.mu.Lock()
		switch {
		case el > 30*time.Minute && el < 100*time.Minute:
			fake.credErr = "the SSO session has expired: run aws sso login"
		default:
			fake.credErr = ""
		}
		fake.mu.Unlock()
		if el > 80*time.Minute && midState == nil {
			st := loadRefreshed(t, f.a)
			ag, _ := st.Agent("mon")
			midState = f.a.Renewal(st, ag)
		}
		calls = append(calls, f.calls())
	})
	if err != nil {
		t.Fatal(err)
	}
	if midState == nil || midState.State != RenewalNeedsLogin || !strings.Contains(midState.Error, "aws sso login") || !strings.Contains(midState.Fix, "sign in") {
		t.Fatalf("status while failing = %+v", midState)
	}
	if n := len(auditActions(t, f.a, "agent.renewal.failing")); n != 1 {
		t.Fatalf("failing audit entries = %d, want 1", n)
	}
	if n := len(auditActions(t, f.a, "agent.renewal.recovered")); n != 1 {
		t.Fatalf("recovered audit entries = %d, want 1", n)
	}
	// 40 to 100 minutes of failures with a 30 s to 5 min back-off: tens of
	// attempts, not one a poll
	if total := f.calls() / 2; total < 8 || total > 30 {
		t.Fatalf("attempts = %d: back-off is off", total)
	}
	// agent.log is readable by the agent: a category and the fix, never the
	// cloud's own words
	log, _ := os.ReadFile(f.a.WS.LocalPath("agents", f.ag.ID, "agent.log"))
	if !strings.Contains(string(log), "fake role r1: sign-in expired; the operator must sign in again") || !strings.Contains(string(log), "works again") {
		t.Fatalf("agent.log lacks the renewal lines:\n%s", log)
	}
	if strings.Contains(string(log), "aws sso login") || strings.Contains(string(log), "SSO session") {
		t.Fatalf("the cloud's message reached agent.log:\n%s", log)
	}
	// the detail is for the operator, on the host, outside the agent's folder
	hostLog, _ := os.ReadFile(f.a.renewLogPath(f.ag.ID))
	if !strings.Contains(string(hostLog), "aws sso login") {
		t.Fatalf("the host log lacks the detail:\n%s", hostLog)
	}
	// recovered: the last status is ok
	if _, err := os.Stat(f.credPath("fake-r1")); err != nil {
		t.Fatal(err)
	}
}

func TestRenewalNeverWritesAfterStop(t *testing.T) {
	f := newRenewFix(t, time.Hour)
	fake.mu.Lock()
	var once sync.Once
	fake.credHook = func() {
		once.Do(func() {
			// a stop that lands in the middle of a renewal, after it read the bindings
			if err := f.a.StopAgent("mon"); err != nil {
				t.Error(err)
			}
		})
	}
	fake.mu.Unlock()
	if err := f.runUntil(t, 3*time.Hour, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(f.a.WS.LocalPath("agents", f.ag.ID, "credentials")); !os.IsNotExist(err) {
		t.Fatalf("the credentials folder exists after the stop: %v", err)
	}
	if _, err := os.Stat(f.a.runPath(f.ag.ID)); !os.IsNotExist(err) {
		t.Fatal("the run file survived the stop")
	}
	if n := len(auditActions(t, f.a, "agent.renewal.failing")); n != 0 {
		t.Fatalf("a stop is not a renewal failure (%d entries)", n)
	}
}

func TestRenewalFollowsBindingChanges(t *testing.T) {
	f := newRenewFix(t, time.Hour)
	done := false
	err := f.runUntil(t, 3*time.Hour, func(c *rclock) {
		el := c.Now().Sub(f.start)
		if el > 10*time.Minute && !done {
			done = true
			if err := f.a.Unbind("mon", "r2", ModeKeep); err != nil {
				t.Error(err)
			}
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(f.credPath("fake-r2")); !os.IsNotExist(err) {
		t.Fatalf("the unbound role's file is still there: %v", err)
	}
	if _, err := os.Stat(f.credPath("fake-r1")); err != nil {
		t.Fatal(err)
	}
}

func TestRenewalStaysForAgentsWithoutRolesAndPicksUpNewBindings(t *testing.T) {
	f := newRenewFix(t, time.Hour)
	unbound, bound := false, false
	var boundAt, wroteAt time.Duration
	err := f.runUntil(t, 90*time.Minute, func(c *rclock) {
		el := c.Now().Sub(f.start)
		if el > 10*time.Minute && !unbound {
			unbound = true
			for _, r := range []string{"r1", "r2"} {
				if err := f.a.Unbind("mon", r, ModeKeep); err != nil {
					t.Error(err)
				}
			}
		}
		if el > 50*time.Minute && !bound {
			bound = true
			boundAt = el
			if _, err := f.a.Bind("mon", "r1", ""); err != nil {
				t.Error(err)
			}
		}
		if bound && wroteAt == 0 {
			if _, err := os.Stat(f.credPath("fake-r1")); err == nil {
				wroteAt = el
			}
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	// it did not end when the last role went, and the new role was written
	// within one look at the state (30 s) of its binding
	if wroteAt == 0 || wroteAt-boundAt > 40*time.Second {
		t.Fatalf("bound at %s, written at %s", boundAt, wroteAt)
	}
	if _, err := os.Stat(f.credPath("fake-r2")); !os.IsNotExist(err) {
		t.Fatal("the unbound role's file is still there")
	}
}

func TestStartSpawnsRenewalForAgentsWithoutRoles(t *testing.T) {
	f := newRenewFix(t, time.Hour)
	f.resetSpawn()
	if _, err := f.a.CreateAgent(CreateAgentOpts{Name: "bare", Kind: model.KindClaudeCode, Managed: &model.ManagedSpec{Task: "t"}}); err != nil {
		t.Fatal(err)
	}
	ag, err := f.a.StartAgent("bare")
	if err != nil {
		t.Fatal(err)
	}
	defer f.a.StopAgent("bare")
	if len(f.spawned()) != 1 || f.spawned()[0] != ag.ID {
		t.Fatalf("a managed agent with no role must get a renewal process too: %v", f.spawned())
	}
	// and it renews nothing, quietly, until a role comes
	if f.a.currentRun(ag.ID) == "" {
		t.Fatal("no run file")
	}
}

func TestRenewalEndsWhenAgentDeleted(t *testing.T) {
	f := newRenewFix(t, time.Hour)
	done := false
	err := f.runUntil(t, 5*time.Hour, func(c *rclock) {
		if c.Now().Sub(f.start) > 10*time.Minute && !done {
			done = true
			if err := f.a.DeleteAgent("mon", ModeKeep); err != nil {
				t.Error(err)
			}
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := f.clk.Now().Sub(f.start); got > time.Hour {
		t.Fatalf("kept running %s after the delete", got)
	}
}

func TestRenewalAfterSleepRenewsOnceAtOnce(t *testing.T) {
	f := newRenewFix(t, time.Hour)
	before := f.calls()
	jumped := false
	err := f.runUntil(t, 3*time.Hour, func(c *rclock) {
		if !jumped && c.Now().Sub(f.start) > 10*time.Minute {
			jumped = true
			c.Jump(2 * time.Hour) // the laptop slept
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	// the round at the start, one on waking (about 2h10m) and the next 40 minutes later
	if got := (f.calls() - before) / 2; got != 3 {
		t.Fatalf("rounds = %d, want 3", got)
	}
}

func TestRenewalNoExpiryAndBindingEnd(t *testing.T) {
	f := newRenewFix(t, 0) // credentials that never expire
	end := f.start.Add(10 * time.Minute)
	setExpiry(t, f.a, "mon", "r1", end)
	setExpiry(t, f.a, "mon", "r2", end)
	var gone time.Duration
	err := f.runUntil(t, 40*time.Minute, func(c *rclock) {
		el := c.Now().Sub(f.start)
		if _, err := os.Stat(f.credPath("fake-r1")); os.IsNotExist(err) && gone == 0 {
			gone = el
		}
		if el < 9*time.Minute && gone != 0 {
			t.Errorf("files gone at %s, before the binding ended", el)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	// no expiry means a look every 30 minutes, but a binding that ends at 10
	// minutes is looked at just after it, and its files go then
	if gone < 10*time.Minute || gone > 11*time.Minute {
		t.Fatalf("the ended binding's files went at %s, want just after 10m", gone)
	}
}

func TestRenewalOneProcessPerAgent(t *testing.T) {
	f := newRenewFix(t, time.Hour)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			o := RenewOpts{AgentID: f.ag.ID, Run: f.run, Poll: 5 * time.Millisecond, WaitLock: 150 * time.Millisecond}
			errs <- f.a.RunRenewal(ctx, o)
		}()
	}
	// the second one gives up with an error; the first runs until cancelled
	select {
	case err := <-errs:
		if err == nil || !strings.Contains(err.Error(), "still holds") {
			t.Fatalf("second start: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("neither ended")
	}
	if !f.a.renewerAlive(f.ag.ID) {
		t.Fatal("the first renewer does not hold the lock")
	}
	cancel()
	wg.Wait()
	if err := <-errs; err != nil {
		t.Fatal(err)
	}
}

func TestRenewalQuickStopStart(t *testing.T) {
	f := newRenewFix(t, time.Hour)
	id := f.ag.ID
	run1 := f.run
	r1 := make(chan error, 1)
	go func() {
		r1 <- f.a.RunRenewal(context.Background(), RenewOpts{AgentID: id, Run: run1, Poll: 5 * time.Millisecond})
	}()
	waitUntil(t, func() bool { return f.a.renewerAlive(id) })
	if err := f.a.StopAgent("mon"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.a.StartAgent("mon"); err != nil {
		t.Fatal(err)
	}
	run2 := f.run
	if run2 == run1 {
		t.Fatal("a new start must have a new run number")
	}
	r2 := make(chan error, 1)
	ctx2, cancel2 := context.WithCancel(context.Background())
	go func() {
		r2 <- f.a.RunRenewal(ctx2, RenewOpts{AgentID: id, Run: run2, Poll: 5 * time.Millisecond, WaitLock: 10 * time.Second})
	}()
	select {
	case err := <-r1:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the old renewer did not end after the stop")
	}
	// the new one takes over: it reports under its own run number
	waitUntil(t, func() bool {
		rf := f.a.readRenewFile(id)
		return rf != nil && rf.Run == run2
	})
	if _, err := os.Stat(f.credPath("fake-r1")); err != nil {
		t.Fatal(err)
	}
	if err := f.a.StopAgent("mon"); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-r2:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the new renewer did not end after the stop")
	}
	cancel2()
	if _, err := os.Stat(f.a.WS.LocalPath("agents", id, "credentials")); !os.IsNotExist(err) {
		t.Fatalf("credentials survived: %v", err)
	}
}

func waitUntil(t *testing.T, cond func() bool) {
	t.Helper()
	for i := 0; i < 400; i++ {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition never became true")
}

func TestStartSpawnsRenewalOnlyForManagedAgents(t *testing.T) {
	f := newRenewFix(t, time.Hour)
	a := f.a
	f.resetSpawn()
	// a custom (unmanaged) agent with a role: keeps today's behaviour
	if _, err := a.CreateAgent(CreateAgentOpts{Name: "cust", Kind: "custom", Runtime: model.Runtime{Type: "local", Command: []string{"sleep", "30"}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Bind("cust", "r1", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := a.StartAgent("cust"); err != nil {
		t.Fatal(err)
	}
	defer a.StopAgent("cust")
	if len(f.spawned()) != 0 {
		t.Fatalf("spawned for %v", f.spawned())
	}
	// a refused second start must not touch the running agent's renewal
	run := a.currentRun(f.ag.ID)
	if _, err := a.StartAgent("mon"); err == nil {
		t.Fatal("second start accepted")
	}
	if a.currentRun(f.ag.ID) != run || len(f.spawned()) != 0 {
		t.Fatal("a refused start changed the run number or spawned a second renewer")
	}
}

func TestSpawnRenewerArgumentsCarryNoSecrets(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("shell scripts")
	}
	a := newApp(t)
	out := filepath.Join(t.TempDir(), "args")
	exe := filepath.Join(t.TempDir(), "agentctl")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\necho \"$@\" > '"+out+"'\necho \"$AGENTCTL_WORKSPACE\" >> '"+out+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := spawnRenewer(a, exe, "ag-1", "run123"); err != nil {
		t.Fatal(err)
	}
	got := strings.Split(strings.TrimSpace(string(waitFile(t, out))), "\n")
	if got[0] != "agent-creds ag-1 --run run123 --wait-lock 60s" {
		t.Fatalf("argv = %q", got[0])
	}
	if len(got) < 2 {
		waitUntil(t, func() bool { b, _ := os.ReadFile(out); return strings.Count(string(b), "\n") >= 2 })
	}
}

func TestRenewalStatusForDisplay(t *testing.T) {
	f := newRenewFix(t, time.Hour)
	st := loadRefreshed(t, f.a)
	ag, _ := st.Agent("mon")
	if rn := f.a.Renewal(st, ag); rn == nil || rn.State != RenewalStopped || rn.Short() == "" || !strings.Contains(rn.Fix, "refresh") {
		t.Fatalf("nobody renews yet: %+v", rn)
	}
	unlock, ok, err := f.a.WS.TryLocalLock(renewLockName(ag.ID))
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	defer unlock()
	if rn := f.a.Renewal(st, ag); rn == nil || rn.State != RenewalOK {
		t.Fatalf("a renewer holds the lock: %+v", rn)
	}
	// an agent that does not need renewal shows nothing
	bare, _ := f.a.CreateAgent(CreateAgentOpts{Name: "bare2", Kind: "custom", Runtime: model.Runtime{Type: "none"}})
	if f.a.Renewal(st, bare) != nil {
		t.Fatal("status for an agent without renewal")
	}
	if got := needsSignIn("invalid_grant: token expired"); !got {
		t.Fatal("expired login not recognised")
	}
	if needsSignIn("rate limit exceeded") {
		t.Fatal("rate limit is not a sign-in problem")
	}
}

func (f *renewFix) spawned() []string {
	f.smu.Lock()
	defer f.smu.Unlock()
	return append([]string(nil), f.spawn...)
}
