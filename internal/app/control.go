package app

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strconv"
	"strings"
	"time"

	"github.com/Enforc3rr/agentctl/internal/control"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/runtime"
	"github.com/Enforc3rr/agentctl/internal/safefs"
	"github.com/Enforc3rr/agentctl/internal/workspace"
)

// ControlSocket is where `agentctl serve` listens (per machine, not shared).
func (a *App) ControlSocket() string { return a.WS.LocalPath("control.sock") }

// ControlTokens is the per-machine store of token hashes.
func (a *App) ControlTokens() *control.Tokens {
	return &control.Tokens{
		Path:       a.WS.LocalPath("control-tokens.json"),
		PendingDir: a.WS.LocalPath("rotations"),
		Lock:       func() (func(), error) { return a.WS.LocalLock("control.lock") },
		Now:        a.now,
	}
}

func (a *App) now() time.Time {
	if a.Clock != nil {
		return a.Clock()
	}
	return time.Now()
}

// HeartbeatStore is the per-machine store of last heartbeats.
func (a *App) HeartbeatStore() *control.Store {
	return &control.Store{
		Path: a.WS.LocalPath("heartbeats.json"),
		Now:  a.now,
		Lock: func() (func(), error) { return a.WS.LocalLock("control.lock") },
		Keep: func() map[string]bool {
			st, err := a.Load()
			if err != nil {
				return nil
			}
			keep := map[string]bool{}
			for _, ag := range st.Agents {
				keep[ag.ID] = true
			}
			return keep
		},
	}
}

// ServeLock is held by `agentctl serve` for its whole life; it fails at once
// if another serve holds it.
func (a *App) ServeLock() (func(), error) {
	unlock, ok, err := a.WS.TryLocalLock("serve.lock")
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errors.New("another `agentctl serve` is already running for this workspace")
	}
	// The pid is for status displays only; the lock is the truth.
	pidFile := a.WS.LocalPath(servePIDFile)
	// pid and start time, so a reused pid is not taken for the server.
	_ = os.WriteFile(pidFile, []byte(strconv.Itoa(os.Getpid())+" "+procStart(os.Getpid())+"\n"), 0o600)
	return func() {
		_ = os.Remove(pidFile)
		unlock()
	}, nil
}

// revokeControl removes an agent's token and heartbeat. Failures are
// reported on stderr: the credentials are gone either way, but a token that
// could not be revoked stays valid until the next start.
func (a *App) revokeControl(agentID string) {
	if err := a.ControlTokens().Remove(agentID); err != nil {
		fmt.Fprintf(os.Stderr, "warning: could not revoke the control token of %s: %v\n", agentID, err)
	}
	a.clearHeartbeat(agentID)
}

