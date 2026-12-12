package cli

import (
	"encoding/json"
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
