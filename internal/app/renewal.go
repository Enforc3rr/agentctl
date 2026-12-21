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
	"strings"
	"time"

	"github.com/Enforc3rr/agentctl/internal/agentrun"
	"github.com/Enforc3rr/agentctl/internal/control"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/runtime"
	"github.com/Enforc3rr/agentctl/internal/safefs"
)

// Automatic renewal of a running managed agent's cloud credentials.
//
// `agent start` starts one small detached host process per agent (the hidden
// command `agentctl agent-creds`). It runs as the operator, never in the
// container, and only re-issues the credential files: the agent gains no
// access. How it ends and why it can never write after a stop:
//
//   - A start writes a run file (.agentctl/renewal/ID.run) holding a random run
//     number, and passes the number to the process. A stop (or delete) removes
//     the file in the same step, under the control lock, that removes the
//     credentials folder. The process writes credentials only under that lock
//     and only while the file still holds its number, so no file can appear
//     after a stop. A quick stop and start leaves a new number: the old
//     process sees the change within a poll and ends, and the new one waits for
//     the per-agent lock the old one holds.
//   - It also ends when the agent is gone, no longer runs, or has no roles.
//   - It is never killed by name or by a guessed pid: it ends by itself.
const (
	renewPoll       = 2 * time.Second  // run file and wall clock are looked at this often (sleep, clock changes)
	renewStateCheck = 30 * time.Second // how often the encrypted state is read to see if the agent is still wanted
	renewBackoff    = 30 * time.Second
	renewBackoffMax = 5 * time.Minute
	renewNoExpiry   = 30 * time.Minute // credentials that never expire still follow changed bindings
	renewMinWait    = 5 * time.Second
	renewLogMax     = 1 << 20
)

// RenewalFixSignIn is what to do when the operator's own login is the problem.
const RenewalFixSignIn = "sign in again with the cloud's own tool (for example `aws sso login` or `gcloud auth login`); renewal retries by itself, or run `agentctl refresh` now"

// Renewal states, in RenewalStatus.State.
const (
	RenewalOK         = "ok"
	RenewalFailing    = "failing"
	RenewalNeedsLogin = "needs-signin"
	RenewalNotRunning = "not-running"
)

// RenewalStatus is what the renewal process reports, as data for `agent show`,
// the agents list and (later) alerts. It never holds a secret.
type RenewalStatus struct {
	State  string    `json:"state"`
	Error  string    `json:"error,omitempty"`
	Fix    string    `json:"fix,omitempty"`
	Since  time.Time `json:"since,omitempty"`   // when the state began
	LastOK time.Time `json:"last_ok,omitempty"` // the last successful renewal
	Next   time.Time `json:"next,omitempty"`    // the next attempt
	PID    int       `json:"pid,omitempty"`
}

// Short is a few words for a table cell.
func (r *RenewalStatus) Short() string {
	switch r.State {
	case RenewalNeedsLogin:
		return "needs sign-in"
	case RenewalFailing:
		return "renewal failing"
	case RenewalNotRunning:
		return "renewal not running"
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
func (a *App) renewLogPath(id string) string {
	return filepath.Join(a.renewalDir(), id+".log")
}
func renewLockName(id string) string { return "renew-" + id + ".lock" }

// renewalWanted: a managed local or Docker agent with at least one binding.
func renewalWanted(st *model.State, ag *model.Agent) bool {
	if ag.Managed == nil || (ag.Runtime.Type != "local" && ag.Runtime.Type != "docker") {
		return false
	}
	return len(st.BindingsForAgent(ag.ID)) > 0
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
		return control.WriteFileAtomic(a.runPath(id), []byte(run+"\n"), 0o600)
	})
	return run, err
}

