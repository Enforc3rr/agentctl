package kubernetes

import (
	"strings"
	"testing"

	"github.com/Enforc3rr/agentctl/internal/module"
)

func TestEditClusterRole(t *testing.T) {
	k := &Kube{}
	valid := func(s map[string]any) {
		t.Helper()
		if err := k.ValidateRole(&module.Env{}, s); err != nil {
			t.Fatalf("edit produced an invalid spec %v: %v", s, err)
		}
	}
	spec := map[string]any{"namespace": "default", "cluster_role": "view"}
	valid(spec)
	// Adding a ClusterRole replaces the current one: a role binds exactly one.
	got, err := k.AddPermissions(spec, []string{"edit"})
	if err != nil || module.Str(got, "cluster_role") != "edit" {
		t.Fatalf("replace: %v, %v", got, err)
	}
	valid(got)
	if module.Str(spec, "cluster_role") != "view" {
		t.Fatalf("input mutated: %v", spec)
	}
	if again, err := k.AddPermissions(got, []string{"edit"}); err != nil || module.Str(again, "cluster_role") != "edit" {
		t.Fatalf("re-add: %v, %v", again, err)
	}
	if _, err := k.AddPermissions(spec, []string{"a", "b"}); err == nil {
		t.Fatal("two cluster roles accepted")
	}
	if _, err := k.AddPermissions(spec, []string{"pods: get"}); err == nil {
		t.Fatal("verb id accepted")
	}
	// Roles with inline rules are edited with role update, not mixed.
	rules := map[string]any{"namespace": "default", "rules": []any{map[string]any{"resources": []any{"pods"}, "verbs": []any{"get"}}}}
	valid(rules)
	if _, err := k.AddPermissions(rules, []string{"view"}); err == nil || !strings.Contains(err.Error(), "role update") {
		t.Fatalf("add to a rules role: %v", err)
	}
	// The cluster_role is the role's only permission, so removing it is refused with a way forward.
	if _, err := k.RemovePermissions(got, []string{"edit"}); err == nil || !strings.Contains(err.Error(), "only permission") {
		t.Fatalf("remove only: %v", err)
	}
	if _, err := k.RemovePermissions(got, []string{"view"}); err == nil || !strings.Contains(err.Error(), "view is not in this role") {
		t.Fatalf("remove absent: %v", err)
	}
}
