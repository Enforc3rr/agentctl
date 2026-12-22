package gcp

import (
	"fmt"
	"strings"

	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
)

// gcpLevels maps the access-level answer to IAM roles.
var gcpLevels = map[string]struct {
	slug, label string
	roles       []string
}{
	"vms":      {"vm-viewer", "view virtual machines", []string{"roles/compute.viewer"}},
	"view":     {"viewer", "view most resources", []string{"roles/viewer"}},
	"storage":  {"storage-read", "read Cloud Storage objects", []string{"roles/storage.objectViewer"}},
	"bigquery": {"bigquery-read", "read BigQuery data and run queries", []string{"roles/bigquery.dataViewer", "roles/bigquery.jobUser"}},
	"edit":     {"editor", "change most resources", []string{"roles/editor"}},
}

// Flow is the GCP part of the AI panel (module.Flower).
func (g *GCP) Flow(*module.Env) (module.Flow, error) {
	return module.Flow{
		Questions: []module.FlowQuestion{
			{ID: "project", Prompt: "Which GCP project?", Kind: module.QuestionChoice, OptionsField: "project", AllowOther: true, FromAccount: true,
				Hint: "empty means the project in agentctl settings"},
			{ID: "level", Prompt: "What should it be able to do?", Kind: module.QuestionChoice, Required: true, Options: []module.FlowOption{
				{Value: "vms", Label: "View virtual machines", Hint: "roles/compute.viewer", Words: []string{"vm", "vms", "virtual machine", "virtual machines", "instance", "instances", "compute"}},
				{Value: "view", Label: "View most resources", Hint: "roles/viewer"},
				{Value: "storage", Label: "Read Cloud Storage", Hint: "roles/storage.objectViewer", Words: []string{"bucket", "buckets", "storage", "gcs"}},
				{Value: "bigquery", Label: "Read BigQuery", Hint: "data viewer and job user", Words: []string{"bigquery", "big query"}},
				{Value: "edit", Label: "Edit most resources", Hint: "roles/editor", Warning: "roles/editor can change almost every resource in the project."},
			}},
		},
		Presets: []string{"gcp-viewer"},
		Example: "Check the health of my VMs in {account} every 5 minutes",
	}, nil
}

// BuildRole proposes the role for the answers.
func (g *GCP) BuildRole(_ *module.Env, a map[string]string) (*module.RoleDraft, error) {
	l, ok := gcpLevels[a["level"]]
	if !ok {
		return nil, fmt.Errorf("unknown access level %q", a["level"])
	}
	proj := strings.TrimSpace(a["project"])
	spec := map[string]any{"roles": anyList(l.roles)}
	where := "GCP"
	if proj != "" {
		spec["project"] = proj
		where += " " + proj
	}
	return &module.RoleDraft{Name: module.RoleName("gcp", proj, l.slug), Spec: spec,
		Description: l.label + " in " + where, Summary: where + " · " + strings.Join(l.roles, ", ")}, nil
}

// MatchRoles finds existing GCP roles with exactly the IAM roles of the level.
func (g *GCP) MatchRoles(_ *module.Env, a map[string]string, roles []*model.Role) ([]module.RoleMatch, error) {
	l, ok := gcpLevels[a["level"]]
	if !ok {
		return nil, nil
	}
	var out []module.RoleMatch
	for _, r := range roles {
		if strings.EqualFold(module.Str(r.Spec, "project"), strings.TrimSpace(a["project"])) && module.SameSet(module.StrList(r.Spec, "roles"), l.roles) {
			out = append(out, module.RoleMatch{Role: r.Name, Reason: strings.Join(l.roles, ", ")})
		}
	}
	return out, nil
}

func anyList(l []string) []any {
	var out []any
	for _, x := range l {
		out = append(out, x)
	}
	return out
}
