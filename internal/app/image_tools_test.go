package app

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// TestRealImageHasWhatClaudeToolsNeed runs the tools Claude Code's Bash and
// file tools rely on in a real container of the image named by
// AGENTCTL_TEST_IMAGE (build it with `agentctl image build claude-code`), as a
// random uid with no passwd entry and a read-only root, the way agentctl runs
// it. No model is called. It skips itself without docker or the variable.
func TestRealImageHasWhatClaudeToolsNeed(t *testing.T) {
	img := os.Getenv("AGENTCTL_TEST_IMAGE")
	if img == "" {
		t.Skip("set AGENTCTL_TEST_IMAGE to an agentctl claude-code image to run this")
	}
	docker, err := exec.LookPath("docker")
	if err != nil {
		t.Skip("no docker")
	}
	script := `set -e
mkdir -p $HOME && touch $HOME/x
for c in bash sh ls cat cp mv rm mkdir find grep sed awk head tail sort tr wc xargs git ps curl jq tar gzip; do command -v $c >/dev/null || { echo "MISSING $c"; exit 1; }; done
echo "a b" | sed s/a/z/ | grep -q z
mkdir -p /tmp/r && cd /tmp/r && git init -q && git -c user.email=a@b -c user.name=n commit -q --allow-empty -m x
ps -o pid,comm >/dev/null
echo '{"a":1}' | jq -e .a >/dev/null
claude --version
/bin/sh -c "echo sh-ok"`
	out, err := exec.Command(docker, "run", "--rm", "--user", "31337:31337", "--read-only", "--tmpfs", "/tmp",
		"--cap-drop", "ALL", "--security-opt", "no-new-privileges", "-e", "HOME=/tmp/h", img, "bash", "-c", script).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "Claude Code") || !strings.Contains(string(out), "sh-ok") {
		t.Fatalf("%v\n%s", err, out)
	}
}
