package github

import (
	"fmt"
	"strings"

	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
)

var ghLevels = map[string]map[string]any{
	"read":  {"contents": "read", "metadata": "read"},
	"write": {"contents": "write", "pull_requests": "write", "metadata": "read"},
}

// Flow is the GitHub part of the AI panel (module.Flower).
func (g *GitHub) Flow(*module.Env) (module.Flow, error) {
	return module.Flow{
		Questions: []module.FlowQuestion{
			{ID: "repositories", Prompt: "Which repositories?", Kind: module.QuestionText, Required: true, Hint: "names, comma separated"},
			{ID: "access", Prompt: "Read or write?", Kind: module.QuestionChoice, Required: true, Options: []module.FlowOption{
				{Value: "read", Label: "Read the code", Hint: "contents and metadata: read"},
				{Value: "write", Label: "Read and write", Hint: "push code and open pull requests",
					Warning: "Write access lets the agent push commits and change pull requests in these repositories."},
			}},
		},
		Presets: []string{"github-read-contents"},
	}, nil
}

func repos(a map[string]string) []string { return module.AnswerSet(a, "repositories") }

// BuildRole proposes the role for the answers.
func (g *GitHub) BuildRole(_ *module.Env, a map[string]string) (*module.RoleDraft, error) {
	perms, ok := ghLevels[a["access"]]
	rs := repos(a)
	if !ok || len(rs) == 0 {
		return nil, fmt.Errorf("name the repositories and read or write")
	}
	var rl []any
	for _, r := range rs {
		rl = append(rl, r)
	}
	pm := map[string]any{}
	for k, v := range perms {
		pm[k] = v
	}
	return &module.RoleDraft{
		Name: module.RoleName(append([]string{"github", a["access"]}, rs...)...), Spec: map[string]any{"repositories": rl, "permissions": pm},
		Description: a["access"] + " access to " + strings.Join(rs, ", "), Summary: "GitHub " + strings.Join(rs, ", ") + " · " + a["access"],
	}, nil
}

// MatchRoles finds existing roles for the same repositories and permissions.
func (g *GitHub) MatchRoles(_ *module.Env, a map[string]string, roles []*model.Role) ([]module.RoleMatch, error) {
	perms, ok := ghLevels[a["access"]]
	if !ok {
		return nil, nil
	}
	var out []module.RoleMatch
	for _, r := range roles {
		got := module.StrMap(r.Spec, "permissions")
		same := len(got) == len(perms)
		for k, v := range perms {
			same = same && got[k] == fmt.Sprint(v)
		}
		if same && module.SameSet(module.StrList(r.Spec, "repositories"), repos(a)) {
			out = append(out, module.RoleMatch{Role: r.Name, Reason: "same repositories, " + a["access"]})
		}
	}
	return out, nil
}
