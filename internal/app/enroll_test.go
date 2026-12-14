package app

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Enforc3rr/agentctl/internal/control"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/runtime"
	"github.com/Enforc3rr/agentctl/internal/workspace"
)

func remoteApp(t *testing.T) *App {
	t.Helper()
	a := shortApp(t)
	if err := a.WS.UpdateControl(func(c *workspace.ControlConfig) error {
		c.Listen = ":7443"
		c.TLSHosts = []string{"hub.example.test"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.CreateAgent(CreateAgentOpts{Name: "rem", Runtime: model.Runtime{Type: "remote"}}); err != nil {
		t.Fatal(err)
	}
	return a
}

func TestRemoteRuntimeValidation(t *testing.T) {
	a := shortApp(t)
	_, err := a.CreateAgent(CreateAgentOpts{Name: "rem", Runtime: model.Runtime{Type: "remote"}})
	if err == nil || !strings.Contains(err.Error(), "control.listen") {
		t.Fatalf("created a remote agent without a listener: %v", err)
	}
	b := remoteApp(t)
	if _, err := b.CreateAgent(CreateAgentOpts{Name: "bad", Runtime: model.Runtime{Type: "remote", Image: "x"}}); err == nil {
		t.Fatal("image accepted for a remote agent")
	}
	for _, f := range []func() error{
		func() error { _, err := b.StartAgent("rem"); return err },
		func() error { return b.StopAgent("rem") },
	} {
		err := f()
		if err == nil || !strings.Contains(err.Error(), "agent enroll") || !strings.Contains(err.Error(), "agent revoke") {
			t.Fatalf("start/stop = %v", err)
		}
	}
	if _, err := runtime.Get("remote"); err != nil {
		t.Fatal(err)
	}
}

func TestEnrollJoinRevoke(t *testing.T) {
	a := remoteApp(t)
	e, err := a.Enroll("rem", 0, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if e.URL != "tls://hub.example.test:7443" || len(e.Token) != 64 || len(strings.Split(e.Fingerprint, ":")) != 32 {
		t.Fatalf("enrolment = %+v", e)
	}
	want := "AGENTCTL_JOIN_TOKEN=" + e.Token + " agentctl join tls://hub.example.test:7443 --ca-sha256 " + e.Fingerprint
	if e.Command != want {
		t.Fatalf("command = %q", e.Command)
	}
	ents := auditActions(t, a, "agent.enroll")
	if len(ents) != 1 || strings.Contains(ents[0].Detail, e.Token) || strings.Contains(ents[0].Target+ents[0].Actor, e.Token) {
		t.Fatalf("audit = %+v", ents)
	}
	if _, err := a.Enroll("rem", 0, "https://x", false); err == nil {
		t.Fatal("non-tls url accepted")
	}
	if _, err := a.Enroll("rem", 48*time.Hour, "", false); err == nil {
		t.Fatal("ttl over the maximum accepted")
	}
	e2, err := a.Enroll("rem", time.Hour, "tls://other.example:9000", false)
	if err != nil || e2.URL != "tls://other.example:9000" {
		t.Fatalf("e2 = %+v %v", e2, err)
	}
	// a new enrolment voids the earlier join token
	if _, _, _, _, err := a.ControlTokens().Join(e.Token, a.JoinCheck); !errors.Is(err, control.ErrBadJoin) {
		t.Fatalf("voided token: %v", err)
	}
	id, name, tok, replaced, err := a.ControlTokens().Join(e2.Token, a.JoinCheck)
	if err != nil || name != "rem" || replaced {
		t.Fatalf("join = %v %v %v", name, replaced, err)
	}
	if err := a.RecordJoin(id, name, "203.0.113.9:5555", replaced); err != nil {
		t.Fatal(err)
	}
	j := auditActions(t, a, "agent.join")
	if len(j) != 1 || !strings.Contains(j[0].Detail, "203.0.113.9:5555") || strings.Contains(j[0].Detail, tok) {
		t.Fatalf("join audit = %+v", j)
	}
	st, _ := a.Load()
	a.RefreshStatus(st)
	if ag, _ := st.Agent("rem"); ag.Status != model.StatusRunning {
		t.Fatalf("status after join = %s", ag.Status)
	}
	// joining again replaces and says so
	if _, err := a.Enroll("rem", 0, "", false); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("enrolling an agent that has a token without --force: %v", err)
	}
	e3, err := a.Enroll("rem", 0, "", true)
	if err != nil {
		t.Fatal(err)
	}
	_, _, tok2, replaced, err := a.ControlTokens().Join(e3.Token, a.JoinCheck)
	if err != nil || !replaced {
		t.Fatalf("rejoin: %v %v", replaced, err)
	}
	_ = a.RecordJoin(id, name, "198.51.100.1:1", replaced)
	if j := auditActions(t, a, "agent.join"); !strings.Contains(j[1].Detail, "replaced") {
		t.Fatalf("second join audit = %q", j[1].Detail)
	}
	if _, ok := a.ControlTokens().Verify(tok); ok {
		t.Fatal("replaced token still works")
	}
	// rotation is queued, not written
	if ok, err := a.RotateAgentToken("rem", 0); err != nil || !ok {
		t.Fatalf("rotate: %v %v", ok, err)
	}
	if r := auditActions(t, a, "agent.token.rotate"); len(r) != 1 || !strings.Contains(r[0].Detail, "queued") {
		t.Fatalf("rotate audit = %+v", r)
	}
	// revoke
	e4, _ := a.Enroll("rem", 0, "", true)
	if err := a.RevokeAgent("rem"); err != nil {
		t.Fatal(err)
	}
	if _, ok := a.ControlTokens().Verify(tok2); ok {
		t.Fatal("token works after revoke")
	}
	if _, _, _, _, err := a.ControlTokens().Join(e4.Token, a.JoinCheck); !errors.Is(err, control.ErrBadJoin) {
		t.Fatalf("join token works after revoke: %v", err)
	}
	if len(auditActions(t, a, "agent.revoke")) != 1 {
		t.Fatal("revoke not audited")
	}
	st, _ = a.Load()
	a.RefreshStatus(st)
	if ag, _ := st.Agent("rem"); ag.Status != model.StatusStopped {
		t.Fatalf("status after revoke = %s", ag.Status)
	}
}

func TestEnrollRefusals(t *testing.T) {
	a := remoteApp(t)
	if _, err := a.CreateAgent(CreateAgentOpts{Name: "loc", Runtime: model.Runtime{Type: "none"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Enroll("loc", 0, "", false); err == nil || !strings.Contains(err.Error(), "only remote agents") {
		t.Fatalf("err = %v", err)
	}
	if _, err := a.Enroll("nobody", 0, "", false); err == nil {
		t.Fatal("unknown agent")
	}
	// revoke works for any runtime
	if err := a.RevokeAgent("loc"); err != nil {
		t.Fatal(err)
	}
	// no tls host and a wildcard listen address: say what to do
	if err := a.WS.UpdateControl(func(c *workspace.ControlConfig) error { c.TLSHosts = nil; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Enroll("rem", 0, "", false); err == nil || !strings.Contains(err.Error(), "--url") {
		t.Fatalf("err = %v", err)
	}
	if err := a.WS.UpdateControl(func(c *workspace.ControlConfig) error { c.Listen = ""; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Enroll("rem", 0, "", false); err == nil || !strings.Contains(err.Error(), "listener") {
		t.Fatalf("err = %v", err)
	}
}
