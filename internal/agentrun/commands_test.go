package agentrun

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Enforc3rr/agentctl/internal/agentcmd"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/modules/gcp"
)

func testRules(t *testing.T) *agentcmd.Rules {
	t.Helper()
	sets, err := (&gcp.GCP{}).CommandSets(nil)
	if err != nil {
		t.Fatal(err)
	}
	r := &agentcmd.Rules{Version: agentcmd.RulesVersion, CredDir: t.TempDir(), Modules: map[string]agentcmd.ModuleEnv{"gcp": {
		Env: map[string]string{"CLOUDSDK_CORE_PROJECT": "p"}, Files: []string{"tok"}, Vars: map[string]string{"project": "p"}}}}
	for _, s := range sets {
		if s.ID == "read-vms" {
			r.Sets = append(r.Sets, agentcmd.Set{Module: "gcp", ID: s.ID, Title: s.Title, Commands: s.Commands})
		}
	}
	return r
}

func TestClaudeGetsOneMCPToolOnTopOfTheAccessFlags(t *testing.T) {
	const tool = "mcp__agentctl__run_command"
	cfg := `--mcp-config={"mcpServers":{"agentctl":{"args":["agent-tools","--agent-dir","/a","--rules-sha256","H"],"command":"/bin/agentctl"}}}`
	eq(t, claudeArgsTool(model.ManagedSpec{Access: model.AccessRead}, "/w", "", false, false, "/bin/agentctl", "/a", "H"), []string{
		"-p", "--output-format", "json", "--setting-sources", "user",
		"--restricted", "--tools=Read,Grep,Glob", "--permission-mode", "dontAsk",
		"--allowedTools=Read(//w/**),Grep,Glob," + tool, cfg, "--strict-mcp-config"})
	eq(t, claudeArgsTool(model.ManagedSpec{Access: model.AccessEdit}, "/w", "s1", false, false, "/bin/agentctl", "/a", "H"), []string{
		"-p", "--output-format", "json", "--setting-sources", "user",
		"--restricted", "--permission-mode", "acceptEdits", "--allowedTools=" + tool, cfg, "--strict-mcp-config", "--resume", "s1"})
	// full access has a shell: no tool, no MCP configuration
	eq(t, claudeArgsTool(model.ManagedSpec{Access: model.AccessFull}, "/w", "", false, false, "/bin/agentctl", "/a", "H"), []string{
		"-p", "--output-format", "json", "--setting-sources", "user", "--dangerously-skip-permissions"})
	// no rules, no tool
	eq(t, claudeArgsTool(model.ManagedSpec{Access: model.AccessEdit}, "/w", "", false, false, "", "", ""), claudeArgs(model.ManagedSpec{Access: model.AccessEdit}, "/w", "", false))
	// the tool never comes with a Bash allowance
	for _, a := range claudeArgsTool(model.ManagedSpec{Access: model.AccessRead}, "/w", "", false, false, "/bin/agentctl", "/a", "H") {
		if strings.Contains(a, "Bash") {
			t.Fatal(a)
		}
	}
}

func TestCodexGetsTheMCPServerThroughConfigOverrides(t *testing.T) {
	got := codexArgsTool(model.ManagedSpec{Access: model.AccessRead}, "", "/o", `C:\agentctl.exe`, `C:\a b`, "H")
	want := []string{"exec", "--skip-git-repo-check", "--json", "--output-last-message", "/o",
		"-c", `mcp_servers.agentctl.command="C:\\agentctl.exe"`,
		"-c", `mcp_servers.agentctl.args=["agent-tools","--agent-dir","C:\\a b","--rules-sha256","H"]`,
		"--sandbox", "read-only", "-"}
	eq(t, got, want)
	eq(t, codexArgsTool(model.ManagedSpec{Access: model.AccessFull}, "", "/o", "/x", "/a", "H"), codexArgs(model.ManagedSpec{Access: model.AccessFull}, "", "/o"))
}

func TestToolInputIsShownAsTheCommandLine(t *testing.T) {
	l, ok := argvLine([]any{"gcloud", "compute", "instances", "list", "--filter=status=RUNNING AND name~x", "--limit=5"}, func(s string) string { return s })
	if !ok || l != `gcloud compute instances list "--filter=status=RUNNING AND name~x" --limit=5` {
		t.Fatalf("%q", l)
	}
	if _, ok := argvLine([]any{1}, func(s string) string { return s }); ok {
		t.Fatal("numbers")
	}
}

