package app

import (
	"path/filepath"
	"time"

	"github.com/Enforc3rr/agentctl/internal/control"
	"github.com/Enforc3rr/agentctl/internal/model"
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
// It takes the same state lock as every other write, so it is safe to call
// from the long-running serve process.
func (a *App) RecordFirstClockIn(agentID string) error {
	return a.WS.Update(func(st *model.State) error {
		ag, err := st.Agent(agentID)
		if err != nil {
			return err
		}
		st.Log("agent:"+ag.Name, "agent.clockin", ag.Name, "first heartbeat")
		return nil
	})
}
