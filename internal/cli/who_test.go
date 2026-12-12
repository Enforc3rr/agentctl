package cli

import (
	"time"

	"encoding/json"
	"github.com/Enforc3rr/agentctl/internal/module"
	"strings"
	"testing"
)

func TestWho(t *testing.T) {
	setup(t)
	for _, args := range [][]string{
		{"agent", "create", "bot-2", "--runtime", "none"},
		{"agent", "create", "bot-1", "--runtime", "none"},
		{"role", "create", "reader", "-m", "clifake", "--set", "perms=[read]"},
		{"role", "create", "wild", "-m", "clifake", "--set", "perms=[re*]", "--no-check"},
		{"bind", "bot-2", "reader"},
		{"bind", "bot-1", "reader", "--for", "3h"},
	} {
		if _, _, err := run(t, args...); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
	out, _, err := run(t, "who", "READ")
	if err != nil {
		t.Fatal(err)
	}
	want := "READ\n" +
		"  [CLIFAKE] role reader (grants read)\n" +
		"    - agent bot-1  (expires in 2h59m)\n" + // time-dependent, see below
		"    - agent bot-2\n" +
		"  [CLIFAKE] role wild (grants re*)\n" +
		"    - no agents bound\n"
	if i := strings.Index(out, "  (expires in "); i < 0 || strings.Replace(want, "  (expires in 2h59m)", out[i:i+strings.Index(out[i:], ")")+1], 1) != out {
		t.Fatalf("who = %q", out)
	}
	out, _, err = run(t, "who", "write", "-m", "clifake")
	if err != nil || out != "No role grants write.\n" {
		t.Fatalf("who write = %q, %v", out, err)
	}
	out, _, err = run(t, "--json", "who", "read")
	var got []struct {
		Role   string
		Agents []struct{ Name string }
	}
	if err != nil || json.Unmarshal([]byte(out), &got) != nil || len(got) != 2 || len(got[0].Agents) != 2 || got[0].Agents[0].Name != "bot-1" {
		t.Fatalf("json = %q, %v", out, err)
	}
	if _, _, err := run(t, "who", "read", "-m", "nope"); err == nil {
		t.Fatal("unknown module accepted")
	}
	out, _, _ = run(t, "role", "show", "reader")
	if !strings.Contains(out, "bot-1 (expires in ") || !strings.Contains(out, "bot-2") {
		t.Fatalf("role show = %q", out)
	}
	out, _, _ = run(t, "--json", "role", "show", "reader")
	if !strings.Contains(out, `"agents"`) || !strings.Contains(out, `"bindings"`) || !strings.Contains(out, `"agent": "bot-1"`) {
		t.Fatalf("role show json = %q", out)
	}
}

// cliNoRefs can't list permissions offline.
type cliNoRefs struct{ cliFake }

func (cliNoRefs) Info() module.Info { return module.Info{Name: "clinorefs"} }
func (cliNoRefs) RolePermissions()  {}

func init() { module.Register(cliNoRefs{}) }

func TestWhoAllRolesSkipped(t *testing.T) {
	setup(t)
	if _, _, err := run(t, "role", "create", "nr", "-m", "clinorefs", "--set", "perms=[read]", "--no-check"); err != nil {
		t.Fatal(err)
	}
	out, _, err := run(t, "who", "read")
	if err != nil || !strings.Contains(out, "No role grants read (1 role(s) skipped, see below).") || !strings.Contains(out, "nr (module clinorefs can't list its permissions offline)") {
		t.Fatalf("who = %q, %v", out, err)
	}
	// With a filter for another module the skipped role is not mentioned.
	out, _, _ = run(t, "who", "read", "-m", "clifake")
	if out != "No role grants read.\n" {
		t.Fatalf("filtered = %q", out)
	}
}

func TestRoleShowJSONShape(t *testing.T) {
	setup(t)
	for _, args := range [][]string{
		{"agent", "create", "a1", "--runtime", "none"},
		{"agent", "create", "a2", "--runtime", "none"},
		{"role", "create", "r", "-m", "clifake", "--set", "perms=[read]"},
		{"role", "create", "empty", "-m", "clifake", "--set", "perms=[read]"},
		{"bind", "a1", "r", "--for", "3h"},
		{"bind", "a2", "r"},
	} {
		if _, _, err := run(t, args...); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
	out, _, err := run(t, "--json", "role", "show", "r")
	var got struct {
		Agents   []string
		Bindings []map[string]any
	}
	if err != nil || json.Unmarshal([]byte(out), &got) != nil || len(got.Agents) != 2 || len(got.Bindings) != 2 {
		t.Fatalf("json = %q, %v", out, err)
	}
	b := got.Bindings[0]
	if _, err := time.Parse(time.RFC3339, b["expires_at"].(string)); err != nil || b["expired"] != false || b["agent"] != "a1" {
		t.Fatalf("binding with expiry = %v", b)
	}
	if _, has := got.Bindings[1]["expires_at"]; has || got.Bindings[1]["expired"] != false {
		t.Fatalf("binding without expiry = %v", got.Bindings[1])
	}
	out, _, _ = run(t, "--json", "role", "show", "empty")
	if !strings.Contains(out, `"agents": []`) || !strings.Contains(out, `"bindings": []`) {
		t.Fatalf("empty role json = %q", out)
	}
}
