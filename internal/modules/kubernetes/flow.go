package kubernetes

import (
	"fmt"
	"strings"

	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
)

var kubeLevels = map[string]string{"view": "view", "edit": "edit"}

// Flow is the Kubernetes part of the AI panel (module.Flower).
func (k *Kube) Flow(*module.Env) (module.Flow, error) {
	return module.Flow{
		Questions: []module.FlowQuestion{
			{ID: "namespace", Prompt: "Which namespace?", Kind: module.QuestionText, Required: true, Default: "default"},
			{ID: "access", Prompt: "Read-only or edit?", Kind: module.QuestionChoice, Required: true, Options: []module.FlowOption{
				{Value: "view", Label: "Read-only", Hint: "the built-in view ClusterRole; cannot read secrets"},
				{Value: "edit", Label: "Edit", Hint: "the built-in edit ClusterRole",
					Warning: "edit can change workloads and read secrets in the namespace."},
			}},
		},
		Presets: []string{"k8s-view"},
	}, nil
}

// BuildRole proposes the role for the answers.
func (k *Kube) BuildRole(_ *module.Env, a map[string]string) (*module.RoleDraft, error) {
	cr, ok := kubeLevels[a["access"]]
	ns := strings.TrimSpace(a["namespace"])
	if ns == "" {
		ns = "default"
	}
	if !ok {
		return nil, fmt.Errorf("unknown access %q", a["access"])
	}
	return &module.RoleDraft{Name: module.RoleName("k8s", cr, ns), Spec: map[string]any{"namespace": ns, "cluster_role": cr},
		Description: cr + " in namespace " + ns, Summary: "Kubernetes " + ns + " · " + cr + " ClusterRole"}, nil
}

// MatchRoles finds existing roles for the namespace and ClusterRole.
func (k *Kube) MatchRoles(_ *module.Env, a map[string]string, roles []*model.Role) ([]module.RoleMatch, error) {
	cr, ok := kubeLevels[a["access"]]
	ns := strings.TrimSpace(a["namespace"])
	if ns == "" {
		ns = "default"
	}
	if !ok {
		return nil, nil
	}
	var out []module.RoleMatch
	for _, r := range roles {
		if module.Str(r.Spec, "namespace") == ns && module.Str(r.Spec, "cluster_role") == cr && len(module.Maps(r.Spec, "rules")) == 0 {
			out = append(out, module.RoleMatch{Role: r.Name, Reason: cr + " in " + ns})
		}
	}
	return out, nil
}
