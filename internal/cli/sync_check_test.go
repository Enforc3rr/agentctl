package cli

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/workspace"
)

func mustRun(t *testing.T, args ...string) {
	t.Helper()
	if _, _, err := run(t, args...); err != nil {
		t.Fatalf("%v: %v", args, err)
	}
}

func exitOf(err error) int {
	var ee *ExitError
	if errors.As(err, &ee) {
		return ee.Code
	}
	if err != nil {
		return -1
	}
	return 0
}

// syncSetup makes agents a and b, roles r1 and r2, and binds a/r1 and b/r2.
func syncSetup(t *testing.T) {
	t.Helper()
	setup(t)
	mustRun(t, "agent", "create", "a", "--runtime", "none")
	mustRun(t, "agent", "create", "b", "--runtime", "none")
	mustRun(t, "role", "create", "r1", "-m", "clifake", "--set", "perms=[read]")
	mustRun(t, "role", "create", "r2", "-m", "clifake", "--set", "perms=[read]")
	mustRun(t, "bind", "a", "r1")
	mustRun(t, "bind", "b", "r2")
}

func updateBindings(t *testing.T, fn func(st *model.State, b *model.Binding)) {
	t.Helper()
	ws, err := workspace.Open(os.Getenv("AGENTCTL_WORKSPACE"))
	if err != nil {
		t.Fatal(err)
	}
	if err := ws.Update(func(st *model.State) error {
		for _, b := range st.Bindings {
			fn(st, b)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestSyncCheckInSync(t *testing.T) {
	syncSetup(t)
	cliFakeInSync = true
	out, _, err := run(t, "sync", "--check")
	if err != nil || exitOf(err) != 0 {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(out, "a / r1: in sync") || !strings.Contains(out, "b / r2: in sync") || !strings.Contains(out, "Everything is in sync.") {
		t.Fatalf("out = %q", out)
	}
}

func TestSyncCheckDriftIsReadOnly(t *testing.T) {
	syncSetup(t)
	ws, _ := workspace.Open(os.Getenv("AGENTCTL_WORKSPACE"))
	before, _ := ws.Load()
	out, _, err := run(t, "sync", "--check")
	if exitOf(err) != 2 {
		t.Fatalf("exit = %d (%v)", exitOf(err), err)
	}
	if err.Error() != "exit status 2" {
		t.Fatalf("drift error text %q", err)
	}
	if !strings.Contains(out, "a / r1: drift") || !strings.Contains(out, "+ create  res-a") {
		t.Fatalf("out = %q", out)
	}
	after, _ := ws.Load()
	if after.Revision != before.Revision {
		t.Fatalf("state revision changed %d -> %d", before.Revision, after.Revision)
	}
}

func TestSyncCheckExpiredIncompleteError(t *testing.T) {
	syncSetup(t)
	cliFakeInSync = true
	past := time.Now().Add(-time.Minute)
	updateBindings(t, func(st *model.State, b *model.Binding) {
		if st.AgentByID(b.AgentID).Name == "a" {
			b.ExpiresAt = &past
		} else {
			b.Incomplete = true
		}
	})
	out, _, err := run(t, "sync", "--check")
	if exitOf(err) != 2 {
		t.Fatalf("incomplete should be drift (exit 2), got %d", exitOf(err))
	}
	if !strings.Contains(out, "a / r1: expired") || !strings.Contains(out, "b / r2: incomplete: bind again to finish") {
		t.Fatalf("out = %q", out)
	}
	// Expired alone is drift too: the cloud access stays until `expire` runs.
	updateBindings(t, func(st *model.State, b *model.Binding) { b.Incomplete = false })
	if _, _, err := run(t, "sync", "--check"); exitOf(err) != 2 {
		t.Fatalf("expired only: want exit 2, got %v", err)
	}
	// A mistyped filter is an error, not an empty pass.
	for _, f := range [][]string{{"--agent", "nobody"}, {"--role", "nothing"}} {
		if _, _, err := run(t, append([]string{"sync", "--check"}, f...)...); err == nil || exitOf(err) == 0 {
			t.Fatalf("%v: want an error, got %v", f, err)
		}
	}
	// Plan errors win over drift and do not stop other bindings.
	updateBindings(t, func(st *model.State, b *model.Binding) { b.ExpiresAt = nil })
	cliFakeInSync = false
	cliFakePlanErr = errors.New("cloud down")
	out, _, err = run(t, "sync", "--check")
	if exitOf(err) != 1 || strings.Count(out, "error: cloud down") != 2 {
		t.Fatalf("exit %d, out = %q", exitOf(err), out)
	}
}

func TestSyncCheckJSONAndFilters(t *testing.T) {
	syncSetup(t)
	out, _, err := run(t, "sync", "--check", "--json")
	if exitOf(err) != 2 {
		t.Fatalf("exit = %d", exitOf(err))
	}
	var rows []map[string]any
	if err := json.Unmarshal([]byte(out), &rows); err != nil || len(rows) != 2 {
		t.Fatalf("json: %v, %q", err, out)
	}
	r := rows[0]
	if r["agent"] != "a" || r["role"] != "r1" || r["module"] != "clifake" || r["status"] != "drift" || len(r["changes"].([]any)) != 1 {
		t.Fatalf("row = %v", r)
	}
	if _, has := r["error"]; has {
		t.Fatalf("error key on non-error row: %v", r)
	}

	cliFakeInSync = true
	out, _, err = run(t, "sync", "--check", "--json", "--agent", "b")
	if err != nil {
		t.Fatal(err)
	}
	rows = nil
	_ = json.Unmarshal([]byte(out), &rows)
	if len(rows) != 1 || rows[0]["agent"] != "b" || rows[0]["status"] != "in_sync" || rows[0]["changes"] == nil {
		t.Fatalf("agent filter rows = %v", rows)
	}
	out, _, _ = run(t, "sync", "--check", "--role", "r1")
	if strings.Contains(out, "b / r2") || !strings.Contains(out, "a / r1") {
		t.Fatalf("role filter out = %q", out)
	}
	_, _, err = run(t, "sync", "--check", "--json", "--agent", "nobody")
	if err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("unknown agent: %v", err)
	}
}

func TestSyncAgentFilterApplies(t *testing.T) {
	syncSetup(t)
	out, errOut, err := run(t, "sync", "--agent", "a")
	if err != nil || !strings.Contains(out, "Synced 1 binding(s).") || strings.Contains(errOut, "b / r2") {
		t.Fatalf("out %q err %q: %v", out, errOut, err)
	}
}
