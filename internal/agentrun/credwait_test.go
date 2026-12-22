package agentrun

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeExpiry(t *testing.T, dir string, at time.Time) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, ExpiryFile), []byte(at.UTC().Format(time.RFC3339)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// waitRun runs waitCredentials and advances the fake clock in half seconds
// until it returns; it reports how much fake time passed.
func waitRun(t *testing.T, clk *fakeClock, s *Supervisor, each func(elapsed time.Duration)) time.Duration {
	t.Helper()
	done := make(chan struct{})
	go func() { s.waitCredentials(context.Background()); close(done) }()
	start := clk.Now()
	for {
		select {
		case <-done:
			return clk.Now().Sub(start)
		default:
		}
		clk.mu.Lock()
		live := false
		for _, x := range clk.timers {
			live = live || !x.stopped
		}
		clk.mu.Unlock()
		if !live {
			time.Sleep(time.Millisecond)
			continue
		}
		if each != nil {
			each(clk.Now().Sub(start))
		}
		clk.stepIfWaiting(500 * time.Millisecond)
		time.Sleep(time.Millisecond)
	}
}

func TestScheduledRunWaitsForRenewedCredentials(t *testing.T) {
	cred := t.TempDir()
	clk := &fakeClock{now: time.Date(2026, 12, 21, 14, 0, 0, 0, time.UTC)}
	s := NewSupervisor(Options{Dir: t.TempDir(), CredDir: cred, Clock: clk})

	// No file (no roles, an older start) or credentials still valid: no wait.
	if d := waitRun(t, clk, s, nil); d != 0 {
		t.Fatalf("waited %s without an expiry file", d)
	}
	writeExpiry(t, cred, clk.Now().Add(time.Minute))
	if d := waitRun(t, clk, s, nil); d != 0 {
		t.Fatalf("waited %s with valid credentials", d)
	}

	// Expired (the machine slept): the host renews after 5 s, the run goes then.
	writeExpiry(t, cred, clk.Now().Add(-time.Hour))
	renewed := false
	d := waitRun(t, clk, s, func(el time.Duration) {
		if el >= 5*time.Second && !renewed {
			renewed = true
			writeExpiry(t, cred, clk.Now().Add(time.Hour))
		}
	})
	if d < 5*time.Second || d > 7*time.Second {
		t.Fatalf("waited %s, want about 5s", d)
	}

	// Never renewed: it gives up after 30 s and the run goes ahead.
	writeExpiry(t, cred, clk.Now().Add(-time.Hour))
	d = waitRun(t, clk, s, nil)
	if d < CredWait || d > CredWait+2*time.Second {
		t.Fatalf("waited %s, want about %s", d, CredWait)
	}
}

func TestCredentialWaitIgnoresBadFiles(t *testing.T) {
	cred := t.TempDir()
	clk := &fakeClock{now: time.Date(2026, 12, 21, 14, 0, 0, 0, time.UTC)}
	s := NewSupervisor(Options{Dir: t.TempDir(), CredDir: cred, Clock: clk})
	if err := os.WriteFile(filepath.Join(cred, ExpiryFile), []byte("not a time"), 0o600); err != nil {
		t.Fatal(err)
	}
	if d := waitRun(t, clk, s, nil); d != 0 {
		t.Fatalf("waited %s on a garbage file", d)
	}
}

// The scheduler must hold a run whose credentials have expired (the call in
// runScheduled), starting it when the host writes new ones, or after 30 s.
func TestSchedulerHoldsRunForExpiredCredentials(t *testing.T) {
	for _, tc := range []struct {
		name     string
		viaEnv   bool // the folder comes from AGENTCTL_CREDENTIALS_DIR, as in agent-run
		renew    bool
		min, max time.Duration
	}{
		{"renewed", false, true, 0, 5 * time.Second},
		{"never renewed", false, false, CredWait, CredWait + 2*time.Second},
		{"folder from the environment", true, false, CredWait, CredWait + 2*time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			clk := &fakeClock{now: time.Date(2026, 12, 21, 14, 0, 0, 0, time.UTC)}
			cred := t.TempDir()
			writeExpiry(t, cred, clk.Now().Add(-time.Hour))
			drv := &fakeDriver{fn: func(string) (string, error) { return "ok\nLEVEL: ok", nil }}
			o := schedOpts(e, drv, clk)
			if tc.viaEnv {
				t.Setenv("AGENTCTL_CREDENTIALS_DIR", cred)
			} else {
				o.CredDir = cred
			}
			startSup(t, o)
			time.Sleep(200 * time.Millisecond) // the schedule fires at once
			if n := len(drv.got()); n != 0 {
				t.Fatalf("the run started with expired credentials (%d turns)", n)
			}
			start := clk.Now()
			waitFor(t, func() bool {
				if tc.renew && clk.Now().Sub(start) >= 2*time.Second {
					writeExpiry(t, cred, clk.Now().Add(time.Hour))
				}
				clk.stepIfWaiting(500 * time.Millisecond)
				return len(drv.got()) == 1
			})
			if d := clk.Now().Sub(start); d < tc.min || d > tc.max {
				t.Fatalf("the run started after %s, want %s to %s", d, tc.min, tc.max)
			}
		})
	}
}

// stepIfWaiting advances the clock by d only when a timer due within d is
// waiting for it. Stepping regardless lets the clock run ahead of a goroutine
// that a slow machine has not scheduled yet, and the measured wait grows.
func (c *fakeClock) stepIfWaiting(d time.Duration) {
	c.mu.Lock()
	waiting := false
	for _, x := range c.timers {
		waiting = waiting || !x.stopped && !x.at.After(c.now.Add(d))
	}
	c.mu.Unlock()
	if waiting {
		c.Advance(d)
	}
}
