package app

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Enforc3rr/agentctl/internal/agentrun"
	"github.com/Enforc3rr/agentctl/internal/control"
	"github.com/Enforc3rr/agentctl/internal/keep"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/runtime"
	"github.com/Enforc3rr/agentctl/internal/workspace"
)

// Keep running: a managed local or Docker agent that was running comes back
// after a crash or a reboot.
//
// The wish ("this machine should run this agent") is a file on this machine,
// .agentctl/keep/ID.json, written by `agent start`. `agent stop` does not
// delete it: it writes "do not run" with a new generation number, and every
// restart checks that generation after it takes the agent's lock, right before
// the sandbox starts and right after it started (and stops the sandbox again
// if it lost). A restart never creates a wish; only `agent start` does.
//
// The wish is local because the encrypted state is shared by every machine
// that uses the workspace and a process or container exists on one machine
// only. The file records the machine (host name, machine id, workspace path)
// and only that machine restarts the agent. The switch ("keep running" off for
// one agent) is in the shared state (model.ManagedSpec.NoRestart).
//
// A restart is a normal start (StartAgent), so the provider key, the
// credentials and the command rules are issued fresh; nothing is put on disk
// to make Docker restart a container. The per-agent host process of renewal.go
// calls KeepStep every few seconds. A per-agent lock (keep-ID.lock) is held by
// a restart and by `agent start` and `agent stop`.
//
// No cause ends the retries (see package keep). A failure the supervisor
// reports (a signed class, never log text) only changes the wait and the words.
const (
	keepLook    = 10 * time.Second
	keepFileMax = 256 << 10

	keepUnreach = 3 * time.Minute // a runtime that cannot be asked for this long is shown, alerted and retried
)

// keepLockWait is how long stop, delete and start wait for a restart that holds
// the agent's lock (a variable for tests).
var keepLockWait = 30 * time.Second

// Seams for tests.
var (
	// KeepHost names this machine: host name and machine id. The workspace's
	// path is added to it (a cloned machine has both the same; a copied
	// workspace folder has another path).
	KeepHost = func() string {
		h, _ := os.Hostname()
		return h + "|" + machineID()
	}
	// KeepBoot identifies this boot of this machine ("" when unknown), so a
	// restart can be called a reboot.
	KeepBoot = func() string {
		b, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(b))
	}
	machineIDOnce sync.Once
	machineIDVal  string
)

// machineID is a stable id of this machine: /etc/machine-id, IOPlatformUUID
// (macOS) or MachineGuid (Windows). "" when none can be read.
func machineID() string {
	machineIDOnce.Do(func() {
		switch goruntime.GOOS {
		case "linux":
			for _, p := range []string{"/etc/machine-id", "/var/lib/dbus/machine-id"} {
				if b, err := os.ReadFile(p); err == nil && strings.TrimSpace(string(b)) != "" {
					machineIDVal = strings.TrimSpace(string(b))
					return
				}
			}
		case "darwin":
			if out, err := exec.Command("ioreg", "-rd1", "-c", "IOPlatformExpertDevice").Output(); err == nil {
				for _, l := range strings.Split(string(out), "\n") {
					if strings.Contains(l, "IOPlatformUUID") {
						if f := strings.Split(l, "\""); len(f) >= 4 {
							machineIDVal = f[3]
						}
					}
				}
			}
		case "windows":
			if out, err := exec.Command("reg", "query", `HKLM\SOFTWARE\Microsoft\Cryptography`, "/v", "MachineGuid").Output(); err == nil {
				if f := strings.Fields(string(out)); len(f) > 0 {
					machineIDVal = f[len(f)-1]
				}
			}
		}
	})
	return machineIDVal
}

// keepIdent is who this machine is for the workspace at ws.
func keepIdent(ws string) string { return KeepHost() + "|" + ws }

// hostLabel is the host name part of an identity, for people.
func hostLabel(ident string) string {
	h, _, _ := strings.Cut(ident, "|")
	return h
}

