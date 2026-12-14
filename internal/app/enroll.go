package app

import (
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"time"

	"github.com/Enforc3rr/agentctl/internal/control"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/workspace"
)

// Join-token lifetime limits.
const (
	DefaultJoinTTL = 15 * time.Minute
	MaxJoinTTL     = 24 * time.Hour
)

// Enrolment is what `agentctl agent enroll` prints.
type Enrolment struct {
	Agent       string    `json:"agent"`
	URL         string    `json:"url"`
	Token       string    `json:"token"`
	Fingerprint string    `json:"ca_sha256"`
	Expires     time.Time `json:"expires"`
	Command     string    `json:"command"`
}

// joinURL is the URL the remote machine dials: override, else the first
// control.tls_hosts entry (or the listen host, if it names one machine) with
// the listen port.
func (a *App) joinURL(override string) (string, error) {
	cc := a.WS.LiveControl()
	if override != "" {
		ep, err := control.ParseURL(override)
		if err != nil || !ep.TLS {
			return "", fmt.Errorf("--url must be tls://host[:port], got %q", override)
		}
		return override, nil
	}
	port := control.ListenPort(cc.Listen)
	host := ""
	if len(cc.TLSHosts) > 0 {
		host = cc.TLSHosts[0]
	} else if h, _, err := net.SplitHostPort(cc.Listen); err == nil && h != "" && !control.Unspecified(cc.Listen) {
		host = h
	}
	if host == "" {
		return "", errors.New("cannot tell which name the remote machine should dial: pass --url tls://HOST:PORT, or set `agentctl config set control.tls_hosts '[HOST]'` (that name also goes into the server certificate)")
	}
	return "tls://" + net.JoinHostPort(host, fmt.Sprint(port)), nil
}

// ShellQuote quotes s for a POSIX shell only if it needs it.
func ShellQuote(s string) string {
	if strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789:/._-") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// Enroll issues a one-time join token for a remote agent. It replaces any
// earlier unused join token of the agent and audits agent.enroll (never the
// token). Under the workspace lock, then the control lock, like stop and
// revoke.
func (a *App) Enroll(ref string, ttl time.Duration, urlOverride string, force bool) (*Enrolment, error) {
	if ttl == 0 {
		ttl = DefaultJoinTTL
	}
	if ttl < 0 || ttl > MaxJoinTTL {
		return nil, fmt.Errorf("--ttl must be between 1s and %s", MaxJoinTTL)
	}
	st, err := a.Load()
	if err != nil {
		return nil, err
	}
	ag, err := st.Agent(ref)
	if err != nil {
		return nil, err
	}
	if ag.Runtime.Type != "remote" {
		return nil, fmt.Errorf("%s has runtime %q: only remote agents are enrolled (create one with `agentctl agent create NAME --runtime remote`)", ag.Name, ag.Runtime.Type)
	}
	if !force && a.ControlTokens().Has(ag.ID) {
		return nil, fmt.Errorf("%s already has a control token, and a join replaces it: the agent that holds it is cut off. Pass --force if that is what you want (to cut access without a new join, use `agentctl agent revoke`)", ag.Name)
	}
	if control.ListenPort(a.WS.LiveControl().Listen) == 0 {
		return nil, errors.New("no network listener is configured on this machine: run `agentctl config set control.listen :7443` and restart `agentctl serve` (see docs/remote-agents.md)")
	}
	url, err := a.joinURL(urlOverride)
	if err != nil {
		return nil, err
	}
	pem, err := a.ControlCAPEM("")
	if err != nil {
		return nil, err
	}
	cas, err := control.ParseCerts(pem)
	if err != nil || len(cas) == 0 {
		return nil, errors.New("could not read the CA certificate")
	}
	fp := control.Fingerprint(cas[0])
	if ep, err := control.ParseURL(url); err == nil && a.WS.LiveControl().TLSCert == "" {
		if sans := a.CertStore().SANs(); !hasName(sans, ep.Host) {
			a.notice("warning: the server certificate has no name " + ep.Host + ", so the join will fail the certificate check. Add it: `agentctl config set control.tls_hosts '[" + ep.Host + "]'` and restart `agentctl serve`.")
		}
	}
	tok, err := control.NewToken()
	if err != nil {
		return nil, err
	}
	expires := a.now().Add(ttl).UTC()
	err = a.WS.Update(func(st *model.State) error {
		cur, err := st.Agent(ag.ID)
		if err != nil {
			return err
		}
		if err := a.ControlTokens().Do(func(x *control.Tx) error {
			x.SetJoin(cur.ID, tok, expires)
			return nil
		}); err != nil {
			return err
		}
		st.Log(a.Actor(), "agent.enroll", cur.Name, "one-time join token, valid "+ttl.String()+" (until "+expires.Format(time.RFC3339)+"); any earlier unused join token is void")
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &Enrolment{
		Agent: ag.Name, URL: url, Token: tok, Fingerprint: fp, Expires: expires,
		Command: fmt.Sprintf("AGENTCTL_JOIN_TOKEN=%s agentctl join %s --ca-sha256 %s", tok, ShellQuote(url), fp),
	}, nil
}

func hasName(sans []string, host string) bool {
	for _, s := range sans {
		if strings.EqualFold(s, host) {
			return true
		}
	}
	return false
}

// RevokeAgent removes an agent's control token, old tokens and join token,
// whatever its runtime, and its heartbeat, and audits agent.revoke. A process
// that still holds the token is refused from its next request on. A running
// local agent is not stopped.
func (a *App) RevokeAgent(ref string) error {
	return a.WS.Update(func(st *model.State) error {
		ag, err := st.Agent(ref)
		if err != nil {
			return err
		}
		had := a.ControlTokens().Has(ag.ID)
		if err := a.ControlTokens().Remove(ag.ID); err != nil {
			return fmt.Errorf("could not revoke the control token: %w", err)
		}
		a.clearHeartbeat(ag.ID)
		if ag.Runtime.Type == "remote" {
			ag.Status = model.StatusStopped
		}
		detail := "control token and join token removed"
		if !had {
			detail = "no control token was active; any join token removed"
		}
		st.Log(a.Actor(), "agent.revoke", ag.Name, detail)
		return nil
	})
}

// JoinCheck is the check inside the join transaction: the agent must still
// exist and be remote. It returns the agent's name.
func (a *App) JoinCheck(agentID string) (string, error) {
	st, err := a.Load()
	if err != nil {
		return "", err
	}
	ag, err := st.Agent(agentID)
	if err != nil {
		return "", err
	}
	if ag.Runtime.Type != "remote" {
		return "", errors.New("not a remote agent")
	}
	return ag.Name, nil
}

// RecordJoin writes the agent.join audit entry: where the join came from
// and whether it replaced an existing control token. Like RecordFirstClockIn
// it re-opens the workspace first, because serve runs for days.
func (a *App) RecordJoin(agentID, name, from string, replaced bool) error {
	ws, err := workspace.Open(a.WS.Dir)
	if err != nil {
		return err
	}
	ws.OnWarn = func(m string) { fmt.Fprintln(os.Stderr, m) }
	return ws.Update(func(st *model.State) error {
		ag, err := st.Agent(agentID)
		if err != nil {
			return err
		}
		detail := "joined from " + from
		if replaced {
			detail += "; replaced the agent's existing control token (the old one no longer works)"
		}
		st.Log("agent:"+ag.Name, "agent.join", ag.Name, detail)
		return nil
	})
}