func TestRulesFileRoundTripAndRefusals(t *testing.T) {
	dir := t.TempDir()
	if r, err := ReadRules(dir, ""); r != nil || err != nil {
		t.Fatalf("no file: %v %v", r, err)
	}
	r := testRules(t)
	hash, err := WriteRules(dir, r, 0o600)
	if err != nil || len(hash) != 64 {
		t.Fatalf("%q %v", hash, err)
	}
	got, err := ReadRules(dir, hash)
	if err != nil || len(got.Sets) != 1 || got.Sets[0].ID != "read-vms" {
		t.Fatalf("%+v %v", got, err)
	}
	// a shell smuggled into the file is refused when it is read, even with a
	// matching hash (the validation is the second line)
	b, _ := os.ReadFile(filepath.Join(dir, RulesFile))
	bad := strings.Replace(string(b), `"program": "gcloud"`, `"program": "bash"`, 1)
	if err := os.WriteFile(filepath.Join(dir, RulesFile), []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadRules(dir, HashRules([]byte(bad))); err == nil {
		t.Fatal("a shell in commands.json was accepted")
	}
	if err := os.WriteFile(filepath.Join(dir, RulesFile), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadRules(dir, HashRules([]byte("{"))); err == nil {
		t.Fatal("garbage accepted")
	}
	ClearRules(dir)
	if r, err := ReadRules(dir, ""); r != nil || err != nil {
		t.Fatalf("after clear: %v %v", r, err)
	}
	// a link in place of the file is not followed
	if runtime.GOOS != "windows" {
		other := filepath.Join(t.TempDir(), "x.json")
		_ = os.WriteFile(other, b, 0o600)
		if err := os.Symlink(other, filepath.Join(dir, RulesFile)); err == nil {
			if r, err := ReadRules(dir, hash); r != nil || err == nil {
				t.Fatalf("a linked commands.json was read: %v %v", r, err)
			}
		}
	}
}

// A commands.json the agent changed, planted or deleted switches everything
// off: the host's hash is what counts.
func TestTamperedRulesFileIsRefused(t *testing.T) {
	dir := t.TempDir()
	hash, err := WriteRules(dir, testRules(t), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, RulesFile)
	orig, _ := os.ReadFile(path)
	// a harmless-looking edit: the file is still valid rules
	edited := strings.Replace(string(orig), `"title": `, `"title": "x`, 1)
	if err := os.WriteFile(path, []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}
	if r, err := ReadRules(dir, hash); r != nil || err == nil || !strings.Contains(err.Error(), "hash check failed") {
		t.Fatalf("edited file accepted: %v %v", r, err)
	}
	// a file with no hash from the host (planted)
	if r, err := ReadRules(dir, ""); r != nil || err == nil {
		t.Fatalf("planted file accepted: %v %v", r, err)
	}
	// the file deleted
	_ = os.Remove(path)
	if r, err := ReadRules(dir, hash); r != nil || err == nil {
		t.Fatalf("missing file accepted: %v %v", r, err)
	}
	// the original again is fine
	_ = os.WriteFile(path, orig, 0o600)
	if r, err := ReadRules(dir, hash); err != nil || r == nil {
		t.Fatalf("%v %v", r, err)
	}
}

func TestByokRunCommandGoesThroughTheRules(t *testing.T) {
	r := testRules(t)
	for _, access := range []string{model.AccessRead, model.AccessEdit} {
		tb, err := newToolbox(t.TempDir(), nil, access, func(string, ...any) {})
		if err != nil {
			t.Fatal(err)
		}
		has := func() bool {
			for _, d := range tb.defs() {
				if d.Name == "run_command" {
					return true
				}
			}
			return false
		}
		if has() {
			t.Fatalf("%s: run_command without rules", access)
		}
		if _, err := tb.call(context.Background(), "run_command", `{"command":"id"}`); err == nil {
			t.Fatalf("%s: run_command called without rules", access)
		}
		tb.cmd = &agentcmd.Runner{Rules: r}
		if !has() {
			t.Fatalf("%s: no run_command with rules", access)
		}
		// the shell form is refused, the argv form is checked against the rules
		for _, args := range []string{`{"command":"gcloud compute instances list"}`, `{"argv":["gcloud","compute","instances","delete","x"]}`, `{"argv":["sh","-c","id"]}`, `{"argv":["gcloud"],"command":"id"}`, `{}`} {
			_, err := tb.call(context.Background(), "run_command", args)
			if err == nil {
				t.Fatalf("%s %s: accepted", access, args)
			}
		}
		_, err = tb.call(context.Background(), "run_command", `{"argv":["gcloud","compute","instances","delete","x"]}`)
		if !strings.Contains(err.Error(), "not an allowed command") {
			t.Fatalf("%v", err)
		}
	}
	// full access keeps its shell tool: the argv tool is not added next to it
	tb, _ := newToolbox(t.TempDir(), nil, model.AccessFull, func(string, ...any) {})
	tb.cmd = &agentcmd.Runner{Rules: r}
	n := 0
	for _, d := range tb.defs() {
		if d.Name == "run_command" {
			n++
			if _, ok := d.Schema["properties"].(map[string]any)["command"]; !ok {
				t.Fatalf("full access run_command is not the shell tool: %v", d.Schema)
			}
		}
	}
	if n != 1 {
		t.Fatalf("%d run_command tools", n)
	}
}

func TestArgvIsRedactedBeforeItIsQuoted(t *testing.T) {
	// a secret with a space and a quote in it would not match once quoted
	red := func(s string) string { return strings.ReplaceAll(s, `s3 "cret`, "[x]") }
	l, ok := argvLine([]any{"gcloud", "--filter=name=s3 \"cret"}, red)
	if !ok || strings.Contains(l, "cret") || !strings.Contains(l, "[x]") {
		t.Fatalf("%q", l)
	}
}
