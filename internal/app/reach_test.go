package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Enforc3rr/agentctl/internal/control"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/workspace"
)

func reachApp(t *testing.T) *App {
	t.Helper()
	a, _ := plannerApp(t)
	newDockerWorld(t, a)
	if err := a.WS.UpdateControl(func(c *workspace.ControlConfig) error { c.Listen = "172.17.0.1:7443"; return nil }); err != nil {
		t.Fatal(err)
	}
	return a
}

func TestReachOKIsCachedForTheAddressAndImage(t *testing.T) {
	a := reachApp(t)
	n := 0
	reachProbe = func(context.Context, string, int, []byte) (int, string, error) { n++; return 0, "", nil }
	for i := 0; i < 3; i++ {
		if r := a.CheckReach(context.Background(), "img:1", false); r.State != ReachOK {
			t.Fatalf("%+v", r)
		}
	}
	if n != 1 {
		t.Fatalf("probed %d times", n)
	}
	a.CheckReach(context.Background(), "img:2", false)
	a.CheckReach(context.Background(), "img:1", true) // check again skips the cache
	if n != 3 {
		t.Fatalf("probed %d times", n)
	}
	// an HTTP error after a verified handshake still proves it is our serve
	for _, code := range []int{22, 52, 56} {
		if !reachHandshakeDone(code) {
			t.Fatalf("%d", code)
		}
	}
	for _, code := range []int{7, 28, 35, 60} { // refused, timeout, handshake failed, wrong CA
		if reachHandshakeDone(code) {
			t.Fatalf("%d", code)
		}
	}
}

func TestReachBlockedNamesTheFirewallTheCommandAndWhatItOpens(t *testing.T) {
	a := reachApp(t)
	reachProbe = func(context.Context, string, int, []byte) (int, string, error) { return 28, "timed out", nil }
	r := a.CheckReach(context.Background(), "img:1", true)
	if !r.Blocked() || r.Iface != "docker0" || r.Port != 7443 {
		t.Fatalf("%+v", r)
	}
	if got := strings.Join(r.Fix.Command, " "); got != "sudo ufw allow in on docker0 to any port 7443 proto tcp" {
		t.Fatal(got)
	}
	for _, want := range []string{"firewall blocks containers from reaching agentctl", "could not chat with you or report in", "port 7443", "docker0", "not opened to your network"} {
		if !strings.Contains(r.Problem, want) {
			t.Errorf("problem lacks %q: %s", want, r.Problem)
		}
	}
	if !strings.Contains(r.Fix.Skip, "scheduled runs still work") {
		t.Fatal(r.Fix.Skip)
	}
	firewall = func() string { return "firewalld" }
	r = a.CheckReach(context.Background(), "img:1", true)
	if c := strings.Join(r.Fix.Command, " "); !strings.HasPrefix(c, "sudo sh -c firewall-cmd --zone=docker --add-port=7443/tcp --permanent") || !strings.Contains(c, "--reload") {
		t.Fatal(c)
	}
	firewall = func() string { return "" }
	r = a.CheckReach(context.Background(), "img:1", true)
	if len(r.Fix.Command) != 0 || !strings.Contains(r.Problem, "allow TCP port 7443 in from docker0") {
		t.Fatalf("%+v", r)
	}
	if line := ReachWarning(r); !strings.Contains(line, "warning:") || strings.Contains(line, "\n") {
		t.Fatal(line)
	}
}

func TestReachNoServeAndUnknownAreNotAFirewallProblem(t *testing.T) {
	a := reachApp(t)
	reachProbe = func(context.Context, string, int, []byte) (int, string, error) { return 7, "", nil }
	probeServe = func(*App, string) serveProbe { return serveNothing }
	if r := a.CheckReach(context.Background(), "img:1", true); r.State != ReachNoServe || r.Fix != nil {
		t.Fatalf("%+v", r)
	}
	probeServe = func(*App, string) serveProbe { return serveOther }
	if r := a.CheckReach(context.Background(), "img:1", true); r.State != ReachNoServe || !strings.Contains(r.Problem, "Another program") {
		t.Fatalf("%+v", r)
	}
	reachProbe = func(context.Context, string, int, []byte) (int, string, error) {
		return 127, "executable file not found", nil
	}
	if r := a.CheckReach(context.Background(), "img:1", true); r.State != ReachUnknown || ReachWarning(r) != "" {
		t.Fatalf("no curl: %+v", r)
	}
	if r := a.CheckReach(context.Background(), "", true); r.State != ReachUnknown {
		t.Fatalf("%+v", r)
	}
	_ = a.WS.UpdateControl(func(c *workspace.ControlConfig) error { c.Listen = ""; return nil })
	if r := a.CheckReach(context.Background(), "img:1", true); r.State != ReachUnknown {
		t.Fatalf("no listener: %+v", r)
	}
}

