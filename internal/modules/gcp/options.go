package gcp

import "github.com/Enforc3rr/agentctl/internal/module"

// OptionFields lists the spec fields that have suggestions (module.FieldOptioner).
func (g *GCP) OptionFields() []string { return []string{"project"} }

// FieldOptions suggests the configured default project. Listing every project
// the credentials can see needs Resource Manager search permissions most
// operators do not grant, so it is not attempted.
func (g *GCP) FieldOptions(env *module.Env, field string) ([]module.FieldOption, error) {
	if field != "project" {
		return nil, nil
	}
	if p := module.Str(env.Config, "project"); p != "" {
		return []module.FieldOption{{Value: p, Label: p, Hint: "configured in modules.gcp.project"}}, nil
	}
	return nil, nil
}
