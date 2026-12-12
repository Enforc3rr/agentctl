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
	}
}

// HeartbeatStore is the per-machine store of last heartbeats.
func (a *App) HeartbeatStore() *control.Store {
	return &control.Store{
		Path: a.WS.LocalPath("heartbeats.json"),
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
