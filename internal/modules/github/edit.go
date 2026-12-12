package github

import (
	"errors"
	"fmt"
	"strings"

	"github.com/Enforc3rr/agentctl/internal/module"
)

// AddPermissions sets App permissions from name:level ids. A new level for a
// permission already in the spec replaces the old one
// (module.PermissionEditor).
func (g *GitHub) AddPermissions(spec map[string]any, ids []string) (map[string]any, error) {
	if strings.ToLower(module.Str(spec, "auth")) == "pat" {
		return nil, errors.New("a PAT role has no permissions to add: the token's own permissions apply. Give the token more access on GitHub, or use auth app")
	}
	perms := module.StrMap(spec, "permissions")
	for _, id := range ids {
		name, level, ok := strings.Cut(id, ":")
		if !ok || name == "" || level == "" {
			return nil, fmt.Errorf("%q should look like name:level, e.g. contents:read", id)
		}
		perms[name] = level
	}
	out := module.CopySpec(spec)
	m := make(map[string]any, len(perms))
	for k, v := range perms {
		m[k] = v
	}
	out["permissions"] = m
	return out, nil
}

// RemovePermissions drops App permissions by name, or by name:level when the
// level must match (module.PermissionEditor).
func (g *GitHub) RemovePermissions(spec map[string]any, ids []string) (map[string]any, error) {
	perms := module.StrMap(spec, "permissions")
	var missing []string
	for _, id := range ids {
		name, level, hasLevel := strings.Cut(id, ":")
		cur, ok := perms[name]
		if !ok || (hasLevel && cur != level) {
			missing = append(missing, id)
			continue
		}
		delete(perms, name)
	}
	if len(missing) > 0 {
		return nil, module.NotInRole(missing)
	}
	out := module.CopySpec(spec)
	m := make(map[string]any, len(perms))
	for k, v := range perms {
		m[k] = v
	}
	out["permissions"] = m
	return out, nil
}
