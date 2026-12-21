package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Enforc3rr/agentctl/internal/agentcmd"
	"github.com/Enforc3rr/agentctl/internal/agentrun"
	"github.com/Enforc3rr/agentctl/internal/control"
	"github.com/Enforc3rr/agentctl/internal/model"

	_ "github.com/Enforc3rr/agentctl/internal/modules/gcp"
)

func TestModuleCommandsListsTheExactCommands(t *testing.T) {
	setup(t)
	out, _, err := run(t, "module", "commands", "gcp")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"gcp:read-vms  Read VM status  (default)", "gcloud compute instances list", "gcloud compute instances describe ARG",
		"gcp:read-serial-logs  Read serial console logs", "! can show secrets", "gcloud compute instances get-serial-port-output ARG",
		"gcp:start-stop-vms  Start and stop VMs", "! changes things", "gcloud compute instances reset",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	out, _, err = run(t, "--json", "module", "commands", "gcp")
	var sets []map[string]any
	if err != nil || json.Unmarshal([]byte(out), &sets) != nil || len(sets) != 3 {
		t.Fatalf("%v %s", err, out)
	}
	// a module with no command sets says so
	if _, _, err := run(t, "module", "commands", "aws"); err == nil || !strings.Contains(err.Error(), "offers no command sets") {
		t.Fatalf("%v", err)
	}
	if _, _, err := run(t, "module", "commands", "nosuch"); err == nil {
		t.Fatal("unknown module")
	}
}

func TestAgentCommandsAllowRemoveAndAudit(t *testing.T) {
	setup(t)
	if _, _, err := run(t, "agent", "create", "mon", "--kind", "claude-code", "--access", "read", "--allow", "gcp:read-vms"); err != nil {
		t.Fatal(err)
	}
	m := mustState(t).Agents[0].Managed
	if len(m.Commands) != 1 || m.Commands[0].String() != "gcp:read-vms" {
		t.Fatalf("%+v", m.Commands)
	}
	if v := mustState(t).FormatVersion(); v != 5 {
		t.Fatalf("version %d", v)
	}
	out, _, err := run(t, "agent", "commands", "mon")
	if err != nil || !strings.Contains(out, "gcp:read-vms  Read VM status") || !strings.Contains(out, "gcloud compute instances list") {
		t.Fatalf("%q %v", out, err)
	}
	out, _, err = run(t, "agent", "commands", "mon", "--allow", "gcp:start-stop-vms", "--remove", "gcp:read-vms")
	if err != nil || !strings.Contains(out, "takes effect at the next start") || !strings.Contains(out, "! changes things") || strings.Contains(out, "Read VM status") {
		t.Fatalf("%q %v", out, err)
	}
	if out, _, err = run(t, "agent", "show", "mon"); err != nil || !strings.Contains(out, "commands gcp:start-stop-vms") {
		t.Fatalf("%q %v", out, err)
	}
	for _, args := range [][]string{
		{"agent", "commands", "mon", "--allow", "gcp:nope"},
		{"agent", "commands", "mon", "--allow", "gcp"},
		{"agent", "commands", "mon", "--allow", "nomod:x"},
		{"agent", "commands", "nosuchagent", "--allow", "gcp:read-vms"},
		{"agent", "create", "b1", "--kind", "claude-code", "--allow", "gcp:nope"},
	} {
		if _, _, err := run(t, args...); err == nil {
			t.Errorf("%v accepted", args)
		}
	}
	var audited bool
	for _, e := range mustState(t).Audit {
		audited = audited || (e.Action == "agent.commands" && strings.Contains(e.Detail, "allow gcp:start-stop-vms") && strings.Contains(e.Detail, "remove gcp:read-vms"))
	}
	if !audited {
		t.Fatal("not audited")
	}
	// --allow with access full says it adds nothing
	_, errOut, err := run(t, "agent", "create", "boss", "--kind", "claude-code", "--access", "full", "--allow", "gcp:read-vms")
	if err != nil || !strings.Contains(errOut, "access full has a shell") {
		t.Fatalf("%q %v", errOut, err)
	}
}

// rulesAgentDir writes rules and a launch file the way `agent start` does and
// returns the folder and the host's hash.
func rulesAgentDir(t *testing.T, kind string) (dir, hash string) {
	t.Helper()
	dir = filepath.Join(t.TempDir(), "ag_1")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	r := &agentcmd.Rules{Version: agentcmd.RulesVersion, CredDir: filepath.Join(dir, "credentials"), Modules: map[string]agentcmd.ModuleEnv{}}
	hash, err := agentrun.WriteRules(dir, r, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := agentrun.WriteLaunch(dir, agentrun.Launch{Kind: kind, Name: "n", Spec: model.ManagedSpec{Access: model.AccessRead}}); err != nil {
		t.Fatal(err)
	}
	return dir, hash
}

func tamper(t *testing.T, dir string) {
	t.Helper()
	p := filepath.Join(dir, agentrun.RulesFile)
	b, _ := os.ReadFile(p)
	if err := os.WriteFile(p, []byte(strings.Replace(string(b), `"version": 1`, `"version": 1, "agent": "x"`, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestAgentToolsRefusesATamperedRulesFile(t *testing.T) {
	dir, hash := rulesAgentDir(t, model.KindClaudeCode)
	serve := func(args ...string) (string, error) {
		var out, errb bytes.Buffer
		root := NewRoot()
		root.SetIn(strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}` + "\n"))
		root.SetOut(&out)
		root.SetErr(&errb)
		root.SetArgs(append([]string{"agent-tools"}, args...))
		err := root.Execute()
		return out.String(), err
	}
	out, err := serve("--agent-dir", dir, "--rules-sha256", hash)
	if err != nil || !strings.Contains(out, `"result"`) {
		t.Fatalf("the untouched file was not served: %q %v", out, err)
	}
	// no hash from the supervisor: nothing is served
	if out, err := serve("--agent-dir", dir); err == nil || out != "" {
		t.Fatalf("served without a hash: %q %v", out, err)
	}
	tamper(t, dir)
	if out, err := serve("--agent-dir", dir, "--rules-sha256", hash); err == nil || out != "" || !strings.Contains(err.Error(), "hash check failed") {
		t.Fatalf("served a tampered file: %q %v", out, err)
	}
}

func TestAgentRunRefusesATamperedRulesFileForByok(t *testing.T) {
	for _, kind := range []string{model.KindBYOK, model.KindClaudeCode} {
		dir, hash := rulesAgentDir(t, kind)
		tok := filepath.Join(t.TempDir(), "tok")
		_ = os.WriteFile(tok, []byte("control-token"), 0o600)
		t.Setenv(control.TokenFileEnv, tok)
		t.Setenv("AGENTCTL_AGENT_DIR", dir)
		t.Setenv("AGENTCTL_CONTROL_URL", "unix:///nonexistent")
		t.Setenv(agentrun.RulesHashEnv, hash)
		tamper(t, dir)
		_, _, err := run(t, "agent-run", "ag_1")
		if err == nil || !strings.Contains(err.Error(), "hash check failed") {
			t.Fatalf("%s: a tampered commands.json was accepted: %v", kind, err)
		}
	}
}
