package aws

import (
	"fmt"
	"strings"

	"github.com/Enforc3rr/agentctl/internal/module"
)

// editKey says which spec list an id belongs to: policy ARNs go to
// managed_policies, service:Action ids to actions.
func editKey(id string) (string, error) {
	switch {
	case strings.HasPrefix(id, "arn:") && strings.Contains(id, ":policy/"):
		return "managed_policies", nil
	case actionRe.MatchString(id):
		return "actions", nil
	}
	return "", fmt.Errorf("%q is neither an IAM action (service:Action) nor a managed policy ARN", id)
}

// listKey compares entries of a spec list: IAM actions are case-insensitive
// (S3:GetObject is s3:GetObject); policy ARNs are compared exactly.
func listKey(k string) func(string) string {
	if k == "actions" {
		return strings.ToLower
	}
	return nil
}

// split groups ids by the spec key they belong to.
func splitIDs(ids []string) (map[string][]string, error) {
	out := map[string][]string{}
	for _, id := range ids {
		k, err := editKey(id)
		if err != nil {
			return nil, err
		}
		out[k] = append(out[k], id)
	}
	return out, nil
}

// AddPermissions appends actions and managed policy ARNs to the spec
// (module.PermissionEditor).
func (m *Module) AddPermissions(spec map[string]any, ids []string) (map[string]any, error) {
	groups, err := splitIDs(ids)
	if err != nil {
		return nil, err
	}
	out := module.CopySpec(spec)
	for _, k := range []string{"managed_policies", "actions"} {
		if len(groups[k]) > 0 {
			module.SetList(out, k, module.AddToListBy(module.StrList(spec, k), groups[k], listKey(k)))
		}
	}
	return out, nil
}

// RemovePermissions drops actions and managed policy ARNs from the spec
// (module.PermissionEditor).
func (m *Module) RemovePermissions(spec map[string]any, ids []string) (map[string]any, error) {
	groups, err := splitIDs(ids)
	if err != nil {
		return nil, err
	}
	out := module.CopySpec(spec)
	var missing []string
	for _, k := range []string{"managed_policies", "actions"} {
		if len(groups[k]) == 0 {
			continue
		}
		left, miss := module.RemoveFromListBy(module.StrList(spec, k), groups[k], listKey(k))
		missing = append(missing, miss...)
		module.SetList(out, k, left)
	}
	if len(missing) > 0 {
		return nil, module.NotInRole(missing)
	}
	return out, nil
}
