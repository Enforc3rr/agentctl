package github

import (
	"strings"
	"testing"

	"github.com/Enforc3rr/agentctl/internal/module"
)

func TestEditAddRemove(t *testing.T) {
	g := &GitHub{}
	spec := map[string]any{"owner": "acme", "permissions": map[string]any{"contents": "read", "issues": "write"}}
	got, err := g.AddPermissions(spec, []string{"contents:write", "pull_requests:read", "issues:write"})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"contents": "write", "issues": "write", "pull_requests": "read"}
	for k, v := range want {
		if module.StrMap(got, "permissions")[k] != v {
			t.Fatalf("permissions = %v", got["permissions"])
		}
	}
	if module.StrMap(spec, "permissions")["contents"] != "read" || got["owner"] != "acme" {
		t.Fatalf("input mutated: %v", spec)
	}
	if _, err := g.AddPermissions(spec, []string{"contents"}); err == nil {
		t.Fatal("id without level accepted")
	}
	// Remove by name, or by name:level when the level matches.
	got, err = g.RemovePermissions(got, []string{"contents", "issues:write"})
	if err != nil {
		t.Fatal(err)
	}
	if p := module.StrMap(got, "permissions"); len(p) != 1 || p["pull_requests"] != "read" {
		t.Fatalf("permissions = %v", p)
	}
	_, err = g.RemovePermissions(got, []string{"pull_requests:write"})
	if err == nil || !strings.Contains(err.Error(), "pull_requests:write is not in this role") {
		t.Fatalf("level mismatch: %v", err)
	}
	if _, err := g.RemovePermissions(got, []string{"gists"}); err == nil {
		t.Fatal("absent accepted")
	}
}
