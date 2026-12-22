package app

import (
	"context"
	"strings"
	"testing"

	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
)

// fillCloud is flowCloud with words on its options and command sets, like a
// module that reads a request's words for the panel.
type fillCloud struct{ flowCloud }

func init() { module.Register(fillCloud{}) }

func (fillCloud) Info() module.Info {
	in := flowCloud{}.Info()
	in.Name, in.Description = "fillcloud", "test cloud with words"
	return in
}

func (fillCloud) Flow(*module.Env) (module.Flow, error) {
	return module.Flow{Questions: []module.FlowQuestion{
		{ID: "level", Prompt: "How much?", Kind: "choice", Required: true, Options: []module.FlowOption{
			{Value: "all", Label: "Everything"},
			{Value: "vms", Label: "View machines", Words: []string{"vm", "vms", "machines"}},
		}},
	}, Presets: []string{"aws-read-all"}}, nil
}

func (fillCloud) BuildRole(_ *module.Env, a map[string]string) (*module.RoleDraft, error) {
	return &module.RoleDraft{Name: module.RoleName("fillcloud", a["level"]), Description: "level " + a["level"],
		Spec: map[string]any{"perms": []any{"read"}}, Summary: a["level"] + " · read"}, nil
}
func (fillCloud) MatchRoles(*module.Env, map[string]string, []*model.Role) ([]module.RoleMatch, error) {
	return nil, nil
}

func (fillCloud) CommandSets(*module.Env) ([]module.CommandSet, error) {
	cmd := func(path ...string) module.Command { return module.Command{Program: "fillcli", Path: path} }
	return []module.CommandSet{
		{ID: "read-vms", Title: "Read VM status", Default: true, Tools: []string{"gcloud"}, Words: []string{"vm", "vms"}, Commands: []module.Command{cmd("vms", "list"), cmd("vms", "describe")}},
		{ID: "serial", Title: "Read serial logs", Warning: "can show secrets", Tools: []string{"gcloud"}, Words: []string{"serial log", "serial logs"}, Commands: []module.Command{cmd("vms", "serial")}},
		{ID: "ghost", Title: "Needs an unknown program", Tools: []string{"no-such-tool"}, Words: []string{"ghost"}, Commands: []module.Command{cmd("ghost")}},
	}, nil
}
func (fillCloud) CommandEnv(*module.Env, module.Target) (*module.CommandEnv, error) {
	return &module.CommandEnv{}, nil
}

const fillReply = `{"intent":"deploy","message":"ok","modules":["fillcloud"],"agent":{"kind":"claude-code","runtime":"local","schedule_phrase":"every 5 mins","instructions":"Check the health of every machine. Report problems. End with LEVEL: ok, warning or alert."}}`