type keepFile struct {
	Want       bool      `json:"want"`
	Name       string    `json:"name,omitempty"`
	Host       string    `json:"host"` // keepIdent
	Boot       string    `json:"boot,omitempty"`
	Gen        string    `json:"gen"` // new at every start and every stop
	Since      time.Time `json:"since"`
	Rt         string    `json:"rt,omitempty"`   // runtime and kind it was wished for
	Kind       string    `json:"kind,omitempty"` // (a change of either drops the wish)
	Key        string    `json:"key,omitempty"`  // signs the supervisor's failure reports (never in the agent's folder)
	FP         string    `json:"fp,omitempty"`   // what a start uses, to notice a change
	Blocked    string    `json:"blocked,omitempty"`
	Paused     bool      `json:"paused,omitempty"`
	Unreach    time.Time `json:"unreach,omitzero"` // since when the runtime could not be asked
	UnreachMsg string    `json:"unreach_msg,omitempty"`
	keep.State
}

func (a *App) keepDir() string { return a.WS.LocalPath("keep") }
func (a *App) keepPath(id string) string {
	return filepath.Join(a.keepDir(), id+".json")
}
func keepLockName(id string) string     { return "keep-" + id + ".lock" }
func keepFileLockName(id string) string { return "keepfile-" + id + ".lock" }

// keepEligible: managed agents that run as a local process or a container.
func keepEligible(ag *model.Agent) bool { return renewalWanted(ag) }

var errLockBusy = errors.New("another start, stop or restart of the agent is still going on")