// The setup step stops on a blocked firewall with the fix; c goes on.
func TestPlanStopsOnTheFirewallAndContinuesWithoutChat(t *testing.T) {
	a, be := plannerApp(t)
	w := newDockerWorld(t, a)
	w.reach = 28
	p := dockerPlan(t, a, be, true)
	res, err := p.Execute(context.Background(), nil)
	if err != nil || res.Failed != reachStepTitle || res.Issue == nil || res.Issue.Fix == nil || res.Issue.Fix.Skip == "" {
		t.Fatalf("%+v %v", res, err)
	}
	if st, _ := a.Load(); len(st.Agents) != 0 {
		t.Fatal("an agent was created")
	}
	// the owner ran the fix: the check passes and the plan goes on
	w.reach = 0
	if res, err = p.Execute(context.Background(), nil); err != nil || res.Failed != "" {
		t.Fatalf("after the fix: %+v %v", res, err)
	}
	// and the other way: continue without chat
	a2, be2 := plannerApp(t)
	w2 := newDockerWorld(t, a2)
	w2.reach = 28
	p2 := dockerPlan(t, a2, be2, true)
	if res, _ = p2.Execute(context.Background(), nil); res.Failed != reachStepTitle {
		t.Fatalf("%+v", res)
	}
	if _, err := p2.Edit("no_chat", "true"); err != nil {
		t.Fatal(err)
	}
	if res, err = p2.Execute(context.Background(), nil); err != nil || res.Failed != "" {
		t.Fatalf("without chat: %+v %v", res, err)
	}
	if st, _ := a2.Load(); len(st.Agents) != 1 {
		t.Fatal("the agent was not created")
	}
}

func TestNoContactIsShownWithItsReason(t *testing.T) {
	a := reachApp(t)
	var ag *model.Agent
	if err := a.WS.Update(func(st *model.State) error {
		ag = &model.Agent{ID: "ag_0000000a", Name: "nc", Kind: model.KindClaudeCode, Status: model.StatusRunning,
			Runtime: model.Runtime{Type: "docker", Image: "img:1"}, Managed: &model.ManagedSpec{Task: "t", Access: "read"}}
		st.Agents = append(st.Agents, ag)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(a.agentDir("ag_0000000a"), "credentials")
	_ = os.MkdirAll(dir, 0o700)
	tok := filepath.Join(dir, control.TokenFile)
	_ = os.WriteFile(tok, []byte("x"), 0o600)
	st, lerr := a.Load()
	if lerr != nil {
		t.Fatal(lerr)
	}
	if x, ok := a.Activity(st)["ag_0000000a"]; ok {
		t.Fatalf("too early to say: %+v", x)
	}
	old := time.Now().Add(-10 * time.Minute)
	_ = os.Chtimes(tok, old, old)
	x := a.Activity(st)["ag_0000000a"]
	if x.NoContact == "" || x.Short(time.Now()) != "no contact" {
		t.Fatalf("%+v", x)
	}
	// the firewall is named when a check found it
	reachProbe = func(context.Context, string, int, []byte) (int, string, error) { return 28, "", nil }
	a.CheckReach(context.Background(), "img:1", true)
	if x = a.Activity(st)["ag_0000000a"]; !strings.Contains(x.NoContact, "firewall") {
		t.Fatalf("%+v", x)
	}
	// a heartbeat after the start ends it
	if _, err := a.HeartbeatStore().Record("ag_0000000a", "idle", ""); err != nil {
		t.Fatal(err)
	}
	if x = a.Activity(st)["ag_0000000a"]; x.NoContact != "" {
		t.Fatalf("%+v", x)
	}
}