func fillPlan(t *testing.T, request string) (*App, Planner, *PlanTurn) {
	t.Helper()
	a, be := plannerApp(t)
	configureModule(t, a, "fillcloud", map[string]any{"region": "x"})
	be.answers = []string{fillReply}
	p := newPlanner(t, a, be)
	ctx := context.Background()
	turn, err := p.Ask(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	return a, p, turn
}

// answerUntilPlan answers the questions it is told to and fails on any other.
func answerUntilPlan(t *testing.T, p Planner, turn *PlanTurn, answers map[string]string) *Plan {
	t.Helper()
	for i := 0; turn.Question != nil && i < 12; i++ {
		v, ok := answers[turn.Question.ID]
		if !ok {
			t.Fatalf("unexpected question %s: %+v", turn.Question.ID, turn.Question)
		}
		var err error
		if turn, err = p.Answer(context.Background(), turn.Question.ID, v); err != nil {
			t.Fatal(err)
		}
	}
	if turn.Plan == nil {
		t.Fatalf("no plan: %+v", turn)
	}
	return turn.Plan
}

func TestPanelFillsScheduleCommandsAlertsAndStart(t *testing.T) {
	_, p, turn := fillPlan(t, "assign it to an agent that keeps on monitoring the health of my VMs every 5 mins in dev, use claude code")
	// the level comes from the words, the commands from the module: only the account and the role are asked
	pl := answerUntilPlan(t, p, turn, map[string]string{"fillcloud.account": "dev", "fillcloud.role": "new"})
	ag := pl.Agent
	if ag.Schedule == nil || ag.Schedule.Every != "5m" || ag.Schedule.Session != model.SessionFresh || ag.ScheduleText != "every 5 min" {
		t.Fatalf("schedule %+v", ag.Schedule)
	}
	if len(ag.Commands) != 1 || ag.Commands[0].String() != "fillcloud:read-vms" || ag.Access != model.AccessRead || !strings.Contains(ag.AccessText, "only the commands") {
		t.Fatalf("commands %v access %q", ag.Commands, ag.Access)
	}
	if len(pl.Commands) != 1 || pl.Commands[0].Commands[0] != "fillcli vms list" {
		t.Fatalf("the review lists the exact commands: %+v", pl.Commands)
	}
	if !ag.Start {
		t.Fatal("an ongoing request starts by default")
	}
	if strings.Contains(ag.Instructions, "LEVEL") || !strings.Contains(ag.Instructions, "run_command") {
		t.Fatalf("the LEVEL line is added by the supervisor, run_command is named once: %q", ag.Instructions)
	}
	if pl.Alerts == nil || len(pl.Alerts.Rows) != 3 || pl.Alerts.Rows[0].Level != model.LevelOK {
		t.Fatalf("alerts %+v", pl.Alerts)
	}
	for _, want := range []string{"--every 5m", "--allow fillcloud:read-vms", "--access read"} {
		if !strings.Contains(pl.CLI, want) {
			t.Errorf("Same as lacks %s: %s", want, pl.CLI)
		}
	}
	if strings.Contains(pl.CLI, "--no-start") {
		t.Errorf("starting: %s", pl.CLI)
	}
	if len(pl.NewRoles) != 1 || pl.NewRoles[0].Name != "fillcloud-vms" {
		t.Fatalf("roles %+v", pl.NewRoles)
	}
}

func TestPanelAsksForAnUnclearSchedule(t *testing.T) {
	_, p, turn := fillPlan(t, "check my VMs twice an hour")
	if turn.Question == nil || turn.Question.ID != "fillcloud.account" {
		// the module questions come first; the schedule question comes with them
		t.Logf("first question %s", turn.Question.ID)
	}
	var seen string
	for i := 0; turn.Question != nil && i < 10; i++ {
		id := turn.Question.ID
		v := map[string]string{"fillcloud.account": "dev", "fillcloud.role": "new", "agent.schedule": "every:15m"}[id]
		if id == "agent.schedule" {
			seen = turn.Question.Hint
			if len(turn.Question.Options) < 3 {
				t.Fatalf("options %+v", turn.Question.Options)
			}
		}
		var err error
		if turn, err = p.Answer(context.Background(), id, v); err != nil {
			t.Fatal(err)
		}
	}
	if !strings.Contains(seen, "twice an hour") {
		t.Fatalf("the question says what was unclear: %q", seen)
	}
	if turn.Plan == nil || turn.Plan.Agent.Schedule == nil || turn.Plan.Agent.Schedule.Every != "15m" {
		t.Fatalf("plan %+v", turn.Plan)
	}
}

func TestPanelAsksBeforeARiskyCommandSet(t *testing.T) {
	_, p, turn := fillPlan(t, "monitor my VMs every hour and read the serial logs")
	pl := answerUntilPlan(t, p, turn, map[string]string{"fillcloud.account": "dev", "fillcloud.role": "new", "fillcloud.commands": "read-vms,serial"})
	if len(pl.Commands) != 2 {
		t.Fatalf("commands %+v", pl.Commands)
	}
	found := false
	for _, w := range pl.Warnings {
		found = found || strings.Contains(w, "can show secrets")
	}
	if !found {
		t.Fatalf("a risky set carries its warning: %v", pl.Warnings)
	}
}

func TestPanelCommandQuestionHasTheDefaultTicked(t *testing.T) {
	_, p, turn := fillPlan(t, "monitor my VMs every hour and read the serial logs")
	for turn.Question != nil && turn.Question.ID != "fillcloud.commands" {
		v := map[string]string{"fillcloud.account": "dev", "fillcloud.role": "new"}[turn.Question.ID]
		turn, _ = p.Answer(context.Background(), turn.Question.ID, v)
	}
	q := turn.Question
	if q == nil || q.Kind != "multi" || q.Default != "read-vms" || len(q.Options) != 3 {
		t.Fatalf("question %+v", q)
	}
	if q.Options[1].Warning != "can show secrets" || !strings.Contains(q.Options[0].Hint, "fillcli vms list") {
		t.Fatalf("options %+v", q.Options)
	}
}

func TestPanelChangesInWords(t *testing.T) {
	_, p, turn := fillPlan(t, "monitor my VMs every 5 minutes")
	pl := answerUntilPlan(t, p, turn, map[string]string{"fillcloud.account": "dev", "fillcloud.role": "new"})
	if !pl.Agent.Start {
		t.Fatal("starts")
	}
	ctx := context.Background()
	turn, err := p.Ask(ctx, "every 10 minutes instead, do not start it, and also let it read serial logs")
	if err != nil {
		t.Fatal(err)
	}
	if turn.Question == nil || turn.Question.ID != "fillcloud.commands" {
		t.Fatalf("a risky set asks its question: %+v", turn)
	}
	if turn, err = p.Answer(ctx, "fillcloud.commands", "read-vms"); err != nil || turn.Plan == nil {
		t.Fatalf("%v %+v", err, turn)
	}
	ag := turn.Plan.Agent
	if ag.Schedule == nil || ag.Schedule.Every != "10m" || ag.Start || len(ag.Commands) != 1 {
		t.Fatalf("%+v start=%v", ag.Schedule, ag.Start)
	}
	turn, _ = p.Ask(ctx, "keep one session")
	if turn.Plan == nil || turn.Plan.Agent.Schedule.Session != model.SessionSame || !strings.Contains(turn.Plan.CLI, "--session same") {
		t.Fatalf("%+v", turn)
	}
	turn, _ = p.Ask(ctx, "not the serial logs")
	if turn.Plan == nil || len(turn.Plan.Agent.Commands) != 1 {
		t.Fatalf("%+v", turn.Plan.Agent.Commands)
	}
}

func TestPanelEditsAreChecked(t *testing.T) {
	_, p, turn := fillPlan(t, "monitor my VMs every 5 minutes")
	answerUntilPlan(t, p, turn, map[string]string{"fillcloud.account": "dev", "fillcloud.role": "new"})
	for _, bad := range [][2]string{{"schedule", "every 5 seconds"}, {"schedule", "whenever"}, {"session", "both"}, {"commands", "fillcloud:nope"}, {"commands", "other:read-vms"}} {
		if _, err := p.Edit(bad[0], bad[1]); err == nil {
			t.Errorf("Edit %v must fail", bad)
		}
	}
	pl, err := p.Edit("schedule", "every morning")
	if err != nil || pl.Agent.Schedule.At != "08:00" {
		t.Fatalf("%v %+v", err, pl)
	}
	if pl, err = p.Edit("schedule", "off"); err != nil || pl.Agent.Schedule != nil || pl.Alerts != nil {
		t.Fatalf("%v %+v", err, pl.Agent.Schedule)
	}
	if pl, err = p.Edit("commands", "none"); err != nil || len(pl.Agent.Commands) != 0 || pl.Agent.Access != "" {
		t.Fatalf("%v %+v", err, pl.Agent)
	}
}

func TestPanelPlanExecutesWithTheSameSpec(t *testing.T) {
	a, p, turn := fillPlan(t, "monitor my VMs every 5 minutes, keep one session")
	pl := answerUntilPlan(t, p, turn, map[string]string{"fillcloud.account": "dev", "fillcloud.role": "new"})
	if _, err := p.Edit("start", "false"); err != nil {
		t.Fatal(err)
	}
	accept(t, p)
	res, err := p.Execute(context.Background(), nil)
	if err != nil || res.Failed != "" {
		t.Fatalf("%+v %v", res, err)
	}
	st, _ := a.Load()
	ag, err := st.Agent(pl.Agent.Name)
	if err != nil {
		t.Fatal(err)
	}
	m := ag.Managed
	if m.Schedule == nil || m.Schedule.Every != "5m" || m.Schedule.Session != model.SessionSame || m.Access != model.AccessRead || len(m.Commands) != 1 || m.Commands[0].Set != "read-vms" {
		t.Fatalf("spec %+v", m)
	}
}

func TestPanelWebhookInTheRequest(t *testing.T) {
	a, p, turn := fillPlan(t, "monitor my VMs every 5 minutes and alert me on slack")
	pl := answerUntilPlan(t, p, turn, map[string]string{"fillcloud.account": "dev", "fillcloud.role": "new"})
	if pl.Alerts == nil || len(pl.Alerts.Notes) != 1 || !strings.Contains(pl.Alerts.Notes[0], "agentctl alert webhook add") || len(pl.Errors) != 0 {
		t.Fatalf("with no webhook the review says where to add one and does not block: %+v %v", pl.Alerts, pl.Errors)
	}
	if _, err := a.AddWebhook("ops", model.WebhookSlack, "https://hooks.example.com/services/T0/B0/xyz", false); err != nil {
		t.Fatal(err)
	}
	pl, err := p.Edit("start", "true")
	if err != nil {
		t.Fatal(err)
	}
	if pl.Agent.Alerts == nil || len(pl.Agent.Alerts.Alert.Webhooks) != 1 || pl.Agent.Alerts.Alert.Webhooks[0] != "ops" || len(pl.Alerts.Notes) != 0 {
		t.Fatalf("alerts %+v %+v", pl.Agent.Alerts, pl.Alerts)
	}
	if !strings.Contains(pl.CLI, "agent alerts") || !strings.Contains(pl.CLI, "--alert chat,ops") {
		t.Fatalf("Same as: %s", pl.CLI)
	}
}

func TestPanelNoScheduleKeepsTheOldBehaviour(t *testing.T) {
	_, p, turn := fillPlan(t, "give an agent read access to the machines in dev")
	pl := answerUntilPlan(t, p, turn, map[string]string{"fillcloud.account": "dev", "fillcloud.level": "all", "fillcloud.role": "new"})
	ag := pl.Agent
	if ag.Schedule != nil || ag.Start || len(ag.Commands) != 0 || ag.Access != "" || pl.Alerts != nil {
		t.Fatalf("%+v", ag)
	}
}

func TestTaskForAgentSaysLevelAndRunCommandOnce(t *testing.T) {
	in := "Check the VMs. End with LEVEL: ok, warning or alert. Be brief."
	if got := taskForAgent(in, true, true); strings.Contains(got, "LEVEL") || strings.Count(got, "run_command") != 1 || !strings.Contains(got, "Be brief.") {
		t.Fatalf("%q", got)
	}
	if got := taskForAgent(in, false, false); got != in {
		t.Fatalf("without a schedule the draft is kept: %q", got)
	}
	if got := taskForAgent("Use run_command for gcloud.", true, true); strings.Count(got, "run_command") != 1 {
		t.Fatalf("%q", got)
	}
}

func TestPanelDockerOffersOnlySetsTheSandboxCanInstall(t *testing.T) {
	a, be := plannerApp(t)
	pp, err := a.NewPlanner(be)
	if err != nil {
		t.Fatal(err)
	}
	p := pp.(*planner)
	p.agent.Runtime = "local"
	if n := len(p.cmdSets("fillcloud")); n != 3 {
		t.Fatalf("local offers every set: %d", n)
	}
	p.cfg.cmdCache = nil
	p.agent.Runtime = "docker"
	sets := p.cmdSets("fillcloud")
	if len(sets) != 2 || sets[0].ID != "read-vms" || sets[1].ID != "serial" {
		t.Fatalf("a set whose program has no sandbox recipe is not offered: %+v", sets)
	}
}
