package kubernetes

import (
	"fmt"
	"strings"

	"github.com/Enforc3rr/agentctl/internal/module"
)

// AddPermissions sets the spec's cluster_role (module.PermissionEditor). A
// role binds exactly one ClusterRole or one set of inline rules, so adding a
// ClusterRole replaces the current one, like a GitHub permission level.
// Roles with inline rules are edited with `role update`.
func (k *Kube) AddPermissions(spec map[string]any, ids []string) (map[string]any, error) {
	if len(ids) != 1 {
		return nil, fmt.Errorf("a kubernetes role binds exactly one cluster_role: add one at a time")
	}
	id := ids[0]
	if strings.ContainsAny(id, " :") {
		return nil, fmt.Errorf("%q is not a ClusterRole name (verbs belong in inline rules)", id)
	}
	if _, ok := spec["rules"]; ok {
		return nil, fmt.Errorf("this role uses inline rules, which role add can't edit: use `agentctl role update ROLE --spec-file ...`")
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
	// A role must grant something: its cluster_role is all it has.
	return nil, fmt.Errorf("%s is this role's only permission: add a different one to replace it (`agentctl role add ROLE CLUSTERROLE`), or delete the role", cur)
}
