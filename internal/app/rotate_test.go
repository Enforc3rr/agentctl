package app

import (
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"
	"time"

	"github.com/Enforc3rr/agentctl/internal/control"
	"github.com/Enforc3rr/agentctl/internal/model"
)

func startedBot(t *testing.T, name string) (*App, *model.Agent, *time.Time) {
	t.Helper()
	if goruntime.GOOS == "windows" {
		t.Skip("uses sleep")
	}
	a := shortApp(t)
	clock := time.Now()
	a.Clock = func() time.Time { return clock }
	if _, err := a.CreateAgent(CreateAgentOpts{Name: name, Kind: "custom", Runtime: model.Runtime{Type: "local", Command: []string{"sleep", "30"}}}); err != nil {
		t.Fatal(err)
	}
	ag, err := a.StartAgent(name)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.StopAgent(name) })
	return a, ag, &clock
}

func tokenOf(t *testing.T, a *App, ag *model.Agent) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(a.WS.LocalPath("agents", ag.ID, "credentials"), control.TokenFile))
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(b))
}

func auditActions(t *testing.T, a *App, action string) []model.AuditEntry {
	t.Helper()
	st, err := a.Load()
	if err != nil {
		t.Fatal(err)
	}
	var out []model.AuditEntry
	for _, e := range st.Audit {
		if e.Action == action {
			out = append(out, e)
		}
	}
	return out
}

func TestRotateTokenGrace(t *testing.T) {
	a, ag, clock := startedBot(t, "bot")
	old := tokenOf(t, a, ag)
	ok, err := a.RotateAgentToken("bot", 0)
	if err != nil || !ok {
		t.Fatalf("rotate: %v %v", ok, err)
	}
	cur := tokenOf(t, a, ag)
	if cur == old {
		t.Fatal("token unchanged")
	}
	tk := a.ControlTokens()
	if id, ok := tk.Verify(cur); !ok || id != ag.ID {
		t.Fatal("new token does not work at once")
	}
	if _, ok := tk.Verify(old); !ok {
		t.Fatal("old token should work during the grace period")
	}
	*clock = clock.Add(control.DefaultGrace - time.Second)
	if _, ok := tk.Verify(old); !ok {
		t.Fatal("old token should still work just before the grace ends")
	}
	*clock = clock.Add(2 * time.Second)
	if _, ok := tk.Verify(old); ok {
		t.Fatal("old token works after the grace period")
	}
	if _, ok := tk.Verify(cur); !ok {
		t.Fatal("new token stopped working")
	}
	// the expiry is stored, so a later process drops the old hash too
	if err := tk.Prune(); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(a.WS.LocalPath("control-tokens.json"))
	if strings.Contains(string(raw), control.HashToken(old)) || strings.Contains(string(raw), old) || strings.Contains(string(raw), cur) {
		t.Fatalf("expired hash or a token in the store: %s", raw)
	}
	if st, _ := os.Stat(filepath.Join(a.WS.LocalPath("agents", ag.ID, "credentials"), control.TokenFile)); goruntime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", st.Mode())
	}
}

func TestRotateAudit(t *testing.T) {
	a, ag, _ := startedBot(t, "bot")
	old := tokenOf(t, a, ag)
	if _, err := a.RotateAgentToken("bot", 0); err != nil {
		t.Fatal(err)
	}
	ents := auditActions(t, a, "agent.token.rotate")
	if len(ents) != 1 || ents[0].Target != "bot" {
		t.Fatalf("audit = %+v", ents)
	}
	st, _ := a.Load()
	for _, e := range st.Audit {
		for _, tok := range []string{old, tokenOf(t, a, ag)} {
			if strings.Contains(e.Detail+e.Target+e.Actor, tok) {
				t.Fatalf("token in audit: %+v", e)
			}
		}
	}
	// refresh rotates too, one audit entry per agent
	res, err := a.RefreshRunning()
	if err != nil || res["bot"] != nil {
		t.Fatalf("refresh: %v %v", res, err)
	}
	if n := len(auditActions(t, a, "agent.token.rotate")); n != 2 {
		t.Fatalf("want 2 rotate entries, got %d", n)
	}
}

func TestRotateStoppedAgent(t *testing.T) {
	a, ag, _ := startedBot(t, "bot")
	if err := a.StopAgent("bot"); err != nil {
		t.Fatal(err)
	}
	ok, err := a.RotateAgentToken("bot", 0)
	if err != nil || ok {
		t.Fatalf("stopped agent rotated: %v %v", ok, err)
	}
	if n := len(auditActions(t, a, "agent.token.rotate")); n != 0 {
		t.Fatalf("audit for a stopped agent: %d", n)
	}
	if _, err := os.Stat(filepath.Join(a.WS.LocalPath("agents", ag.ID, "credentials"), control.TokenFile)); err == nil {
		t.Fatal("token file recreated")
	}
}

func TestSilenceEpisodes(t *testing.T) {
	a, ag, clock := startedBot(t, "bot")
	other, _ := a.CreateAgent(CreateAgentOpts{Name: "idle", Kind: "custom", Runtime: model.Runtime{Type: "local", Command: []string{"sleep", "30"}}})
	_ = other // stopped and never clocked in
	hb := a.HeartbeatStore()
	start := *clock
	if _, err := hb.Record(ag.ID, "working", "x"); err != nil {
		t.Fatal(err)
	}
	iv := a.WS.HeartbeatInterval()
	check := func() {
		t.Helper()
		if err := a.CheckSilence(); err != nil {
			t.Fatal(err)
		}
	}
	check()
	*clock = start.Add(2 * iv)
	check()
	if n := len(auditActions(t, a, "agent.silent")); n != 0 {
		t.Fatalf("silent too early: %d", n)
	}
	*clock = start.Add(4 * iv)
	check()
	check()
	// a restarted serve is a fresh App over the same workspace
	b := &App{WS: a.WS, Ctx: a.Ctx, Clock: a.Clock}
	if err := b.CheckSilence(); err != nil {
		t.Fatal(err)
	}
	*clock = start.Add(5 * iv)
	check()
	if n := len(auditActions(t, a, "agent.silent")); n != 1 {
		t.Fatalf("want 1 silent entry, got %d", n)
	}
	if n := len(auditActions(t, a, "agent.back")); n != 0 {
		t.Fatal("back before it reported")
	}
	*clock = start.Add(6 * iv)
	if _, err := hb.Record(ag.ID, "working", "x"); err != nil {
		t.Fatal(err)
	}
	check()
	check()
	back := auditActions(t, a, "agent.back")
	if len(back) != 1 || !strings.Contains(back[0].Detail, control.Age(6*iv)) {
		t.Fatalf("back = %+v", back)
	}
	// a second episode is logged again
	*clock = start.Add(20 * iv)
	check()
	if n := len(auditActions(t, a, "agent.silent")); n != 2 {
		t.Fatalf("second episode: %d", n)
	}
	// stopping ends the episode without a back entry; stopped agents are skipped
	if err := a.StopAgent("bot"); err != nil {
		t.Fatal(err)
	}
	check()
	*clock = start.Add(40 * iv)
	check()
	if len(auditActions(t, a, "agent.silent")) != 2 || len(auditActions(t, a, "agent.back")) != 1 {
		t.Fatal("stopped agent produced silence entries")
	}
}
