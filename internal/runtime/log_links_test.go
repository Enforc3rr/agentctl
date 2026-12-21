package runtime

import (
	"bytes"
	"os"
	"path/filepath"
	goruntime "runtime"
	"testing"

	"github.com/Enforc3rr/agentctl/internal/model"
)

// agent.log lives in a folder the agent can write: a link there must be
// refused when the host opens it to write (Start) or to show it (Logs).
func TestAgentLogLinksAreNotFollowed(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("symlinks and sh")
	}
	dir := t.TempDir()
	victim := filepath.Join(t.TempDir(), "victim")
	if err := os.WriteFile(victim, []byte("SECRET\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, filepath.Join(dir, "agent.log")); err != nil {
		t.Skip("no symlinks")
	}
	ag := &model.Agent{Name: "a", Runtime: model.Runtime{Type: "local", Command: []string{"/bin/sh", "-c", "echo hi"}}}
	if _, err := (Local{}).Start(Spec{Agent: ag, AgentDir: dir}); err == nil {
		t.Fatal("Start wrote through a linked agent.log")
	}
	if b, _ := os.ReadFile(victim); string(b) != "SECRET\n" {
		t.Fatalf("the link target was changed: %q", b)
	}
	var out bytes.Buffer
	if err := (Local{}).Logs(ag, dir, &out); err == nil || out.Len() != 0 {
		t.Fatalf("Logs followed a link: %q %v", out.String(), err)
	}
}
