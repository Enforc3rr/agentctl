package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Enforc3rr/agentctl/internal/agentrun"
	"github.com/Enforc3rr/agentctl/internal/model"
)

func (f *renewFix) setFake(fn func()) { fake.mu.Lock(); fn(); fake.mu.Unlock() }

func (f *renewFix) roleCalls(role string) int {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	return fake.roleCalls[role]
}

func (f *renewFix) expiryFile(t *testing.T) time.Time {
	t.Helper()
	b, err := os.ReadFile(f.credPath(agentrun.ExpiryFile))
	if err != nil {
		t.Fatal(err)
	}
	exp, err := time.Parse(time.RFC3339, strings.TrimSpace(string(b)))
	if err != nil {
		t.Fatal(err)
	}
	return exp
}

// Review item 1: one failing role must not stop the healthy one.
func TestRenewalOneFailingRoleDoesNotStopTheOther(t *testing.T) {
	f := newRenewFix(t, time.Hour)
	var mid *RenewalStatus
	err := f.runUntil(t, 100*time.Minute, func(c *rclock) {
		el := c.Now().Sub(f.start)
		if el > 5*time.Minute {
			f.setFake(func() { fake.failRole = "r1" })
		}
		if el > 95*time.Minute && mid == nil {
			st := loadRefreshed(t, f.a)
			ag, _ := st.Agent("mon")
			mid = f.a.Renewal(st, ag)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	// r2 renewed on its own schedule: at the start, 40 and 80 minutes
	if n := f.roleCalls("r2"); n != 3 {
		t.Fatalf("r2 was issued %d times, want 3", n)
	}
	// r1 backed off by itself: tries at 40 minutes and then 30 s, 1, 2, 4, 5 ... minutes
	if n := f.roleCalls("r1"); n < 6 || n > 20 {
		t.Fatalf("r1 was issued %d times: back-off is off", n)
	}
	// r1's old files stay; nothing claims they are fresh
	if b, err := os.ReadFile(f.credPath("fake-r1")); err != nil || string(b) != "secret-r1" {
		t.Fatalf("r1's file: %q %v", b, err)
	}
	// credentials-expiry is what is healthy (r2, renewed at 80 minutes), not r1's old one
	if exp := f.expiryFile(t); exp.Before(f.start.Add(139 * time.Minute)) {
		t.Fatalf("credentials-expiry %s is not r2's", exp.Sub(f.start))
	}
	if mid == nil || mid.State != RenewalNeedsLogin || len(mid.FailedRoles) != 1 || mid.FailedRoles[0] != "fake/r1" ||
		!strings.Contains(mid.Message, "fake role r1: sign-in expired; the operator must sign in again") || strings.Contains(mid.Message, "r2") {
		t.Fatalf("status = %+v", mid)
	}
}

// A role that has never worked keeps what the start wrote, and the rest still renews.
func TestRenewalRoleThatNeverWorkedKeepsItsFilesAndIsLeftOutOfExpiry(t *testing.T) {
	f := newRenewFix(t, time.Hour)
	f.setFake(func() { fake.failRole = "r1" })
	env0, _ := os.ReadFile(f.credPath("credentials.env"))
	if err := f.runUntil(t, 50*time.Minute, nil); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(f.credPath("fake-r1")); err != nil || string(b) != "secret-r1" {
		t.Fatalf("r1's file from the start was removed: %q %v", b, err)
	}
	if env1, _ := os.ReadFile(f.credPath("credentials.env")); string(env1) != string(env0) {
		t.Fatalf("credentials.env changed without r1:\n%s\nvs\n%s", env0, env1)
	}
	if exp := f.expiryFile(t); exp.Before(f.start.Add(59 * time.Minute)) {
		t.Fatalf("credentials-expiry %s", exp.Sub(f.start))
	}
}

// Review item 3: a dead renewer is started again, once, and shows as stopped meanwhile.
func TestEnsureRenewal(t *testing.T) {
	f := newRenewFix(t, time.Hour)
	a, id := f.a, f.ag.ID
	age := func() { _ = os.Chtimes(a.stampPath(id), time.Now().Add(-time.Minute), time.Now().Add(-time.Minute)) }
	ag := agentNow(t, a, "mon")
	f.resetSpawn()

	// just spawned (the start did): not again
	if a.EnsureRenewal(ag) || len(f.spawned()) != 0 {
		t.Fatal("spawned a second process while the first is coming up")
	}
	// it never came up (or died): the status is stopped, never ok
	if rn := a.Renewal(loadRefreshed(t, a), ag); rn == nil || rn.State != RenewalStopped || rn.Short() != "renewal stopped" {
		t.Fatalf("status of a dead renewer = %+v", rn)
	}
	age()
	if !a.EnsureRenewal(ag) || len(f.spawned()) != 1 {
		t.Fatalf("a dead renewer was not started again: %v", f.spawned())
	}
	// twice in a row: once
	if a.EnsureRenewal(ag) || len(f.spawned()) != 1 {
		t.Fatal("two spawns in a row")
	}
	// alive: nothing
	age()
	unlock, ok, _ := a.WS.TryLocalLock(renewLockName(id))
	if !ok {
		t.Fatal("lock")
	}
	if a.EnsureRenewal(ag) || len(f.spawned()) != 1 {
		t.Fatal("spawned while one holds the lock")
	}
	unlock()
	// an agent started by an older version has no run file at all
	a.endRenewalRun(id)
	if !a.EnsureRenewal(ag) || len(f.spawned()) != 2 || a.currentRun(id) == "" || a.currentRun(id) != f.run {
		t.Fatalf("older agent: spawns %v run %q", f.spawned(), a.currentRun(id))
	}
	// a stopped agent is left alone
	if err := a.StopAgent("mon"); err != nil {
		t.Fatal(err)
	}
	stopped := agentNow(t, a, "mon")
	if a.EnsureRenewal(stopped) || len(f.spawned()) != 2 {
		t.Fatal("renewal for a stopped agent")
	}
}

func TestEnsureRenewalFromBindRefreshAndServe(t *testing.T) {
	f := newRenewFix(t, time.Hour)
	a, id := f.a, f.ag.ID
	age := func() {
		_ = os.Chtimes(a.stampPath(id), time.Now().Add(-time.Minute), time.Now().Add(-time.Minute))
		a.mu.Lock()
		a.ensureLast = time.Time{}
		a.mu.Unlock()
	}
	f.resetSpawn()
	age()
	if _, err := a.Bind("mon", "r1", ""); err != nil {
		t.Fatal(err)
	}
	if len(f.spawned()) != 1 {
		t.Fatalf("bind: spawns %v", f.spawned())
	}
	age()
	if _, _, err := a.RefreshRunning(false); err != nil {
		t.Fatal(err)
	}
	if len(f.spawned()) != 2 {
		t.Fatalf("refresh: spawns %v", f.spawned())
	}
	// the slow tick of serve (the built-in one is the TUI's)
	age()
	b, err := a.StartBuiltinServe(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Stop()
	waitUntil(t, func() bool { return len(f.spawned()) == 3 })
	// and it is rate limited
	age()
	a.EnsureRenewals()
	a.EnsureRenewals()
	if len(f.spawned()) != 4 {
		t.Fatalf("EnsureRenewals twice in a row: spawns %v", f.spawned())
	}
}

// Review item 4: an attempt that hangs is a failure, shown as one, and does not hold up the other role.
func TestRenewalHungAttemptIsAFailure(t *testing.T) {
	f := newRenewFix(t, time.Hour)
	hang := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-hang:
		default:
			close(hang)
		}
	})
	f.after = func(time.Duration) <-chan time.Time { // the 2 minutes pass once the others have answered
		ch := make(chan time.Time, 1)
		go func() {
			time.Sleep(300 * time.Millisecond)
			ch <- time.Now()
		}()
		return ch
	}
	var mid *RenewalStatus
	freed := false
	err := f.runUntil(t, 100*time.Minute, func(c *rclock) {
		el := c.Now().Sub(f.start)
		if el > 5*time.Minute && el < 46*time.Minute {
			f.setFake(func() { fake.hangRole, fake.hang = "r1", hang })
		}
		if el > 42*time.Minute && mid == nil {
			st := loadRefreshed(t, f.a)
			ag, _ := st.Agent("mon")
			mid = f.a.Renewal(st, ag)
		}
		if el > 46*time.Minute && !freed {
			freed = true
			f.setFake(func() { fake.hangRole = "" })
			close(hang)
			time.Sleep(time.Second) // real time for the freed call to return: the fake clock does not wait for it
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if mid == nil || mid.State != RenewalFailing || !strings.Contains(mid.Message, "fake role r1: no answer from the cloud") {
		t.Fatalf("status while hung = %+v", mid)
	}
	// r2 kept its schedule (start, 40, 80); r1 was asked once at the start and once
	// at 40 minutes (the hung call), then not again while that call was stuck
	if n := f.roleCalls("r2"); n != 3 {
		hl, _ := os.ReadFile(f.a.renewLogPath(f.ag.ID))
		t.Fatalf("r2 issued %d times\n%s", n, hl)
	}
	if n := f.roleCalls("r1"); n < 2 || n > 4 {
		t.Fatalf("r1 issued %d times: attempts piled up on a hung call", n)
	}
	// once the call came back, the next attempt worked and the episode ended
	if len(auditActions(t, f.a, "agent.renewal.failing")) != 1 || len(auditActions(t, f.a, "agent.renewal.recovered")) != 1 {
		t.Fatal("one failing and one recovered entry expected")
	}
}

func TestRenewalEndsWhenAttemptsPileUpHung(t *testing.T) {
	f := newRenewFix(t, time.Hour)
	hang := make(chan struct{})
	t.Cleanup(func() { close(hang) })
	f.after = func(time.Duration) <-chan time.Time {
		ch := make(chan time.Time, 1)
		go func() { time.Sleep(300 * time.Millisecond); ch <- time.Now() }()
		return ch
	}
	names := []string{"r1", "r2"}
	for i := 3; i <= 6; i++ {
		n := "r" + string(rune('0'+i))
		names = append(names, n)
		if _, err := f.a.CreateRole(n, "fake", "", map[string]any{"perms": "read"}); err != nil {
			t.Fatal(err)
		}
		if _, err := f.a.Bind("mon", n, ""); err != nil {
			t.Fatal(err)
		}
	}
	armed := false
	err := f.runUntil(t, 3*time.Hour, func(c *rclock) {
		if !armed && c.Now().Sub(f.start) > 5*time.Minute {
			armed = true
			f.setFake(func() { fake.hangRole, fake.hang = strings.Join(names, ","), hang })
		}
	})
	if err == nil || !strings.Contains(err.Error(), "hung") {
		t.Fatalf("err = %v: a process with five stuck calls must exit to be started again", err)
	}
}

// Follow-up from #46: the limit also works with one hung role. Without it a
// single stuck call was skipped for ever and the process never restarted.
func TestRenewalEndsWhenOneRoleStaysHung(t *testing.T) {
	f := newRenewFix(t, time.Hour)
	hang := make(chan struct{})
	t.Cleanup(func() { close(hang) })
	f.after = func(time.Duration) <-chan time.Time {
		ch := make(chan time.Time, 1)
		go func() { time.Sleep(300 * time.Millisecond); ch <- time.Now() }()
		return ch
	}
	armed := false
	err := f.runUntil(t, 5*time.Hour, func(c *rclock) {
		if !armed && c.Now().Sub(f.start) > 5*time.Minute {
			armed = true
			f.setFake(func() { fake.hangRole, fake.hang = "r1", hang }) // r2 stays healthy
		}
	})
	if err == nil || !strings.Contains(err.Error(), "hung") {
		t.Fatalf("err = %v: one role stuck for five rounds must end the process", err)
	}
	if f.a.readCrash(f.ag.ID).N != 1 {
		t.Fatal("the exit was not noted as a crash")
	}
}

// Follow-up from #46: a process that keeps ending with an error is not started
// again every 20 seconds.
func TestEnsureRenewalBacksOffAfterCrashes(t *testing.T) {
	f := newRenewFix(t, time.Hour)
	a, id := f.a, f.ag.ID
	ag := agentNow(t, a, "mon")
	f.resetSpawn()
	_ = os.Chtimes(a.stampPath(id), time.Now().Add(-time.Minute), time.Now().Add(-time.Minute))
	a.noteRenewCrash(id, a.now())
	if w := a.renewCrashWait(id); w <= 0 || w > renewCrashBase {
		t.Fatalf("first wait = %s", w)
	}
	if a.EnsureRenewal(ag) || len(f.spawned()) != 0 {
		t.Fatal("started again at once after a crash")
	}
	for i := 0; i < 8; i++ {
		a.noteRenewCrash(id, a.now())
	}
	if w := a.renewCrashWait(id); w < renewCrashMax-5*time.Second || w > renewCrashMax {
		t.Fatalf("wait after many crashes = %s, want the cap %s", w, renewCrashMax)
	}
	// the pause is over
	a.noteRenewCrash(id, a.now().Add(-time.Hour))
	if !a.EnsureRenewal(ag) || len(f.spawned()) != 1 {
		t.Fatal("not started again after the pause")
	}
	// an explicit start begins afresh
	a.noteRenewCrash(id, a.now())
	if _, err := a.beginRenewalRun(id); err != nil || a.renewCrashWait(id) != 0 {
		t.Fatalf("start did not clear the crash record: %v", err)
	}
}

// A process that lived for a while is not in a crash loop.
func TestRenewalHealthyStretchClearsCrashRecord(t *testing.T) {
	f := newRenewFix(t, time.Hour)
	f.a.noteRenewCrash(f.ag.ID, f.a.now())
	if err := f.runUntil(t, 10*time.Minute, nil); err != nil {
		t.Fatal(err)
	}
	if f.a.readCrash(f.ag.ID).N != 0 {
		t.Fatal("crash record not cleared after a healthy stretch")
	}
}

// Follow-up from #46: the status is read again inside the lock, and an agent
// whose runtime cannot answer is left alone (a stale "running" must not respawn).
func TestEnsureRenewalSkipsWhenTheRuntimeCannotAnswer(t *testing.T) {
	f := newRenewFix(t, time.Hour)
	a, id := f.a, f.ag.ID
	bin := filepath.Join(t.TempDir(), "docker")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho 'Cannot connect to the Docker daemon' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENTCTL_DOCKER", bin)
	_ = os.Chtimes(a.stampPath(id), time.Now().Add(-time.Minute), time.Now().Add(-time.Minute))
	f.resetSpawn()
	ag := *agentNow(t, a, "mon")
	ag.Runtime.Type, ag.Runtime.Handle, ag.Status = "docker", "c1", model.StatusRunning // the caller's old answer
	if a.EnsureRenewal(&ag) || len(f.spawned()) != 0 {
		t.Fatal("respawned while the Docker daemon could not be asked")
	}
	// and an agent that has stopped meanwhile (the caller still sees running)
	if err := a.StopAgent("mon"); err != nil {
		t.Fatal(err)
	}
	stale := *agentNow(t, a, "mon")
	stale.Status = model.StatusRunning
	if a.EnsureRenewal(&stale) || len(f.spawned()) != 0 {
		t.Fatal("respawned for an agent that stopped after the caller looked")
	}
}

// Review item 5: a clock set back never lengthens a wait.
func TestRenewalClockSetBack(t *testing.T) {
	f := newRenewFix(t, time.Hour)
	var jumpedAt time.Time
	var base int
	var renewedAfter time.Duration
	err := f.runUntil(t, 6*time.Hour, func(c *rclock) {
		el := c.Now().Sub(f.start)
		if jumpedAt.IsZero() && el > 10*time.Minute {
			jumpedAt = c.Now()
			base = f.calls()
			c.Jump(-time.Hour) // 30 minutes were left; with the clock an hour back they look like 90
			jumpedAt = c.Now()
		}
		if !jumpedAt.IsZero() && renewedAfter == 0 && f.calls() > base {
			renewedAfter = c.Now().Sub(jumpedAt)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if renewedAfter == 0 || renewedAfter > 41*time.Minute {
		t.Fatalf("renewed %s after the clock was set back, want within the 40 minute interval", renewedAfter)
	}
}

// Review items 6 and 9: the agent reads a category; the host log has the redacted detail and stays small.
func TestRenewalDetailGoesToTheHostLogRedacted(t *testing.T) {
	f := newRenewFix(t, time.Hour)
	const secret = "tok-res-mon-r2" // FAKE_TOKEN of r2
	err := f.runUntil(t, 60*time.Minute, func(c *rclock) {
		if c.Now().Sub(f.start) > 5*time.Minute {
			f.setFake(func() {
				fake.credErr = "account 123456789012 sign-in expired \x1b[31mred\x1b[0m using " + secret
			})
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	agentLog, _ := os.ReadFile(f.a.WS.LocalPath("agents", f.ag.ID, "agent.log"))
	if strings.Contains(string(agentLog), "123456789012") || strings.Contains(string(agentLog), secret) {
		t.Fatalf("agent.log (readable by the agent) has the detail:\n%s", agentLog)
	}
	host, _ := os.ReadFile(f.a.renewLogPath(f.ag.ID))
	if !strings.Contains(string(host), "123456789012") || strings.Contains(string(host), secret) || strings.Contains(string(host), "\x1b") || !strings.Contains(string(host), "[redacted]") {
		t.Fatalf("host log:\n%s", host)
	}
	rn := f.a.readRenewFile(f.ag.ID)
	if rn == nil || !strings.Contains(rn.Error, "123456789012") || strings.Contains(rn.Error, secret) || strings.Contains(rn.Message, "123456789012") {
		t.Fatalf("status file: %+v", rn)
	}
	// the audit log is shared with the team: category only
	for _, e := range auditActions(t, f.a, "agent.renewal.failing") {
		if strings.Contains(e.Detail, "123456789012") {
			t.Fatalf("audit entry has the detail: %q", e.Detail)
		}
	}
}

func TestRenewalHostLogIsCappedWhileRunning(t *testing.T) {
	a := newApp(t)
	logf, closeLog := a.renewLogger("ag_x", time.Now)
	line := strings.Repeat("x", 200)
	for i := 0; i < 4*renewLogMax/len(line); i++ {
		logf("%s", line)
	}
	closeLog()
	fi, err := os.Stat(a.renewLogPath("ag_x"))
	if err != nil || fi.Size() > renewLogMax {
		t.Fatalf("log size %v %v, cap %d", fi, err, renewLogMax)
	}
	b, _ := os.ReadFile(a.renewLogPath("ag_x"))
	if !strings.Contains(string(b), "x") {
		t.Fatal("log is empty after a cut")
	}
}

// Review nit: the state cannot be read for 10 minutes: the process ends and says why.
func TestRenewalEndsWhenTheStateCannotBeRead(t *testing.T) {
	f := newRenewFix(t, time.Hour)
	statePath := filepath.Join(f.a.WS.Dir, "state.age")
	good, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	defer os.WriteFile(statePath, good, 0o600)
	broke := false
	err = f.runUntil(t, 2*time.Hour, func(c *rclock) {
		if !broke && c.Now().Sub(f.start) > time.Minute {
			broke = true
			_ = os.WriteFile(statePath, []byte("not age data"), 0o600)
		}
	})
	if err == nil || !strings.Contains(err.Error(), "could not be read") {
		t.Fatalf("err = %v", err)
	}
	if got := f.clk.Now().Sub(f.start); got < 10*time.Minute || got > 12*time.Minute {
		t.Fatalf("ended after %s, want about 10 minutes", got)
	}
	_ = os.WriteFile(statePath, good, 0o600)
	rn := f.a.Renewal(loadRefreshed(t, f.a), agentNow(t, f.a, "mon"))
	if rn == nil || rn.State != RenewalStopped || !strings.Contains(rn.Message, "could not be read") {
		t.Fatalf("status after the exit = %+v", rn)
	}
}

func TestWaitForFloorsTheInterval(t *testing.T) {
	for _, tc := range []struct{ ttl, want time.Duration }{
		{time.Hour, 40 * time.Minute},
		{time.Minute, 40 * time.Second},
		{20 * time.Second, renewMinWait},
		{5 * time.Second, renewMinWait},
		{0, renewMinWait},
	} {
		if got := waitFor(tc.ttl); got != tc.want {
			t.Errorf("waitFor(%s) = %s, want %s", tc.ttl, got, tc.want)
		}
	}
}

var _ = context.Background
var _ = model.StatusRunning

func (f *renewFix) resetSpawn() { f.smu.Lock(); f.spawn = nil; f.smu.Unlock() }
