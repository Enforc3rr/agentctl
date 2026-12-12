package app

import (
	"context"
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
