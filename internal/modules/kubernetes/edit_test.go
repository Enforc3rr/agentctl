package kubernetes

import (
	"strings"
	"testing"

	"github.com/Enforc3rr/agentctl/internal/module"
)

func TestEditClusterRole(t *testing.T) {
	k := &Kube{}
	rules := []any{map[string]any{"resources": []any{"pods"}}}
	spec := map[string]any{"namespace": "default", "rules": rules}
	got, err := k.AddPermissions(spec, []string{"view"})
	if err != nil {
		t.Fatal(err)
	}
	if module.Str(got, "cluster_role") != "view" || len(module.Maps(got, "rules")) != 1 {
		t.Fatalf("got %v", got)
	}
	if spec["cluster_role"] != nil {
		t.Fatalf("input mutated: %v", spec)
	}
	// Same again is a no-op; a different one is a conflict.
	if again, err := k.AddPermissions(got, []string{"view"}); err != nil || module.Str(again, "cluster_role") != "view" {
		t.Fatalf("re-add: %v, %v", again, err)
	}
	_, err = k.AddPermissions(got, []string{"edit"})
	if err == nil || !strings.Contains(err.Error(), "already has cluster_role view") || !strings.Contains(err.Error(), "remove it first") {
		t.Fatalf("conflict: %v", err)
	}
	if _, err := k.AddPermissions(spec, []string{"a", "b"}); err == nil {
		t.Fatal("two cluster roles accepted")
	}
	if _, err := k.AddPermissions(spec, []string{"pods: get"}); err == nil {
		t.Fatal("verb id accepted")
	}
	got, err = k.RemovePermissions(got, []string{"view"})
	if err != nil || got["cluster_role"] != nil || len(module.Maps(got, "rules")) != 1 {
		t.Fatalf("remove: %v, %v", got, err)
	}
	if _, err := k.RemovePermissions(got, []string{"view"}); err == nil || !strings.Contains(err.Error(), "view is not in this role") {
		t.Fatalf("remove absent: %v", err)
	}
}
