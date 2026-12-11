package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newWS(t *testing.T) (*Workspace, *[]string) {
	t.Helper()
	t.Setenv("AGENTCTL_IDENTITY", "")
	t.Setenv("AGENTCTL_IDENTITY_FILE", filepath.Join(t.TempDir(), "id"))
	ws, err := Init(t.TempDir(), "t", "me")
	if err != nil {
		t.Fatal(err)
	}
	var warns []string
	ws.OnWarn = func(m string) { warns = append(warns, m) }
	return ws, &warns
}

func TestInitRefusesExistingState(t *testing.T) {
	ws, _ := newWS(t)
	os.Remove(filepath.Join(ws.Dir, ConfigFile))
	if _, err := Init(ws.Dir, "t", "me"); err == nil || !strings.Contains(err.Error(), "state.age exists") {
		t.Fatalf("want refusal, got %v", err)
	}
}

func TestRevisionRollbackWarning(t *testing.T) {
	ws, warns := newWS(t)
	st, err := ws.Load()
	if err != nil {
		t.Fatal(err)
	}
	old, _ := os.ReadFile(filepath.Join(ws.Dir, StateFile))
	for i := 0; i < 2; i++ {
		if err := ws.Save(st); err != nil {
			t.Fatal(err)
		}
	}
	if len(*warns) != 0 {
		t.Fatalf("unexpected warnings %v", *warns)
	}
	os.WriteFile(filepath.Join(ws.Dir, StateFile), old, 0o600) // roll back
	if _, err := ws.Load(); err != nil {
		t.Fatal(err)
	}
	if len(*warns) != 1 || !strings.Contains((*warns)[0], "rolled back") {
		t.Fatalf("want rollback warning, got %v", *warns)
	}
}

func TestRecipientChangeWarning(t *testing.T) {
	ws, warns := newWS(t)
	if _, err := ws.Load(); err != nil {
		t.Fatal(err)
	}
	ws.Config.Recipients = append(ws.Config.Recipients, Recipient{Name: "x", Key: "age1xxx"})
	if _, err := ws.Load(); err != nil {
		t.Fatal(err)
	}
	if len(*warns) != 1 || !strings.Contains((*warns)[0], "recipient list") {
		t.Fatalf("want recipient warning, got %v", *warns)
	}
}
