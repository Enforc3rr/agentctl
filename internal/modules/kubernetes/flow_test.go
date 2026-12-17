package kubernetes

import (
	"testing"

	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
)

func TestFlowBuildAndMatch(t *testing.T) {
	k := &Kube{}
	var _ module.Flower = k
	d, err := k.BuildRole(nil, map[string]string{"namespace": "Staging", "access": "edit"})
	if err != nil || d.Name != "k8s-edit-staging" && d.Name != "k8s-edit-Staging" || module.Str(d.Spec, "cluster_role") != "edit" {
		t.Fatalf("%+v %v", d, err)
	}
	d, _ = k.BuildRole(nil, map[string]string{"access": "view"})
	if module.Str(d.Spec, "namespace") != "default" {
		t.Fatalf("%+v", d)
	}
	roles := []*model.Role{{Name: "v", Spec: map[string]any{"namespace": "default", "cluster_role": "view"}}, {Name: "e", Spec: map[string]any{"namespace": "default", "cluster_role": "edit"}}}
	got, _ := k.MatchRoles(nil, map[string]string{"access": "view"}, roles)
	if len(got) != 1 || got[0].Role != "v" {
		t.Fatalf("%+v", got)
	}
}
