package cli

import (
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"
)

func TestClaudeTokenCommands(t *testing.T) {
	setup(t)
	const tok = "sk-ant-oat01-SECRETSECRETSECRET"
	out, errs, err := runIn(t, tok+"\n", "claude", "token", "set")
	if err != nil || strings.Contains(out+errs, tok) || !strings.Contains(out, "Stored the Claude token") {
		t.Fatalf("set: %q %q %v", out, errs, err)
	}
	for _, args := range [][]string{{"claude", "token", "status"}, {"--json", "claude", "token", "status"}, {"audit"}, {"secret", "list"}, {"provider", "list"}} {
		o, e, err := runIn(t, "", args...)
		if err != nil || strings.Contains(o+e, tok) || strings.Contains(o+e, "SECRETSECRET") {
			t.Fatalf("%v: %q %q %v", args, o, e, err)
		}
	}
	if o, _, _ := runIn(t, "", "claude", "token", "status"); !strings.Contains(o, "A Claude token is stored") {
		t.Fatalf("status: %q", o)
	}
	// a key with spaces is refused, and a token is never taken from argv
	if _, _, err := runIn(t, "two words\n", "claude", "token", "set"); err == nil {
		t.Fatal("accepted a token with a space")
	}
	if _, _, err := runIn(t, "", "claude", "token", "set", "sk-ant-in-argv"); err == nil {
		t.Fatal("a token on the command line must not be accepted")
	}
	if _, _, err := runIn(t, "", "claude", "token", "remove"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runIn(t, "", "claude", "token", "remove"); err == nil {
		t.Fatal("removing twice")
	}
	if o, _, _ := runIn(t, "", "claude", "token", "status"); !strings.Contains(o, "No Claude token") {
		t.Fatalf("status: %q", o)
	}
}

func fakeBuildDocker(t *testing.T) string {
	t.Helper()
	if goruntime.GOOS == "windows" {
		t.Skip("shell scripts")
	}
	dir := t.TempDir()
	script := `#!/bin/sh
D='` + dir + `'
echo "$@" >> "$D/calls"
case "$1" in
version) echo 27 ;;
image) if [ -f "$D/built" ]; then echo "agentctl $(cat $D/built)"; else echo 'Fehler' >&2; exit 1; fi ;;
build) echo '#1 [fetch 1/2] FROM debian'; echo '#2 [tool-gcloud 2/2] RUN fetch'; echo '#1 DONE 1s'; echo '#2 DONE 2s'
  for a in "$@"; do case "$a" in io.agentctl.dockerfile-sha256=*) echo "${a#*=}" > "$D/built" ;; esac; done ;;
*) exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENTCTL_DOCKER", filepath.Join(dir, "docker"))
	return dir
}

func TestImageBuildCommandWithTools(t *testing.T) {
	setup(t)
	dir := fakeBuildDocker(t)
	out, errs, err := runIn(t, "", "image", "build", "claude-code", "--tool", "gcloud")
	if err != nil || !strings.Contains(out, "Built agentctl/claude-code:") || strings.Contains(out, ":local") {
		t.Fatalf("%q %q %v", out, errs, err)
	}
	if !strings.Contains(errs, "Setting up the agent image: installing gcloud") || !strings.Contains(errs, "of 2") {
		t.Fatalf("no progress on stderr: %q", errs)
	}
	calls, _ := os.ReadFile(filepath.Join(dir, "calls"))
	if strings.Count(string(calls), "build --progress") != 1 {
		t.Fatalf("calls: %s", calls)
	}
	// an unknown tool is a clear message, not a build
	if _, _, err := runIn(t, "", "image", "build", "codex", "--tool", "kubectl"); err == nil || !strings.Contains(err.Error(), "does not know how to install") {
		t.Fatalf("unknown tool: %v", err)
	}
	// built already: nothing more is built
	if _, _, err := runIn(t, "", "image", "build", "claude-code", "--tool", "gcloud"); err != nil {
		t.Fatal(err)
	}
	calls, _ = os.ReadFile(filepath.Join(dir, "calls"))
	if strings.Count(string(calls), "build --progress") != 1 {
		t.Fatalf("rebuilt: %s", calls)
	}
}

func TestLaunchInDockerSetsTheImageUpByItself(t *testing.T) {
	setup(t)
	dir := fakeBuildDocker(t)
	if _, _, err := runIn(t, "", "config", "set", "control.listen", ":7443"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runIn(t, "sk-test-ABCDEFGHIJKLMNOP1234\n", "provider", "set", "openai"); err != nil {
		t.Fatal(err)
	}
	out, errs, err := runIn(t, "", "launch", "coder", "--kind", "codex", "--runtime", "docker", "--no-start")
	if err != nil {
		t.Fatalf("launch: %v\n%s\n%s", err, out, errs)
	}
	if !strings.Contains(errs, "Setting up the agent image") || strings.Contains(out+errs, "agentctl image build") {
		t.Fatalf("stderr: %q", errs)
	}
	list, _, _ := runIn(t, "", "--json", "agent", "list")
	if !strings.Contains(list, "agentctl/codex:") || strings.Contains(list, "codex:local") {
		t.Fatalf("list: %s", list)
	}
	// a custom image is never replaced and never built
	calls, _ := os.ReadFile(filepath.Join(dir, "calls"))
	n := strings.Count(string(calls), "build --progress")
	if _, _, err := runIn(t, "", "launch", "own", "--kind", "codex", "--runtime", "docker", "--no-start", "--image", "mine/codex:1"); err != nil {
		t.Fatal(err)
	}
	calls, _ = os.ReadFile(filepath.Join(dir, "calls"))
	if strings.Count(string(calls), "build --progress") != n {
		t.Fatal("a custom image was built over")
	}
	list, _, _ = runIn(t, "", "--json", "agent", "list")
	if !strings.Contains(list, "mine/codex:1") {
		t.Fatalf("custom image lost: %s", list)
	}
}

func TestWhoPaysIsSaidWhenCredentialsChange(t *testing.T) {
	setup(t)
	if _, _, err := runIn(t, "sk-ant-oat01-AAAAAAAAAAAAAAAAAAAAAA\n", "claude", "token", "set"); err != nil {
		t.Fatal(err)
	}
	// a key stored later does not take over
	_, errs, err := runIn(t, "sk-ant-api03-BBBBBBBBBBBBBBBBBBBBBB\n", "provider", "set", "anthropic")
	if err != nil || !strings.Contains(errs, "keep signing in with your Claude subscription") || !strings.Contains(errs, "claude token use apikey") {
		t.Fatalf("%q %v", errs, err)
	}
	// the chosen one removed: say what the agents do now
	_, errs, err = runIn(t, "", "claude", "token", "remove")
	if err != nil || !strings.Contains(errs, "will not start until") || !strings.Contains(errs, "not used unless you switch") {
		t.Fatalf("%q %v", errs, err)
	}
	// switching on purpose works, and the choice is not in any listing as a secret
	if out, _, err := runIn(t, "", "claude", "token", "use", "apikey"); err != nil || !strings.Contains(out, "Anthropic API key") {
		t.Fatalf("%q %v", out, err)
	}
	if out, _, _ := runIn(t, "", "secret", "list"); strings.Contains(out, "signin") {
		t.Fatalf("the choice is listed as a secret: %q", out)
	}
}
