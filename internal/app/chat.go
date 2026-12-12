package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/Enforc3rr/agentctl/internal/control"
)

// ChatStore is the per-machine store of conversations. serve keeps one for
// its life (its message cache lives in it); other processes use a fresh one
// only to delete files, under the same lock file.
func (a *App) ChatStore() *control.Chat {
	return &control.Chat{
		Dir:  a.WS.LocalPath("chat"),
		Lock: func() (func(), error) { return a.WS.LocalLock("chat.lock") },
	}
}

// OperatorTokenPath is where `agentctl serve` writes the operator token.
func (a *App) OperatorTokenPath() string { return a.WS.LocalPath(control.OperatorTokenFile) }

// ResolveAgentID turns an agent name or id into the id. serve calls it per
// request, so it re-reads the state and sees agents created after it started.
func (a *App) ResolveAgentID(ref string) (string, error) {
	st, err := a.Load()
	if err != nil {
		return "", errors.New("cannot read the agent list")
	}
	ag, err := st.Agent(ref)
	if err != nil {
		return "", err
	}
	return ag.ID, nil
}

// ErrServeDown is returned by ChatCall when serve is not running.
var ErrServeDown = errors.New("agentctl serve is not running for this workspace (start it with `agentctl serve`)")

// ChatCall sends an operator request to `agentctl serve`, adding the operator
// token. wait is how long the server may hold a long poll (the call allows a
// few seconds more).
func (a *App) ChatCall(ctx context.Context, req control.Request, wait time.Duration) (control.Response, error) {
	b, err := os.ReadFile(a.OperatorTokenPath())
	tok := strings.TrimSpace(string(b))
	if err != nil || tok == "" {
		return control.Response{}, ErrServeDown
	}
	sock := a.ControlSocket()
	if control.CheckSocketPath(sock) != nil {
		return control.Response{}, fmt.Errorf("the control socket path is too long: move the workspace to a shorter path")
	}
	req.Operator = tok
	if wait > 0 {
		req.Wait = wait.String()
	}
	resp, err := control.Do(ctx, control.URL(sock), req, wait+5*time.Second)
	if err != nil && errors.Is(err, control.ErrUnauthorized) {
		return resp, fmt.Errorf("%w: the operator token is stale (restart `agentctl serve`)", err)
	}
	if err != nil && strings.Contains(err.Error(), "cannot reach agentctl serve") {
		return resp, fmt.Errorf("%w (%v)", ErrServeDown, errors.Unwrap(err))
	}
	return resp, err
}
