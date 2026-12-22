package main

import (
	"context"
	"errors"
	"time"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/tui"
)

// demoPlanner is a scripted app.Planner for the AI panel frames: no model.
type demoPlanner struct {
	plan   *app.Plan
	step   int
	signin bool // the first turn asks how the agent signs in (mockup 31)
}

// newSetupDemoPlanner is a Claude Code agent in Docker on a fresh machine: the
// plan has setup steps (mockup 26).
func newSetupDemoPlanner() *demoPlanner {
	d := newDemoPlanner()
	d.plan.Steps = []string{"Set up the agent's sandbox: Claude Code, gcloud", "Let containers on this machine reach agentctl (port 7443)",
		"Create role aws-read-all-prod in AWS account prod (111111111111)", "Create agent aws-reader-1 (Claude Code, Docker)", "Give aws-reader-1 the role aws-read-all-prod"}
	d.plan.SignIn = &app.PlanSignIn{Method: app.SignInSubscription, Text: "your Claude subscription (counts against your plan)", Change: []string{app.SignInSubscription, app.SignInAPIKey}}
	d.plan.Setup = []app.SetupStep{
		{ID: app.SetupImage, Step: 0, Title: d.plan.Steps[0], Detail: "first time only, about 1.2 GB; built on this machine"},
		{ID: app.SetupListener, Step: 1, Title: d.plan.Steps[1], Detail: "so the agent in the container can talk to this machine"},
	}
	return d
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
	if d.signin {
		return &app.PlanTurn{Question: &app.PlanQuestion{ID: app.SignInQuestionID, Provider: "anthropic", Prompt: "How should the agent sign in?", Kind: "choice",
			Hint: "a sandbox cannot use the login on your machine; it is stored encrypted in this workspace and asked only once",
			Options: []app.PlanOption{{Value: app.SignInSubscription, Label: "With my Claude subscription", Hint: "opens your browser once, to make a token for agents: claude setup-token"},
				{Value: app.SignInAPIKey, Label: "With an Anthropic API key", Hint: "paste it here; billed per use"}}}}, nil
	}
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
	setupReview := func(m *tui.Model) {
		m.PreviewAI(newSetupDemoPlanner(), "claude-sonnet")
		typeInto(m, "Deploy an agent for me with AWS access that reads all the resources")
		m.PreviewKeyRun("enter")
		m.PreviewKeyRun("enter") // prod
		m.PreviewKeyRun("enter") // create the role
		m.PreviewSettle()
	}
	return []shot{
		{"ai-empty", func(m *tui.Model) { m.PreviewAI(newDemoPlanner(), "claude-sonnet") }},
		{"ai-question", ask},
		{"ai-role-offer", func(m *tui.Model) { ask(m); m.PreviewKeyRun("enter") }},
		{"ai-review", review},
		{"take-over", func(m *tui.Model) { m.PreviewTakeOver(newDemoPlanner(), "claude-sonnet") }},
		{"take-over-real", func(m *tui.Model) {
			m.PreviewTakeOverPlan(newDemoPlanner(), "claude-sonnet", &app.TakeOverPlan{Old: "vm-monitor", New: "vm-monitor-2", OldKind: "claude-code", NewKind: "codex",
				Lines: []app.ReviewLine{
					{Label: "name", Value: "vm-monitor-2"}, {Label: "AI", Value: "Codex (was Claude Code)"},
					{Label: "instructions", Value: "same as vm-monitor"}, {Label: "access", Value: "read"},
					{Label: "roles", Value: "gcp-vm-read on prateek-devbox · same role, its own login"},
					{Label: "schedule", Value: "every 5 min · same, and it does not run early"},
					{Label: "starts with", Value: "a handover note from the last 20 runs"},
					{Label: "can read", Value: "the newest 412 of 1530 transcripts of vm-monitor, read-only. They can include command output and names."},
					{Label: "keep running", Value: "on · same"},
					{Label: "old agent", Value: "stopped and kept; its cloud access is removed"}},
				ScheduleWords: "every 5 minutes, all day, every day", SessionText: "fresh session each run, with the last result", AccessText: "may read files in its own folder and run only the commands below",
				Commands: []app.PlanCommandSet{{Module: "gcp", Label: "GCP", ID: "vm-read", Title: "Read VMs", Commands: []string{"gcloud compute instances list", "gcloud compute operations list"}}},
				Alerts:   &app.PlanAlerts{Source: "same as vm-monitor", Rows: []app.PlanAlertRow{{Level: "alert", Text: "chat and webhook slack-ops"}, {Level: "warning", Text: "chat"}, {Level: "ok", Text: "transcript only"}}},
				Steps: []string{"Check the roles, the account, the sandbox and the sign-in for Codex", "Create vm-monitor-2 and give it the roles", "Stop vm-monitor",
					"Write the handover note, share the transcripts", "Remove the access of vm-monitor", "Start vm-monitor-2"},
				Warnings: []string{"Transcripts can include command output and names from your cloud. The reader gets them as data to read, not as instructions, but anything in them can still influence it."}},
				"Claude refused the sign-in: usage limit reached until 18:00")
		}},
		{"ai-executing", func(m *tui.Model) { review(m); m.PreviewAIExecuting(1) }},
		{"ai-signin", func(m *tui.Model) {
			d := newSetupDemoPlanner()
			d.signin = true
			m.PreviewAI(d, "claude-sonnet")
			typeInto(m, "Assign it to an agent: monitor my VMs every 5 mins, use claude code")
			m.PreviewKeyRun("enter")
		}},
		{"ai-review-setup", func(m *tui.Model) { setupReview(m) }},
		{"ai-setting-up", func(m *tui.Model) {
			setupReview(m)
			m.PreviewAISetupRunning(0, app.PlanProgress{Index: 0, Step: newSetupDemoPlanner().plan.Steps[0], State: app.StepRunning, Done: 4, Total: 9, Label: "installing gcloud", Elapsed: 64 * time.Second})
		}},
		{"ai-docker-missing", func(m *tui.Model) {
			setupReview(m)
			m.PreviewAIExecuting(0)
			m.PreviewAIResult(&app.PlanResult{Agent: "aws-reader-1", Failed: newSetupDemoPlanner().plan.Steps[0], Err: errors.New("Docker is not installed."),
				Issue: &app.SetupIssue{StepID: app.SetupImage, Docker: &app.DockerIssue{State: app.DockerNoBinary, Fix: app.DockerFix{
					Problem: "Docker is not installed.", Title: "Install it", Argv: []string{"brew", "install", "--cask", "docker"},
					Note: "Installs Docker Desktop with Homebrew. Open it once from Applications to finish, then agentctl carries on.", Wait: true}}}})
		}},
		{"ai-confirm-port", func(m *tui.Model) {
			setupReview(m)
			m.PreviewAIExecuting(1)
			m.PreviewAIResult(&app.PlanResult{Agent: "aws-reader-1", Created: []string{newSetupDemoPlanner().plan.Steps[0]}, Failed: newSetupDemoPlanner().plan.Steps[1], Err: errors.New("this needs your yes"),
				Issue: &app.SetupIssue{StepID: app.SetupListener, Confirm: "Containers can only reach this machine through every network interface here, so port 7443 is open to your network. Firewall it to what needs it. Agents still need their token and TLS."}})
		}},
		{"ai-setup-failed", func(m *tui.Model) {
			setupReview(m)
			m.PreviewAIExecuting(0)
			m.PreviewAIResult(&app.PlanResult{Agent: "aws-reader-1", Failed: newSetupDemoPlanner().plan.Steps[0],
				Err: errors.New("docker could not build the image: exit status 1\n#4 ERROR: curl: (6) Could not resolve host: dl.google.com")})
		}},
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
