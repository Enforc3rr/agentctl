package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	mrand "math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Enforc3rr/agentctl/internal/control"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
	"github.com/Enforc3rr/agentctl/internal/runtime"
	"github.com/Enforc3rr/agentctl/internal/safefs"
)

// Automatic renewal of a running managed agent's cloud credentials.
//
// `agent start` starts one small detached host process per managed local or
// Docker agent (the hidden command `agentctl agent-creds`), whether or not the
// agent has roles yet. It runs as the operator, never in the container, and
// only re-issues the credential files. How it ends and why it can never write
// after a stop:
//
//   - A start writes a run file (.agentctl/renewal/ID.run) holding a random run
//     number, and passes the number to the process. A stop (or delete) removes
//     the file in the same step, under the control lock, that removes the
//     credentials folder. The process writes credentials only under that lock
//     and only while the file still holds its number, so no file can appear
//     after a stop. A quick stop and start leaves a new number: the old
//     process sees the change within a poll and ends, and the new one waits for
//     the per-agent lock the old one holds.
//   - It also ends when the agent is gone or no longer runs, when it cannot
//     read the workspace state for 10 minutes, or when too many attempts hang.
//   - It is never killed by name or by a guessed pid: it ends by itself. A
//     renewal process that died is started again by EnsureRenewal (from start,
//     bind, refresh, serve and the TUI).
//
// Each role has its own schedule and its own back-off: one failing role never
// delays or stops a healthy one. A failed role keeps the files it had.
const (
	renewPoll           = 2 * time.Second  // run file and wall clock are looked at this often (sleep, clock changes)
	renewStateCheck     = 30 * time.Second // how often the encrypted state is read: bindings, agent still running
	renewBackoff        = 30 * time.Second
	renewBackoffMax     = 5 * time.Minute
	renewNoExpiry       = 30 * time.Minute // credentials that never expire still follow changed bindings
	renewMinWait        = 30 * time.Second // no role is issued more often than this
	renewAttemptTimeout = 2 * time.Minute  // one issue attempt
	renewMaxHung        = 5                // attempts abandoned and still running before the process exits to be restarted
	renewMaxHungRounds  = 5                // one role found hung this many rounds in a row ends the process too
	renewStateFail      = 10 * time.Minute // unreadable state for this long ends the process
	renewStaleBeat      = 3 * time.Minute  // a status this old, from a live process, is a stall
	renewEnsureEvery    = 20 * time.Second
	renewSpawnGrace     = 20 * time.Second // EnsureRenewal does not spawn again within this
	renewLogMax         = 256 << 10
)

// RenewalFixSignIn is what to do when the operator's own login is the problem.
const RenewalFixSignIn = "sign in again with the cloud's own tool (for example `aws sso login` or `gcloud auth login`); renewal retries by itself, or run `agentctl refresh` now"

const renewalFixOther = "renewal retries by itself; the detail is in `agentctl agent show` and `.agentctl/renewal/ID.log` on this machine"

const renewalFixStopped = "the renewal process is not running; `agentctl serve`, the TUI, `bind` and `refresh` start it again, or stop and start the agent. Until then run `agentctl refresh` by hand"

// Renewal states, in RenewalStatus.State.
const (
	RenewalOK         = "ok"
	RenewalFailing    = "failing"
	RenewalNeedsLogin = "needs-signin"
	RenewalStopped    = "stopped"
)

// RenewalStatus is what the renewal process reports, as data for `agent show`,
// the agents list and (later) alerts. It never holds a secret.
type RenewalStatus struct {
	State string `json:"state"`
	// Message is a short, safe category with the fix ("gcp role vm-read:
	// sign-in expired; the operator must sign in again"). It is all the agent
	// itself gets to read (agent.log).
	Message     string    `json:"message,omitempty"`
	FailedRoles []string  `json:"failed_roles,omitempty"` // "module/role"
	Error       string    `json:"error,omitempty"`        // the detail, redacted: for the operator only
	Fix         string    `json:"fix,omitempty"`
	Since       time.Time `json:"since,omitempty"`   // when the state began
	LastOK      time.Time `json:"last_ok,omitempty"` // the last successful renewal of any role
	Next        time.Time `json:"next,omitempty"`    // the next attempt
	Beat        time.Time `json:"beat,omitempty"`    // the process last reported
	PID         int       `json:"pid,omitempty"`
}

// Short is a few words for a table cell ("" when all is well).
func (r *RenewalStatus) Short() string {
	switch r.State {
	case RenewalNeedsLogin:
		return "needs sign-in"
	case RenewalFailing:
		return "renewal failing"
	case RenewalStopped:
		return "renewal stopped"
	}
	return ""
}

type renewFile struct {
	Run string `json:"run"`
	RenewalStatus
}

func (a *App) renewalDir() string { return a.WS.LocalPath("renewal") }
func (a *App) runPath(id string) string {
	return filepath.Join(a.renewalDir(), id+".run")
}
func (a *App) statusPath(id string) string { return filepath.Join(a.renewalDir(), id+".json") }
func (a *App) stampPath(id string) string  { return filepath.Join(a.renewalDir(), id+".spawn") }
func (a *App) renewLogPath(id string) string {
	return filepath.Join(a.renewalDir(), id+".log")
}
func (a *App) crashPath(id string) string { return filepath.Join(a.renewalDir(), id+".crash") }
func renewLockName(id string) string      { return "renew-" + id + ".lock" }
func ensureLockName(id string) string     { return "renew-ensure-" + id + ".lock" }

