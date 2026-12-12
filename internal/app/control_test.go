package app

import (
	"context"
	"filippo.io/age"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"

	"github.com/Enforc3rr/agentctl/internal/control"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/workspace"
)

func TestStartIssuesControlToken(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("uses sleep")
	}
	dir, err := os.MkdirTemp("", "ac")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	t.Setenv("AGENTCTL_IDENTITY_FILE", filepath.Join(dir, "id.txt"))
	t.Setenv("AGENTCTL_CACHE_DIR", filepath.Join(dir, "cache"))
	ws, err := workspace.Init(filepath.Join(dir, "ws"), "test", "tester")
	if err != nil {
		t.Fatal(err)
	}
	a := &App{WS: ws, Ctx: context.Background()}
	ag, err := a.CreateAgent(CreateAgentOpts{Name: "bot", Kind: "custom", Runtime: model.Runtime{Type: "local", Command: []string{"sleep", "30"}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.StartAgent("bot"); err != nil {
		t.Fatal(err)
	}
	defer a.StopAgent("bot")
	tokFile := filepath.Join(ws.LocalPath("agents", ag.ID, "credentials"), control.TokenFile)
	raw, err := os.ReadFile(tokFile)
	if err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(tokFile); goruntime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Errorf("token file mode %v", st.Mode())
	}
	tok := strings.TrimSpace(string(raw))
	if id, ok := a.ControlTokens().Verify(tok); !ok || id != ag.ID {
		t.Fatalf("token verifies as %q %v", id, ok)
	}
	if b, _ := os.ReadFile(ws.LocalPath("control-tokens.json")); strings.Contains(string(b), tok) {
		t.Fatal("token stored in the clear")
	}
	// a refresh (non-partial write) must keep the token file
	if _, is, err := a.IssueCredentials("bot", ""); err != nil {
		t.Fatal(err)
	} else if _, err := a.WriteCredentials(ag, is); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(tokFile); err != nil {
		t.Fatalf("refresh removed the token: %v", err)
	}
	// first clock-in is audited, without the token
	if err := a.RecordFirstClockIn(ag.ID); err != nil {
		t.Fatal(err)
	}
	st, _ := a.Load()
	last := st.Audit[len(st.Audit)-1]
	if last.Action != "agent.clockin" || last.Actor != "agent:bot" || strings.Contains(last.Detail+last.Target, tok) {
		t.Fatalf("audit = %+v", last)
	}
	if err := a.StopAgent("bot"); err != nil {
		t.Fatal(err)
	}
	if _, ok := a.ControlTokens().Verify(tok); ok {
		t.Fatal("token still valid after stop")
	}
}

func shortApp(t *testing.T) *App {
	t.Helper()
	dir, err := os.MkdirTemp("", "ac")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	t.Setenv("AGENTCTL_IDENTITY_FILE", filepath.Join(dir, "id.txt"))
	t.Setenv("AGENTCTL_IDENTITY", "")
	t.Setenv("AGENTCTL_CACHE_DIR", filepath.Join(dir, "cache"))
	t.Setenv("AGENTCTL_WORKSPACE", "")
	ws, err := workspace.Init(filepath.Join(dir, "ws"), "test", "tester")
	if err != nil {
		t.Fatal(err)
	}
	return &App{WS: ws, Ctx: context.Background()}
}

func TestStartTokenOnlyWhenStartProceeds(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("uses sleep")
	}
	a := shortApp(t)
	ag, _ := a.CreateAgent(CreateAgentOpts{Name: "bot", Kind: "custom", Runtime: model.Runtime{Type: "local", Command: []string{"sleep", "30"}}})
	if _, err := a.StartAgent("bot"); err != nil {
		t.Fatal(err)
	}
	defer a.StopAgent("bot")
	tokFile := filepath.Join(a.WS.LocalPath("agents", ag.ID, "credentials"), control.TokenFile)
	before, _ := os.ReadFile(tokFile)
	hashes, _ := os.ReadFile(a.WS.LocalPath("control-tokens.json"))
	// a second start of a running agent fails and must not touch its token
	if _, err := a.StartAgent("bot"); err == nil || !strings.Contains(err.Error(), "already running") {
		t.Fatalf("second start: %v", err)
	}
	after, _ := os.ReadFile(tokFile)
	hashes2, _ := os.ReadFile(a.WS.LocalPath("control-tokens.json"))
	if string(before) != string(after) || string(hashes) != string(hashes2) {
		t.Fatal("failed start of a running agent replaced its token")
	}
	if _, ok := a.ControlTokens().Verify(strings.TrimSpace(string(before))); !ok {
		t.Fatal("running agent's token no longer valid")
	}

	// a start that fails leaves no valid token and no token file
	bad, _ := a.CreateAgent(CreateAgentOpts{Name: "broken", Kind: "custom", Runtime: model.Runtime{Type: "local", Command: []string{"/nonexistent/agentctl-test-cmd"}}})
	if _, err := a.StartAgent("broken"); err == nil {
		t.Fatal("start of a missing command succeeded")
	}
	if _, err := os.Stat(filepath.Join(a.WS.LocalPath("agents", bad.ID, "credentials"), control.TokenFile)); err == nil {
		t.Fatal("token file left behind")
	}
	if b, _ := os.ReadFile(a.WS.LocalPath("control-tokens.json")); strings.Contains(string(b), bad.ID) {
		t.Fatalf("token hash left behind: %s", b)
	}
}

