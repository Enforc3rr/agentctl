package kubernetes

import (
	"fmt"
	"strings"

	"github.com/Enforc3rr/agentctl/internal/module"
)

// AddPermissions sets the spec's cluster_role (module.PermissionEditor). A
// role binds one ClusterRole, so a different one already set is an error.
// Inline rules are left alone.
func (k *Kube) AddPermissions(spec map[string]any, ids []string) (map[string]any, error) {
	if len(ids) != 1 {
		return nil, fmt.Errorf("a kubernetes role binds exactly one cluster_role: add one at a time")
	}
	id := ids[0]
	if strings.ContainsAny(id, " :") {
		return nil, fmt.Errorf("%q is not a ClusterRole name (verbs belong in inline rules)", id)
	}
	if cur := module.Str(spec, "cluster_role"); cur != "" && cur != id {
		return nil, fmt.Errorf("this role already has cluster_role %s: remove it first with `agentctl role remove ROLE %s`", cur, cur)
	}
	out := module.CopySpec(spec)
	out["cluster_role"] = id
	return out, nil
}

// RemovePermissions clears the spec's cluster_role (module.PermissionEditor).
func (k *Kube) RemovePermissions(spec map[string]any, ids []string) (map[string]any, error) {
	cur := module.Str(spec, "cluster_role")
	var missing []string
	for _, id := range ids {
		if cur == "" || id != cur {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		return nil, module.NotInRole(missing)
	}
	out := module.CopySpec(spec)
	delete(out, "cluster_role")
	return out, nil
}
