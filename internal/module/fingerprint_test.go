package module

import (
	"os"
	"path/filepath"
	"testing"
)

func TestInsideWorkspaceChecksLiteralAndResolvedPaths(t *testing.T) {
	ws, out := t.TempDir(), t.TempDir()
	t.Setenv("AGENTCTL_WORKSPACE", ws)
	if err := os.WriteFile(filepath.Join(ws, "in"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(out, "out"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// A link inside the workspace pointing out: the literal path is inside.
	if err := os.Symlink(filepath.Join(out, "out"), filepath.Join(ws, "link-out")); err != nil {
		t.Skip("symlinks unavailable")
	}
	// A link outside pointing in: the resolved path is inside.
	if err := os.Symlink(filepath.Join(ws, "in"), filepath.Join(out, "link-in")); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]bool{
		filepath.Join(ws, "in"):       true,
		filepath.Join(ws, "link-out"): true,
		filepath.Join(out, "link-in"): true,
		filepath.Join(out, "out"):     false,
	} {
		if got := InsideWorkspace(path); got != want {
			t.Errorf("InsideWorkspace(%s) = %v, want %v", path, got, want)
		}
	}
}