func TestBrokenControlFilesDoNotBreakLifecycle(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("uses sleep")
	}
	a := shortApp(t)
	ag, _ := a.CreateAgent(CreateAgentOpts{Name: "bot", Kind: "custom", Runtime: model.Runtime{Type: "local", Command: []string{"sleep", "30"}}})
	for _, junk := range []string{"null", "", "{garbage"} {
		for _, f := range []string{"control-tokens.json", "heartbeats.json"} {
			_ = os.WriteFile(a.WS.LocalPath(f), []byte(junk), 0o600)
		}
		if _, err := a.StartAgent("bot"); err != nil {
			t.Fatalf("%q: start: %v", junk, err)
		}
		for _, f := range []string{"control-tokens.json", "heartbeats.json"} {
			_ = os.WriteFile(a.WS.LocalPath(f), []byte(junk), 0o600)
		}
		if err := a.StopAgent("bot"); err != nil {
			t.Fatalf("%q: stop: %v", junk, err)
		}
	}
	_ = os.WriteFile(a.WS.LocalPath("heartbeats.json"), []byte("null"), 0o600)
	if _, err := a.DeleteAgentWarn(ag.ID, ModeDelete); err != nil {
		t.Fatalf("delete: %v", err)
	}
}

func TestHeartbeatClearedOnStartStopDelete(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("uses sleep")
	}
	a := shortApp(t)
	ag, _ := a.CreateAgent(CreateAgentOpts{Name: "bot", Kind: "custom", Runtime: model.Runtime{Type: "local", Command: []string{"sleep", "30"}}})
	hb := a.HeartbeatStore()
	has := func() bool { m, _ := hb.All(); _, ok := m[ag.ID]; return ok }
	_, _ = hb.Record(ag.ID, "working", "old run")
	if _, err := a.StartAgent("bot"); err != nil {
		t.Fatal(err)
	}
	if has() {
		t.Fatal("start kept the previous run's heartbeat")
	}
	_, _ = hb.Record(ag.ID, "working", "")
	if err := a.StopAgent("bot"); err != nil {
		t.Fatal(err)
	}
	if has() {
		t.Fatal("stop kept the heartbeat")
	}
	_, _ = hb.Record(ag.ID, "working", "")
	if _, err := a.DeleteAgentWarn(ag.ID, ModeDelete); err != nil {
		t.Fatal(err)
	}
	if has() {
		t.Fatal("delete kept the heartbeat")
	}
}

func TestModuleCannotWriteControlToken(t *testing.T) {
	a := shortApp(t)
	ag, _ := a.CreateAgent(CreateAgentOpts{Name: "bot", Kind: "custom", Runtime: model.Runtime{Type: "none"}})
	_, err := a.WriteCredentials(ag, &Issued{Env: map[string]string{}, Files: map[string]string{control.TokenFile: "evil"}})
	if err == nil {
		t.Fatal("module overwrote the control token file")
	}
}

// serve opened the workspace long ago; a teammate has since been added. The
// audit write must encrypt to the current recipients, not the cached ones.
func TestFirstClockInUsesCurrentRecipients(t *testing.T) {
	a := shortApp(t)
	ag, _ := a.CreateAgent(CreateAgentOpts{Name: "bot", Kind: "custom", Runtime: model.Runtime{Type: "none"}})
	serveApp := &App{WS: a.WS, Ctx: context.Background()} // what serve holds since it started

	mate, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	cli, err := workspace.Open(a.WS.Dir) // a CLI command: team add
	if err != nil {
		t.Fatal(err)
	}
	cli.Config.Recipients = append(cli.Config.Recipients, workspace.Recipient{Name: "mate", Key: mate.Recipient().String()})
	if err := cli.SaveConfig(); err != nil {
		t.Fatal(err)
	}
	if err := cli.Update(func(*model.State) error { return nil }); err != nil { // re-encrypt for both
		t.Fatal(err)
	}

	if err := serveApp.RecordFirstClockIn(ag.ID); err != nil {
		t.Fatal(err)
	}
	// the teammate can still decrypt, and sees the audit entry
	t.Setenv("AGENTCTL_IDENTITY", mate.String())
	ws, err := workspace.Open(a.WS.Dir)
	if err != nil {
		t.Fatal(err)
	}
	st, err := ws.Load()
	if err != nil {
		t.Fatalf("teammate locked out after clock-in: %v", err)
	}
	if last := st.Audit[len(st.Audit)-1]; last.Action != "agent.clockin" {
		t.Fatalf("audit = %+v", last)
	}
}
