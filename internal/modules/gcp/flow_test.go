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

func TestVMLevelAndWords(t *testing.T) {
	g := &GCP{}
	d, err := g.BuildRole(nil, map[string]string{"project": "p1", "level": "vms"})
	if err != nil || d.Name != "gcp-p1-vm-viewer" || module.StrList(d.Spec, "roles")[0] != "roles/compute.viewer" {
		t.Fatalf("%+v %v", d, err)
	}
	f, _ := g.Flow(nil)
	var level module.FlowQuestion
	for _, q := range f.Questions {
		if q.ID == "level" {
			level = q
		}
	}
	if level.Options[0].Value != "vms" || len(level.Options[0].Words) == 0 {
		t.Fatalf("the VM level is offered first, with its words: %+v", level.Options[0])
	}
	sets, _ := g.CommandSets(nil)
	if err := module.ValidateCommandSets(sets); err != nil {
		t.Fatal(err)
	}
	for _, s := range sets {
		if len(s.Words) == 0 {
			t.Errorf("set %s has no request words", s.ID)
		}
	}
}
