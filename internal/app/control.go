package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Enforc3rr/agentctl/internal/control"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/runtime"
	"github.com/Enforc3rr/agentctl/internal/workspace"
)

// ControlSocket is where `agentctl serve` listens (per machine, not shared).
func (a *App) ControlSocket() string { return a.WS.LocalPath("control.sock") }

// ControlTokens is the per-machine store of token hashes.
func (a *App) ControlTokens() *control.Tokens {
	return &control.Tokens{
		Path: a.WS.LocalPath("control-tokens.json"),
		Lock: func() (func(), error) { return a.WS.LocalLock("control.lock") },
		Now:  a.now,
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
	return unlock, nil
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

func (a *App) clearHeartbeat(agentID string) {
	if err := a.HeartbeatStore().Remove(agentID); err != nil {
		fmt.Fprintf(os.Stderr, "warning: could not clear the heartbeat of %s: %v\n", agentID, err)
	}
}

// issueControlToken mints a token for a local agent, writes it into the
// agent's credentials folder and records only its hash. It returns the env
// vars to give the agent. Docker agents get none yet: the socket is not
// reachable from a container (see docs/clock-in.md).
func (a *App) issueControlToken(ag *model.Agent, credDir string) (map[string]string, error) {
	if ag.Runtime.Type != "local" && ag.Runtime.Type != "" {
		return nil, nil
	}
	sock := a.ControlSocket()
	if control.CheckSocketPath(sock) != nil {
		return nil, nil // path too long for a socket: starting still works, `agentctl serve` explains
	}
	tok, err := control.NewToken()
	if err != nil {
		return nil, err
	}
	// File first, then the hash, under the control lock that rotation, stop
	// and revoke also take: no other writer can interleave between the two.
	tokFile := filepath.Join(credDir, control.TokenFile)
	err = a.ControlTokens().Do(func(x *control.Tx) error {
		if err := control.WriteFileAtomic(tokFile, []byte(tok+"\n"), 0o600); err != nil {
			return err
		}
		x.Set(ag.ID, tok)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return map[string]string{
		"AGENTCTL_AGENT_TOKEN": tok,
		control.TokenFileEnv:   tokFile,
		"AGENTCTL_CONTROL_URL": control.URL(sock),
	}, nil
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
		if h, ok := hbs[ag.ID]; ok && ag.Status == model.StatusRunning {
			out[ag.ID] = control.Describe(h, now, iv)
		}
	}
	return out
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
		if err != nil || (cur.Runtime.Type != "local" && cur.Runtime.Type != "") {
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
		if err := control.WriteFileAtomic(tokFile, []byte(tok+"\n"), 0o600); err != nil {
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
			st.Log(a.Actor(), "agent.token.rotate", n, "old token valid for "+grace.String())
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
