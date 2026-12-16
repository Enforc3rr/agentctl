package app

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// Preset is a named role spec for one module, shipped in code, so "AWS: read
// everything" is one choice in the launch form instead of a role the user has
// to write first. Choosing it creates the role (or reuses an identical one);
// binding then goes through the usual plan and confirmation.
type Preset struct {
	ID          string
	Module      string
	Title       string
	Description string
	// Hint is one plain sentence about what the preset lets an agent do, shown
	// when the choice is highlighted in the launch form.
	Hint string
	// Warning is shown before the preset is bound; empty for none.
	Warning string
	// Param names a value the preset needs from the user (github: the
	// repositories, kubernetes: the namespace). Empty when it needs none.
	Param     string
	ParamHint string
	// Optional marks a Param that has a default (Default) when left empty.
	Default string
	// spec builds the role spec from the parameter.
	spec func(param string) map[string]any
}

// Presets lists the shipped presets in a stable order.
func Presets() []Preset {
	out := append([]Preset(nil), presetList...)
	return out
}

// PresetByID finds a preset.
func PresetByID(id string) (Preset, bool) {
	for _, p := range presetList {
		if p.ID == id {
			return p, true
		}
	}
	return Preset{}, false
}

var presetList = []Preset{
	{
		ID: "aws-read-all", Module: "aws", Title: "AWS: read everything",
		Hint:        "read-only access to everything in the AWS account, including S3 objects and Lambda settings",
		Description: "managed policy ReadOnlyAccess: list and read in every service",
		Warning:     "ReadOnlyAccess can read your data: S3 objects, DynamoDB items, logs, and also Lambda environment variables (often secrets), SSM parameters, CloudFormation outputs and more. AWS: view settings only (aws-view-only) reads much less, but it is not metadata only.",
		spec: func(string) map[string]any {
			return map[string]any{"managed_policies": []any{"arn:aws:iam::aws:policy/ReadOnlyAccess"}}
		},
	},
	{
		ID: "aws-view-only", Module: "aws", Title: "AWS: view settings only",
		Hint:        "list and describe AWS resources and their settings; reads far less data than read everything",
		Description: "managed policy ViewOnlyAccess: list and describe resources and their configuration; far less data than ReadOnlyAccess, but some calls return configuration values",
		spec: func(string) map[string]any {
			return map[string]any{"managed_policies": []any{"arn:aws:iam::aws:policy/job-function/ViewOnlyAccess"}}
		},
	},
	{
		ID: "gcp-viewer", Module: "gcp", Title: "GCP: viewer",
		Hint:        "read access to most resources in the configured Google Cloud project",
		Description: "roles/viewer on the configured project (read access to most resources, including some data)",
		spec: func(string) map[string]any {
			return map[string]any{"roles": []any{"roles/viewer"}}
		},
	},
	{
		ID: "github-read-contents", Module: "github", Title: "GitHub: read repositories",
		Hint:        "read the code of the repositories you name (you are asked for the names)",
		Description: "contents: read and metadata: read on the repositories you name",
		Param:       "repositories", ParamHint: "repository names, comma separated (required)",
		spec: func(p string) map[string]any {
			var repos []any
			for _, r := range sortedList(p) {
				repos = append(repos, r)
			}
			return map[string]any{"repositories": repos, "permissions": map[string]any{"contents": "read", "metadata": "read"}}
		},
	},
	{
		ID: "k8s-view", Module: "kubernetes", Title: "Kubernetes: view a namespace",
		Hint:        "look at what runs in one namespace, but not secrets (you are asked for the namespace)",
		Description: "the built-in view ClusterRole, bound in one namespace (cannot read secrets)",
		Param:       "namespace", ParamHint: "namespace (default: default)", Default: "default",
		spec: func(p string) map[string]any {
			return map[string]any{"namespace": p, "cluster_role": "view"}
		},
	},
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// sortedList splits a comma list, sorts it and drops repeats, so the same set
// always gives the same role name and spec.
func sortedList(s string) []string {
	l := splitList(s)
	sort.Strings(l)
	var out []string
	for i, x := range l {
		if i == 0 || x != l[i-1] {
			out = append(out, x)
		}
	}
	return out
}

var nonName = regexp.MustCompile(`[^A-Za-z0-9_-]+`)

// RoleName is the name of the role the preset creates for param.
func (p Preset) RoleName(param string) string {
	if p.Param == "" {
		return p.ID
	}
	joined := strings.Join(sortedList(param), ",")
	suffix := nonName.ReplaceAllString(strings.ReplaceAll(joined, ",", "-"), "-")
	if len(suffix) > 32 || suffix != strings.ReplaceAll(joined, ",", "-") {
		// Truncated or sanitised: two different parameters could collide, so
		// add a short hash of the full sorted value.
		sum := sha256.Sum256([]byte(joined))
		if len(suffix) > 32 {
			suffix = suffix[:32]
		}
		suffix += "-" + hex.EncodeToString(sum[:3])
	}
	return p.ID + "-" + suffix
}

// Resolve applies the default and checks the parameter.
func (p Preset) Resolve(param string) (string, error) {
	param = strings.TrimSpace(param)
	if p.Param == "" {
		return "", nil
	}
	if param == "" {
		param = p.Default
	}
	if param == "" {
		return "", fmt.Errorf("preset %s needs %s: %s", p.ID, p.Param, p.ParamHint)
	}
	return param, nil
}

// PresetReady says whether the preset's module has any configuration. An
// unconfigured module cannot create or bind roles, so the launch form sends
// the user to Settings first.
func (a *App) PresetReady(p Preset) error {
	if len(a.WS.ModuleConfig(p.Module)) == 0 {
		return fmt.Errorf("the %s module is not configured, so preset %s cannot be used: set it up in Settings (S), or `agentctl config set modules.%s.<key> <value>` (see `agentctl module info %s`)", p.Module, p.ID, p.Module, p.Module)
	}
	return nil
}

// EnsurePreset creates the role for a preset, or reuses an existing role with
// the same name, module and spec. It returns the role name and whether it was
// created. A role of that name with a different spec is an error: it was
// edited or is someone else's, and a preset must mean what it says.
func (a *App) EnsurePreset(id, param string) (name string, created bool, err error) {
	p, ok := PresetByID(id)
	if !ok {
		return "", false, fmt.Errorf("unknown preset %q (see `agentctl role presets`)", id)
	}
	if param, err = p.Resolve(param); err != nil {
		return "", false, err
	}
	if err := a.PresetReady(p); err != nil {
		return "", false, err
	}
	name = p.RoleName(param)
	spec := p.spec(param)
	st, err := a.Load()
	if err != nil {
		return "", false, err
	}
	if r, err := st.Role(name); err == nil {
		if r.Module == p.Module && sameSpec(r.Spec, spec) {
			return name, false, nil
		}
		return "", false, fmt.Errorf("role %q already exists with a different spec, so preset %s will not overwrite it: rename or delete that role, or bind it by name", name, p.ID)
	}
	if _, err := a.CreateRole(name, p.Module, p.Title+" (preset "+p.ID+")", spec); err != nil {
		return "", false, err
	}
	return name, true, nil
}

// Spec is the role spec the preset creates for param (after Resolve).
func (p Preset) Spec(param string) map[string]any { return p.spec(param) }
