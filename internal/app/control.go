package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/Enforc3rr/agentctl/internal/control"
	"github.com/Enforc3rr/agentctl/internal/model"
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
	if err := writeAtomic(filepath.Join(credDir, control.TokenFile), []byte(tok+"\n"), 0o600); err != nil {
		return nil, err
	}
	if err := a.ControlTokens().Set(ag.ID, tok); err != nil {
		return nil, err
	}
	return map[string]string{
		"AGENTCTL_AGENT_TOKEN": tok,
		control.TokenFileEnv:   filepath.Join(credDir, control.TokenFile),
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
// grace (control.DefaultGrace if zero). It returns false, with no error, for
// an agent that has no token to rotate (stopped, or not a local runtime).
func (a *App) RotateToken(ag *model.Agent, grace time.Duration) (bool, error) {
	if ag.Status != model.StatusRunning || (ag.Runtime.Type != "local" && ag.Runtime.Type != "") {
		return false, nil
	}
	if grace <= 0 {
		grace = control.DefaultGrace
	}
	tokFile := filepath.Join(a.WS.LocalPath("agents", ag.ID, "credentials"), control.TokenFile)
	if _, err := os.Stat(filepath.Dir(tokFile)); err != nil {
		return false, nil
	}
	tok, err := control.NewToken()
	if err != nil {
		return false, err
	}
	// Hash first, file second: if the file write fails the agent still holds
	// the old token, which stays valid for the grace period.
	if err := a.ControlTokens().Rotate(ag.ID, tok, grace); err != nil {
		return false, err
	}
	if err := writeAtomic(tokFile, []byte(tok+"\n"), 0o600); err != nil {
		return false, fmt.Errorf("new token issued but not written (the old one works for %s): %w", grace, err)
	}
	return true, nil
}

// auditRotations logs agent.token.rotate for each name in one update. The
// token is never part of the entry.
func (a *App) auditRotations(names []string, grace time.Duration) error {
	if len(names) == 0 {
		return nil
	}
	if grace <= 0 {
		grace = control.DefaultGrace
	}
	return a.WS.Update(func(st *model.State) error {
		for _, n := range names {
			st.Log(a.Actor(), "agent.token.rotate", n, "old token valid for "+grace.String())
		}
		return nil
	})
}

// RotateAgentToken rotates one agent's token by name and audits it. The
// bool is false when the agent has no token to rotate.
func (a *App) RotateAgentToken(ref string, grace time.Duration) (bool, error) {
	st, err := a.Load()
	if err != nil {
		return false, err
	}
	ag, err := st.Agent(ref)
	if err != nil {
		return false, err
	}
	a.RefreshStatus(st)
	ok, err := a.RotateToken(ag, grace)
	if err != nil || !ok {
		return false, err
	}
	return true, a.auditRotations([]string{ag.Name}, grace)
}

// CheckSilence logs agent.silent and agent.back for running agents that
// stopped or resumed clocking in, once per silence episode. Episodes are kept
// in .agentctl/silence.json so a serve restart does not repeat them.
//
// Like RecordFirstClockIn it re-opens the workspace before writing, so serve
// never encrypts the state to a stale recipient list; all agents go into
// one update.
func (a *App) CheckSilence() error {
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
	names := map[string]string{}
	for _, ag := range st.Agents {
		names[ag.ID] = ag.Name
		running[ag.ID] = ag.Status == model.StatusRunning
	}
	store := &control.SilenceStore{Path: a.WS.LocalPath("silence.json")}
	ev, next := control.DetectSilence(hbs, running, store.Load(), a.now(), a.WS.HeartbeatInterval())
	if len(ev) > 0 {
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
			return err // episodes unchanged: the next check retries
		}
	}
	return store.Save(next)
}
