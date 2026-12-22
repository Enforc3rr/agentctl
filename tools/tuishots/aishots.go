package main

import (
	"context"
	"errors"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/tui"
)

// demoPlanner is a scripted app.Planner for the AI panel frames: no model.
type demoPlanner struct {
	plan *app.Plan
	step int
}

func newDemoPlanner() *demoPlanner {
	return &demoPlanner{plan: &app.Plan{
		Agent:    app.PlanAgent{Name: "aws-reader-1", Kind: "claude-code", Runtime: "docker", Instructions: "List every resource in prod and summarise costs"},
		NewRoles: []app.PlanRole{{Name: "aws-read-all-prod", Module: "aws", Summary: "AWS prod · ReadOnlyAccess (managed policy)", Warnings: []string{"can read your data: S3 objects, DynamoDB items, secrets metadata"}}},
		Grants:   []string{"aws-read-all-prod"},
		Steps:    []string{"Create role aws-read-all-prod in AWS account prod (111111111111)", "Create agent aws-reader-1 (Claude Code, Docker)", "Give aws-reader-1 the role aws-read-all-prod"},
		CLI:      "agentctl launch aws-reader-1 --kind claude-code --preset aws-read-all …",
	}}
}

func (d *demoPlanner) Ask(context.Context, string) (*app.PlanTurn, error) {
	// prod is the default on this machine, so the account question is
	// answered and skipped, and the AI says so
	return &app.PlanTurn{Message: "Got it: a new agent with AWS read access.\nI'll use your default AWS account, prod (111111111111). Say \"use dev\" to pick another.", Question: &app.PlanQuestion{
		ID: "aws.level", Module: "aws", Step: 1, Steps: 2, Prompt: "Read everything, or settings only?", Kind: "choice",
		Options: []app.PlanOption{{Value: "all", Label: "Read everything", Hint: "ReadOnlyAccess"}, {Value: "view", Label: "Settings only", Hint: "ViewOnlyAccess"}},
		Next:    []string{"which agent (Claude Code, Codex…)?"}}}, nil
}

func (d *demoPlanner) Answer(_ context.Context, id, v string) (*app.PlanTurn, error) {
	d.step++
	if d.step == 1 {
		return &app.PlanTurn{Message: "No role in prod reads everything yet.", Question: &app.PlanQuestion{
			ID: "aws.role", Module: "aws", Step: 2, Steps: 2, Prompt: "No matching role. Create one?", Kind: "choice",
			Hint:    "I can create aws-read-all-prod with ReadOnlyAccess when you confirm on the review card.",
			Options: []app.PlanOption{{Value: "create", Label: "Create aws-read-all-prod", Hint: "new", Warning: "ReadOnlyAccess can read S3 objects and DynamoDB items"}, {Value: "pick", Label: "Pick an existing role"}}}}, nil
	}
	return &app.PlanTurn{Message: "Here is everything. Nothing is created until you confirm.", Plan: d.plan}, nil
}

func (d *demoPlanner) Edit(string, string) (*app.Plan, error) { return d.plan, nil }
func (d *demoPlanner) Execute(context.Context, func(app.PlanProgress)) (*app.PlanResult, error) {
	return nil, errors.New("not used in the preview")
}
func (d *demoPlanner) Preview(context.Context) (string, string) { return "", "" }
func (d *demoPlanner) Plan() *app.Plan                          { return d.plan }

func typeInto(m *tui.Model, s string) {
	for _, r := range s {
		m.PreviewKey(string(r))
	}
}

// aiShots are the frames of the AI panel.
func aiShots() []shot {
	ask := func(m *tui.Model) {
		m.PreviewAI(newDemoPlanner(), "claude-sonnet")
		typeInto(m, "Deploy an agent for me with AWS access that reads all the resources")
		m.PreviewKeyRun("enter")
	}
	review := func(m *tui.Model) {
		ask(m)
		m.PreviewKeyRun("enter") // prod
		m.PreviewKeyRun("enter") // create the role
		m.PreviewSettle()
	}
	return []shot{
		{"ai-empty", func(m *tui.Model) { m.PreviewAI(newDemoPlanner(), "claude-sonnet") }},
		{"ai-question", ask},
		{"ai-role-offer", func(m *tui.Model) { ask(m); m.PreviewKeyRun("enter") }},
		{"ai-review", review},
		{"ai-executing", func(m *tui.Model) { review(m); m.PreviewAIExecuting(1) }},
		{"ai-result", func(m *tui.Model) {
			review(m)
			p := newDemoPlanner().plan
			m.PreviewAIResult(&app.PlanResult{Agent: "aws-reader-1", Created: p.Steps})
		}},
	}
}

const demoOut = `Config (agentctl.yaml → modules.gcp):
  project                string    default project id for roles that don't set one   e.g. my-project
  access_token_env       string    env var holding an access token instead of ADC    e.g. AGENTCTL_GCP_ACCESS_TOKEN
  iam_endpoint           string    IAM API base URL                                  e.g. https://iam.googleapis.com
  crm_endpoint           string    Cloud Resource Manager API base URL               e.g. https://cloudresourcemanager.googleapis.com
  iamcredentials_endpoint string   IAM Credentials API base URL                      e.g. https://iamcredentials.googleapis.com

Role spec (agentctl role create NAME -m gcp --set key=value):
  project                string    project to grant roles in (default: config project)
  roles                  []string  IAM roles to grant (required)
  token_lifetime_seconds int       access token lifetime, max 3600 (default 3600)

Supports: doctor credential check, permission name check, role add/remove, AI panel questions`

// aiWideShots are the 160-column frames: the half layout and the viewer.
func aiWideShots() []shot {
	out := func(m *tui.Model) {
		m.PreviewAI(newDemoPlanner(), "claude")
		m.PreviewAIOutput("agentctl module info gcp", demoOut)
	}
	return []shot{
		{"ai-half", out},
		{"ai-70", func(m *tui.Model) { out(m); m.PreviewKey("ctrl+right"); m.PreviewKey("ctrl+right") }},
		{"ai-full", func(m *tui.Model) { out(m); m.PreviewKey("ctrl+o") }},
		{"ai-output", func(m *tui.Model) { out(m); m.PreviewAIView() }},
	}
}