// wipeCredentials removes an agent's credentials folder and revokes its
// token as one step under the control lock that RotateToken, start and revoke
// also take. Without the lock a rotation could write a new token file into the
// folder while it is being removed and leave a (revoked) token file behind.
// Failures are reported on stderr, like revokeControl.
func (a *App) wipeCredentials(agentID string) {
	err := a.ControlTokens().Do(func(x *control.Tx) error {
		// through safefs: the agent folder is the agent's, a link in it must
		// not lead the removal out of it
		var err error
		if d, derr := safefs.Open(a.WS.LocalPath("agents", agentID)); derr == nil {
			err = d.RemoveAll("credentials")
			d.Close()
		} else if !errors.Is(derr, fs.ErrNotExist) {
			err = derr
		}
		x.Remove(agentID)
		a.endRenewalRun(agentID) // no renewal may write after this step
		return err
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: could not remove the credentials or revoke the control token of %s: %v\n", agentID, err)
	}
	a.clearHeartbeat(agentID)
}

func (a *App) clearHeartbeat(agentID string) {
	if err := a.HeartbeatStore().Remove(agentID); err != nil {
		fmt.Fprintf(os.Stderr, "warning: could not clear the heartbeat of %s: %v\n", agentID, err)
	}
}

// CertStore is the TLS certificate store of the network listener, in
// .agentctl/tls. extraHosts (from --tls-host) join control.tls_hosts.
func (a *App) CertStore(extraHosts ...string) *control.CertStore {
	hosts := append(append([]string{}, a.WS.LiveControl().TLSHosts...), extraHosts...)
	return &control.CertStore{
		Dir:   a.WS.LocalPath("tls"),
		Hosts: hosts,
		Now:   a.now,
		Lock:  func() (func(), error) { return a.WS.LocalLock("tls.lock") },
	}
}

// ControlCAPEM is the CA certificate clients pin: override if given, else the
// CA of the configured bring-your-own certificate (control.tls_ca), else the
// generated CA (created if missing).
func (a *App) ControlCAPEM(override string) ([]byte, error) {
	file := override
	if cc := a.WS.LiveControl(); file == "" && cc.TLSCert != "" {
		if cc.TLSCA == "" {
			return nil, errors.New("control.tls_cert is set without control.tls_ca: set the CA that signed it")
		}
		file = cc.TLSCA
	}
	if file != "" {
		b, err := os.ReadFile(file)
		if err != nil {
			return nil, fmt.Errorf("read CA: %w", err)
		}
		if _, err := control.ParseCerts(b); err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		return b, nil
	}
	cs := a.CertStore()
	if _, err := cs.EnsureCA(); err != nil {
		return nil, err
	}
	return cs.ReadCAPEM()
}

// dockerHost is the name a container uses for the host running serve.
const dockerHost = "host.docker.internal"

// issueControlToken mints a token for an agent, writes it into the agent's
// credentials folder and records only its hash. It returns the env vars to
// give the agent.
//
// Local agents use the Unix socket. Docker agents get a token only when the
// network listener is configured (control.listen): the token file and the CA
// certificate go into the credentials folder, which is mounted at
// /run/agentctl, and the env points at tls://host.docker.internal:PORT. The
// plain token is not put in a docker agent's env (docker inspect shows it).
// Without a listener a docker agent is unchanged, and the operator gets one hint.
func (a *App) issueControlToken(ag *model.Agent, credDir string) (map[string]string, error) {
	docker := ag.Runtime.Type == "docker"
	if !docker && ag.Runtime.Type != "local" && ag.Runtime.Type != "" {
		return nil, nil
	}
	var env map[string]string
	fileMode := os.FileMode(0o600)
	var caPEM []byte
	if docker {
		addr := a.WS.LiveControl().Listen
		port := control.ListenPort(addr)
		if port == 0 {
			a.notice("hint: this docker agent cannot clock in or chat. Set `agentctl config set control.listen :7443` to let docker agents reach `agentctl serve` over TLS (see docs/remote-agents.md).")
			return nil, nil
		}
		if control.LoopbackOnly(addr) && goruntime.GOOS == "linux" {
			a.notice("warning: control.listen is " + addr + ", which a container cannot reach on Linux; listen on :" + fmt.Sprint(port) + " (all interfaces, firewall it) or on the docker0 address")
		}
		if a.WS.IgnoredControl() {
			a.notice("warning: agentctl.yaml has a `control` section; it is ignored (opening a port is a per-machine decision: use `agentctl config set control.listen`)")
		}
		var err error
		if caPEM, err = a.ControlCAPEM(""); err != nil {
			return nil, err
		}
		// 0644, not 0600, like every other credential file of a docker agent:
		// the container may run as a different uid than the host user, and
		// the 0700 agent folder above already keeps other host users out.
		fileMode = 0o644
		env = map[string]string{
			"AGENTCTL_CONTROL_URL": fmt.Sprintf("tls://%s:%d", dockerHost, port),
			control.CAEnv:          runtime.ContainerCredDir + "/" + control.CAFile,
			control.TokenFileEnv:   runtime.ContainerCredDir + "/" + control.TokenFile,
		}
	} else {
		sock := a.ControlSocket()
		if control.CheckSocketPath(sock) != nil {
			return nil, nil // path too long for a socket: starting still works, `agentctl serve` explains
		}
		env = map[string]string{"AGENTCTL_CONTROL_URL": control.URL(sock)}
	}
	tok, err := control.NewToken()
	if err != nil {
		return nil, err
	}
	// File first, then the hash, under the control lock that rotation, stop
	// and revoke also take: no other writer can interleave between the two.
	tokFile := filepath.Join(credDir, control.TokenFile)
	err = a.ControlTokens().Do(func(x *control.Tx) error {
		if caPEM != nil {
			if err := control.WriteFileAtomic(filepath.Join(credDir, control.CAFile), caPEM, 0o644); err != nil {
				return err
			}
		}
		if err := control.WriteFileAtomic(tokFile, []byte(tok+"\n"), fileMode); err != nil {
			return err
		}
		x.Set(ag.ID, tok)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if !docker {
		env["AGENTCTL_AGENT_TOKEN"] = tok
		env[control.TokenFileEnv] = tokFile
	}
	return env, nil
}

func (a *App) notice(m string) {
	if a.Notice != nil {
		a.Notice(m)
	}
}

// Activity returns the clock-in activity of running agents that have sent a
// heartbeat, keyed by agent id. Read errors give an empty map.
func (a *App) Activity(st *model.State) map[string]control.Activity {
	out := map[string]control.Activity{}
	hbs, err := a.HeartbeatStore().All()
	if err != nil {
		return out
	}
	now, iv := time.Now(), a.WS.HeartbeatInterval()
	for _, ag := range st.Agents {
		if ag.Status != model.StatusRunning {
			continue
		}
		h, ok := hbs[ag.ID]
		if why := a.noContact(ag, h, ok, now, iv); why != "" {
			out[ag.ID] = control.Activity{NoContact: why}
		} else if ok {
			out[ag.ID] = control.Describe(h, now, iv)
		}
	}
	return out
}

// noContact is the reason a running managed agent has never clocked in since
// it started ("" when it has, or it is too early to say). The start time is
// when its control token was issued.
func (a *App) noContact(ag *model.Agent, h control.Heartbeat, hasHB bool, now time.Time, iv time.Duration) string {
	if ag.Managed == nil || (ag.Runtime.Type != "docker" && ag.Runtime.Type != "local") {
		return ""
	}
	fi, err := os.Stat(filepath.Join(a.agentDir(ag.ID), "credentials", control.TokenFile))
	if err != nil {
		return ""
	}
	start := fi.ModTime()
	wait := 3 * iv
	if wait < 90*time.Second {
		wait = 90 * time.Second
	}
	if now.Sub(start) < wait || (hasHB && h.Time.After(start)) {
		return ""
	}
	if ag.Runtime.Type == "docker" {
		if control.ListenPort(a.WS.LiveControl().Listen) == 0 {
			return "there is no network listener, so a container cannot clock in: run `agentctl config set control.listen ADDR`"
		}
		if r, ok := a.CachedReach(ag.Runtime.Image); ok {
			switch r.State {
			case ReachBlocked:
				return "this machine's firewall blocks containers from reaching agentctl (see `agentctl doctor`)"
			case ReachProblem, ReachNoServe:
				return r.Problem
			}
		}
	}
	if s := a.ServeState(); s.Mode == "off" {
		return "agentctl serve is not running, so the agent cannot clock in: start `agentctl serve`"
	}
	return "it has not clocked in since it started: see `agentctl agent logs " + ag.Name + "`"
}

// RecordFirstClockIn writes the audit entry for an agent's first heartbeat.
//
// serve runs for days, so it must not write the shared state from the
// workspace it opened at start: the recipient list in agentctl.yaml may have
// changed since, and saving would encrypt to the old one. The workspace is
// re-opened here, the way every CLI command opens it, so the config and the
// recipients-hash tripwire are current; Update then locks and reloads the
// state as for any other write.
func (a *App) RecordFirstClockIn(agentID string) error {
	ws, err := workspace.Open(a.WS.Dir)
	if err != nil {
		return err
	}
	ws.OnWarn = func(m string) { fmt.Fprintln(os.Stderr, m) }
	host, _ := os.Hostname()
	return ws.Update(func(st *model.State) error {
		ag, err := st.Agent(agentID)
		if err != nil {
			return err
		}
		st.Log("agent:"+ag.Name, "agent.clockin", ag.Name, "first heartbeat on "+host)
		return nil
	})
}

// RotateToken issues a new control token to a running local agent. The new
// token is in the agent's token file at once; the old one keeps working for
// grace (clock_in.token_grace if zero). It reports false, with no error, for
// an agent that has no token to rotate (stopped, or not a local runtime).
//
// Everything happens under the control lock that start, stop and revoke
// also take: the running check, the new token file (temp file, fsync,
// rename), then the hash. A failure before the hash changes leaves the old
// token current. rotated is true whenever the token file changed, even if
// the error says the hash could not be saved, so the caller audits it.
func (a *App) RotateToken(ag *model.Agent, grace time.Duration) (rotated bool, err error) {
	if grace <= 0 {
		grace = a.WS.LiveClockIn().GraceDuration()
	}
	tokFile := filepath.Join(a.WS.LocalPath("agents", ag.ID, "credentials"), control.TokenFile)
	err = a.ControlTokens().Do(func(x *control.Tx) error {
		st, err := a.Load()
		if err != nil {
			return err
		}
		cur, err := st.Agent(ag.ID)
		if err == nil && cur.Runtime.Type == "remote" {
			// The remote token file is not ours to write: serve hands the new
			// token out with the agent's next request.
			if !x.Has(cur.ID) {
				return nil
			}
			rotated = true
			return x.MarkRotate(cur.ID, grace)
		}
		if err != nil || (cur.Runtime.Type != "local" && cur.Runtime.Type != "" && cur.Runtime.Type != "docker") {
			return nil
		}
		rt, err := runtime.Get(cur.Runtime.Type)
		if err != nil {
			return err
		}
		if status, _ := rt.Status(cur); status != model.StatusRunning || !x.Has(cur.ID) {
			return nil // stopped: nothing to rotate, and no entry is created
		}
		if _, err := os.Stat(filepath.Dir(tokFile)); err != nil {
			return nil
		}
		tok, err := control.NewToken()
		if err != nil {
			return err
		}
		mode := os.FileMode(0o600)
		if cur.Runtime.Type == "docker" {
			mode = 0o644 // readable by a non-root container user
		}
		if err := control.WriteFileAtomic(tokFile, []byte(tok+"\n"), mode); err != nil {
			return fmt.Errorf("could not write the new token (the old one stays current): %w", err)
		}
		rotated = true
		if err := x.Rotate(cur.ID, tok, grace); err != nil {
			return err
		}
		return nil
	})
	return rotated, err
}

// auditRotations logs agent.token.rotate for each name in one update. The
// token is never part of the entry.
func (a *App) auditRotations(names []string, grace time.Duration) error {
	if len(names) == 0 {
		return nil
	}
	if grace <= 0 {
		grace = a.WS.LiveClockIn().GraceDuration()
	}
	return a.WS.Update(func(st *model.State) error {
		for _, n := range names {
			detail := "old token valid for " + grace.String()
			if ag, err := st.Agent(n); err == nil && ag.Runtime.Type == "remote" {
				detail = "queued: delivered with the agent's next request, then the old token is valid for " + grace.String()
			}
			st.Log(a.Actor(), "agent.token.rotate", n, detail)
		}
		return nil
	})
}

// RotateAgentToken rotates one agent's token by name and audits it. The
// bool is false when the agent has no token to rotate. When only the audit
// write fails the rotation stands: it returns (true, nil) and warns.
func (a *App) RotateAgentToken(ref string, grace time.Duration) (bool, error) {
	st, err := a.Load()
	if err != nil {
		return false, err
	}
	ag, err := st.Agent(ref)
	if err != nil {
		return false, err
	}
	rotated, rerr := a.RotateToken(ag, grace)
	if rotated {
		if aerr := a.auditRotations([]string{ag.Name}, grace); aerr != nil {
			fmt.Fprintf(os.Stderr, "warning: rotated the token of %s but could not write the audit entry: %v\n", ag.Name, aerr)
		}
	}
	return rotated, rerr
}

// silenceBackoff is how long CheckSilence waits after it could not save its
// episode file, so a broken disk does not repeat the work every tick.
const silenceBackoff = 5 * time.Minute

// recentAudit is how many of the newest audit entries are searched when a
// pending episode is resolved after a restart.
const recentAudit = 20

// CheckSilence logs agent.silent and agent.back for running agents that
// stopped or resumed clocking in, once per silence episode. Episodes are kept
// in .agentctl/silence.json so a serve restart does not repeat them: the file
// is written with the episode marked pending before the audit entry, and
// cleared after. A pending episode found later is settled by looking for the
// entry in the newest audit records, and is only logged again if absent.
//
// Like RecordFirstClockIn it re-opens the workspace before writing, so serve
// never encrypts the state to a stale recipient list; all agents go into
// one update. Silence is measured from the later of the last heartbeat and
// a.ServeStart, because nothing can clock in while serve is down.
func (a *App) CheckSilence() error {
	if a.now().Before(a.silenceRetry) {
		return nil
	}
	st, err := a.Load()
	if err != nil {
		return err
	}
	a.RefreshStatus(st)
	hbs, err := a.HeartbeatStore().All()
	if err != nil {
		return err
	}
	running := map[string]bool{}
	for _, ag := range st.Agents {
		running[ag.ID] = ag.Status == model.StatusRunning
	}
	store := &control.SilenceStore{Path: a.WS.LocalPath("silence.json")}
	open := store.Load()
	settlePending(st, open)
	ev, next := control.DetectSilence(hbs, running, open, a.now(), a.WS.LiveClockIn().IntervalDuration(), a.ServeStart)
	if len(ev) == 0 {
		if !sameEpisodes(open, next) {
			return a.saveEpisodes(store, next)
		}
		return nil
	}
	if err := a.saveEpisodes(store, next); err != nil {
		return err // nothing was logged, so nothing can repeat
	}
	ws, err := workspace.Open(a.WS.Dir)
	if err != nil {
		return err
	}
	ws.OnWarn = func(m string) { fmt.Fprintln(os.Stderr, m) }
	err = ws.Update(func(st *model.State) error {
		for _, e := range ev {
			ag, err := st.Agent(e.AgentID)
			if err != nil {
				continue // deleted meanwhile
			}
			if e.Back {
				st.Log("agentctl serve", "agent.back", ag.Name, "clocked in again after "+control.Age(e.Silent)+" of silence")
			} else {
				st.Log("agentctl serve", "agent.silent", ag.Name, "no heartbeat since "+e.Since.UTC().Format(time.RFC3339))
			}
		}
		return nil
	})
	if err != nil {
		return err // episodes stay pending; the next check settles or repeats them
	}
	done := map[string]control.Episode{}
	for id, ep := range next {
		switch ep.Pending {
		case control.PendingSilent:
			ep.Pending = ""
			done[id] = ep
		case control.PendingBack:
		default:
			done[id] = ep
		}
	}
	if err := store.Save(done); err != nil {
		fmt.Fprintf(os.Stderr, "warning: could not save silence.json (entries are marked pending and will not repeat): %v\n", err)
	}
	return nil
}

func (a *App) saveEpisodes(store *control.SilenceStore, m map[string]control.Episode) error {
	if err := store.Save(m); err != nil {
		a.silenceRetry = a.now().Add(silenceBackoff)
		return fmt.Errorf("could not save silence.json (backing off %s): %w", silenceBackoff, err)
	}
	return nil
}

func sameEpisodes(a, b map[string]control.Episode) bool {
	if len(a) != len(b) {
		return false
	}
	for id, x := range a {
		y, ok := b[id]
		if !ok || !x.Since.Equal(y.Since) || x.Pending != y.Pending {
			return false
		}
	}
	return true
}

// settlePending resolves episodes whose audit entry was not confirmed: if the
// entry is among the newest audit records it is done, otherwise a pending
// silent episode is dropped so it is detected and logged again.
func settlePending(st *model.State, open map[string]control.Episode) {
	recent := st.Audit
	if len(recent) > recentAudit {
		recent = recent[len(recent)-recentAudit:]
	}
	for id, ep := range open {
		if ep.Pending == "" {
			continue
		}
		ag, err := st.Agent(id)
		if err != nil {
			delete(open, id)
			continue
		}
		found := false
		for _, e := range recent {
			if e.Target != ag.Name {
				continue
			}
			if ep.Pending == control.PendingSilent && e.Action == "agent.silent" && strings.Contains(e.Detail, ep.Since.UTC().Format(time.RFC3339)) {
				found = true
			}
			if ep.Pending == control.PendingBack && e.Action == "agent.back" && e.Time.After(ep.Since) {
				found = true
			}
		}
		switch {
		case found && ep.Pending == control.PendingBack:
			delete(open, id)
		case found:
			ep.Pending = ""
			open[id] = ep
		case ep.Pending == control.PendingSilent:
			delete(open, id)
		}
	}
}
