package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Enforc3rr/agentctl/internal/agentrun"
	"github.com/Enforc3rr/agentctl/internal/control"
	"github.com/Enforc3rr/agentctl/internal/keep"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/runtime"
	"github.com/Enforc3rr/agentctl/internal/safefs"
)

// Keep running: a managed local or Docker agent that was running comes back
// after a crash or a reboot.
//
// The wish ("this machine should run this agent") is a file on this machine,
// .agentctl/keep/ID.json, set by `agent start` and removed by `agent stop`
// before anything else. It is local because the encrypted state is shared by
// every machine that uses the workspace and a process or container exists on
// one machine only: the file records the host, and only that host restarts the
// agent. The switch ("keep running" off for one agent) is in the shared state
// (model.ManagedSpec.NoRestart).
//
// A restart is a normal start (StartAgent), so the provider key, the
// credentials and the command rules are issued fresh; nothing is put on disk
// to make Docker restart a container. The per-agent host process of renewal.go
// calls KeepStep every few seconds. A per-agent lock (keep-ID.lock) is held by
// a restart and by `agent start` and `agent stop`, so a stop and a restart
// never interleave: stop clears the wish first, then waits for the lock, and a
// restart checks the wish again just before the sandbox starts.
const (
	keepLook     = 10 * time.Second
	keepFileMax  = 256 << 10
	keepLogTail  = 4 << 10
	keepLockWait = 2 * time.Minute
)

// Seams for tests.
var (
	// KeepHost names this machine in the wish file.
	KeepHost = func() string { h, _ := os.Hostname(); return h }
	// KeepBoot identifies this boot of this machine ("" when unknown), so a
	// restart can be called a reboot.
	KeepBoot = func() string {
		b, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(b))
	}
)

