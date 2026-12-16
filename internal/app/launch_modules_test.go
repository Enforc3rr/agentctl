package app

import (
	"testing"

	"github.com/Enforc3rr/agentctl/internal/model"
)

func TestRoleOptionsOrderAndSummary(t *testing.T) {
	st := &model.State{
		Agents: []*model.Agent{{ID: "a1", Name: "a1"}},
		Roles: []*model.Role{
			{ID: "r1", Name: "zeta", Module: "aws", Spec: map[string]any{"managed_policies": []any{"p1", "p2"}}},
			{ID: "r2", Name: "alpha", Module: "aws", Description: "reads buckets"},
			{ID: "r3", Name: "other", Module: "gcp"},
		},
		Bindings: []*model.Binding{{ID: "b1", AgentID: "a1", RoleID: "r1"}},
	}
	got := RoleOptions(st, "aws")
	if len(got) < 4 || got[0].ID != "zeta" || got[1].ID != "alpha" || got[2].Preset == false {
		t.Fatalf("order: %+v", got)
	}
	if got[0].Detail != "managed_policies: p1, p2" || got[1].Detail != "reads buckets" {
		t.Fatalf("details: %q %q", got[0].Detail, got[1].Detail)
	}
	for _, o := range got {
		if o.ID == "other" {
			t.Fatal("role of another module listed")
		}
	}
	if ModuleLabel("github") != "GitHub" || ModuleLabel("echo") != "echo" {
		t.Fatal("labels")
	}
}
