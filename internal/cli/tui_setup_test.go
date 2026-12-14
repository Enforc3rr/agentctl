package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/workspace"
)

// Outside a workspace, in a terminal, the TUI starts its wizard instead of
// exiting with "run agentctl init"; without a terminal nothing changes.
func TestNoWorkspaceStartsWizardInTerminal(t *testing.T) {
	dir, err := os.MkdirTemp("", "ac")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	t.Setenv("AGENTCTL_IDENTITY_FILE", filepath.Join(dir, "id.txt"))
	t.Setenv("AGENTCTL_WORKSPACE", "")
	t.Setenv("AGENTCTL_IDENTITY", "")
	empty := filepath.Join(dir, "empty")
	if err := os.MkdirAll(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(empty)
	wd, _ := os.Getwd()

	oldTTY, oldSetup, oldTUI := isTTY, TUISetupFunc, TUIFunc
	t.Cleanup(func() { isTTY, TUISetupFunc, TUIFunc = oldTTY, oldSetup, oldTUI })
	var got *app.SetupInfo
	TUISetupFunc = func(i app.SetupInfo) error { got = &i; return nil }
	TUIFunc = func(*app.App) error { t.Fatal("main TUI started without a workspace"); return nil }

	isTTY = func() bool { return false }
	if _, _, err := run(t, "tui"); err == nil || !strings.Contains(err.Error(), "no agentctl workspace") {
		t.Fatalf("without a terminal the error must stay, got %v", err)
	}
	if got != nil {
		t.Fatal("wizard started without a terminal")
	}

	isTTY = func() bool { return true }
	for _, args := range [][]string{{"tui"}, {}} {
		got = nil
		if _, _, err := run(t, args...); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		if got == nil || got.Dir != wd || got.WorkspaceDir != "" {
			t.Fatalf("%v: wizard info = %+v, want Dir %s", args, got, wd)
		}
	}

	// A workspace made by a teammate, and no identity here yet.
	t.Setenv("AGENTCTL_IDENTITY_FILE", filepath.Join(dir, "teammate.txt"))
	shared := filepath.Join(dir, "shared")
	if _, err := workspace.Init(shared, "shared", "mate"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENTCTL_IDENTITY_FILE", filepath.Join(dir, "none.txt"))
	t.Chdir(shared)
	wd, _ = os.Getwd()
	got = nil
	if _, _, err := run(t, "tui"); err != nil {
		t.Fatal(err)
	}
	if got == nil || got.WorkspaceDir != wd {
		t.Fatalf("identity-missing info = %+v, want WorkspaceDir %s", got, wd)
	}

	// A broken config is not the wizard's business.
	if err := os.WriteFile(filepath.Join(shared, "agentctl.yaml"), []byte("name: [\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got = nil
	if _, _, err := run(t, "tui"); err == nil || got != nil {
		t.Fatalf("broken config: err=%v wizard=%v", err, got)
	}
}

func TestConfigSetTUIServe(t *testing.T) {
	setup(t)
	if _, _, err := run(t, "config", "set", "tui.serve", "background"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := run(t, "config", "set", "tui.serve", "sometimes"); err == nil {
		t.Fatal("accepted a bad policy")
	}
	b, _ := os.ReadFile(filepath.Join(os.Getenv("AGENTCTL_WORKSPACE"), "agentctl.yaml"))
	if !strings.Contains(string(b), "serve: background") {
		t.Fatalf("agentctl.yaml:\n%s", b)
	}
}