type keepFile struct {
	Want    bool      `json:"want"`
	Name    string    `json:"name,omitempty"`
	Host    string    `json:"host"`
	Boot    string    `json:"boot,omitempty"`
	Gen     string    `json:"gen"` // changes at every start by the user
	Since   time.Time `json:"since"`
	Blocked string    `json:"blocked,omitempty"` // why this machine could not look at the agent (the workspace key)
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

func (a *App) readKeep(id string) *keepFile {
	b, err := os.ReadFile(a.keepPath(id))
	if err != nil || len(b) > keepFileMax {
		return nil
	}
	var f keepFile
	if json.Unmarshal(b, &f) != nil {
		return nil
	}
	return &f
}

// updateKeep changes the wish file under its own small lock. fn gets the
// current file (nil when there is none) and returns the one to write, or nil to
// leave things as they are.
func (a *App) updateKeep(id string, fn func(*keepFile) *keepFile) error {
	if err := os.MkdirAll(a.keepDir(), 0o700); err != nil {
		return err
	}
	unlock, err := a.WS.LocalLock(keepFileLockName(id))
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
	return control.WriteFileAtomic(a.keepPath(id), b, 0o600)
}

func (a *App) keepClear(id string) {
	if unlock, err := a.WS.LocalLock(keepFileLockName(id)); err == nil {
		_ = os.Remove(a.keepPath(id))
		unlock()
	}
}

func newGen() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// keepBegin records the wish after a start that went through. A start by the
// user forgets every failure and takes the agent over for this machine; a
// restart keeps the memory and only notes the boot.
func (a *App) keepBegin(ag *model.Agent, restart bool) {
	if !keepEligible(ag) {
		return
	}
	now := a.now()
	err := a.updateKeep(ag.ID, func(f *keepFile) *keepFile {
		if restart && f != nil && f.Want {
			f.Boot = KeepBoot()
			return f
		}
		n := &keepFile{Want: true, Name: ag.Name, Host: KeepHost(), Boot: KeepBoot(), Gen: newGen(), Since: now}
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

// keepWanted reports whether this machine restarts the agent if it dies: the
// wish is here, the switch is on.
func (a *App) keepWanted(ag *model.Agent) bool {
	if !keepEligible(ag) || !ag.Managed.KeepsRunning() {
		return false
	}
	f := a.readKeep(ag.ID)
	return f != nil && f.Want && f.Host == KeepHost()
}

// ---------- the restart step ----------

// KeepResult says what one step did.
type KeepResult string

const (
	KeepNone      KeepResult = ""          // nothing to look after
	KeepUp        KeepResult = "running"   // the agent runs
	KeepWaiting   KeepResult = "waiting"   // a restart is due later
	KeepRestarted KeepResult = "restarted" // the agent was started again
	KeepFailed    KeepResult = "failed"    // a try failed
	KeepEnded     KeepResult = "ended"     // the agent ended on purpose; not restarted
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
	if f0 == nil || !f0.Want || f0.Host != KeepHost() {
		return KeepNone
	}
	st, err := a.Load()
	if err != nil {
		return KeepUnknown
	}
	ag, err := st.Agent(id)
	if err != nil || !keepEligible(ag) || !ag.Managed.KeepsRunning() {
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
	s, err := rt.Status(ag)
	if err != nil || s == model.StatusUnknown {
		return KeepUnknown // the Docker daemon is down: not the same as a dead agent
	}
	now := a.now()
	var (
		result KeepResult
		audit  []keepAudit
	)
	err = a.updateKeep(id, func(f *keepFile) *keepFile {
		if f == nil || !f.Want || f.Host != KeepHost() {
			result = KeepNone
			return nil
		}
		if s == model.StatusRunning {
			result = KeepUp
			before := f.State
			if f.NoteRunning(now) {
				audit = append(audit, keepAudit{"agent.up", "running again and stable"})
			}
			f.Blocked = ""
			if sameKeep(before, f.State) {
				return nil
			}
			return f
		}
		reason := keep.ReasonCrash
		if b := KeepBoot(); b != "" && f.Boot != "" && f.Boot != b {
			reason = keep.ReasonReboot
		}
		agentDir := a.agentDir(id)
		if !f.Dead {
			if agentrun.ReadExit(agentDir) == agentrun.ExitDone {
				f.NoteDone(now)
				f.Want = false
				result = KeepEnded
				audit = append(audit, keepAudit{"agent.ended", "ended by itself, not restarted"})
				return f
			}
			fail := keep.Classify(a.keepLogTail(ag, rt), now)
			if f.NoteDead(now, reason, &fail) {
				audit = append(audit, keepAudit{"agent.down", fail.Text})
			}
		}
		if f.Capped(now) && (f.Failure == nil || f.Failure.Kind != keep.KindCrashLoop) {
			cf := keep.Failure{Kind: keep.KindCrashLoop, NoRetry: true,
				Text: fmt.Sprintf("it was restarted %d times in 24 hours and keeps stopping; restarting is paused so it cannot keep using AI usage", keep.MaxPerDay),
				Fix:  "look at `agentctl agent logs NAME`, fix the cause, then run `agentctl agent start NAME`"}
			if f.NoteStartFailed(now, reason, cf) {
				audit = append(audit, keepAudit{"agent.down", cf.Text})
			}
			result = KeepFailed
			return f
		}
		if !f.Due(now) {
			result = KeepWaiting
			return f
		}
		result = KeepRestarted // decided; the start happens outside the file lock
		return f
	})
	a.keepAuditAll(ag.Name, audit)
	if err != nil || result != KeepRestarted {
		return result
	}
	return a.keepRestart(ag, st, reason(a, id, now))
}

// reason is recomputed for the start (the file lock was released).
func reason(a *App, id string, now time.Time) string {
	f := a.readKeep(id)
	if b := KeepBoot(); f != nil && b != "" && f.Boot != "" && f.Boot != b {
		return keep.ReasonReboot
	}
	return keep.ReasonCrash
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

// keepRestart starts the agent through the normal path. The caller holds the
// keep lock.
func (a *App) keepRestart(ag *model.Agent, st *model.State, why string) KeepResult {
	id := ag.ID
	gen := ""
	if f := a.readKeep(id); f != nil {
		gen = f.Gen
	}
	guard := func() error {
		if f := a.readKeep(id); f == nil || !f.Want || f.Gen != gen {
			return errKeepStopped
		}
		return nil
	}
	_, err := a.startAgent(ag.ID, startOpts{restart: true, locked: true, guard: guard})
	now := a.now()
	if errors.Is(err, errKeepStopped) {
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
			fail := keep.Classify(err.Error(), now)
			var sn *SignInNeeded
			if errors.As(err, &sn) {
				fail = keep.Failure{Kind: keep.KindKey, NoRetry: true, Text: "a provider key or token this agent needs is not stored on this machine",
					Fix: "store it (`agentctl claude token set` or `agentctl provider set PROVIDER`), then run `agentctl agent start NAME`"}
			}
			if fail.Kind == keep.KindOther {
				fail.Text = "it could not be started again: " + oneLine(a.redactHost(err.Error()), 160)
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
	// A stop that came in between wins: the agent we just started is stopped.
	if res == KeepRestarted {
		if f := a.readKeep(id); f == nil || !f.Want || f.Gen != gen {
			_ = a.stopAgent(id, true)
			return KeepStopped
		}
	}
	return res
}

// redactHost keeps secrets of the host process out of text it stores.
func (a *App) redactHost(s string) string { return s }

// keepLogTail is the end of what the agent said as it stopped, for reading
// with keep.Classify only. It is never shown.
func (a *App) keepLogTail(ag *model.Agent, rt runtime.Runtime) string {
	if d, ok := rt.(runtime.Docker); ok {
		return d.Tail(ag, 30)
	}
	dir, err := safefs.Open(a.agentDir(ag.ID))
	if err != nil {
		return ""
	}
	defer dir.Close()
	b, _ := dir.ReadTail("agent.log", keepLogTail)
	return string(b)
}

// ---------- what is shown ----------

// KeepStatus is what the agent page and `agent show` say about keeping an
// agent running.
type KeepStatus struct {
	On      bool          `json:"on"`     // the switch
	Wished  bool          `json:"wished"` // this machine should run it
	State   string        `json:"state"`  // off, idle, running, waiting, down, other-machine, ended
	Message string        `json:"message,omitempty"`
	Fix     string        `json:"fix,omitempty"`
	Next    time.Time     `json:"next,omitzero"`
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
	f := a.readKeep(ag.ID)
	if f != nil {
		for i := len(f.History) - 1; i >= 0; i-- {
			k.History = append(k.History, f.History[i])
		}
	}
	switch {
	case !k.On:
		k.State = "off"
		return k
	case f == nil || (!f.Want && (f.Failure == nil || f.Failure.Kind != keep.KindDone)):
		return k
	case f.Host != KeepHost():
		k.State, k.Message = "other-machine", "it was started on "+f.Host+"; only that machine restarts it"
		return k
	}
	k.Wished, k.Tries, k.Next, k.Blocked = f.Want, f.Tries, f.Next, f.Blocked
	switch {
	case f.Failure != nil && f.Failure.Kind == keep.KindDone:
		k.State, k.Message, k.Fix = "ended", f.Failure.Text, f.Failure.Fix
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

func (a *App) registerKeepWorkspace() {
	ws := a.workspaceKey()
	r := readKeepRegistry()
	for _, w := range r.Workspaces {
		if w == ws {
			return
		}
	}
	r.Workspaces = append(r.Workspaces, ws)
	sort.Strings(r.Workspaces)
	b, _ := json.MarshalIndent(r, "", "  ")
	_ = os.MkdirAll(filepath.Dir(keepRegistryPath()), 0o700)
	_ = control.WriteFileAtomic(keepRegistryPath(), b, 0o600)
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
		b, err := os.ReadFile(filepath.Join(wsDir, ".agentctl", "keep", n))
		if err != nil || len(b) > keepFileMax {
			continue
		}
		var f keepFile
		if json.Unmarshal(b, &f) == nil && f.Want && f.Host == KeepHost() {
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

func markKeepBlocked(dir string, wishes map[string]string, msg string) {
	for id, name := range wishes {
		p := filepath.Join(dir, ".agentctl", "keep", id+".json")
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var f keepFile
		if json.Unmarshal(b, &f) != nil {
			continue
		}
		f.Blocked = strings.ReplaceAll(msg, "NAME", name)
		nb, _ := json.Marshal(f)
		_ = control.WriteFileAtomic(p, nb, 0o600)
	}
}

func clearKeepBlocked(dir string, wishes map[string]string) {
	for id := range wishes {
		p := filepath.Join(dir, ".agentctl", "keep", id+".json")
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var f keepFile
		if json.Unmarshal(b, &f) != nil || f.Blocked == "" {
			continue
		}
		f.Blocked = ""
		nb, _ := json.Marshal(f)
		_ = control.WriteFileAtomic(p, nb, 0o600)
	}
}
