package github

import (
	"testing"

	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
)

func TestFlowBuildAndMatch(t *testing.T) {
	g := &GitHub{}
	var _ module.Flower = g
	d, err := g.BuildRole(nil, map[string]string{"repositories": "web, api", "access": "write"})
	if err != nil || d.Name != "github-write-web-api" || module.StrMap(d.Spec, "permissions")["pull_requests"] != "write" {
		t.Fatalf("%+v %v", d, err)
	}
	if _, err := g.BuildRole(nil, map[string]string{"access": "read"}); err == nil {
		t.Fatal("no repositories")
	}
	roles := []*model.Role{
		{Name: "r", Spec: map[string]any{"repositories": []any{"api", "web"}, "permissions": map[string]any{"contents": "read", "metadata": "read"}}},
		{Name: "w", Spec: map[string]any{"repositories": []any{"api", "web"}, "permissions": map[string]any{"contents": "write", "pull_requests": "write", "metadata": "read"}}},
	}
	got, _ := g.MatchRoles(nil, map[string]string{"repositories": "web,api", "access": "read"}, roles)
	if len(got) != 1 || got[0].Role != "r" {
		t.Fatalf("%+v", got)
	}
}