// endRenewalRun removes the run file and the report. Callers hold the control
// lock (wipeCredentials) or do not need it (a start that failed).
func (a *App) endRenewalRun(id string) {
	_ = os.Remove(a.runPath(id))
	_ = os.Remove(a.statusPath(id))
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
		_ = os.Remove(lp)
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

// startRenewal runs after the agent started. A failure to start it is a
// warning, not a failed start: the agent runs, and `agent show` says what is
// missing.
func (a *App) startRenewal(ag *model.Agent, run string) {
	exe, err := Executable()
	if err == nil {
		err = SpawnRenewer(a, exe, ag.ID, run)
	}
	if err != nil {
		a.notice(fmt.Sprintf("warning: automatic credential renewal did not start (%v): the agent's cloud access ends when its credentials expire; run `agentctl refresh` by hand", err))
	}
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
// expected (not running, not a managed local or Docker agent, no roles).
func (a *App) Renewal(st *model.State, ag *model.Agent) *RenewalStatus {
	if ag.Status != model.StatusRunning || !renewalWanted(st, ag) {
		return nil
	}
	if !a.renewerAlive(ag.ID) {
		return &RenewalStatus{State: RenewalNotRunning, Fix: "stop and start the agent (an agent started by an older agentctl has no renewal), or run `agentctl refresh` by hand"}
	}
	f := a.readRenewFile(ag.ID)
	if f == nil {
		return &RenewalStatus{State: RenewalOK}
	}
	r := f.RenewalStatus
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
	Sleep  func(ctx context.Context, d time.Duration)
	Jitter func() float64
	Logf   func(format string, args ...any)
}

type renewer struct {
	a    *App
	o    RenewOpts
	due  time.Time // next renewal
	next time.Time // next look at the state
	// failing, errN: the current run of failures (errN counts attempts)
	failing bool
	errN    int
	since   time.Time
	lastOK  time.Time
	errText string
	pid     int
	agent   *model.Agent
}

var errRenewStopped = errors.New("the agent was stopped")

func (r *renewer) now() time.Time { return r.o.Now().Round(0) } // wall clock only: a monotonic reading stops while asleep

func (r *renewer) mine() bool { return r.a.RenewalRunIs(r.o.AgentID, r.o.Run) }

// RunRenewal keeps one agent's credential files fresh until the agent stops.
// It returns nil when it ended because the agent stopped, ran out, was
// deleted or lost its roles (or another start took over), and an error only
// for problems that stop it for other reasons.
func (a *App) RunRenewal(ctx context.Context, o RenewOpts) error {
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
	if o.Poll <= 0 {
		o.Poll = renewPoll
	}
	if o.Jitter == nil {
		o.Jitter = mrand.Float64
	}
	if o.Logf == nil {
		o.Logf = func(string, ...any) {}
	}
	r := &renewer{a: a, o: o, pid: os.Getpid()}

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
			return fmt.Errorf("another renewal process still holds agent %s after %s: not starting a second one", o.AgentID, o.WaitLock)
		}
		o.Sleep(ctx, 100*time.Millisecond)
		if ctx.Err() != nil {
			return nil
		}
	}
	defer unlock()
	if !r.mine() {
		return nil
	}
	if why := r.gone(); why != "" {
		o.Logf("not renewing: %s", why)
		return nil
	}
	now := r.now()
	r.since = now
	r.due = r.firstDue(now)
	r.next = now.Add(renewStateCheck)
	r.report(RenewalOK, "", r.due)
	o.Logf("renewing credentials for %s; first renewal at %s", r.agent.Name, r.due.Local().Format("15:04:05"))

	for ctx.Err() == nil {
		now = r.now()
		if !r.mine() {
			o.Logf("stopping: the agent was stopped or started again")
			return nil
		}
		if !now.Before(r.next) {
			if why := r.gone(); why != "" {
				o.Logf("stopping: %s", why)
				r.finish()
				return nil
			}
			r.next = now.Add(renewStateCheck)
		}
		if !now.Before(r.due) {
			if err := r.renew(now); errors.Is(err, errRenewStopped) {
				o.Logf("stopping: %v", err)
				return nil
			}
			continue
		}
		wait := minDur(o.Poll, r.due.Sub(now), r.next.Sub(now))
		if wait < time.Millisecond {
			wait = time.Millisecond
		}
		o.Sleep(ctx, wait)
	}
	return nil
}

