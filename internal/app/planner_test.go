package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
	"github.com/Enforc3rr/agentctl/internal/workspace"
)

// flowCloud is a module with a flow: an account picker, an access level, a
// role designer catalogue. Bind fails while flowFailBind is set.
type flowCloud struct{ plainModule }

var (
	flowMu       sync.Mutex
	flowFailBind bool
)

func setFlowFail(v bool) { flowMu.Lock(); flowFailBind = v; flowMu.Unlock() }

func init() { module.Register(flowCloud{}); module.Register(flowPlain{}) }

func (flowCloud) Info() module.Info {
	return module.Info{Name: "flowcloud", Description: "test cloud", Config: []module.Field{{Name: "region", Type: "string"}},
		RoleSpec: []module.Field{{Name: "account", Type: "string"}, {Name: "perms", Type: "[]string", Required: true}}}
}
func (flowCloud) ValidateRole(_ *module.Env, s map[string]any) error {
	if len(module.StrList(s, "perms")) == 0 {
		return fmt.Errorf("perms required")
	}
	return nil
}
func (flowCloud) Catalog(_ *module.Env, q string) ([]module.Permission, error) {
	return module.Filter([]module.Permission{{ID: "read", Kind: "scope"}, {ID: "write", Kind: "scope"}}, q), nil
}
func (flowCloud) RolePermissions(s map[string]any) []string { return module.StrList(s, "perms") }
func (flowCloud) Bind(_ *module.Env, t module.Target, dry bool) ([]module.Change, map[string]string, error) {
	flowMu.Lock()
	defer flowMu.Unlock()
	if flowFailBind && !dry {
		return nil, nil, fmt.Errorf("injected bind failure")
	}
	return []module.Change{{Op: "create", Resource: "res-" + t.Role.Name}}, map[string]string{"r": "1"}, nil
}
func (flowCloud) OptionFields() []string { return []string{"account"} }
func (flowCloud) FieldOptions(_ *module.Env, field string) ([]module.FieldOption, error) {
	return []module.FieldOption{{Value: "prod", Label: "prod 1111", Hint: "configured"}, {Value: "dev", Label: "dev 2222", Hint: "configured"}}, nil
}
func (flowCloud) Flow(*module.Env) (module.Flow, error) {
	return module.Flow{Questions: []module.FlowQuestion{
		{ID: "account", Prompt: "Which account?", Kind: "choice", OptionsField: "account", AllowOther: true},
		{ID: "level", Prompt: "How much?", Kind: "choice", Required: true, Options: []module.FlowOption{
			{Value: "all", Label: "Everything", Warning: "reads your data"}, {Value: "some", Label: "Some"}}},
	}}, nil
}
func (flowCloud) MatchRoles(_ *module.Env, a map[string]string, roles []*model.Role) ([]module.RoleMatch, error) {
	var out []module.RoleMatch
	for _, r := range roles {
		if module.Str(r.Spec, "account") == a["account"] && module.SameSet(module.StrList(r.Spec, "perms"), []string{"read"}) && a["level"] == "all" {
			out = append(out, module.RoleMatch{Role: r.Name, Reason: "only read"})
		}
	}
	return out, nil
}
func (flowCloud) BuildRole(_ *module.Env, a map[string]string) (*module.RoleDraft, error) {
	return &module.RoleDraft{Name: module.RoleName("flowcloud", a["account"], "read"), Description: "read " + a["account"],
		Spec: map[string]any{"account": a["account"], "perms": []any{"read"}}, Summary: a["account"] + " · read"}, nil
}

// flowPlain has no flow: its role spec fields become text questions.
type flowPlain struct{ plainModule }

func (flowPlain) Info() module.Info {
	return module.Info{Name: "flowplain", Description: "no flow", RoleSpec: []module.Field{
		{Name: "scope", Type: "string", Required: true, Description: "Which scope?"}, {Name: "tags", Type: "[]string", Description: "Tags"}, {Name: "extra", Type: "map"}}}
}
func (flowPlain) ValidateRole(_ *module.Env, s map[string]any) error {
	if module.Str(s, "scope") == "" {
		return fmt.Errorf("scope required")
	}
	return nil
}
func (flowPlain) Catalog(_ *module.Env, q string) ([]module.Permission, error) {
	return module.Filter([]module.Permission{{ID: "alpha", Kind: "scope"}, {ID: "beta", Kind: "scope"}}, q), nil
}
func (flowPlain) RolePermissions(s map[string]any) []string { return module.StrList(s, "scope") }