// renewalWanted: every managed local or Docker agent has a renewal process, with
// roles or without (a role bound later is picked up by it).
func renewalWanted(ag *model.Agent) bool {
	return ag.Managed != nil && (ag.Runtime.Type == "local" || ag.Runtime.Type == "docker")
}

// beginRenewalRun records a new run number for the agent (under the control
// lock, so a stop cannot interleave) and returns it.
func (a *App) beginRenewalRun(id string) (string, error) {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	run := hex.EncodeToString(b[:])
	if err := os.MkdirAll(a.renewalDir(), 0o700); err != nil {
		return "", err
	}
	err := a.ControlTokens().Do(func(*control.Tx) error {
		_ = os.Remove(a.statusPath(id)) // the last run's report is not this run's
		_ = os.Remove(a.stampPath(id))
		_ = os.Remove(a.crashPath(id)) // a start by hand begins afresh
		return control.WriteFileAtomic(a.runPath(id), []byte(run+"\n"), 0o600)
	})
	return run, err
}

// endRenewalRun removes the run file and the report. Callers hold the control
// lock (wipeCredentials) or do not need it (a start that failed).
func (a *App) endRenewalRun(id string) {
	_ = os.Remove(a.runPath(id))
	_ = os.Remove(a.statusPath(id))
	_ = os.Remove(a.stampPath(id))
}

