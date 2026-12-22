package app

import (
	"fmt"
	"sort"
	"strings"

	"github.com/Enforc3rr/agentctl/internal/model"
)

// ModuleChoice is one module the new-agent wizard offers.
type ModuleChoice struct {
	Name, Label, Description string
	Plugin                   bool
	// Configured is false when modules.<name> is empty in agentctl.yaml: its
	// roles cannot be bound until it is set up.
	Configured bool
	// Found counts accounts the module found on this machine that are not
	// connected yet (the module store connects them).
	Found int
}

var moduleLabels = map[string]string{"aws": "AWS", "gcp": "GCP", "github": "GitHub", "kubernetes": "Kubernetes"}

// ModuleLabel is the plain name of a module ("AWS", "GitHub", a plugin's own name).
func ModuleLabel(name string) string {
	if l, ok := moduleLabels[name]; ok {
		return l
	}
	return name
}

// LaunchModules lists the modules a new agent can get roles from: the
// built-ins first (AWS, GCP, GitHub, Kubernetes), then trusted plugins.
func (a *App) LaunchModules() []ModuleChoice {
	var out []ModuleChoice
	for _, mod := range a.Modules() {
		if IsUntrusted(mod) {
			continue
		}
		in := mod.Info()
		mc := ModuleChoice{
			Name: in.Name, Label: ModuleLabel(in.Name), Description: in.Description,
			Plugin: in.External, Configured: len(a.WS.ModuleConfig(in.Name)) > 0,
		}
		if !mc.Configured {
			mc.Found = a.CachedFound(in.Name) // never looks: a screen is open
		}
		out = append(out, mc)
	}
	return out
}

// RoleOption is one line of the permissions step: a role that exists, or a
// built-in preset that creates one when the agent is launched.
type RoleOption struct {
	Preset bool
	// ID is the role name, or the preset id.
	ID, Title, Detail, Warning string
	// Param, ParamHint and Default describe the value a preset needs.
	Param, ParamHint, Default string
	// Agents is how many agents the role is bound to (roles only).
	Agents int
}

// RoleOptions lists, for one module, the roles to offer a new agent: the
// existing roles (those bound to the most agents first, then by name), then the
// module's presets.
func RoleOptions(st *model.State, module string) []RoleOption {
	var roles []RoleOption
	if st != nil {
		for _, r := range st.Roles {
			if r.Module != module {
				continue
			}
			roles = append(roles, RoleOption{ID: r.Name, Title: r.Name, Detail: RoleSummary(r), Agents: len(st.BindingsForRole(r.ID))})
		}
	}
	sort.SliceStable(roles, func(i, j int) bool {
		if roles[i].Agents != roles[j].Agents {
			return roles[i].Agents > roles[j].Agents
		}
		return roles[i].ID < roles[j].ID
	})
	for _, p := range Presets() {
		if p.Module == module {
			roles = append(roles, RoleOption{Preset: true, ID: p.ID, Title: p.Title, Detail: p.Hint, Warning: p.Warning,
				Param: p.Param, ParamHint: p.ParamHint, Default: p.Default})
		}
	}
	return roles
}

// RoleSummary is one line about what a role grants: its description, else its
// spec as key: value pairs.
func RoleSummary(r *model.Role) string {
	if d := strings.TrimSpace(r.Description); d != "" {
		return d
	}
	keys := make([]string, 0, len(r.Spec))
	for k := range r.Spec {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s: %s", k, specText(r.Spec[k])))
	}
	return strings.Join(parts, "; ")
}

func specText(v any) string {
	switch x := v.(type) {
	case []any:
		var s []string
		for _, e := range x {
			s = append(s, specText(e))
		}
		return strings.Join(s, ", ")
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var s []string
		for _, k := range keys {
			s = append(s, k+"="+specText(x[k]))
		}
		return strings.Join(s, ", ")
	}
	return fmt.Sprint(v)
}
