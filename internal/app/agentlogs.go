package app

import (
	"bytes"

	"github.com/Enforc3rr/agentctl/internal/runtime"
)

// AgentLogs returns the tail (at most max bytes) of the agent's output.
func (a *App) AgentLogs(ref string, max int) (string, error) {
	st, err := a.Load()
	if err != nil {
		return "", err
	}
	ag, err := st.Agent(ref)
	if err != nil {
		return "", err
	}
	rt, err := runtime.Get(ag.Runtime.Type)
	if err != nil {
		return "", err
	}
	dir, err := a.WS.AgentDir(ag.ID)
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	if err := rt.Logs(ag, dir, &buf); err != nil {
		return "", err
	}
	b := buf.Bytes()
	if max > 0 && len(b) > max {
		b = b[len(b)-max:]
	}
	return string(b), nil
}
