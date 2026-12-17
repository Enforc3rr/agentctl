package gcp

import (
	"testing"

	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
)

func TestFlowBuildAndMatch(t *testing.T) {
	g := &GCP{}
	var _ module.Flower = g
	d, err := g.BuildRole(nil, map[string]string{"project": "p1", "level": "bigquery"})
	if err != nil || d.Name != "gcp-p1-bigquery-read" || len(module.StrList(d.Spec, "roles")) != 2 || module.Str(d.Spec, "project") != "p1" {
		t.Fatalf("%+v %v", d, err)
	}
	if _, err := g.BuildRole(nil, map[string]string{"level": "x"}); err == nil {
		t.Fatal("unknown level")
	}
	roles := []*model.Role{{Name: "v", Spec: map[string]any{"project": "p1", "roles": []any{"roles/viewer"}}}, {Name: "v2", Spec: map[string]any{"project": "p2", "roles": []any{"roles/viewer"}}}}
	got, _ := g.MatchRoles(nil, map[string]string{"project": "p1", "level": "view"}, roles)
	if len(got) != 1 || got[0].Role != "v" {
		t.Fatalf("%+v", got)
	}
}