func minDur(ds ...time.Duration) time.Duration {
	m := ds[0]
	for _, d := range ds[1:] {
		if d < m {
			m = d
		}
	}
	return m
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

// gone says why the agent no longer needs renewal ("" if it does). A state
// that cannot be read is not a reason.
func (r *renewer) gone() string {
	st, err := r.a.Load()
	if err != nil {
		r.o.Logf("cannot read the state (will look again): %v", err)
		return ""
	}
	ag, err := st.Agent(r.o.AgentID)
	if err != nil {
		return "the agent was deleted"
	}
	r.agent = ag
	rt, err := runtime.Get(ag.Runtime.Type)
	if err != nil {
		return "unknown runtime"
	}
	if s, _ := rt.Status(ag); s != model.StatusRunning {
		return "the agent is not running"
	}
	if len(st.BindingsForAgent(ag.ID)) == 0 {
		return "the agent has no roles left"
	}
	return ""
}

// firstDue is when the first renewal is due after a start: from the expiry
// the start recorded in the credentials folder.
func (r *renewer) firstDue(now time.Time) time.Time {
	agentDir := r.a.WS.LocalPath("agents", r.o.AgentID)
	d, err := safefs.Open(filepath.Join(agentDir, "credentials"))
	if err != nil {
		return now.Add(renewMinWait)
	}
	defer d.Close()
	b, _, err := d.ReadFile(agentrun.ExpiryFile, 256)
	if err != nil {
		return r.capByBindings(now, now.Add(renewNoExpiry))
	}
	exp, err := time.Parse(time.RFC3339, strings.TrimSpace(string(b)))
	if err != nil {
		return now.Add(renewMinWait)
	}
	return r.capByBindings(now, now.Add(waitFor(exp.Sub(now))))
}

// capByBindings moves due earlier when a binding ends before it: the files of
// an ended binding go at a renewal, so there must be one just after.
func (r *renewer) capByBindings(now, due time.Time) time.Time {
	st, err := r.a.Load()
	if err != nil {
		return due
	}
	for _, b := range st.BindingsForAgent(r.o.AgentID) {
		if b.ExpiresAt != nil && b.ExpiresAt.After(now) && b.ExpiresAt.Add(time.Second).Before(due) {
			due = b.ExpiresAt.Add(time.Second)
		}
	}
	return due
}

// waitFor is how long to wait before renewing credentials that last ttl more:
// control.RefreshAfter (two thirds of the life, a minute of margin), but never
// past two thirds, so a short life (one minute) is renewed before it ends.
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

// renew issues and writes the credentials once. The returned error is only
// errRenewStopped; every other problem is a failed attempt, kept in the
// status, and retried after a back-off.
func (r *renewer) renew(now time.Time) error {
	a, id := r.a, r.o.AgentID
	ag, is, err := a.IssueCredentials(id, "")
	if err == nil && len(is.Errors) > 0 {
		err = errors.New(strings.Join(is.Errors, "; "))
	}
	if err == nil {
		// Under the control lock, and only while this run is current: a
		// stop removes the run file and the folder in one such step.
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
	}
	now = r.now()
	if err != nil {
		r.fail(now, err)
		return nil
	}
	for _, w := range is.Warnings {
		r.o.Logf("%s", w)
	}
	r.errN = 0
	r.lastOK = now
	wait := renewNoExpiry
	if is.Expires != nil {
		wait = waitFor(is.Expires.Sub(now))
	}
	r.due = now.Add(wait)
	r.due = r.capByBindings(now, r.due)
	if r.failing {
		r.failing = false
		r.since = now
		a.auditRenewal("agent.renewal.recovered", ag.Name, "")
		r.o.Logf("credentials renewed again after a failure")
		r.agentLog(ag, "credential renewal works again")
	}
	r.errText = ""
	r.report(RenewalOK, "", r.due)
	r.o.Logf("credentials renewed; next renewal at %s", r.due.Local().Format("15:04:05"))
	return nil
}

func (r *renewer) fail(now time.Time, err error) {
	msg := oneLine(err.Error(), 300)
	r.errN++
	back := time.Duration(float64(renewBackoff) * math.Pow(2, float64(r.errN-1)))
	if back > renewBackoffMax || back <= 0 {
		back = renewBackoffMax
	}
	back = time.Duration(float64(back) * (0.75 + 0.5*r.o.Jitter()))
	r.due = now.Add(back)
	state := RenewalFailing
	if needsSignIn(msg) {
		state = RenewalNeedsLogin
	}
	if !r.failing {
		r.failing, r.since = true, now
		name := r.o.AgentID
		if r.agent != nil {
			name = r.agent.Name
		}
		r.a.auditRenewal("agent.renewal.failing", name, msg)
		if r.agent != nil {
			fix := ""
			if state == RenewalNeedsLogin {
				fix = ": " + RenewalFixSignIn
			}
			r.agentLog(r.agent, "credential renewal failed: "+msg+fix)
		}
	}
	r.errText = msg
	r.report(state, msg, r.due)
	r.o.Logf("renewal failed (attempt %d), retrying at %s: %s", r.errN, r.due.Local().Format("15:04:05"), msg)
}

func oneLine(s string, max int) string {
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
func (r *renewer) report(state, errText string, next time.Time) {
	if !r.mine() {
		return
	}
	f := renewFile{Run: r.o.Run, RenewalStatus: RenewalStatus{State: state, Error: errText, Since: r.since, LastOK: r.lastOK, Next: next, PID: r.pid}}
	if state == RenewalNeedsLogin {
		f.Fix = RenewalFixSignIn
	} else if state == RenewalFailing {
		f.Fix = "renewal retries by itself; run `agentctl refresh` to see the full error"
	}
	if f.Since.IsZero() {
		f.Since = r.now()
	}
	b, _ := json.Marshal(f)
	if err := control.WriteFileAtomic(r.a.statusPath(r.o.AgentID), b, 0o600); err != nil {
		r.o.Logf("cannot write the status: %v", err)
	}
}

// agentLog adds a line to agent.log of a local agent, where the owner looks
// first. (A Docker agent's log is the container's: its status is in
// `agent show` and in the renewal log.)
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