func plannerApp(t *testing.T) (*App, *scripted) {
	t.Helper()
	a := newApp(t)
	fakeLaunchBinaries(t)
	old := haveDocker
	haveDocker = func() bool { return false } // no runtime question
	t.Cleanup(func() { haveDocker = old })
	setFlowFail(false)
	configureModule(t, a, "flowcloud", map[string]any{"region": "x"})
	if err := a.WS.Update(func(st *model.State) error {
		st.Secrets[model.ProviderSecret("anthropic")] = keyAnthropic
		st.Secrets["gh-pat-bot"] = keyOther
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return a, &scripted{}
}

const awsAll = `{"intent":"deploy","message":"I will set that up.","modules":["flowcloud"],
 "agent":{"kind":"claude-code","runtime":"local","instructions":"Read every resource and report what you find."},
 "answers":{"flowcloud.level":"all"}}`

func accept(t *testing.T, p Planner) {
	t.Helper()
	if _, err := p.Edit("accept_warnings", "true"); err != nil {
		t.Fatal(err)
	}
}

func newPlanner(t *testing.T, a *App, be AssistBackend) Planner {
	t.Helper()
	p, err := a.NewPlanner(be)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestPlannerFullFlowCreatesRoleAgentAndGrant(t *testing.T) {
	a, be := plannerApp(t)
	be.answers = []string{awsAll}
	p := newPlanner(t, a, be)
	ctx := context.Background()
	turn, err := p.Ask(ctx, "Deploy an agent with cloud access that reads all the resources")
	if err != nil {
		t.Fatal(err)
	}
	q := turn.Question
	if q == nil || q.ID != "flowcloud.account" || q.Module != "flowcloud" || q.Step != 1 || q.Steps != 3 || len(q.Options) != 2 || !q.AllowOther {
		t.Fatalf("question: %+v", q)
	}
	if turn.Message != "I will set that up." {
		t.Fatalf("message %q", turn.Message)
	}
	turn, err = p.Answer(ctx, "flowcloud.account", "prod")
	if err != nil {
		t.Fatal(err)
	}
	q = turn.Question
	if q == nil || q.ID != "flowcloud.role" || q.Step != 3 || len(q.Options) != 1 || q.Options[0].Value != "new" ||
		!strings.Contains(q.Options[0].Label, "Create flowcloud-prod-read") || !strings.Contains(q.Options[0].Hint, "new") {
		t.Fatalf("role question: %+v", q)
	}
	if st, _ := a.Load(); len(st.Roles) != 0 || len(st.Agents) != 0 {
		t.Fatal("something was created before the review")
	}
	turn, err = p.Answer(ctx, "flowcloud.role", "new")
	if err != nil || turn.Plan == nil || turn.Question != nil {
		t.Fatalf("turn %+v err %v", turn, err)
	}
	pl := turn.Plan
	if len(pl.Errors) != 0 || len(pl.NewRoles) != 1 || pl.NewRoles[0].Name != "flowcloud-prod-read" || pl.NewRoles[0].Module != "flowcloud" {
		t.Fatalf("plan %+v", pl)
	}
	if pl.Agent.Start || pl.Agent.Kind != "claude-code" || pl.Agent.Runtime != "local" || pl.Agent.Name != "claude-code-1" ||
		!strings.Contains(pl.Agent.Instructions, "Read every resource") {
		t.Fatalf("agent %+v", pl.Agent)
	}
	if len(pl.Steps) != 3 || !strings.Contains(strings.Join(pl.Warnings, "|"), "reads your data") || !strings.Contains(pl.CLI, "role create flowcloud-prod-read") || !strings.Contains(pl.CLI, "--no-start") {
		t.Fatalf("steps %v warnings %v cli %s", pl.Steps, pl.Warnings, pl.CLI)
	}
	if p.Plan() == nil {
		t.Fatal("Plan() is nil")
	}
	var seen []string
	if _, err := p.Execute(ctx, nil); err == nil || !strings.Contains(err.Error(), "accepted") {
		t.Fatalf("warnings were not accepted but Execute ran: %v", err)
	}
	accept(t, p)
	res, err := p.Execute(ctx, func(pp PlanProgress) {
		if pp.State == StepRunning {
			seen = append(seen, pp.Step)
		}
	})
	if err != nil || res.Failed != "" || res.Err != nil || len(res.Created) != 3 || len(seen) < 3 {
		t.Fatalf("result %+v err %v seen %v", res, err, seen)
	}
	st, _ := a.Load()
	ag, err := st.Agent("claude-code-1")
	if err != nil || ag.Managed == nil || !strings.Contains(ag.Managed.Task, "Read every resource") || ag.Status == "running" {
		t.Fatalf("agent %+v err %v", ag, err)
	}
	role, err := st.Role("flowcloud-prod-read")
	if err != nil || role.Module != "flowcloud" || module.Str(role.Spec, "account") != "prod" {
		t.Fatalf("role %+v err %v", role, err)
	}
	if bs := st.BindingsForAgent(ag.ID); len(bs) != 1 || bs[0].RoleID != role.ID {
		t.Fatalf("bindings %+v", bs)
	}
	audits := 0
	for _, e := range st.Audit {
		if e.Action == "plan.execute" {
			audits++
			if strings.Contains(e.Detail, "Read every resource") || strings.Contains(e.Detail, keyAnthropic) {
				t.Fatalf("audit leaks: %s", e.Detail)
			}
		}
	}
	if audits < 4 {
		t.Fatalf("audit entries: %d", audits)
	}
}

func TestPlannerExistingRoleMatchedAndInferredAccount(t *testing.T) {
	a, be := plannerApp(t)
	if _, err := a.CreateRole("cloud-read", "flowcloud", "", map[string]any{"account": "prod", "perms": []any{"read"}}); err != nil {
		t.Fatal(err)
	}
	be.answers = []string{strings.Replace(awsAll, `"flowcloud.level":"all"`, `"flowcloud.level":"all","flowcloud.account":"prod"`, 1)}
	p := newPlanner(t, a, be)
	turn, err := p.Ask(context.Background(), "agent that reads everything in prod")
	if err != nil {
		t.Fatal(err)
	}
	q := turn.Question
	if q == nil || q.ID != "flowcloud.role" || len(q.Options) != 2 {
		t.Fatalf("expected the role question first (account inferred): %+v", turn)
	}
	if q.Options[0].Value != "role:cloud-read" || q.Options[0].Label != "Use cloud-read" || !strings.Contains(q.Options[0].Hint, "existing · only read") || q.Options[1].Value != "new" {
		t.Fatalf("options %+v", q.Options)
	}
	turn, err = p.Answer(context.Background(), "flowcloud.role", "role:cloud-read")
	if err != nil || turn.Plan == nil || len(turn.Plan.NewRoles) != 0 || len(turn.Plan.Grants) != 1 || turn.Plan.Grants[0] != "cloud-read" {
		t.Fatalf("plan %+v err %v", turn, err)
	}
	// typed text picks an option too
	p2 := newPlanner(t, a, &scripted{answers: []string{awsAll}})
	if _, err := p2.Ask(context.Background(), "x"); err != nil {
		t.Fatal(err)
	}
	turn, err = p2.Ask(context.Background(), "dev") // the account question
	if err != nil || turn.Question == nil || turn.Question.ID != "flowcloud.role" {
		t.Fatalf("typed answer: %+v %v", turn, err)
	}
}

func TestPlannerDropsWhatTheModelInvents(t *testing.T) {
	a, be := plannerApp(t)
	be.answers = []string{`{"intent":"deploy","message":"ok","modules":["nosuchcloud","flowcloud"],
 "agent":{"kind":"gpt-9","runtime":"mainframe","name":"Bad Name!","instructions":"do it"},
 "answers":{"flowcloud.level":"galactic","flowcloud.bogus":"x","flowcloud.account":"mars","nosuch.q":"y"}}`}
	p := newPlanner(t, a, be)
	turn, err := p.Ask(context.Background(), "deploy something")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"nosuchcloud", "gpt-9", "mainframe", "flowcloud.bogus", "nosuch.q"} {
		if !strings.Contains(turn.Message, want) {
			t.Errorf("message does not say %q was ignored: %q", want, turn.Message)
		}
	}
	// the invented agent kind is dropped, so it is asked
	if turn.Question == nil || turn.Question.ID != "agent.kind" {
		t.Fatalf("question %+v", turn.Question)
	}
	turn, _ = p.Answer(context.Background(), "agent.kind", "claude-code")
	// the unknown account "mars" is not an option: asked, not trusted
	if turn.Question == nil || turn.Question.ID != "flowcloud.account" || turn.Question.Default != "" {
		t.Fatalf("question %+v", turn.Question)
	}
	turn, _ = p.Answer(context.Background(), "flowcloud.account", "dev")
	// "galactic" is not a level option: asked
	if turn.Question == nil || turn.Question.ID != "flowcloud.level" {
		t.Fatalf("question %+v", turn.Question)
	}
	// a value that is not an option is refused and the question repeats
	turn, _ = p.Answer(context.Background(), "flowcloud.level", "nonsense")
	if turn.Question == nil || turn.Question.ID != "flowcloud.level" || !strings.Contains(turn.Message, "not one of the options") {
		t.Fatalf("turn %+v", turn)
	}
}

func TestPlannerOtherIntentDelegatesToTheAssistant(t *testing.T) {
	a, be := plannerApp(t)
	be.answers = []string{`{"intent":"other"}`, `{"message":"Nothing to run.","steps":[],"done":true}`}
	p := newPlanner(t, a, be)
	turn, err := p.Ask(context.Background(), "give claude-code-1 the s3 role")
	if err != nil {
		t.Fatal(err)
	}
	if turn.Question == nil || turn.Question.ID != "assist.delegate" || turn.Delegate != nil || len(be.sent) != 1 {
		t.Fatalf("the delegated request needs consent first: %+v (sent %d)", turn, len(be.sent))
	}
	if _, u := p.Preview(context.Background()); !strings.Contains(u, "Command reference") && !strings.Contains(u, "Context") {
		t.Fatalf("preview is not the assistant's: %s", u)
	}
	turn, err = p.Answer(context.Background(), "assist.delegate", "yes")
	if err != nil {
		t.Fatal(err)
	}
	if turn.Delegate == nil || turn.Session == nil || turn.Delegate.Message != "Nothing to run." || turn.Question != nil || turn.Plan != nil {
		t.Fatalf("turn %+v", turn)
	}
	if _, err := p.Ask(context.Background(), "more"); err == nil {
		t.Fatal("asking a delegated planner should fail")
	}
}

func TestPlannerExecuteStopsAtTheFirstFailureAndSaysWhatExists(t *testing.T) {
	a, be := plannerApp(t)
	be.answers = []string{awsAll}
	p := newPlanner(t, a, be)
	ctx := context.Background()
	_, _ = p.Ask(ctx, "go")
	_, _ = p.Answer(ctx, "flowcloud.account", "prod")
	if turn, _ := p.Answer(ctx, "flowcloud.role", "new"); turn.Plan == nil {
		t.Fatal("no plan")
	}
	if _, err := p.Edit("start", "true"); err != nil {
		t.Fatal(err)
	}
	setFlowFail(true)
	accept(t, p)
	res, err := p.Execute(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Failed != "Give claude-code-1 the role flowcloud-prod-read" || res.Err == nil || !strings.Contains(res.Err.Error(), "injected bind failure") {
		t.Fatalf("result %+v", res)
	}
	if len(res.Created) != 2 || !strings.Contains(res.Created[0], "Create the flowcloud role") || !strings.Contains(res.Created[1], "Create agent") {
		t.Fatalf("created %v", res.Created)
	}
	st, _ := a.Load()
	ag, err := st.Agent("claude-code-1")
	if err != nil || ag.Status == "running" {
		t.Fatalf("the agent should exist and not be started: %+v %v", ag, err)
	}
	if _, err := st.Role("flowcloud-prod-read"); err != nil {
		t.Fatal(err)
	}
}

func TestPlannerEditRechecksThePlan(t *testing.T) {
	a, be := plannerApp(t)
	be.answers = []string{awsAll}
	p := newPlanner(t, a, be)
	ctx := context.Background()
	if _, err := p.Edit("name", "x"); err == nil {
		t.Fatal("edit before a plan")
	}
	_, _ = p.Ask(ctx, "go")
	_, _ = p.Answer(ctx, "flowcloud.account", "prod")
	_, _ = p.Answer(ctx, "flowcloud.role", "new")
	if _, err := a.CreateAgent(CreateAgentOpts{Name: "taken", Runtime: model.Runtime{Type: "none"}}); err != nil {
		t.Fatal(err)
	}
	pl, err := p.Edit("name", "taken")
	if err != nil || len(pl.Errors) == 0 || !strings.Contains(pl.Errors[0], "already exists") {
		t.Fatalf("plan %+v err %v", pl, err)
	}
	if _, err := p.Execute(ctx, nil); err == nil {
		t.Fatal("a plan with errors must not execute")
	}
	pl, err = p.Edit("name", "fresh")
	if err != nil || len(pl.Errors) != 0 || pl.Agent.Name != "fresh" {
		t.Fatalf("plan %+v err %v", pl, err)
	}
	long := strings.Repeat("a", model.MaxTask+1)
	for f, v := range map[string]string{"instructions": long, "name": "Bad Name", "kind": "gpt", "runtime": "vm", "start": "maybe", "model": "has space", "nope": "x"} {
		if _, err := p.Edit(f, v); err == nil {
			t.Errorf("Edit(%s) accepted %q", f, v[:min(len(v), 10)])
		}
	}
	pl, _ = p.Edit("instructions", "Only say hello.")
	if pl.Agent.Instructions != "Only say hello." {
		t.Fatalf("instructions %q", pl.Agent.Instructions)
	}
	pl, _ = p.Edit("kind", "openai")
	if pl.Agent.Kind != "openai" || pl.Agent.Model == "" {
		t.Fatalf("kind edit: %+v", pl.Agent)
	}
	if len(pl.Errors) == 0 { // no OpenAI key stored
		t.Fatalf("expected the missing key to block: %+v", pl)
	}
}

func TestPlannerFollowUpUpdatesAnswers(t *testing.T) {
	a, be := plannerApp(t)
	be.answers = []string{awsAll, `{"answers":{"flowcloud.level":"some"},"message":"Narrowed."}`}
	p := newPlanner(t, a, be)
	ctx := context.Background()
	_, _ = p.Ask(ctx, "go")
	_, _ = p.Answer(ctx, "flowcloud.account", "prod")
	if turn, _ := p.Answer(ctx, "flowcloud.role", "new"); turn.Plan == nil {
		t.Fatal("no plan")
	}
	turn, err := p.Ask(ctx, "make it read only")
	if err != nil {
		t.Fatal(err)
	}
	// the level changed, so the role must be chosen again
	if turn.Message != "Narrowed." || turn.Question == nil || turn.Question.ID != "flowcloud.role" || p.Plan() != nil {
		t.Fatalf("turn %+v", turn)
	}
	if !strings.Contains(be.sent[1], "make it read only") || !strings.Contains(be.sent[1], "flowcloud.level = all") {
		t.Fatalf("the follow-up prompt lacks the state: %s", be.sent[1])
	}
}

func TestPlannerModuleWithoutFlowFallsBackToTextQuestions(t *testing.T) {
	a, be := plannerApp(t)
	be.answers = []string{`{"intent":"deploy","message":"ok","modules":["flowplain"],"agent":{"kind":"claude-code","runtime":"local"}}`}
	p := newPlanner(t, a, be)
	ctx := context.Background()
	turn, err := p.Ask(ctx, "agent with plain access")
	if err != nil || turn.Question == nil || turn.Question.ID != "flowplain.scope" || turn.Question.Kind != "text" || turn.Question.Prompt != "Which scope?" || turn.Question.Steps != 3 {
		t.Fatalf("turn %+v err %v", turn, err)
	}
	if turn, _ = p.Answer(ctx, "flowplain.scope", ""); turn.Question == nil || turn.Question.ID != "flowplain.scope" {
		t.Fatalf("a required text question must repeat: %+v", turn)
	}
	turn, _ = p.Answer(ctx, "flowplain.scope", "alpha")
	if turn.Question == nil || turn.Question.ID != "flowplain.tags" {
		t.Fatalf("turn %+v", turn)
	}
	turn, _ = p.Answer(ctx, "flowplain.tags", "")
	if turn.Question == nil || turn.Question.ID != "flowplain.role" || turn.Question.Options[0].Value != "new" {
		t.Fatalf("turn %+v", turn)
	}
	turn, _ = p.Answer(ctx, "flowplain.role", "new")
	if turn.Plan == nil || len(turn.Plan.Errors) != 0 || len(turn.Plan.NewRoles) != 1 || module.Str(turn.Plan.NewRoles[0].Spec, "scope") != "alpha" || len(turn.Plan.NewRoles[0].Spec) != 1 {
		t.Fatalf("plan %+v", turn.Plan)
	}
}

func TestPlannerRoleReviewErrorsBlockAndUnconfiguredModuleIsAnError(t *testing.T) {
	a, be := plannerApp(t)
	be.answers = []string{`{"intent":"deploy","modules":["flowplain"],"agent":{"kind":"claude-code","runtime":"local"},"answers":{"flowplain.scope":"gamma"}}`,
		`{"intent":"deploy","modules":["flowcloud"],"agent":{"kind":"claude-code","runtime":"local"}}`}
	p := newPlanner(t, a, be)
	ctx := context.Background()
	turn, _ := p.Ask(ctx, "x")
	if turn.Question.ID != "flowplain.tags" {
		t.Fatalf("%+v", turn.Question)
	}
	turn, _ = p.Answer(ctx, "flowplain.tags", "")
	turn, _ = p.Answer(ctx, "flowplain.role", "new")
	// gamma is not in the catalogue: the designer's review refuses it
	if turn.Plan == nil || len(turn.Plan.Errors) == 0 || !strings.Contains(strings.Join(turn.Plan.Errors, "|"), "gamma") || len(turn.Plan.NewRoles[0].Errors) == 0 {
		t.Fatalf("plan %+v", turn.Plan)
	}
	if _, err := p.Execute(ctx, nil); err == nil {
		t.Fatal("executed a plan with a review error")
	}
	if st, _ := a.Load(); len(st.Roles) != 0 || len(st.Agents) != 0 {
		t.Fatal("something was created")
	}
	// a module that is not configured
	a2, be2 := plannerApp(t)
	t.Setenv("AGENTCTL_CONFIG_DIR", t.TempDir())
	_ = a2.WS.UpdateConfig(func(c *workspace.Config) error { delete(c.Modules, "flowcloud"); return nil })
	if err := a2.SetModuleEnabled("flowcloud", true); err != nil { // it starts off: nothing is set up
		t.Fatal(err)
	}
	be2.answers = []string{`{"intent":"deploy","modules":["flowcloud"],"agent":{"kind":"claude-code","runtime":"local"},"answers":{"flowcloud.level":"all","flowcloud.account":"prod"}}`}
	p2 := newPlanner(t, a2, be2)
	turn, _ = p2.Ask(ctx, "x")
	turn, _ = p2.Answer(ctx, "flowcloud.role", "new")
	if turn.Plan == nil || !strings.Contains(strings.Join(turn.Plan.Errors, "|"), "not set up") {
		t.Fatalf("plan %+v", turn.Plan)
	}
}

func TestPlannerNeverSendsSecretsAndBadReplyIsAMessage(t *testing.T) {
	a, be := plannerApp(t)
	be.answers = []string{"I am not JSON at all", awsAll}
	p := newPlanner(t, a, be)
	ctx := context.Background()
	system, user := p.Preview(ctx)
	if !strings.Contains(user, "has not typed it yet") {
		t.Fatalf("preview: %s", user)
	}
	turn, err := p.Ask(ctx, "use my key "+keyAnthropic+" and "+keyOther)
	if err != nil || turn.Question != nil || turn.Plan != nil || !strings.Contains(turn.Message, "expected format") {
		t.Fatalf("turn %+v err %v", turn, err)
	}
	if _, err := p.Ask(ctx, "again with "+keyOther); err != nil {
		t.Fatal(err)
	}
	system, user = p.Preview(ctx)
	for _, s := range append(be.sent, system, user) {
		if strings.Contains(s, keyAnthropic) || strings.Contains(s, keyOther) || strings.Contains(s, "SECRETSECRET") {
			t.Fatalf("a secret reached the model:\n%s", s)
		}
	}
	if !strings.Contains(strings.Join(be.sent, ""), "[redacted]") && !strings.Contains(strings.Join(be.sent, ""), "redacted") {
		t.Fatalf("expected redaction markers in %v", be.sent)
	}
}

func TestPlannerLimits(t *testing.T) {
	a, be := plannerApp(t)
	p := newPlanner(t, a, be)
	be.answers = []string{awsAll}
	ctx := context.Background()
	_, _ = p.Ask(ctx, "go")
	// follow-ups are capped like assistant turns
	var lastErr error
	for i := 0; i < assistMaxTurns+2; i++ {
		be.answers = append(be.answers, `{"message":"ok"}`)
		if turn, err := p.Ask(ctx, fmt.Sprintf("tweak %d with some words", i)); err != nil {
			lastErr = err
			break
		} else if turn.Message != "ok" && turn.Message != "" && strings.Contains(turn.Message, "turns") {
			lastErr = errors.New(turn.Message)
			break
		}
	}
	if lastErr == nil || !strings.Contains(lastErr.Error(), "turns") {
		t.Fatalf("turns were not capped: %v", lastErr)
	}
	// a long model answer is cut, not trusted
	huge := `{"intent":"deploy","message":"` + strings.Repeat("x", plannerOutputCap) + `"}`
	a2, be2 := plannerApp(t)
	be2.answers = []string{huge}
	turn, err := newPlanner(t, a2, be2).Ask(ctx, "go")
	if err != nil || !strings.Contains(turn.Message, "expected format") {
		t.Fatalf("turn %+v err %v", turn, err)
	}
}

func TestPlannerPluginFlowOverTheProtocol(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("shell plugin")
	}
	a, be := plannerApp(t)
	dir := t.TempDir()
	calls := filepath.Join(dir, "calls")
	script := "#!/bin/sh\ncat > /dev/null\necho \"$1\" >> " + calls + "\ncase \"$1\" in\n" +
		`info) echo '{"info":{"name":"flowplug","description":"plugin with a flow","role_spec":[{"name":"scope","type":"string","required":true}],"capabilities":["flow","permissions"]}}';;
flow) echo '{"flow":{"questions":[{"id":"scope","prompt":"Which scope?","kind":"choice","required":true,"options":[{"value":"alpha","label":"Alpha","hint":"first"},{"value":"beta","label":"Beta"}]},{"id":"bad id","prompt":"dropped"}]}}';;
match_roles) echo '{"matches":[]}';;
build_role) echo '{"draft":{"name":"plug-alpha","description":"alpha","spec":{"scope":"alpha"},"summary":"Plug alpha"}}';;
permissions) echo '{"ids":["alpha"]}';;
catalog) echo '{"permissions":[{"id":"alpha","kind":"scope"},{"id":"beta","kind":"scope"}]}';;
validate) echo '{}';;
bind) echo '{"changes":[{"op":"create","resource":"r"}],"state":{"k":"v"}}';;
*) echo '{}';;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "agentctl-module-flowplug"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	be.answers = []string{`{"intent":"deploy","modules":["flowplug"],"agent":{"kind":"claude-code","runtime":"local"},"answers":{"flowplug.scope":"alpha"}}`}
	p := newPlanner(t, a, be)
	ctx := context.Background()
	turn, err := p.Ask(ctx, "agent with the plugin")
	if err != nil {
		t.Fatal(err)
	}
	// the model's inferred answer is one of the plugin's options: no scope question
	q := turn.Question
	if q == nil || q.ID != "flowplug.role" || q.Options[0].Value != "new" || !strings.Contains(q.Options[0].Label, "plug-alpha") || q.Steps != 2 {
		t.Fatalf("turn %+v", turn)
	}
	if !strings.Contains(be.sent[0], "flowplug.scope (choice): Which scope?") || strings.Contains(be.sent[0], "bad id") {
		t.Fatalf("the plugin's questions are not in the prompt (or the bad one is): %s", be.sent[0])
	}
	turn, _ = p.Answer(ctx, "flowplug.role", "new")
	if turn.Plan == nil || len(turn.Plan.Errors) != 0 || turn.Plan.NewRoles[0].Name != "plug-alpha" {
		t.Fatalf("plan %+v", turn.Plan)
	}
	accept(t, p)
	res, err := p.Execute(ctx, nil)
	if err != nil || res.Failed != "" {
		t.Fatalf("res %+v err %v", res, err)
	}
	b, _ := os.ReadFile(calls)
	for _, m := range []string{"flow", "build_role", "bind"} {
		if !strings.Contains(string(b), m+"\n") {
			t.Errorf("plugin was not called with %s: %s", m, b)
		}
	}
}

func TestPlannerAgentQuestionsWhenNothingIsInferred(t *testing.T) {
	a, be := plannerApp(t)
	be.answers = []string{`{"intent":"deploy","message":"Sure."}`}
	p := newPlanner(t, a, be)
	ctx := context.Background()
	turn, _ := p.Ask(ctx, "deploy an agent")
	if turn.Question == nil || turn.Question.ID != "agent.kind" || len(turn.Question.Options) != 5 || turn.Question.Module != "" {
		t.Fatalf("%+v", turn.Question)
	}
	turn, _ = p.Answer(ctx, "agent.kind", "2") // by number: the Claude API
	if turn.Question == nil || turn.Question.ID != "agent.modules" {
		t.Fatalf("%+v", turn.Question)
	}
	turn, _ = p.Answer(ctx, "agent.modules", "none")
	if turn.Plan == nil || turn.Plan.Agent.Kind != "claude-api" || turn.Plan.Agent.Model == "" || len(turn.Plan.Grants) != 0 {
		t.Fatalf("plan %+v", turn.Plan)
	}
}

func TestPlannerExtraQuestionsAreCappedAndFoldedIntoTheInstructions(t *testing.T) {
	a, be := plannerApp(t)
	be.answers = []string{`{"intent":"deploy","modules":[],"agent":{"kind":"claude-code","runtime":"local","instructions":"Watch the logs."},
 "questions":[{"prompt":"How often?","kind":"choice","options":[{"value":"hourly","label":"Hourly"},{"value":"daily","label":"Daily"}]},
  {"prompt":"Which channel?","kind":"text"},{"prompt":"Third?","kind":"text"},{"prompt":"Fourth?","kind":"text"}]}`}
	p := newPlanner(t, a, be)
	ctx := context.Background()
	turn, _ := p.Ask(ctx, "x")
	turn, _ = p.Answer(ctx, "agent.modules", "none")
	if turn.Question == nil || turn.Question.ID != "x.1" || !turn.Question.Extra || len(turn.Question.Options) != 2 {
		t.Fatalf("%+v", turn)
	}
	turn, _ = p.Answer(ctx, "x.1", "daily")
	turn, _ = p.Answer(ctx, "x.2", "#ops")
	turn, _ = p.Answer(ctx, "x.3", "n/a")
	if turn.Plan == nil || !strings.Contains(turn.Plan.Agent.Instructions, "also said: Daily") && !strings.Contains(turn.Plan.Agent.Instructions, "How often") || strings.Contains(turn.Plan.Agent.Instructions, "Fourth") {
		t.Fatalf("plan %+v", turn.Plan)
	}
}

// flowRisky lists an account that is only known after running a profile's
// credentials command: it needs the user's explicit yes.
type flowRisky struct{ flowCloud }

var riskyResolved int

func init() { module.Register(flowRisky{}) }

func (flowRisky) Info() module.Info {
	i := flowCloud{}.Info()
	i.Name, i.Config = "flowrisky", nil
	return i
}
func (flowRisky) FieldOptions(*module.Env, string) ([]module.FieldOption, error) {
	return []module.FieldOption{{Value: "p1", Label: "profile p1 · account unknown", Unresolved: true, Confirm: "Look up the account for profile p1? This runs its credential_process."}}, nil
}
func (flowRisky) ResolveOption(_ *module.Env, _ string, o module.FieldOption, allowRun bool) (module.FieldOption, error) {
	if o.Confirm != "" && !allowRun {
		return o, errors.New("needs consent")
	}
	riskyResolved++
	return module.FieldOption{Value: "acct-9", Label: "p1 acct-9"}, nil
}

func TestPlannerRiskyLookupNeedsConsent(t *testing.T) {
	a, be := plannerApp(t)
	riskyResolved = 0
	be.answers = []string{`{"intent":"deploy","modules":["flowrisky"],"agent":{"kind":"claude-code","runtime":"local"},"answers":{"flowrisky.level":"all","flowrisky.account":"p1"}}`}
	p := newPlanner(t, a, be)
	ctx := context.Background()
	turn, _ := p.Ask(ctx, "x")
	// the model may not pick an option that needs consent
	if turn.Question == nil || turn.Question.ID != "flowrisky.account" || turn.Question.Options[0].Warning == "" {
		t.Fatalf("%+v", turn)
	}
	turn, _ = p.Answer(ctx, "flowrisky.account", "p1")
	if turn.Question == nil || turn.Question.ID != "flowrisky.account.consent" || !strings.Contains(turn.Question.Prompt, "credential_process") || riskyResolved != 0 {
		t.Fatalf("%+v resolved=%d", turn.Question, riskyResolved)
	}
	turn, _ = p.Answer(ctx, "flowrisky.account.consent", "no")
	if turn.Question == nil || turn.Question.ID != "flowrisky.account" || riskyResolved != 0 {
		t.Fatalf("%+v resolved=%d", turn.Question, riskyResolved)
	}
	_, _ = p.Answer(ctx, "flowrisky.account", "p1")
	turn, _ = p.Ask(ctx, "yes") // typed yes
	if riskyResolved != 1 || turn.Question == nil || turn.Question.ID != "flowrisky.role" || !strings.Contains(turn.Question.Options[0].Label, "acct-9") {
		t.Fatalf("%+v resolved=%d", turn, riskyResolved)
	}
}

// flowAcct lists an account that is not in the settings yet (Needs an entry);
// its roles are only valid once the entry exists.
type flowAcct struct{ flowCloud }

func init() { module.Register(flowAcct{}) }

func (flowAcct) Info() module.Info {
	i := flowCloud{}.Info()
	i.Name = "flowacct"
	return i
}
func (flowAcct) ValidateRole(env *module.Env, s map[string]any) error {
	if acct := module.Str(s, "account"); acct != "" {
		ok := false
		for _, m := range module.Maps(env.Config, "accounts") {
			ok = ok || m["name"] == acct
		}
		if !ok {
			return fmt.Errorf("unknown account %q", acct)
		}
	}
	return flowCloud{}.ValidateRole(env, s)
}
func (flowAcct) FieldOptions(*module.Env, string) ([]module.FieldOption, error) {
	return []module.FieldOption{{Value: "sandbox", Label: "sandbox 444444444444", Needs: &module.ConfigEntry{Key: "accounts",
		Entry: map[string]any{"name": "sandbox", "id": "444444444444"}, Question: "Add account sandbox (444444444444) to AWS settings, managed with profile sandbox?"}}}, nil
}

func TestPlannerConfigEntryIsDeferredToExecute(t *testing.T) {
	a, be := plannerApp(t)
	configureModule(t, a, "flowacct", map[string]any{"region": "x"})
	before := fmt.Sprint(a.WS.ModuleConfig("flowacct"))
	start := func() (Planner, *PlanTurn) {
		be.answers = []string{`{"intent":"deploy","modules":["flowacct"],"agent":{"kind":"claude-code","runtime":"local"},"answers":{"flowacct.level":"all"}}`}
		p := newPlanner(t, a, be)
		ctx := context.Background()
		_, _ = p.Ask(ctx, "x")
		turn, _ := p.Answer(ctx, "flowacct.account", "sandbox")
		if turn.Question == nil || turn.Question.ID != "flowacct.account.consent" || !strings.Contains(turn.Question.Hint, "when you confirm") {
			t.Fatalf("%+v", turn)
		}
		_, _ = p.Answer(ctx, "flowacct.account.consent", "yes")
		turn, _ = p.Answer(ctx, "flowacct.role", "new")
		return p, turn
	}
	p, turn := start()
	pl := turn.Plan
	if pl == nil || len(pl.Errors) != 0 || len(pl.Steps) != 4 || pl.Steps[0] != "add account sandbox (444444444444) to AWS settings, managed with profile sandbox" {
		t.Fatalf("plan %+v", pl)
	}
	// abandoned: nothing was written
	_ = p
	if after := fmt.Sprint(a.WS.ModuleConfig("flowacct")); after != before {
		t.Fatalf("settings changed before Execute: %s", after)
	}
	if st, _ := a.Load(); len(st.Roles) != 0 || len(st.Agents) != 0 {
		t.Fatal("something was created")
	}
	accept(t, p)
	res, err := p.Execute(context.Background(), nil)
	if err != nil || res.Failed != "" || len(res.Created) != 4 || !strings.HasPrefix(res.Created[0], "add account sandbox") {
		t.Fatalf("res %+v err %v", res, err)
	}
	if after := fmt.Sprint(a.WS.ModuleConfig("flowacct")); !strings.Contains(after, "sandbox") {
		t.Fatalf("entry not added: %s", after)
	}
}

func TestPlannerDelegateDeclinedSendsNothing(t *testing.T) {
	a, be := plannerApp(t)
	be.answers = []string{`{"intent":"other"}`, awsAll}
	p := newPlanner(t, a, be)
	ctx := context.Background()
	_, _ = p.Ask(ctx, "give bot a role")
	turn, _ := p.Answer(ctx, "assist.delegate", "no")
	if turn.Message != "Nothing was sent." || len(be.sent) != 1 {
		t.Fatalf("%+v sent %d", turn, len(be.sent))
	}
	// the planner can be used again
	if turn, _ = p.Ask(ctx, "deploy something"); turn.Question == nil {
		t.Fatalf("%+v", turn)
	}
}

func TestPlannerWarningsNeedAcceptingAndAnyChangeResetsIt(t *testing.T) {
	a, be := plannerApp(t)
	be.answers = []string{awsAll}
	p := newPlanner(t, a, be)
	ctx := context.Background()
	_, _ = p.Ask(ctx, "go")
	_, _ = p.Answer(ctx, "flowcloud.account", "prod")
	turn, _ := p.Answer(ctx, "flowcloud.role", "new")
	if len(turn.Plan.Warnings) == 0 {
		t.Fatal("expected warnings")
	}
	if _, err := p.Execute(ctx, nil); err == nil || !strings.Contains(err.Error(), "accept") {
		t.Fatalf("err %v", err)
	}
	accept(t, p)
	if _, err := p.Edit("name", "other-name"); err != nil { // resets the acceptance
		t.Fatal(err)
	}
	if _, err := p.Execute(ctx, nil); err == nil || !strings.Contains(err.Error(), "accept") {
		t.Fatalf("a change must reset the acceptance: %v", err)
	}
	if _, err := p.Edit("accept_warnings", "maybe"); err == nil {
		t.Fatal("bad value")
	}
	accept(t, p)
	if res, err := p.Execute(ctx, nil); err != nil || res.Failed != "" {
		t.Fatalf("%+v %v", res, err)
	}
	st, _ := a.Load()
	oks := 0
	for _, e := range st.Audit {
		if e.Action == "plan.execute" && strings.Contains(e.Detail, "ok step=") {
			oks++
		}
	}
	if oks != 3 {
		t.Fatalf("result audit entries: %d", oks)
	}
}

func TestPlannerRefusesAPlanThatChangedSinceItWasShown(t *testing.T) {
	a, be := plannerApp(t)
	be.answers = []string{awsAll}
	p := newPlanner(t, a, be)
	ctx := context.Background()
	if _, err := p.Execute(ctx, nil); err == nil {
		t.Fatal("no plan")
	}
	_, _ = p.Ask(ctx, "go")
	_, _ = p.Answer(ctx, "flowcloud.account", "prod")
	turn, _ := p.Answer(ctx, "flowcloud.role", "new")
	accept(t, p)
	// the world changes after the review: the name is now taken
	if _, err := a.CreateAgent(CreateAgentOpts{Name: turn.Plan.Agent.Name, Runtime: model.Runtime{Type: "none"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Execute(ctx, nil); err == nil || !strings.Contains(err.Error(), "plan changed; review it again") {
		t.Fatalf("err %v", err)
	}
	if st, _ := a.Load(); len(st.Roles) != 0 {
		t.Fatal("a role was created from a plan that was not the one shown")
	}
	// the new plan must be looked at (Plan() shows it) before it can run
	if pl := p.Plan(); len(pl.Errors) == 0 {
		t.Fatalf("plan %+v", pl)
	}
}

func TestPlannerModelCannotChangeAUserAnswerSilently(t *testing.T) {
	a, be := plannerApp(t)
	be.answers = []string{`{"intent":"deploy","modules":["flowcloud"],"agent":{"kind":"claude-code","runtime":"local"}}`,
		`{"answers":{"flowcloud.level":"all"},"message":"Widened."}`, `{"answers":{"flowcloud.level":"all"}}`}
	p := newPlanner(t, a, be).(*planner)
	ctx := context.Background()
	turn, _ := p.Ask(ctx, "go")
	if turn.Question.ID != "flowcloud.account" {
		t.Fatalf("%+v", turn.Question)
	}
	_, _ = p.Answer(ctx, "flowcloud.account", "prod")
	_, _ = p.Answer(ctx, "flowcloud.level", "some")
	turn, _ = p.Answer(ctx, "flowcloud.role", "new")
	if turn.Plan == nil {
		t.Fatal("no plan")
	}
	turn, err := p.Ask(ctx, "actually make it everything please")
	if err != nil {
		t.Fatal(err)
	}
	q := turn.Question
	if q == nil || q.ID != "flowcloud.level.change" || !strings.Contains(q.Prompt, "from 'Some' to 'Everything'") {
		t.Fatalf("turn %+v", turn)
	}
	if p.answers["flowcloud.level"] != "some" {
		t.Fatal("the answer was changed before the user said yes")
	}
	turn, _ = p.Answer(ctx, "flowcloud.level.change", "no")
	if turn.Plan == nil || p.answers["flowcloud.level"] != "some" {
		t.Fatalf("declined: %+v answer %s", turn, p.answers["flowcloud.level"])
	}
	_, _ = p.Ask(ctx, "again, everything")
	turn, _ = p.Answer(ctx, "flowcloud.level.change", "yes")
	if p.answers["flowcloud.level"] != "all" || turn.Question == nil || turn.Question.ID != "flowcloud.role" {
		t.Fatalf("accepted: %+v answer %s", turn, p.answers["flowcloud.level"])
	}
}

func TestTruncateKeepsUTF8(t *testing.T) {
	s := strings.Repeat("é", 10) // 2 bytes each
	for n := 1; n < 20; n++ {
		if got := truncate(s, n); !utf8.ValidString(strings.TrimSuffix(got, "...")) {
			t.Fatalf("n=%d: %q", n, got)
		}
	}
}

func TestPlannerRefusesWhenAnExistingRoleWasWidenedAfterTheReview(t *testing.T) {
	a, be := plannerApp(t)
	if _, err := a.CreateRole("cloud-read", "flowcloud", "", map[string]any{"account": "prod", "perms": []any{"read"}}); err != nil {
		t.Fatal(err)
	}
	be.answers = []string{strings.Replace(awsAll, `"flowcloud.level":"all"`, `"flowcloud.level":"all","flowcloud.account":"prod"`, 1)}
	p := newPlanner(t, a, be)
	ctx := context.Background()
	_, _ = p.Ask(ctx, "go")
	turn, _ := p.Answer(ctx, "flowcloud.role", "role:cloud-read")
	if turn.Plan == nil {
		t.Fatal("no plan")
	}
	p.Plan()
	accept(t, p)
	// the role is deleted and recreated wider after the review
	if err := a.DeleteRole("cloud-read"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.CreateRole("cloud-read", "flowcloud", "", map[string]any{"account": "prod", "perms": []any{"read", "write"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Execute(ctx, nil); err == nil || !strings.Contains(err.Error(), "plan changed; review it again") {
		t.Fatalf("err %v", err)
	}
	if st, _ := a.Load(); len(st.Agents) != 0 {
		t.Fatal("an agent was created with the widened role")
	}
}
