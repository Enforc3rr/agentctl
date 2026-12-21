package app

import (
	"os"
	"path/filepath"
	goruntime "runtime"
	"testing"

	"github.com/Enforc3rr/agentctl/internal/model"
)

// A Docker agent can write its folder, so it could put a link where the host
// chmods and writes. WriteCredentials must refuse it and touch nothing else.
func TestWriteCredentialsRefusesLinks(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("symlinks")
	}
	a := newApp(t)
	ag, err := a.CreateAgent(CreateAgentOpts{Name: "bot", Kind: "custom", Runtime: model.Runtime{Type: "local", Command: []string{"true"}}})
	if err != nil {
		t.Fatal(err)
	}
	dir, _ := a.WS.AgentDir(ag.ID)
	victim := t.TempDir()
	if err := os.Chmod(victim, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, filepath.Join(dir, "credentials")); err != nil {
		t.Skip("no symlinks")
	}
	is := &Issued{Env: map[string]string{"A": "b"}, Files: map[string]string{"tok": "secret"}}
	if _, err := a.WriteCredentials(ag, is); err == nil {
		t.Fatal("followed a linked credentials folder")
	}
	if ents, _ := os.ReadDir(victim); len(ents) != 0 {
		t.Fatalf("wrote into the link target: %v", ents)
	}
	if fi, _ := os.Stat(victim); fi.Mode().Perm() != 0o755 {
		t.Fatalf("chmod followed the link: %v", fi.Mode())
	}
	// a link in place of the agent folder itself
	_ = os.Remove(filepath.Join(dir, "credentials"))
	moved := dir + ".real"
	if err := os.Rename(dir, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, dir); err != nil {
		t.Skip("no symlinks")
	}
	if _, err := a.WriteCredentials(ag, is); err == nil {
		t.Fatal("followed a linked agent folder")
	}
	if ents, _ := os.ReadDir(victim); len(ents) != 0 {
		t.Fatalf("wrote into the link target: %v", ents)
	}
	// the normal case still works, and prunes files of unbound roles
	_ = os.Remove(dir)
	_ = os.Rename(moved, dir)
	if _, err := a.WriteCredentials(ag, is); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(dir, "credentials", "stale"), []byte("x"), 0o600)
	if _, err := a.WriteCredentials(ag, is); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "credentials", "stale")); err == nil {
		t.Fatal("a file of an unbound role was kept")
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "credentials", "tok")); string(b) != "secret" {
		t.Fatalf("%q", b)
	}
}

// Stopping an agent removes its credentials folder, and a link the agent put
// there must not lead the removal to someone else's files.
func TestStopRemovesCredentialsWithoutFollowingLinks(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("symlinks")
	}
	a := newApp(t)
	ag, err := a.CreateAgent(CreateAgentOpts{Name: "bot", Kind: "custom", Runtime: model.Runtime{Type: "local", Command: []string{"true"}}})
	if err != nil {
		t.Fatal(err)
	}
	dir, _ := a.WS.AgentDir(ag.ID)
	victim := t.TempDir()
	keep := filepath.Join(victim, "keep.txt")
	if err := os.WriteFile(keep, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, filepath.Join(dir, "credentials")); err != nil {
		t.Skip("no symlinks")
	}
	a.wipeCredentials(ag.ID)
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("the removal followed the link: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "credentials")); err == nil {
		t.Fatal("the link is still there")
	}
}
