package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Enforc3rr/agentctl/internal/control"
)

func TestCredsWithoutAgentNeedsAJoinedMachine(t *testing.T) {
	t.Setenv("AGENTCTL_CONTROL_URL", "")
	_, _, err := run(t, "creds")
	if err == nil || !strings.Contains(err.Error(), "agent.env") {
		t.Fatalf("creds with no agent and no join: %v", err)
	}
}

func TestCredsRemoteFlagChecks(t *testing.T) {
	t.Setenv("AGENTCTL_CONTROL_URL", "tls://127.0.0.1:1")
	t.Setenv(control.TokenFileEnv, filepath.Join(t.TempDir(), "control-token"))
	if _, _, err := run(t, "creds", "--format", "aws-credential-process", "--watch"); err == nil || !strings.Contains(err.Error(), "writes nothing to disk") {
		t.Fatalf("credential_process with --watch: %v", err)
	}
}

func TestLoadAgentEnvKeepsWhatIsSet(t *testing.T) {
	dir := t.TempDir()
	body := "AGENTCTL_CONTROL_URL=tls://h:1\nAGENTCTL_CONTROL_CA='/x/ca.pem'\nPATH=/evil\nAGENTCTL_AGENT_TOKEN_FILE=/x/tok\n"
	if err := os.WriteFile(filepath.Join(dir, "agent.env"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENTCTL_CONTROL_URL", "")
	t.Setenv("AGENTCTL_CONTROL_CA", "")
	t.Setenv(control.TokenFileEnv, "/already/set")
	before := os.Getenv("PATH")
	if err := loadAgentEnv(dir); err != nil {
		t.Fatal(err)
	}
	if os.Getenv("AGENTCTL_CONTROL_URL") != "tls://h:1" || os.Getenv("AGENTCTL_CONTROL_CA") != "/x/ca.pem" {
		t.Fatal("agent.env not loaded")
	}
	if os.Getenv(control.TokenFileEnv) != "/already/set" {
		t.Fatal("the environment was overridden")
	}
	if os.Getenv("PATH") != before {
		t.Fatal("a non-AGENTCTL variable was taken from agent.env")
	}
}