func (a *App) currentRun(id string) string {
	b, err := os.ReadFile(a.runPath(id))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// RenewalRunIs reports whether run is still the agent's current run number.
func (a *App) RenewalRunIs(id, run string) bool { return run != "" && a.currentRun(id) == run }

// SpawnRenewer starts the detached renewal process (a variable for tests: the
// test binary must not be started as the agentctl command).
var SpawnRenewer = spawnRenewer

func spawnRenewer(a *App, exe, id, run string) error {
	if err := os.MkdirAll(a.renewalDir(), 0o700); err != nil {
		return err
	}
	lp := a.renewLogPath(id)
	if fi, err := os.Stat(lp); err == nil && fi.Size() > renewLogMax {
		_ = os.Truncate(lp, 0)
	}
	logFile, err := os.OpenFile(lp, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer logFile.Close()
	// No secret in the arguments: the agent id and a random run number.
	cmd := exec.Command(exe, "agent-creds", id, "--run", run, "--wait-lock", "60s")
	cmd.Dir = a.WS.Dir
	// The operator's own login reaches the process the way it reaches every
	// agentctl command: through this environment (if it is only in environment
	// variables, it is read once, now; see docs/runtimes.md).
	cmd.Env = append(os.Environ(), "AGENTCTL_WORKSPACE="+a.WS.Dir)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, logFile, logFile
	detach(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// startRenewal starts the process for run, and notes when, so a second caller
// (EnsureRenewal) does not start another while this one is still coming up.
// A failure to start is a warning, not a failed start: the agent runs, and
// `agent show` says the renewal is stopped.
func (a *App) startRenewal(ag *model.Agent, run string) {
	_ = control.WriteFileAtomic(a.stampPath(ag.ID), []byte(run+"\n"), 0o600)
	exe, err := Executable()
	if err == nil {
		err = SpawnRenewer(a, exe, ag.ID, run)
	}
	if err != nil {
		a.notice(fmt.Sprintf("warning: automatic credential renewal did not start (%v): it is started again by `agentctl serve`, the TUI, `bind` and `refresh`; until then run `agentctl refresh` by hand", err))
	}
}

// EnsureRenewal starts the renewal process of a running managed agent that
// has none: one that crashed or was killed, a failed spawn, an agent started by
// an older version. It is idempotent and safe to call from anywhere and at any
// time: callers take one lock per agent, the process holds another for its
// whole life, and a process spawned a moment ago is not spawned again.
// ag.Status must be current (RefreshStatus). It reports whether it started one.
func (a *App) EnsureRenewal(ag *model.Agent) bool {
	if !renewalWanted(ag) || a.renewerAlive(ag.ID) {
		return false
	}
	kept := a.keepWanted(ag) // a dead agent that should come back needs its host process too
	if ag.Status != model.StatusRunning && !kept {
		return false
	}
	if err := os.MkdirAll(a.renewalDir(), 0o700); err != nil {
		return false
	}
	unlock, err := a.WS.LocalLock(ensureLockName(ag.ID))
	if err != nil {
		return false
	}
	defer unlock()
	if a.renewerAlive(ag.ID) {
		return false
	}
	// The status the caller holds may be old. Ask again inside the lock, and
	// leave the agent alone when the runtime cannot answer (a Docker daemon
	// that is down): a stale "running" must not respawn a process every 20 s.
	if rt, err := runtime.Get(ag.Runtime.Type); err != nil {
		return false
	} else if s, err := rt.Status(ag); err != nil || (s != model.StatusRunning && !kept) {
		return false
	}
	// A process that keeps crashing is started again with growing pauses.
	if a.renewCrashWait(ag.ID) > 0 {
		return false
	}
	run := a.currentRun(ag.ID)
	if run != "" {
		if fi, err := os.Stat(a.stampPath(ag.ID)); err == nil && time.Since(fi.ModTime()) < renewSpawnGrace {
			if b, _ := os.ReadFile(a.stampPath(ag.ID)); strings.TrimSpace(string(b)) == run {
				return false // spawned a moment ago, still coming up
			}
		}
	} else if run, err = a.beginRenewalRun(ag.ID); err != nil {
		return false
	}
	a.startRenewal(ag, run)
	return true
}

// EnsureRenewals runs EnsureRenewal for every running agent, at most once every
// 20 seconds (callers are loops: serve, the TUI).
func (a *App) EnsureRenewals() {
	a.mu.Lock()
	if time.Since(a.ensureLast) < renewEnsureEvery {
		a.mu.Unlock()
		return
	}
	a.ensureLast = time.Now()
	a.mu.Unlock()
	a.AdoptKeepWishes() // a moved workspace folder takes its wishes over
	st, err := a.Load()
	if err != nil {
		return
	}
	a.RefreshStatus(st)
	for _, ag := range st.Agents {
		a.EnsureRenewal(ag)
	}
}

// ensureRenewalOf is EnsureRenewal for one agent by name (after a bind).
func (a *App) ensureRenewalOf(ref string) {
	st, err := a.Load()
	if err != nil {
		return
	}
	ag, err := st.Agent(ref)
	if err != nil {
		return
	}
	if rt, err := runtime.Get(ag.Runtime.Type); err == nil {
		if s, _ := rt.Status(ag); s != "" {
			ag.Status = s
		}
	}
	a.EnsureRenewal(ag)
}

// ---------- crash loop back-off ----------

// renewCrashBase and renewCrashMax bound the pause before EnsureRenewal starts a
// process again after it ended with an error (state unreadable, hung calls):
// 30 s, 1 min, 2 min ... 10 min.
const (
	renewCrashBase = 30 * time.Second
	renewCrashMax  = 10 * time.Minute
	renewHealthy   = 5 * time.Minute // a process that lives this long is not in a crash loop
)

type renewCrash struct {
	N  int       `json:"n"`
	At time.Time `json:"at"`
}

func (a *App) readCrash(id string) renewCrash {
	var c renewCrash
	if b, err := os.ReadFile(a.crashPath(id)); err == nil && len(b) < 4<<10 {
		_ = json.Unmarshal(b, &c)
	}
	return c
}

// noteRenewCrash records that the process of the agent ended with an error.
func (a *App) noteRenewCrash(id string, now time.Time) {
	c := a.readCrash(id)
	c.N++
	c.At = now
	b, _ := json.Marshal(c)
	_ = os.MkdirAll(a.renewalDir(), 0o700)
	_ = control.WriteFileAtomic(a.crashPath(id), b, 0o600)
}

// renewCrashWait is how long EnsureRenewal still holds back (0: go ahead).
func (a *App) renewCrashWait(id string) time.Duration {
	c := a.readCrash(id)
	if c.N == 0 {
		return 0
	}
	pause := renewCrashBase << min(c.N-1, 10)
	if pause > renewCrashMax || pause <= 0 {
		pause = renewCrashMax
	}
	left := pause - a.now().Sub(c.At)
	switch {
	case left <= 0:
		return 0
	case left > pause: // a clock set back
		return pause
	}
	return left
}

// ---------- reading the status ----------

// renewerAlive reports whether a renewal process holds the agent's lock.
func (a *App) renewerAlive(id string) bool {
	unlock, ok, err := a.WS.TryLocalLock(renewLockName(id))
	if err != nil {
		return false
	}
	if !ok {
		return true
	}
	unlock()
	return false
}

func (a *App) readRenewFile(id string) *renewFile {
	b, err := os.ReadFile(a.statusPath(id))
	if err != nil || len(b) > 64<<10 {
		return nil
	}
	var f renewFile
	if json.Unmarshal(b, &f) != nil {
		return nil
	}
	return &f
}

// Renewal returns the renewal status of a running agent, or nil when none is
// expected (not running, not a managed local or Docker agent). A renewal
// process that is not running, or has not reported for minutes, is a failure,
// never "ok".
func (a *App) Renewal(st *model.State, ag *model.Agent) *RenewalStatus {
	if ag.Status != model.StatusRunning || !renewalWanted(ag) {
		return nil
	}
	f := a.readRenewFile(ag.ID)
	if !a.renewerAlive(ag.ID) {
		r := &RenewalStatus{State: RenewalStopped, Message: "renewal stopped", Fix: renewalFixStopped}
		if f != nil && f.State == RenewalStopped {
			r.Message, r.Error, r.Since = f.Message, f.Error, f.Since
		}
		return r
	}
	if f == nil {
		return &RenewalStatus{State: RenewalOK}
	}
	r := f.RenewalStatus
	if !r.Beat.IsZero() && a.now().Sub(r.Beat) > renewStaleBeat {
		r.State, r.Message = RenewalFailing, "renewal stalled: the process has not reported for "+a.now().Sub(r.Beat).Round(time.Second).String()
		r.Fix = renewalFixOther
	}
	return &r
}

// ---------- the process ----------

// RenewOpts configures RunRenewal. Everything but AgentID and Run has a default.
type RenewOpts struct {
	AgentID, Run string
	Poll         time.Duration // how often the run file and the wall clock are looked at (default 2s)
	WaitLock     time.Duration // how long to wait for the per-agent lock (an older process may still hold it)
	Now          func() time.Time
	// Sleep waits d or until ctx ends (tests advance their clock in it).
	Sleep func(ctx context.Context, d time.Duration)
	// After is the timer of one issue attempt (default time.After).
	After  func(d time.Duration) <-chan time.Time
	Jitter func() float64
	// Logf receives the host-only log (default: .agentctl/renewal/ID.log,
	// capped while running).
	Logf func(format string, args ...any)
}

// roleRenew is the renewal state of one role of the agent.
type roleRenew struct {
	c        *module.Credentials // the last good answer: what is on disk for this role
	due      time.Time           // next attempt
	wait     time.Duration       // the interval due was armed with (a clock set back never lengthens it)
	failing  bool
	login    bool // the failure is the operator's sign-in
	hung     bool // the last attempt timed out
	errN     int
	detail   string // redacted
	inflight bool   // an abandoned attempt is still running (guarded by renewer.mu)
	hungN    int    // rounds in a row that found the attempt still hung (guarded by renewer.mu)
}

type renewer struct {
	a *App
	o RenewOpts

	roles    map[string]*roleRenew // "module/role"
	sig      string                // the bindings the roles were set up from
	dirty    bool                  // a write is due (roles changed, or a write failed)
	dirtyAt  time.Time             // not before
	nextChk  time.Time
	chkWait  time.Duration
	failing  bool // an episode of failures is open (audit)
	since    time.Time
	lastOK   time.Time
	writeErr string
	badSince time.Time // first failed read of the state in a row
	pid      int
	agent    *model.Agent
	began    time.Time
	crashOff bool // the crash record was cleared after a healthy stretch
	down     bool // the agent is not running and is being kept (restarts)
	nextKeep time.Time
	nextRead time.Time // the next refresh of the transcript copies this agent reads
	readBusy atomic.Bool

	mu     sync.Mutex // inflight flags
	logf   func(string, ...any)
	secret []string // values to keep out of every log and status

	// alerts (alerthost.go)
	alertIn   alertInput
	alertNext time.Time
	alertBusy atomic.Bool
	keepBusy  atomic.Bool
	keepWG    sync.WaitGroup
	alertWG   sync.WaitGroup
}

var errRenewStopped = errors.New("the agent was stopped")

func (r *renewer) now() time.Time { return r.o.Now().Round(0) } // wall clock only: a monotonic reading stops while asleep

func (r *renewer) mine() bool { return r.a.RenewalRunIs(r.o.AgentID, r.o.Run) }

// RunRenewal keeps one agent's credential files fresh until the agent stops.
// It returns nil when it ended because the agent stopped, ran out, was
// deleted (or another start took over), and an error for other reasons (the
// state unreadable, too many hung attempts): then EnsureRenewal starts it
// again.
func (a *App) RunRenewal(ctx context.Context, o RenewOpts) (err error) {
	if o.AgentID == "" || o.Run == "" {
		return errors.New("renewal needs an agent id and a run number")
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Sleep == nil {
		o.Sleep = func(ctx context.Context, d time.Duration) {
			t := time.NewTimer(d)
			defer t.Stop()
			select {
			case <-ctx.Done():
			case <-t.C:
			}
		}
	}
	if o.After == nil {
		o.After = time.After
	}
	if o.Poll <= 0 {
		o.Poll = renewPoll
	}
	if o.Jitter == nil {
		o.Jitter = mrand.Float64
	}
	r := &renewer{a: a, o: o, pid: os.Getpid(), roles: map[string]*roleRenew{}}
	held := false // gave up only because another process holds the lock: not a crash
	defer func() {
		if err != nil && !held {
			a.noteRenewCrash(o.AgentID, r.now())
		}
	}()
	rawLog := o.Logf
	if rawLog == nil {
		l, closeLog := a.renewLogger(o.AgentID, r.now)
		defer closeLog()
		rawLog = l
	}
	r.logf = func(format string, args ...any) { rawLog("%s", r.redact(fmt.Sprintf(format, args...))) }
	r.loadOperatorSecrets()
	defer r.keepWG.Wait()  // a restart in flight finishes before the process ends
	defer r.alertWG.Wait() // a pass in flight ends with ctx, or finishes, before the process exits

	// One process per agent. An older one that has not yet noticed the stop
	// still holds the lock: wait for it, but give up if this run is replaced.
	deadline := r.now().Add(o.WaitLock)
	var unlock func()
	for {
		u, ok, err := a.WS.TryLocalLock(renewLockName(o.AgentID))
		if err != nil {
			return err
		}
		if ok {
			unlock = u
			break
		}
		if !r.mine() {
			return nil
		}
		if !r.now().Before(deadline) {
			held = true
			return fmt.Errorf("another renewal process still holds agent %s after %s: not starting a second one", o.AgentID, o.WaitLock)
		}
		o.Sleep(ctx, 100*time.Millisecond)
		if ctx.Err() != nil {
			return nil
		}
	}
	defer unlock()
	// The agent's first look at whether a container can reach serve, once, in
	// the background: a start never waits for it, and nor does a renewal round.
	probeCtx, stopProbe := context.WithCancel(ctx)
	defer stopProbe() // runs before keepWG.Wait: the probe never holds the process up
	r.keepWG.Add(1)
	go func() {
		defer r.keepWG.Done()
		if line := r.a.ProbeReach(probeCtx, o.AgentID); line != "" {
			r.logf("%s", line)
		}
	}()
	now := r.now()
	r.since = now
	r.began = now
	r.nextChk, r.chkWait = now, 0 // look at the state at once

	for ctx.Err() == nil {
		now = r.now()
		if !r.mine() {
			r.logf("stopping: the agent was stopped or started again")
			return nil
		}
		r.clampSteps(now)
		if !r.crashOff && now.Sub(r.began) >= renewHealthy {
			r.crashOff = true
			_ = os.Remove(a.crashPath(o.AgentID))
		}
		if !now.Before(r.nextChk) {
			why, err := r.check(now)
			if err != nil {
				return err
			}
			if why != "" {
				r.logf("stopping: %s", why)
				r.finish()
				return nil
			}
			r.nextChk, r.chkWait = now.Add(renewStateCheck), renewStateCheck
		}
		r.maybeAlert(ctx, now)
		if !now.Before(r.nextKeep) && r.keepBusy.CompareAndSwap(false, true) {
			// In its own goroutine: a start can build the sandbox and take
			// minutes, and the status must not go stale meanwhile (a stalled
			// report is a failure). It is waited for before the process ends.
			r.nextKeep = now.Add(keepLook)
			r.keepWG.Add(1)
			go func() {
				defer r.keepWG.Done()
				defer r.keepBusy.Store(false)
				if r.a.KeepStep(r.o.AgentID) == KeepRestarted {
					r.logf("the agent was restarted") // a new run took over: this process ends at its next look
				}
			}()
		}
		if !now.Before(r.nextRead) && r.readBusy.CompareAndSwap(false, true) {
			// the copies of the transcripts this agent may read, now and then
			// while it runs (a revoked grant is removed here too)
			r.nextRead = now.Add(readableEvery)
			r.keepWG.Add(1)
			go func() {
				defer r.keepWG.Done()
				defer r.readBusy.Store(false)
				r.a.RefreshReadable(r.o.AgentID)
			}()
		}
		if r.down {
			o.Sleep(ctx, o.Poll)
			continue
		}
		if r.roundDue(now) {
			if err := r.round(ctx, now); err != nil {
				if errors.Is(err, errRenewStopped) {
					r.logf("stopping: %v", err)
					return nil
				}
				return err
			}
			continue
		}
		wait := minDur(o.Poll, r.nextChk.Sub(now), r.nextWake().Sub(now))
		if wait < time.Millisecond {
			wait = time.Millisecond
		}
		o.Sleep(ctx, wait)
	}
	return nil
}

// readableEvery is how often a running agent's transcript copies are refreshed.
const readableEvery = 5 * time.Minute

func minDur(ds ...time.Duration) time.Duration {
	m := ds[0]
	for _, d := range ds[1:] {
		if d < m {
			m = d
		}
	}
	return m
}

// clampSteps handles a wall clock that was set back (NTP, a VM resumed): the
// time left before anything is due is never longer than the interval it was
// armed with. (A clock set forward makes things due at once by itself.)
func (r *renewer) clampSteps(now time.Time) {
	for _, s := range r.roles {
		if s.wait > 0 && s.due.Sub(now) > s.wait {
			s.due = now.Add(s.wait)
		}
	}
	if r.nextKeep.Sub(now) > keepLook { // a clock that was ahead must not freeze the restarts
		r.nextKeep = now.Add(keepLook)
	}
	if r.chkWait > 0 && r.nextChk.Sub(now) > r.chkWait {
		r.nextChk = now.Add(r.chkWait)
	}
	if !r.dirtyAt.IsZero() && r.dirtyAt.Sub(now) > renewStateCheck {
		r.dirtyAt = now.Add(renewStateCheck)
	}
}

func (r *renewer) nextWake() time.Time {
	w := r.nextChk
	for _, s := range r.roles {
		if s.due.Before(w) {
			w = s.due
		}
	}
	if r.dirty && !r.dirtyAt.IsZero() && r.dirtyAt.Before(w) {
		w = r.dirtyAt
	}
	return w
}

func (r *renewer) roundDue(now time.Time) bool {
	if r.dirty && !now.Before(r.dirtyAt) {
		return true
	}
	for _, s := range r.roles {
		if !now.Before(s.due) {
			return true
		}
	}
	return false
}

// finish drops this run's files after the agent ended by itself (the run file
// only if it is still ours, and under the control lock).
func (r *renewer) finish() {
	_ = r.a.ControlTokens().Do(func(*control.Tx) error {
		if r.mine() {
			r.a.endRenewalRun(r.o.AgentID)
		}
		return nil
	})
}

// check reads the state: it says why the agent no longer needs renewal ("" if
// it does) and notices bindings that came, went or changed. A state that
// cannot be read is tolerated for renewStateFail, then the process ends (with
// a status saying why) and EnsureRenewal may start it again.
func (r *renewer) check(now time.Time) (string, error) {
	st, err := r.a.Load()
	if err != nil {
		if r.badSince.IsZero() {
			r.badSince = now
		}
		r.logf("cannot read the state (will look again): %v", err)
		if now.Sub(r.badSince) >= renewStateFail {
			msg := fmt.Sprintf("the workspace state could not be read for %s", renewStateFail)
			r.writeStatus(renewFile{Run: r.o.Run, RenewalStatus: RenewalStatus{State: RenewalStopped, Message: "renewal stopped: " + msg, Error: r.redact(oneLine(err.Error(), 300)), Fix: renewalFixStopped, Since: now, Beat: now, PID: r.pid}})
			return "", fmt.Errorf("%s: %w", msg, err)
		}
		return "", nil
	}
	r.badSince = time.Time{}
	ag, err := st.Agent(r.o.AgentID)
	if err != nil {
		return "the agent was deleted", nil
	}
	r.agent = ag
	r.alertIn = r.a.alertInputFor(st, ag)
	for _, u := range r.alertIn.URLs {
		if !slices.Contains(r.secret, u) {
			r.secret = append(r.secret, u) // no log line or status can carry a webhook URL
		}
	}
	rt, err := runtime.Get(ag.Runtime.Type)
	if err != nil {
		return "unknown runtime", nil
	}
	if s, _ := rt.Status(ag); s != model.StatusRunning {
		if r.a.keepWanted(ag) {
			r.down = true // kept alive to restart it (keep.go); no credentials are issued meanwhile
			r.report(now)
			return "", nil
		}
		return "the agent is not running", nil
	}
	r.down = false
	// the bindings in force, by what would change the credentials
	var parts []string
	live := map[string]bool{}
	for _, b := range st.BindingsForAgent(ag.ID) {
		role := st.RoleByID(b.RoleID)
		if role == nil || b.Expired(now) {
			continue
		}
		key := role.Module + "/" + role.Name
		live[key] = true
		end := ""
		if b.ExpiresAt != nil {
			end = b.ExpiresAt.UTC().Format(time.RFC3339)
		}
		parts = append(parts, key+"@"+end)
	}
	sort.Strings(parts)
	sig := strings.Join(parts, ",")
	if sig != r.sig {
		r.sig = sig
		r.dirty, r.dirtyAt = true, now
		for key := range live {
			if r.roles[key] == nil {
				r.roles[key] = &roleRenew{due: now} // a new role: issue it now
			}
		}
		for key := range r.roles {
			if !live[key] {
				delete(r.roles, key) // its files go with the next write
			}
		}
	}
	r.report(now)
	return "", nil
}

// waitFor is how long to wait before renewing credentials that last ttl more:
// control.RefreshAfter (two thirds of the life, a minute of margin), but never
// past two thirds, so a short life (one minute) is renewed before it ends, and
// never under renewMinWait.
func waitFor(ttl time.Duration) time.Duration {
	if ttl <= 0 {
		return renewMinWait
	}
	w := control.RefreshAfter(ttl)
	if lim := ttl * 2 / 3; w > lim {
		w = lim
	}
	if w < renewMinWait {
		w = renewMinWait
	}
	return w
}

type roleResult struct {
	key string
	c   *module.Credentials
	err error
}

// round issues the roles that are due (each in its own goroutine under one
// deadline), merges the answers with what the other roles last gave, and
// writes the whole under the control lock. The only error it returns is
// errRenewStopped or a process-ending one.
func (r *renewer) round(ctx context.Context, now time.Time) error {
	a, id := r.a, r.o.AgentID
	st, err := a.Load()
	if err != nil {
		r.dirty, r.dirtyAt = true, now.Add(renewPoll) // the next check reports it
		return nil
	}
	ag, err := st.Agent(id)
	if err != nil {
		r.dirty, r.dirtyAt = true, now.Add(renewPoll)
		return nil
	}
	type item struct {
		key string
		b   *model.Binding
		rl  *model.Role
	}
	var items []item
	var warnings []string
	for _, b := range st.BindingsForAgent(ag.ID) {
		role := st.RoleByID(b.RoleID)
		if role == nil {
			continue
		}
		if b.Expired(now) {
			warnings = append(warnings, expiredWarning(role, b))
			continue
		}
		items = append(items, item{role.Module + "/" + role.Name, b, role})
	}
	results := make(chan roleResult, len(items))
	attempted := map[string]bool{} // roles that were due
	timedOut := map[string]bool{}
	launched := 0
	for _, it := range items {
		s := r.roles[it.key]
		if s == nil {
			s = &roleRenew{due: now}
			r.roles[it.key] = s
		}
		if now.Before(s.due) {
			continue
		}
		attempted[it.key] = true
		r.mu.Lock()
		busy := s.inflight
		if !busy {
			s.inflight = true
		}
		r.mu.Unlock()
		if busy {
			timedOut[it.key] = true // an earlier attempt is still hung: do not pile on
			r.mu.Lock()
			s.hungN++
			r.mu.Unlock()
			continue
		}
		launched++
		go func(it item, s *roleRenew) {
			c, err := a.issueOne(st, ag, it.b, it.rl)
			r.mu.Lock()
			s.inflight, s.hungN = false, 0
			r.mu.Unlock()
			results <- roleResult{it.key, c, err}
		}(it, s)
	}
	got := map[string]roleResult{}
	if launched > 0 {
		timer := r.o.After(renewAttemptTimeout)
	collect:
		for len(got) < launched {
			select {
			case res := <-results:
				got[res.key] = res
			case <-timer:
				for { // answers that are already there are not timeouts
					select {
					case res := <-results:
						got[res.key] = res
						continue
					default:
					}
					break
				}
				break collect
			case <-ctx.Done():
				return nil
			}
		}
		for key := range attempted {
			if _, ok := got[key]; !ok {
				timedOut[key] = true
				r.mu.Lock()
				r.roles[key].hungN++
				r.mu.Unlock()
			}
		}
	}
	now = r.now()
	// apply what came back, role by role (the answers first, so that their
	// values are known before a failure's text is kept)
	for _, it := range items {
		if !attempted[it.key] {
			continue
		}
		s := r.roles[it.key]
		res, ok := got[it.key]
		if ok && res.err == nil {
			s.c, s.errN, s.failing, s.login, s.hung, s.detail = res.c, 0, false, false, false, ""
			wait := renewNoExpiry
			if res.c.Expires != nil {
				wait = waitFor(res.c.Expires.Sub(now))
			}
			s.arm(now, wait)
			if it.b.ExpiresAt != nil && it.b.ExpiresAt.After(now) && it.b.ExpiresAt.Add(time.Second).Before(s.due) {
				s.arm(now, it.b.ExpiresAt.Add(time.Second).Sub(now)) // the binding ends: look just after
			}
			r.lastOK = now
		}
	}
	r.noteSecrets()
	for _, it := range items {
		if !attempted[it.key] {
			continue
		}
		s := r.roles[it.key]
		res, ok := got[it.key]
		switch {
		case ok && res.err == nil:
		case ok:
			r.failRole(s, now, strings.TrimPrefix(res.err.Error(), it.key+": "), false)
		default:
			r.failRole(s, now, fmt.Sprintf("no answer in %s", renewAttemptTimeout), true)
		}
	}
	// the whole set, from what each role last gave (a failed role: its old files)
	is := newIssued(ag)
	is.Warnings = append(is.Warnings, warnings...)
	var healthy *time.Time
	var failed []string
	for _, it := range items {
		s := r.roles[it.key]
		var ferr error
		if s.failing {
			ferr = errors.New(it.key + ": " + s.detail)
			failed = append(failed, it.key)
		} else if s.c != nil && s.c.Expires != nil && (healthy == nil || s.c.Expires.Before(*healthy)) {
			healthy = s.c.Expires
		}
		is.add(it.rl, s.c, ferr)
	}
	// credentials-expiry says when what is healthy runs out: a role that is
	// already failing does not make a scheduled run wait
	is.Expires = healthy
	err = a.ControlTokens().Do(func(*control.Tx) error {
		if !r.mine() {
			return errRenewStopped
		}
		_, werr := a.WriteCredentials(ag, is)
		return werr
	})
	if errors.Is(err, errRenewStopped) {
		return err
	}
	now = r.now()
	if err != nil {
		r.writeErr = oneLine(err.Error(), 200)
		r.dirty, r.dirtyAt = true, now.Add(renewStateCheck)
		r.logf("cannot write the credentials (will try again): %v", err)
	} else {
		r.writeErr = ""
		r.dirty, r.dirtyAt = false, time.Time{}
		for _, w := range is.Warnings {
			r.logf("%s", w)
		}
	}
	r.episode(ag, now, failed)
	r.report(now)
	if n, rounds := r.stuck(); n >= renewMaxHung || rounds >= renewMaxHungRounds {
		return fmt.Errorf("%d issue attempts are hung (one for %d rounds): exiting so that the renewal process is started again", n, rounds)
	}
	return nil
}

// stuck counts abandoned attempts that have still not returned, and the most
// rounds in a row any one role has been found hung (so an agent with a single
// role reaches the limit too).
func (r *renewer) stuck() (n, rounds int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, s := range r.roles {
		if s.inflight {
			n++
		}
		rounds = max(rounds, s.hungN)
	}
	return n, rounds
}

func (s *roleRenew) arm(now time.Time, wait time.Duration) {
	s.due, s.wait = now.Add(wait), wait
}

func (r *renewer) failRole(s *roleRenew, now time.Time, detail string, hung bool) {
	s.errN++
	back := time.Duration(float64(renewBackoff) * math.Pow(2, float64(s.errN-1)))
	if back > renewBackoffMax || back <= 0 {
		back = renewBackoffMax
	}
	back = time.Duration(float64(back) * (0.75 + 0.5*r.o.Jitter()))
	s.arm(now, back)
	s.failing, s.hung = true, hung
	s.detail = oneLine(r.redact(detail), 300)
	s.login = !hung && needsSignIn(detail)
	r.logf("renewal failed (attempt %d), retrying in %s: %s", s.errN, back.Round(time.Second), s.detail)
}

// category is the short text the agent may read about a failing role.
func (s *roleRenew) category() string {
	switch {
	case s.login:
		return "sign-in expired; the operator must sign in again"
	case s.hung:
		return "no answer from the cloud; will retry"
	}
	return "renewal failed; the operator can see why on the host"
}

// episode keeps the audit entries (one when renewal starts failing, one when
// it works again) and agent.log lines (only categories).
func (r *renewer) episode(ag *model.Agent, now time.Time, failed []string) {
	if len(failed) > 0 && !r.failing {
		r.failing, r.since = true, now
		r.a.auditRenewal("agent.renewal.failing", ag.Name, strings.Join(failed, ", ")+": "+r.roles[failed[0]].category())
	}
	if len(failed) == 0 && r.failing {
		r.failing, r.since = false, now
		r.a.auditRenewal("agent.renewal.recovered", ag.Name, "")
		r.logf("credentials renewed again after a failure")
		r.agentLog(ag, "credential renewal works again")
	}
	// agent.log: a line when a role starts failing
	for _, key := range failed {
		s := r.roles[key]
		if s.errN == 1 {
			mod, name, _ := strings.Cut(key, "/")
			r.agentLog(ag, fmt.Sprintf("%s role %s: %s", mod, name, s.category()))
		}
	}
}

func (r *renewer) failingSet() []string {
	var out []string
	for k, s := range r.roles {
		if s.failing {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

func oneLine(s string, max int) string {
	s = strings.Map(func(c rune) rune {
		if c < 0x20 || c == 0x7f {
			return ' '
		}
		return c
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > max {
		s = string(r[:max]) + "..."
	}
	return s
}

// needsSignIn tells the operator's own expired login from other failures. It
// reads the error text only: module code stays out of it.
func needsSignIn(msg string) bool {
	m := strings.ToLower(msg)
	for _, w := range []string{"sso", "sign in", "sign-in", "signin", "login", "log in", "unauthenticated", "invalid_grant", "expired", "401"} {
		if strings.Contains(m, w) {
			return true
		}
	}
	return false
}

// report writes the status file, unless this run has been replaced.
func (r *renewer) report(now time.Time) {
	failed := r.failingSet()
	st := RenewalStatus{State: RenewalOK, Since: r.since, LastOK: r.lastOK, Next: r.nextWake(), Beat: now, PID: r.pid}
	if len(failed) > 0 || r.writeErr != "" {
		st.State = RenewalFailing
		var msgs, details []string
		for _, key := range failed {
			s := r.roles[key]
			mod, name, _ := strings.Cut(key, "/")
			msgs = append(msgs, fmt.Sprintf("%s role %s: %s", mod, name, s.category()))
			details = append(details, key+": "+s.detail)
			if s.login {
				st.State = RenewalNeedsLogin
			}
		}
		if r.writeErr != "" {
			msgs = append(msgs, "the credentials could not be written")
			details = append(details, r.writeErr)
		}
		st.FailedRoles = failed
		st.Message = strings.Join(msgs, "; ")
		st.Error = oneLine(strings.Join(details, " | "), 600)
		if st.State == RenewalNeedsLogin {
			st.Fix = RenewalFixSignIn
		} else {
			st.Fix = renewalFixOther
		}
	}
	if st.Since.IsZero() {
		st.Since = now
	}
	r.writeStatus(renewFile{Run: r.o.Run, RenewalStatus: st})
}

func (r *renewer) writeStatus(f renewFile) {
	if !r.mine() {
		return
	}
	b, _ := json.Marshal(f)
	if err := control.WriteFileAtomic(r.a.statusPath(r.o.AgentID), b, 0o600); err != nil {
		r.logf("cannot write the status: %v", err)
	}
}

// agentLog adds a line to agent.log of a local agent. The agent can read that
// file, so it gets a category and the fix, never the cloud's message. (A
// Docker agent's log is the container's: its status is in `agent show`.)
func (r *renewer) agentLog(ag *model.Agent, line string) {
	if ag.Runtime.Type != "local" {
		return
	}
	d, err := safefs.Open(r.a.WS.LocalPath("agents", ag.ID))
	if err != nil {
		return
	}
	defer d.Close()
	f, err := d.OpenAppend("agent.log", 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s [agentctl renewal] %s\n", r.now().Format("2006/01/02 15:04:05"), line)
}

// ---------- redaction and the host-only log ----------

// loadOperatorSecrets remembers the operator's secret-looking environment
// values, so no log line or status can carry them.
func (r *renewer) loadOperatorSecrets() {
	for _, kv := range os.Environ() {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || len(v) < 8 {
			continue
		}
		u := strings.ToUpper(k)
		for _, w := range []string{"TOKEN", "SECRET", "KEY", "PASSWORD", "SESSION", "CREDENTIAL"} {
			if strings.Contains(u, w) {
				r.secret = append(r.secret, v)
				break
			}
		}
	}
}

// noteSecrets collects the values of the credentials in hand.
func (r *renewer) noteSecrets() {
	for _, s := range r.roles {
		if s.c == nil {
			continue
		}
		for _, v := range s.c.Env {
			if len(v) >= 8 {
				r.secret = append(r.secret, v)
			}
		}
		for _, v := range s.c.Files {
			if len(v) >= 8 {
				r.secret = append(r.secret, v)
			}
			for _, line := range strings.Split(v, "\n") {
				if line = strings.TrimSpace(line); len(line) >= 8 {
					r.secret = append(r.secret, line)
				}
			}
		}
	}
	if len(r.secret) > 2000 {
		r.secret = r.secret[len(r.secret)-2000:]
	}
}

// redact removes known secret values and control characters.
func (r *renewer) redact(s string) string {
	for _, v := range r.secret {
		if v != "" && strings.Contains(s, v) {
			s = strings.ReplaceAll(s, v, "[redacted]")
		}
	}
	return oneLine(s, 2000)
}

// renewLogger writes lines to the host-only log, truncating it when it passes
// renewLogMax (while the process runs, not only at its start).
func (a *App) renewLogger(id string, now func() time.Time) (logf func(string, ...any), closeFn func()) {
	path := a.renewLogPath(id)
	if err := os.MkdirAll(a.renewalDir(), 0o700); err != nil {
		return func(string, ...any) {}, func() {}
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return func(string, ...any) {}, func() {}
	}
	var mu sync.Mutex
	var size int64
	if fi, err := f.Stat(); err == nil {
		size = fi.Size()
	}
	return func(format string, args ...any) {
			mu.Lock()
			defer mu.Unlock()
			line := now().Format("2006/01/02 15:04:05") + " " + fmt.Sprintf(format, args...) + "\n"
			if size+int64(len(line)) > renewLogMax {
				if err := os.Truncate(path, 0); err == nil {
					size = 0
					line = now().Format("2006/01/02 15:04:05") + " [the log was cut: it reached its size limit]\n" + line
				}
			}
			n, _ := f.WriteString(line)
			size += int64(n)
		}, func() {
			mu.Lock()
			defer mu.Unlock()
			f.Close()
		}
}

// auditRenewal writes one audit entry. It is the only time renewal rewrites
// the encrypted state.
func (a *App) auditRenewal(action, name, detail string) {
	err := a.WS.Update(func(st *model.State) error {
		st.Log(a.Actor(), action, name, detail)
		return nil
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		fmt.Fprintf(os.Stderr, "warning: could not write the audit entry for %s: %v\n", action, err)
	}
}
