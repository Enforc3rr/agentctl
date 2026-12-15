package app

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/Enforc3rr/agentctl/internal/control"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/workspace"
)

// Credentials for remote agents over the control channel (plan 0029).

const (
	// CredsLimit is how many issuances one agent may ask for per CredsWindow.
	CredsLimit  = 10
	CredsWindow = 10 * time.Minute
)

// credsAuditWait is how long the audit write waits for the workspace lock
// before the request fails with a retryable error.
var credsAuditWait = 2 * time.Second

// credsGate is the per-agent rate limit and single flight. It lives in
// memory: it protects the audit log and the cloud APIs, not a secret.
type credsGate struct {
	mu      sync.Mutex
	hits    map[string][]time.Time
	flying  map[string]bool
	limited map[string]time.Time // when the refusal was last audited
}

// enter takes a slot for agent. It returns the wait until the next free slot
// when the agent is over its limit, and whether this refusal should be
// audited (the first one per window).
func (g *credsGate) enter(agent string, now time.Time) (ok bool, retry time.Duration, audit bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.hits == nil {
		g.hits, g.flying, g.limited = map[string][]time.Time{}, map[string]bool{}, map[string]time.Time{}
	}
	keep := g.hits[agent][:0]
	for _, t := range g.hits[agent] {
		if now.Sub(t) < CredsWindow {
			keep = append(keep, t)
		}
	}
	g.hits[agent] = keep
	if len(keep) == 0 && !g.flying[agent] {
		delete(g.hits, agent) // forget idle agents
		delete(g.limited, agent)
	}
	if len(keep) >= CredsLimit {
		retry = CredsWindow - now.Sub(keep[0])
		if last, seen := g.limited[agent]; !seen || now.Sub(last) >= CredsWindow {
			g.limited[agent] = now
			audit = true
		}
		return false, retry, audit
	}
	if g.flying[agent] {
		return false, time.Second, false
	}
	g.flying[agent] = true
	g.hits[agent] = append(keep, now)
	return true, 0, false
}

// refund gives back the slot taken at now (the request did not issue).
func (g *credsGate) refund(agent string, now time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	h := g.hits[agent]
	for i := len(h) - 1; i >= 0; i-- {
		if h[i].Equal(now) {
			g.hits[agent] = append(h[:i], h[i+1:]...)
			return
		}
	}
}

func (g *credsGate) leave(agent string) {
	g.mu.Lock()
	delete(g.flying, agent)
	g.mu.Unlock()
}

// RegisterCreds makes srv answer "creds" requests.
func (a *App) RegisterCreds(srv *control.Server) {
	srv.Handlers["creds"] = a.IssueForControl
}

// IssueForControl answers a "creds" request. The agent is the one the token
// belongs to; the request cannot name another. Credentials are minted by the
// same code as for local agents, and are answered only after the audit entry
// is written.
func (a *App) IssueForControl(agentID string, req *control.Request) control.Response {
	now := a.now()
	ok, retry, audit := a.creds.enter(agentID, now)
	if !ok {
		if audit {
			_ = a.auditCreds(agentID, "creds.limited", "more than "+fmt.Sprint(CredsLimit)+" issuances in "+CredsWindow.String()+"; refused until a slot frees up; from "+req.Remote)
		}
		return control.Response{Error: fmt.Sprintf("%s: retry in %ds", control.ErrRateLimited, int(retry.Seconds())+1)}
	}
	defer a.creds.leave(agentID)
	// A request that issues nothing gives its slot back, so refusals and
	// retryable failures cannot starve the agent's allowance.
	issued := false
	defer func() {
		if !issued {
			a.creds.refund(agentID, now)
		}
	}()
	if req.Superseded {
		return control.Response{Error: "unauthorized: token rotated, use the new token"}
	}

	st, err := a.Load()
	if err != nil {
		return control.Response{Error: "could not issue credentials"}
	}
	ag, err := st.Agent(agentID)
	if err != nil {
		return control.Response{Error: "unknown agent"}
	}
	if ag.Runtime.Type != "remote" {
		return control.Response{Error: "credentials over the control channel are only for remote agents; local and Docker agents read the files agentctl writes"}
	}
	_, is, err := a.IssueCredentials(agentID, req.Module)
	if err != nil {
		return control.Response{Error: "could not issue credentials"}
	}
	// A revoke that landed while we were minting wins.
	if id, ok := a.ControlTokens().Verify(req.Token); !ok || id != agentID {
		return control.Response{Error: control.ErrUnauthorized.Error()}
	}
	detail := fmt.Sprintf("from %s", req.Remote)
	if req.Module != "" {
		detail += "; module " + req.Module
	}
	for _, r := range is.Roles {
		detail += fmt.Sprintf("; %s/%s", r.Module, r.Role)
		if r.Expires != nil {
			detail += " until " + r.Expires.UTC().Format(time.RFC3339)
		}
	}
	if len(is.Roles) == 0 && len(is.FailedRoles) == 0 {
		detail += "; no bindings"
	}
	if len(is.Errors) > 0 {
		detail += "; failed: " + clip(strings.Join(is.Errors, " | "), 400)
	}
	if err := a.auditCreds(agentID, "creds.issue", detail); err != nil {
		return control.Response{Error: "could not record the issuance, so none was made: try again shortly"}
	}
	issued = true
	c := &control.Creds{Env: is.Env, Files: is.Files, Expires: is.Expires, Failed: is.FailedRoles}
	if is.Expires != nil {
		c.TTLSeconds = int64(is.Expires.Sub(now).Seconds())
	}
	for _, r := range is.Roles {
		c.Roles = append(c.Roles, control.CredRole{Module: r.Module, Role: r.Role, Expires: r.Expires})
	}
	return control.Response{OK: true, Creds: c}
}

func clip(s string, n int) string {
	if len(s) > n {
		return s[:n] + "..."
	}
	return s
}

// auditCreds writes one audit entry, re-opening the workspace first like
// RecordJoin does (serve runs for days).
func (a *App) auditCreds(agentID, action, detail string) error {
	if a.credsAudit != nil {
		return a.credsAudit(agentID, action, detail)
	}
	ws, err := workspace.Open(a.WS.Dir)
	if err != nil {
		return err
	}
	ws.OnWarn = func(m string) { fmt.Fprintln(os.Stderr, m) }
	return ws.UpdateWithin(credsAuditWait, func(st *model.State) error {
		ag, err := st.Agent(agentID)
		if err != nil {
			return err
		}
		st.Log("agent:"+ag.Name, action, ag.Name, detail)
		return nil
	})
}
