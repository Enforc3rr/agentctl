package gcp

import "github.com/Enforc3rr/agentctl/internal/module"

// AddPermissions appends roles to the spec (module.PermissionEditor).
func (g *GCP) AddPermissions(spec map[string]any, ids []string) (map[string]any, error) {
	out := module.CopySpec(spec)
	module.SetList(out, "roles", module.AddToList(module.StrList(spec, "roles"), ids))
	return out, nil
}

// RemovePermissions drops roles from the spec (module.PermissionEditor).
func (g *GCP) RemovePermissions(spec map[string]any, ids []string) (map[string]any, error) {
	left, missing := module.RemoveFromList(module.StrList(spec, "roles"), ids)
	if len(missing) > 0 {
		return nil, module.NotInRole(missing)
	}
	out := module.CopySpec(spec)
	module.SetList(out, "roles", left)
	return out, nil
}