// lockWait takes a lock on this machine, waiting at most wait. It uses the
// non-blocking lock (flock, LockFileEx on Windows), so a crashed holder never
// leaves a stale lock and nobody waits for ever.
func (a *App) lockWait(name string, wait time.Duration) (func(), error) {
	deadline := time.Now().Add(wait)
	for {
		u, ok, err := a.WS.TryLocalLock(name)
		if err != nil {
			return nil, err
		}
		if ok {
			return u, nil
		}
		if time.Now().After(deadline) {
			return nil, errLockBusy
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (a *App) readKeep(id string) *keepFile {
	f, _ := a.readKeepChecked(id)
	return f
}

// readKeepChecked reads the wish file; if it is damaged (not valid JSON: disk
// damage or a hand edit, writes are atomic) it uses the last good copy
// (ID.json.bak). damaged is true when the file exists but neither is readable.
func (a *App) readKeepChecked(id string) (f *keepFile, damaged bool) {
	p := a.keepPath(id)
	_, err := os.Stat(p)
	exists := err == nil
	for _, path := range []string{p, p + ".bak"} {
		b, err := os.ReadFile(path)
		if err != nil || len(b) > keepFileMax {
			continue
		}
		var x keepFile
		if json.Unmarshal(b, &x) == nil {
			return &x, false
		}
	}
	return nil, exists
}

// updateKeep changes the wish file under its own small lock. fn gets the
// current file (nil when there is none) and returns the one to write, or nil to
// leave things as they are.
func (a *App) updateKeep(id string, fn func(*keepFile) *keepFile) error {
	if err := os.MkdirAll(a.keepDir(), 0o700); err != nil {
		return err
	}
	unlock, err := a.lockWait(keepFileLockName(id), keepLockWait)
	if err != nil {
		return err
	}
	defer unlock()
	out := fn(a.readKeep(id))
	if out == nil {
		return nil
	}
	b, err := json.Marshal(out)
	if err != nil {
		return err
	}
	// the last good copy first, then the file: one of them is always whole
	_ = control.WriteFileAtomic(a.keepPath(id)+".bak", b, 0o600)
	return control.WriteFileAtomic(a.keepPath(id), b, 0o600)
}

// keepStop writes "do not run" with a new generation (kept as a file, so a
// restart that already decided sees that it lost). With remove the file goes
// (the agent is deleted).
func (a *App) keepStop(id string, remove bool) {
	_ = a.updateKeep(id, func(f *keepFile) *keepFile {
		if remove {
			_ = os.Remove(a.keepPath(id) + ".bak") // first, so it cannot stand in for the file
			_ = os.Remove(a.keepPath(id))
			return nil
		}
		if f == nil {
			return nil
		}
		f.Want, f.Gen = false, newGen()
		return f
	})
}

func newGen() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// keepBegin records the wish after a start by the owner. It forgets every
// failure and takes the agent over for this machine. key signs the
// supervisor's failure reports.
func (a *App) keepBegin(ag *model.Agent, st *model.State, key string) {
	if !keepEligible(ag) {
		return
	}
	now := a.now()
	err := a.updateKeep(ag.ID, func(f *keepFile) *keepFile {
		n := &keepFile{Want: true, Name: ag.Name, Host: keepIdent(a.workspaceKey()), Boot: KeepBoot(), Gen: newGen(), Since: now, Rt: ag.Runtime.Type, Kind: ag.Kind, Key: key}
		if st != nil {
			n.FP = a.keepFingerprint(st, ag)
		}
		if f != nil {
			n.State = f.State
		}
		n.State.NoteManualStart(now)
		return n
	})
	if err != nil {
		a.notice("warning: could not record that " + ag.Name + " should keep running: " + err.Error())
		return
	}
	a.registerKeepWorkspace()
}

// keepStillWanted reports whether the wish is on and still the generation gen.
func (a *App) keepStillWanted(id, gen string) bool {
	f := a.readKeep(id)
	return f != nil && f.Want && f.Gen == gen
}

// keepConfirm is the check right after a restart's sandbox started: the wish
// must still be the one the restart began under. It never creates a wish.
func (a *App) keepConfirm(id, gen, key string) (won bool) {
	_ = a.updateKeep(id, func(f *keepFile) *keepFile {
		if f == nil || !f.Want || f.Gen != gen {
			return nil
		}
		won = true
		f.Boot, f.Key = KeepBoot(), key
		return f
	})
	return won
}

// keepWanted reports whether this machine restarts the agent if it dies: the
// wish is here and on, the switch is on, and nothing about what it was wished
// for has changed.
func (a *App) keepWanted(ag *model.Agent) bool {
	if !keepEligible(ag) || !ag.Managed.KeepsRunning() {
		return false
	}
	f := a.readKeep(ag.ID)
	return f != nil && f.Want && f.Host == keepIdent(a.workspaceKey()) && f.Rt == ag.Runtime.Type && f.Kind == ag.Kind
}

// keepFingerprint is a short hash of what a start uses: the agent's settings,
// the credentials it signs in with (their hash, never the value) and the
// recorded sign-in choice. When it changes, a waiting agent is tried at once.
func (a *App) keepFingerprint(st *model.State, ag *model.Agent) string {
	h := sha256.New()
	cp := *ag
	cp.Runtime.Handle, cp.Status = "", ""
	b, _ := json.Marshal(struct {
		Rt      model.Runtime
		Managed *model.ManagedSpec
		Kind    string
		Claude  string
	}{cp.Runtime, cp.Managed, cp.Kind, st.ClaudeSignIn()})
	h.Write(b)
	var names []string
	for n := range st.Secrets {
		if n == model.ClaudeTokenSecret || strings.HasPrefix(n, "provider/") {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	for _, n := range names {
		h.Write([]byte("\x00" + n + "\x00" + st.Secrets[n]))
	}
	return hex.EncodeToString(h.Sum(nil)[:8])
}

// ---------- the restart step ----------

// KeepResult says what one step did.
type KeepResult string

const (
	KeepNone      KeepResult = ""          // nothing to look after
	KeepUp        KeepResult = "running"   // the agent runs
	KeepPaused    KeepResult = "paused"    // a paused container is left alone
	KeepWaiting   KeepResult = "waiting"   // a restart is due later
	KeepRestarted KeepResult = "restarted" // the agent was started again
	KeepFailed    KeepResult = "failed"    // a try failed
	KeepStopped   KeepResult = "stopped"   // a stop won the race
	KeepBusy      KeepResult = "busy"      // another step or a start or stop is going on
	KeepUnknown   KeepResult = "unknown"   // the runtime could not say
)

var errKeepStopped = errors.New("the agent was stopped while it was being restarted")

// KeepStep looks at one agent and, if it died while it should run, starts it
// again through the normal start path when its turn has come. It is called by
// the agent's host process every few seconds and is safe to call from
// anywhere: one step at a time per agent (a second caller gets KeepBusy).
func (a *App) KeepStep(id string) KeepResult {
	f0 := a.readKeep(id)
	if f0 == nil || !f0.Want || f0.Host != keepIdent(a.workspaceKey()) {
		return KeepNone
	}
	st, err := a.Load()
	if err != nil {
		return KeepUnknown
	}
	ag, err := st.Agent(id)
	if err != nil || !keepEligible(ag) || !ag.Managed.KeepsRunning() || f0.Rt != ag.Runtime.Type || f0.Kind != ag.Kind {
		return KeepNone
	}
	unlock, ok, err := a.WS.TryLocalLock(keepLockName(id))
	if err != nil || !ok {
		return KeepBusy
	}
	defer unlock()
	a.keepBusy.Add(1)
	defer a.keepBusy.Add(-1)
	return a.keepStepLocked(st, ag)
}

// KeepBusy reports whether a restart is in progress in this process. A start
// can build the sandbox image and take minutes: that is not a hang, and the
// process must not be cut short while it runs (see agent-creds).
func (a *App) KeepBusy() bool { return a.keepBusy.Load() > 0 }

func (a *App) keepStepLocked(st *model.State, ag *model.Agent) KeepResult {
	id := ag.ID
	rt, err := runtime.Get(ag.Runtime.Type)
	if err != nil {
		return KeepNone
	}
	s, serr := rt.Status(ag)
	now := a.now()
	var (
		result KeepResult
		audit  []keepAudit
		gen    string
		reason string
	)
	err = a.updateKeep(id, func(f *keepFile) *keepFile {
		if f == nil || !f.Want || f.Host != keepIdent(a.workspaceKey()) {
			result = KeepNone
			return nil
		}
		orig, _ := json.Marshal(f)
		if serr != nil || s == model.StatusUnknown {
			// The Docker daemon is down or cannot be reached, or docker is not
			// on the service's PATH: not the same as a dead agent, and never
			// "running". Shown and alerted once it lasts.
			if f.Unreach.IsZero() || f.Unreach.After(now) {
				f.Unreach, f.UnreachMsg = now, ""
				if serr != nil {
					f.UnreachMsg = oneLine(serr.Error(), 120)
				}
			}
			result = KeepUnknown
			return f
		}
		f.Unreach, f.UnreachMsg = time.Time{}, ""
		f.Paused = s == model.StatusPaused
		if f.Paused {
			result = KeepPaused // the owner paused it: not ours to remove or restart
			return f
		}
		fp := a.keepFingerprint(st, ag)
		changed := f.FP != fp
		f.FP = fp
		if s == model.StatusRunning {
			result = KeepUp
			before := f.State
			if f.NoteRunning(now) {
				audit = append(audit, keepAudit{"agent.up", "running again and stable"})
			}
			f.Blocked = ""
			if now2, _ := json.Marshal(f); !changed && sameKeep(before, f.State) && string(orig) == string(now2) {
				return nil
			}
			return f
		}
		if changed && f.Next.After(now) {
			f.Retrigger(now) // a credential, the sign-in choice or the settings changed: try at once
		}
		reason = keep.ReasonCrash
		if b := KeepBoot(); b != "" && f.Boot != "" && f.Boot != b {
			reason = keep.ReasonReboot
		}
		if !f.Dead {
			// What the supervisor reported (signed), else a plain crash.
			var fail *keep.Failure
			rep := agentrun.ReadFailure(a.agentDir(id))
			if !rep.At.IsZero() && !rep.At.Before(f.StartedAt.Add(-time.Minute)) && !rep.At.After(now.Add(time.Minute)) {
				if x, ok := rep.Failure(f.Key); ok {
					fail = &x
				}
			}
			if f.NoteDead(now, reason, fail) {
				audit = append(audit, keepAudit{"agent.down", f.Failure.Text})
			}
		}
		if held, down := f.CheckCap(now, reason); held {
			if down {
				audit = append(audit, keepAudit{"agent.down", f.Failure.Text})
			}
			result = KeepWaiting
			if f.Due(now) {
				// held: only the hourly look at the window, never a start
				f.Next = now.Add(keep.SlowEvery)
			}
			return f
		}
		if !f.Due(now) {
			result = KeepWaiting
			return f
		}
		gen = f.Gen
		result = KeepRestarted // decided; the start happens outside the file lock
		return f
	})
	a.keepAuditAll(ag.Name, audit)
	if err != nil || result != KeepRestarted {
		return result
	}
	return a.keepRestart(ag, st, reason, gen)
}

type keepAudit struct{ action, detail string }

func (a *App) keepAuditAll(name string, list []keepAudit) {
	if len(list) == 0 {
		return
	}
	_ = a.WS.Update(func(st *model.State) error {
		for _, e := range list {
			st.Log(a.Actor(), e.action, name, e.detail)
		}
		return nil
	})
}

func sameKeep(a, b keep.State) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// keepRestart starts the agent through the normal path, under generation gen.
// The caller holds the keep lock. A stop that comes in cancels a build in
// progress and wins.
func (a *App) keepRestart(ag *model.Agent, st *model.State, why, gen string) KeepResult {
	id := ag.ID
	ctx, cancel := context.WithCancel(a.ctxOrBackground())
	defer cancel()
	done := make(chan struct{})
	defer close(done)
	go func() { // the wish is looked at while the sandbox builds
		t := time.NewTicker(time.Second)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				if !a.keepStillWanted(id, gen) {
					cancel()
					return
				}
			}
		}
	}()
	_, err := a.startAgent(ag.ID, startOpts{restart: true, locked: true, gen: gen, ctx: ctx})
	now := a.now()
	if errors.Is(err, errKeepStopped) || (err != nil && !a.keepStillWanted(id, gen)) {
		return KeepStopped
	}
	var audit []keepAudit
	var res KeepResult
	if err != nil && strings.Contains(err.Error(), "is already running") {
		err = nil // a start by hand won the race: it is up
	}
	_ = a.updateKeep(id, func(f *keepFile) *keepFile {
		if f == nil || !f.Want || f.Gen != gen {
			return nil
		}
		if err != nil {
			fail := keep.Classify(err.Error(), now) // the host's own start error
			var sn *SignInNeeded
			if errors.As(err, &sn) {
				fail = keep.FailureFor(keep.ClassKey, 0)
			}
			if fail.Kind == keep.KindOther {
				fail.Text = "it could not be started again: " + oneLine(err.Error(), 160)
			}
			if f.NoteStartFailed(now, why, fail) {
				audit = append(audit, keepAudit{"agent.down", fail.Text})
			}
			audit = append(audit, keepAudit{"agent.restart-failed", fmt.Sprintf("%s, try %d: %s", why, f.Tries, fail.Text)})
			res = KeepFailed
			return f
		}
		f.NoteStarted(now, why)
		res = KeepRestarted
		audit = append(audit, keepAudit{"agent.restart", why})
		return f
	})
	a.keepAuditAll(ag.Name, audit)
	return res
}

func (a *App) ctxOrBackground() context.Context {
	if a.Ctx != nil {
		return a.Ctx
	}
	return context.Background()
}

// ---------- what is shown ----------

// KeepStatus is what the agent page and `agent show` say about keeping an
// agent running.
type KeepStatus struct {
	On      bool          `json:"on"`     // the switch
	Wished  bool          `json:"wished"` // this machine should run it
	State   string        `json:"state"`  // off, damaged, idle, running, waiting, down, paused, unreachable, other-machine
	Message string        `json:"message,omitempty"`
	Fix     string        `json:"fix,omitempty"`
	Next    time.Time     `json:"next,omitzero"` // the next try, always set while the agent is waiting or down
	Tries   int           `json:"tries,omitempty"`
	Blocked string        `json:"blocked,omitempty"`
	History []keep.Record `json:"restarts,omitempty"` // newest first
}

// Keep returns the keep-running status of an agent (nil: not applicable).
func (a *App) Keep(st *model.State, ag *model.Agent) *KeepStatus {
	if !keepEligible(ag) {
		return nil
	}
	k := &KeepStatus{On: ag.Managed.KeepsRunning(), State: "idle"}
	defer func() { // the fixes are written with NAME: say the agent's own name
		k.Message = strings.ReplaceAll(k.Message, "NAME", ag.Name)
		k.Fix = strings.ReplaceAll(k.Fix, "NAME", ag.Name)
		k.Blocked = strings.ReplaceAll(k.Blocked, "NAME", ag.Name)
	}()
	f, damaged := a.readKeepChecked(ag.ID)
	if f == nil && damaged && k.On {
		k.State = "damaged"
		k.Message = "the record that this agent should keep running is damaged and its copy is too, so it is not restarted"
		k.Fix = "run `agentctl agent start NAME` to write it again"
		return k
	}
	if f != nil {
		for i := len(f.History) - 1; i >= 0; i-- {
			k.History = append(k.History, f.History[i])
		}
	}
	now := a.now()
	switch {
	case !k.On:
		k.State = "off"
		return k
	case f == nil || !f.Want:
		return k
	case f.Host != keepIdent(a.workspaceKey()) && sameMachine(f.Host, keepIdent(a.workspaceKey())) && !workspaceMoved(f.Host, keepIdent(a.workspaceKey())):
		k.State, k.Message = "other-machine", "it was started from another copy of this workspace on this machine ("+f.Host[strings.LastIndex(f.Host, "|")+1:]+"); only that one restarts it"
		return k
	case f.Host != keepIdent(a.workspaceKey()) && sameMachine(f.Host, keepIdent(a.workspaceKey())):
		k.State, k.Message, k.Fix = "moved", "this workspace folder was moved on this machine: restarts are paused until it is taken over", "run `agentctl agent start NAME` or `agentctl keep-running install` here, or open the TUI"
		return k
	case f.Host != keepIdent(a.workspaceKey()):
		k.State, k.Message = "other-machine", "it was started on "+hostLabel(f.Host)+" (or from another copy of the workspace); only that one restarts it"
		return k
	}
	k.Wished, k.Tries, k.Blocked = f.Want, f.Tries, f.Blocked
	if !f.Next.IsZero() {
		k.Next = f.State.NextAt(now)
	}
	switch {
	case f.Down:
		k.State = "down"
		if f.Failure != nil {
			k.Message, k.Fix = f.Failure.Text, f.Failure.Fix
		}
	case f.Dead:
		k.State = "waiting"
		if f.Failure != nil {
			k.Message = f.Failure.Text
		}
	default:
		k.State = "running"
	}
	if f.Paused {
		k.State, k.Message, k.Fix = "paused", "the container is paused; it is left alone and not restarted", "unpause it with `docker unpause`, or run `agentctl agent stop NAME`"
	}
	if !f.Unreach.IsZero() && now.Sub(f.Unreach) >= keepUnreach {
		rf := keep.RuntimeFailure()
		k.State, k.Message, k.Fix = "unreachable", rf.Text, rf.Fix
		if f.UnreachMsg != "" {
			k.Message += " (" + f.UnreachMsg + ")"
		}
		k.Next = now.Add(keep.Wait(3))
	}
	if f.Blocked != "" {
		k.State, k.Message = "down", f.Blocked
	}
	return k
}

// SetKeepRunning turns the switch for one agent on or off. Off stops restarts
// at once; on takes effect at the next start (or now, for an agent that was
// started here and is wished).
func (a *App) SetKeepRunning(ref string, on bool) error {
	return a.WS.Update(func(st *model.State) error {
		ag, err := st.Agent(ref)
		if err != nil {
			return err
		}
		if ag.Managed == nil {
			return fmt.Errorf("%s is not a managed agent: only managed agents are restarted", ag.Name)
		}
		if ag.Runtime.Type != "local" && ag.Runtime.Type != "docker" {
			return fmt.Errorf("%s runs on %q: only local and docker agents are restarted", ag.Name, ag.Runtime.Type)
		}
		if ag.Managed.NoRestart == !on {
			return nil
		}
		ag.Managed.NoRestart = !on
		word := "on"
		if !on {
			word = "off"
		}
		st.Log(a.Actor(), "agent.keep-running", ag.Name, word)
		return nil
	})
}

// RestartEntry is one line of the restart list.
type RestartEntry = keep.Record

// Restarts lists the restarts remembered on this machine, newest first.
func (a *App) Restarts(ag *model.Agent) []RestartEntry {
	if k := a.Keep(nil, ag); k != nil {
		return k.History
	}
	return nil
}

// ---------- machines, workspaces ----------

// keepRegistryPath lists the workspaces whose agents this machine keeps
// running; the boot service reads it.
func keepRegistryPath() string {
	return filepath.Join(filepath.Dir(DefaultsPath()), "keep-running.json")
}

type keepRegistry struct {
	Workspaces []string `json:"workspaces"`
}

func readKeepRegistry() keepRegistry {
	var r keepRegistry
	if b, err := os.ReadFile(keepRegistryPath()); err == nil && len(b) < 1<<20 {
		_ = json.Unmarshal(b, &r)
	}
	return r
}

// updateKeepRegistry changes the list of workspaces under a lock, so two
// `agent start` in different workspaces cannot drop each other's entry.
func updateKeepRegistry(fn func(*keepRegistry)) {
	if err := os.MkdirAll(filepath.Dir(keepRegistryPath()), 0o700); err != nil {
		return
	}
	unlock, err := workspace.LockFile(keepRegistryPath() + ".lock")
	if err != nil {
		return
	}
	defer unlock()
	r := readKeepRegistry()
	before, _ := json.Marshal(r)
	fn(&r)
	sort.Strings(r.Workspaces)
	if after, _ := json.Marshal(r); string(after) == string(before) {
		return
	}
	b, _ := json.MarshalIndent(r, "", "  ")
	_ = control.WriteFileAtomic(keepRegistryPath(), b, 0o600)
}

func (a *App) registerKeepWorkspace() {
	ws := a.workspaceKey()
	updateKeepRegistry(func(r *keepRegistry) {
		for _, w := range r.Workspaces {
			if w == ws {
				return
			}
		}
		r.Workspaces = append(r.Workspaces, ws)
	})
}

// RegisterKeepWorkspaces rebuilds the list for the boot service: this
// workspace plus every known one that still exists. `keep-running install`
// calls it, so an uninstall followed by an install loses nothing.
func (a *App) RegisterKeepWorkspaces() {
	ws := a.workspaceKey()
	updateKeepRegistry(func(r *keepRegistry) {
		var keepL []string
		seen := map[string]bool{}
		for _, w := range append(append([]string{}, r.Workspaces...), ws) {
			if seen[w] {
				continue
			}
			if _, err := os.Stat(filepath.Join(w, "agentctl.yaml")); err != nil && w != ws {
				continue // the folder is gone
			}
			seen[w] = true
			keepL = append(keepL, w)
		}
		r.Workspaces = keepL
	})
}

// AdoptKeepWishes takes over the wishes of this workspace after its folder was
// moved on the same machine: a wish names the machine (host and machine id) and
// the workspace path, and only the path differs. A copy is not a move: while the
// old folder still holds a workspace, or cannot be looked at, its wishes stay
// with it, so an agent never runs twice. It returns how many it took.
func (a *App) AdoptKeepWishes() int {
	ents, err := os.ReadDir(a.keepDir())
	if err != nil {
		return 0
	}
	n, now := 0, keepIdent(a.workspaceKey())
	for _, e := range ents {
		id := strings.TrimSuffix(e.Name(), ".json")
		if id == e.Name() {
			continue
		}
		f := a.readKeep(id)
		if f == nil || !f.Want || f.Host == now || !sameMachine(f.Host, now) || !workspaceMoved(f.Host, now) {
			continue
		}
		_ = a.updateKeep(id, func(f *keepFile) *keepFile {
			if f == nil || !f.Want || !sameMachine(f.Host, now) || !workspaceMoved(f.Host, now) {
				return nil
			}
			f.Host = now
			n++
			return f
		})
	}
	if n > 0 {
		a.registerKeepWorkspace()
	}
	return n
}

// workspaceMoved is whether the workspace of identity old is no longer in its
// folder, or that folder is the one of identity now under another name (a link).
func workspaceMoved(old, now string) bool {
	dir := func(s string) string { return s[strings.LastIndex(s, "|")+1:] }
	if dir(old) == "" {
		return false
	}
	of, err := os.Stat(filepath.Join(dir(old), "agentctl.yaml"))
	if err != nil {
		return errors.Is(err, os.ErrNotExist)
	}
	nf, err := os.Stat(filepath.Join(dir(now), "agentctl.yaml"))
	return err == nil && os.SameFile(of, nf)
}

// sameMachine is whether two identities differ only in the workspace path.
func sameMachine(x, y string) bool {
	cut := func(s string) string {
		if i := strings.LastIndex(s, "|"); i >= 0 {
			return s[:i]
		}
		return s
	}
	return cut(x) == cut(y)
}

// KeepWorkspaces are the workspaces registered on this machine.
func KeepWorkspaces() []string { return readKeepRegistry().Workspaces }

// keepWishes lists the ids and names of agents this machine should run
// (read from the wish files, so it needs no workspace key).
func keepWishes(wsDir string) map[string]string {
	out := map[string]string{}
	ents, err := os.ReadDir(filepath.Join(wsDir, ".agentctl", "keep"))
	if err != nil {
		return out
	}
	for _, e := range ents {
		n := e.Name()
		if !strings.HasSuffix(n, ".json") {
			continue
		}
		var f keepFile
		good := false
		for _, suffix := range []string{"", ".bak"} { // the last good copy when the file is damaged
			b, err := os.ReadFile(filepath.Join(wsDir, ".agentctl", "keep", n+suffix))
			if err == nil && len(b) <= keepFileMax && json.Unmarshal(b, &f) == nil {
				good = true
				break
			}
		}
		if good && f.Want && f.Host == keepIdent(wsDir) {
			out[strings.TrimSuffix(n, ".json")] = f.Name
		}
	}
	return out
}

// KeepWatch is one round of the boot service: for each workspace registered on
// this machine, make sure the agents that should run have a host process (which
// restarts them). A workspace whose key cannot be read is not given up on: each
// agent's wish file says why, and the next round tries again. It returns one
// line per problem, for the log.
func KeepWatch(ctx context.Context, open func(dir string) (*App, error)) []string {
	var problems []string
	_ = os.Remove(problemFile()) // this round is proof that a program was found
	for _, dir := range KeepWorkspaces() {
		wishes := keepWishes(dir)
		if len(wishes) == 0 {
			continue
		}
		a, err := open(dir)
		if err != nil {
			msg := keep.WorkspaceKeyFailure(oneLine(err.Error(), 120))
			problems = append(problems, dir+": "+msg.Text)
			markKeepBlocked(dir, wishes, "workspace key not available at boot: "+oneLine(err.Error(), 120)+"; run `agentctl agent start NAME` once it is, or fix the key (restarts are tried again every few minutes)")
			continue
		}
		clearKeepBlocked(dir, wishes)
		a.Ctx = ctx
		st, err := a.Load()
		if err != nil {
			problems = append(problems, dir+": "+err.Error())
			continue
		}
		for _, ag := range st.Agents {
			if _, ok := wishes[ag.ID]; ok && a.keepWanted(ag) {
				a.EnsureRenewal(ag)
			}
		}
	}
	return problems
}

// markKeepBlocked and clearKeepBlocked work without the workspace key, but under
// the file's own lock like every other change, so they cannot undo a stop.
func markKeepBlocked(dir string, wishes map[string]string, msg string) {
	for id, name := range wishes {
		setKeepBlocked(dir, id, strings.ReplaceAll(msg, "NAME", name))
	}
}

func clearKeepBlocked(dir string, wishes map[string]string) {
	for id := range wishes {
		setKeepBlocked(dir, id, "")
	}
}

func setKeepBlocked(dir, id, msg string) {
	a := &App{WS: &workspace.Workspace{Dir: dir}}
	_ = a.updateKeep(id, func(f *keepFile) *keepFile {
		if f == nil || f.Blocked == msg {
			return nil
		}
		f.Blocked = msg
		return f
	})
}
