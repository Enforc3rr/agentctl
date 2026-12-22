package tui

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/model"
)

// fakePlanner is a scripted app.Planner: no model, no cloud.
type fakePlanner struct {
	mu       sync.Mutex
	preview  func() (string, string)
	ask      func(ctx context.Context, text string) (*app.PlanTurn, error)
	answer   func(ctx context.Context, id, v string) (*app.PlanTurn, error)
	plan     *app.Plan
	editErr  error
	exec     func(progress func(string)) (*app.PlanResult, error) // progress takes a step text and marks it running
	asked    []string
	answered [][2]string
	edits    [][2]string
	execs    int
}

func (f *fakePlanner) Ask(ctx context.Context, text string) (*app.PlanTurn, error) {
	f.mu.Lock()
	f.asked = append(f.asked, text)
	f.mu.Unlock()
	return f.ask(ctx, text)
}
func (f *fakePlanner) Answer(ctx context.Context, id, v string) (*app.PlanTurn, error) {
	f.mu.Lock()
	f.answered = append(f.answered, [2]string{id, v})
	f.mu.Unlock()
	return f.answer(ctx, id, v)
}
func (f *fakePlanner) Edit(field, value string) (*app.Plan, error) {
	f.edits = append(f.edits, [2]string{field, value})
	if f.editErr != nil {
		return nil, f.editErr
	}
	switch field {
	case "name":
		f.plan.Agent.Name = value
	case "start":
		f.plan.Agent.Start = value == "true"
	}
	return f.plan, nil
}
func (f *fakePlanner) Execute(_ context.Context, progress func(app.PlanProgress)) (*app.PlanResult, error) {
	f.execs++
	return f.exec(func(step string) {
		for i, s := range f.plan.Steps {
			if s == step {
				progress(app.PlanProgress{Index: i, Step: s, State: app.StepRunning})
			}
		}
	})
}
func (f *fakePlanner) Preview(context.Context) (string, string) {
	if f.preview != nil {
		return f.preview()
	}
	return "SYSTEM RULES", "WORKSPACE VIEW"
}
func (f *fakePlanner) Plan() *app.Plan { return f.plan }

type fakeBE struct{}

func (fakeBE) Name() string { return "fakeai" }
func (fakeBE) Ask(context.Context, string, string) (string, error) {
	return "", errors.New("the panel never calls the backend directly")
}

func samplePlan() *app.Plan {
	return &app.Plan{
		Agent:    app.PlanAgent{Name: "aws-reader-1", Kind: "claude-code", Runtime: "docker", Instructions: "List every resource in prod"},
		NewRoles: []app.PlanRole{{Name: "aws-read-all-prod", Module: "aws", Summary: "AWS prod · ReadOnlyAccess", Warnings: []string{"can read your data: S3 objects"}}},
		Grants:   []string{"aws-read-all-prod", "existing-role"},
		Steps:    []string{"create role aws-read-all-prod", "create agent aws-reader-1", "give aws-read-all-prod to aws-reader-1"},
		CLI:      "agentctl launch aws-reader-1 --kind claude-code",
	}
}

func acctQuestion() *app.PlanQuestion {
	return &app.PlanQuestion{ID: "aws.account", Module: "aws", Step: 1, Steps: 3, Prompt: "Which account?", Kind: "choice", AllowOther: true,
		Options: []app.PlanOption{{Value: "prod", Label: "prod", Hint: "configured"}, {Value: "dev", Label: "dev", Warning: "dev is shared"}},
		Next:    []string{"read everything, or settings only?"}}
}

// aiSetupWith installs fakes and focuses the panel.
func aiSetupWith(t *testing.T, fp *fakePlanner, w, h int) *Model {
	t.Helper()
	a := setup(t)
	// one agent, so the screen is split (with none the assistant has all of it)
	if _, err := a.CreateAgent(app.CreateAgentOpts{Name: "alpha", Kind: model.KindCustom, Runtime: model.Runtime{Type: "none"}}); err != nil {
		t.Fatal(err)
	}
	oldB, oldP, oldL := assistBackendFn, newPlannerFn, aiLookPath
	assistBackendFn = func(*model.State, app.AssistBackendOpts) (app.AssistBackend, error) { return fakeBE{}, nil }
	newPlannerFn = func(*Model, app.AssistBackend) (app.Planner, error) { return fp, nil }
	t.Cleanup(func() { assistBackendFn, newPlannerFn, aiLookPath = oldB, oldP, oldL })
	m := start(t, a)
	m.ai().pct = 0 // the real default
	m.Update(tea.WindowSizeMsg{Width: w, Height: h})
	press(t, m, "tab")
	if !m.aiFocused() {
		t.Fatal("tab did not focus the panel")
	}
	return m
}

func planFP() *fakePlanner {
	fp := &fakePlanner{plan: samplePlan()}
	fp.ask = func(context.Context, string) (*app.PlanTurn, error) {
		return &app.PlanTurn{Message: "Got it: a new agent with AWS read access.", Question: acctQuestion()}, nil
	}
	fp.answer = func(_ context.Context, id, v string) (*app.PlanTurn, error) {
		return &app.PlanTurn{Plan: fp.plan}, nil
	}
	fp.exec = func(progress func(string)) (*app.PlanResult, error) {
		for _, s := range fp.plan.Steps {
			progress(s)
		}
		return &app.PlanResult{Agent: fp.plan.Agent.Name, Created: fp.plan.Steps}, nil
	}
	return fp
}

func TestAIPanelEmptyStateAndExample(t *testing.T) {
	fp := planFP()
	m := aiSetupWith(t, fp, 120, 36)
	v := m.View()
	wantIn(t, v, "Assistant", "fakeai", "Or start from one of these", "Check the health of my VMs")
	press(t, m, "enter") // the focused example
	wantIn(t, m.View(), "Ready to send to fakeai", "tab shows exactly what is sent")
	press(t, m, "tab")
	wantIn(t, m.View(), "--- your request ---", "SYSTEM RULES", "WORKSPACE VIEW")
	if len(fp.asked) != 0 {
		t.Fatal("sent before the user said so")
	}
	press(t, m, "enter")
	if len(fp.asked) != 1 || !strings.HasPrefix(fp.asked[0], "Check the health") {
		t.Fatalf("asked %v", fp.asked)
	}
	wantIn(t, m.View(), "you", "ai", "Which account?", "Step 1 of 3", "configured", "Next: read everything")
}

func TestAIPanelFlowToReviewAndExecute(t *testing.T) {
	fp := planFP()
	m := aiSetupWith(t, fp, 120, 36)
	typeText(t, m, "deploy an aws reader")
	press(t, m, "enter", "enter") // preview, send
	press(t, m, "down")
	wantIn(t, m.View(), "dev is shared") // the focused option's warning
	press(t, m, "enter")
	if len(fp.answered) != 1 || fp.answered[0] != [2]string{"aws.account", "dev"} {
		t.Fatalf("answered %v", fp.answered)
	}
	v := m.View()
	wantIn(t, v, "Review", "nothing is created until ctrl+s", "aws-read-all-prod", "can read your data", "existing-role", "Start aws-reader-1  (off")
	wantNotIn(t, v, "Same as:") // the command line is behind c
	press(t, m, "ctrl+l")
	wantIn(t, m.View(), "Same as: agentctl launch")
	press(t, m, "ctrl+l")
	// edit the name
	press(t, m, "enter")
	m.aiCard.edit.SetValue("my-reader")
	press(t, m, "enter")
	if len(fp.edits) != 1 || fp.edits[0] != [2]string{"name", "my-reader"} {
		t.Fatalf("edits %v", fp.edits)
	}
	wantIn(t, m.View(), "my-reader")
	press(t, m, " ")
	if fp.edits[1] != [2]string{"start", "true"} {
		t.Fatalf("edits %v", fp.edits)
	}
	wantIn(t, m.View(), "(on")
	if fp.execs != 0 {
		t.Fatal("executed before ctrl+s")
	}
	press(t, m, "ctrl+s")
	if fp.execs != 1 {
		t.Fatal("ctrl+s did not execute")
	}
	wantIn(t, m.View(), "Created my-reader", "✓", "give aws-read-all-prod")
	press(t, m, "esc")
	if m.aiCard != nil {
		t.Fatal("card still open")
	}
	if m.ai().planner != nil {
		t.Fatal("a new request should start a new conversation")
	}
	wantIn(t, m.View(), "Created my-reader")
}

func TestAIPanelExecuteFailsMidway(t *testing.T) {
	fp := planFP()
	fp.exec = func(progress func(string)) (*app.PlanResult, error) {
		progress(fp.plan.Steps[0])
		progress(fp.plan.Steps[1])
		return &app.PlanResult{Agent: "aws-reader-1", Created: fp.plan.Steps[:1], Failed: fp.plan.Steps[1], Err: errors.New("name already taken")}, errors.New("x")
	}
	m := aiSetupWith(t, fp, 120, 36)
	typeText(t, m, "go")
	press(t, m, "enter", "enter", "enter", "ctrl+s")
	wantIn(t, m.View(), "Stopped part way", "create agent aws-reader-1", "name already taken", "Nothing was rolled back")
	press(t, m, "esc")
	if m.aiCard != nil || m.ai().planner == nil {
		t.Fatal("a failure keeps the conversation")
	}
}

func TestAIPanelErrorsBlockCtrlS(t *testing.T) {
	fp := planFP()
	fp.plan.Errors = []string{"role name is taken"}
	m := aiSetupWith(t, fp, 120, 36)
	typeText(t, m, "go")
	press(t, m, "enter", "enter", "enter")
	wantIn(t, m.View(), "role name is taken")
	press(t, m, "ctrl+s")
	if fp.execs != 0 {
		t.Fatal("executed with errors")
	}
	wantIn(t, m.View(), "Fix the errors first")
}

func TestAIPanelEscGoesBackToChat(t *testing.T) {
	fp := planFP()
	m := aiSetupWith(t, fp, 120, 36)
	typeText(t, m, "go")
	press(t, m, "enter", "enter", "enter")
	press(t, m, "esc")
	if m.aiCard != nil {
		t.Fatal("card open")
	}
	wantIn(t, m.View(), "Back in the chat", "Which account?"[:0]+"you")
	if !m.aiFocused() {
		t.Fatal("the panel lost the focus")
	}
}

func TestAIPanelOtherAndNumberKeys(t *testing.T) {
	fp := planFP()
	m := aiSetupWith(t, fp, 120, 36)
	typeText(t, m, "go")
	press(t, m, "enter", "enter")
	press(t, m, "down", "down", "enter") // Other…
	wantIn(t, m.View(), "type your answer")
	typeText(t, m, "555555555555")
	press(t, m, "enter")
	if got := fp.answered[0]; got != [2]string{"aws.account", "555555555555"} {
		t.Fatalf("answered %v", fp.answered)
	}
	// a second question answered with a number key
	fp.plan = samplePlan()
	fp.answer = func(context.Context, string, string) (*app.PlanTurn, error) {
		return &app.PlanTurn{Question: acctQuestion()}, nil
	}
	press(t, m, "esc") // review card from the first answer
	m.aiCard = nil
	m.aiSetQuestion(acctQuestion())
	press(t, m, "1")
	if got := fp.answered[len(fp.answered)-1]; got != [2]string{"aws.account", "prod"} {
		t.Fatalf("answered %v", fp.answered)
	}
}

func TestAIPanelMultiQuestionToggles(t *testing.T) {
	fp := planFP()
	fp.ask = func(context.Context, string) (*app.PlanTurn, error) {
		return &app.PlanTurn{Question: &app.PlanQuestion{ID: "aws.services", Module: "aws", Prompt: "Which services?", Kind: "multi",
			Options: []app.PlanOption{{Value: "s3", Label: "S3"}, {Value: "ddb", Label: "DynamoDB"}, {Value: "sqs", Label: "SQS"}}}}, nil
	}
	m := aiSetupWith(t, fp, 120, 36)
	typeText(t, m, "go")
	press(t, m, "enter", "enter")
	press(t, m, " ", "down", "down", " ", "enter")
	if got := fp.answered[0]; got != [2]string{"aws.services", "s3,sqs"} {
		t.Fatalf("answered %v", fp.answered)
	}
}

func TestAIPanelTypedTextIsAskAndFocusSwitching(t *testing.T) {
	fp := planFP()
	m := aiSetupWith(t, fp, 120, 36)
	typeText(t, m, "n") // a letter in the panel is text
	if m.form != nil {
		t.Fatal("n opened the new-agent form while the panel had the focus")
	}
	if m.ai().in.Value() != "n" {
		t.Fatalf("input %q", m.ai().in.Value())
	}
	press(t, m, "backspace")
	press(t, m, "tab")
	if m.aiFocused() {
		t.Fatal("tab did not return to the list")
	}
	press(t, m, "n")
	if m.form == nil {
		t.Fatal("n did not open the form from the list")
	}
	press(t, m, "esc")
	press(t, m, "/")
	if !m.aiFocused() {
		t.Fatal("/ did not focus the panel")
	}
	press(t, m, "esc")
	if m.aiFocused() {
		t.Fatal("esc did not return to the list")
	}
}

func TestAIPanelFilterMovedToF(t *testing.T) {
	m := aiSetupWith(t, planFP(), 120, 36)
	press(t, m, "tab", "f")
	if !m.filtering {
		t.Fatal("f did not start the filter")
	}
}

func TestAIPanelEscCancelsWaiting(t *testing.T) {
	fp := planFP()
	fp.ask = func(ctx context.Context, _ string) (*app.PlanTurn, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	m := aiSetupWith(t, fp, 120, 36)
	typeText(t, m, "go")
	press(t, m, "enter")   // preview
	m.Update(key("enter")) // the request is out; its command never runs here
	p := m.ai()
	if p.phase != aiWaiting {
		t.Fatalf("phase %d", p.phase)
	}
	press(t, m, "esc")
	if p.phase != aiIdle || m.busy != "" {
		t.Fatalf("not cancelled: phase %d busy %q", p.phase, m.busy)
	}
	wantIn(t, m.View(), "cancelled")
}

func TestAIPanelNoAISetupContinues(t *testing.T) {
	fp := planFP()
	m := aiSetupWith(t, fp, 120, 36)
	have := map[string]bool{"claude": true, "codex": true}
	aiLookPath = func(n string) (string, error) {
		if have[n] {
			return "/bin/" + n, nil
		}
		return "", errors.New("no")
	}
	assistBackendFn = func(_ *model.State, o app.AssistBackendOpts) (app.AssistBackend, error) {
		if o.Name == "" {
			return nil, errors.New("no assistant backend is available")
		}
		return fakeBE{}, nil
	}
	m.ai().probed = false
	press(t, m, "esc", "tab") // re-focus: probes again
	wantIn(t, m.View(), "Set up the assistant", "Use Claude Code on this machine", "Use Codex on this machine", "Anthropic API key")
	press(t, m, "down")
	wantIn(t, m.View(), "Codex's read-only sandbox")
	press(t, m, "up")
	press(t, m, "enter") // claude
	wantIn(t, m.View(), "Using fakeai")
	typeText(t, m, "deploy it")
	press(t, m, "enter")
	wantIn(t, m.View(), "Ready to send to fakeai")
}

func TestAIPanelSetupContinuesPendingRequest(t *testing.T) {
	fp := planFP()
	m := aiSetupWith(t, fp, 120, 36)
	aiLookPath = func(n string) (string, error) { return "", errors.New("no") }
	ok := false
	assistBackendFn = func(_ *model.State, o app.AssistBackendOpts) (app.AssistBackend, error) {
		if !ok {
			return nil, errors.New("none")
		}
		return fakeBE{}, nil
	}
	m.ai().probed = false
	press(t, m, "esc", "tab")
	m.ai().in.SetValue("deploy it")
	m.ai().lines = append(m.ai().lines, aiLine{who: "note", text: "x"})
	press(t, m, "enter")
	wantIn(t, m.View(), "Set up the assistant")
	press(t, m, "enter") // Anthropic: masked key form
	wantIn(t, m.View(), "API key for anthropic")
	typeText(t, m, "sk-ant-secret-ZZZ")
	if strings.Contains(m.View(), "secret-ZZZ") {
		t.Fatal("the key is echoed")
	}
	ok = true
	press(t, m, "enter")
	wantIn(t, m.View(), "Ready to send to fakeai") // continued with the request
	st, _ := m.app.Load()
	if st.Secrets[model.ProviderSecret("anthropic")] != "sk-ant-secret-ZZZ" {
		t.Fatal("key not stored")
	}
}

func TestAIPanelCodexNeedsConfirm(t *testing.T) {
	m := aiSetupWith(t, planFP(), 120, 36)
	aiLookPath = func(n string) (string, error) {
		if n == "codex" {
			return "/bin/codex", nil
		}
		return "", errors.New("no")
	}
	var got []app.AssistBackendOpts
	assistBackendFn = func(_ *model.State, o app.AssistBackendOpts) (app.AssistBackend, error) {
		got = append(got, o)
		if o.Name == "" {
			return nil, errors.New("none")
		}
		return fakeBE{}, nil
	}
	m.ai().probed = false
	press(t, m, "esc", "tab", "enter")
	wantIn(t, m.View(), "Use Codex?", "can still read any file")
	press(t, m, "enter") // enter is cancel
	if last := got[len(got)-1]; last.Name != "" {
		t.Fatalf("codex chosen without a yes: %v", got)
	}
	press(t, m, "enter", "r")
	if last := got[len(got)-1]; last.Name != app.BackendCodex || !last.FileAccessOK {
		t.Fatalf("accepting did not select codex: %v", got)
	}
}

func TestAIPanelLayouts(t *testing.T) {
	m := aiSetupWith(t, planFP(), 120, 36)
	m.ai().in.Blur()
	wantIn(t, m.View(), "│", "Assistant", "Agents")
	// below 100 columns one pane at a time: the list, tab asks the assistant
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 30})
	m.aiUnfocus()
	v := m.View()
	wantIn(t, v, "alpha", "tab  ask the assistant")
	wantNotIn(t, v, "Or start from one of these")
	press(t, m, "tab")
	wantIn(t, m.View(), "Assistant", "Or start from one of these")
	wantNotIn(t, m.View(), "alpha")
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 17})
	for _, l := range strings.Split(m.View(), "\n") {
		if w := cellWidth(l); w > 80 {
			t.Fatalf("line wider than the terminal (%d): %q", w, l)
		}
	}
}

func TestAIPanelDelegateKeysAreCommandsNotText(t *testing.T) {
	b := &tuiScripted{answers: []string{`{"steps":[{"argv":["role","list"],"why":"a"}]}`}}
	m, ran := assistSetup(t, b)
	typeText(t, m, "x")
	press(t, m, "enter", "enter")
	press(t, m, "n") // skip: must not type n into the input
	if len(*ran) != 0 || m.ai().in.Value() != "" {
		t.Fatalf("ran %v input %q", *ran, m.ai().in.Value())
	}
}

func TestAIPanelQuestionVisibleAt80x24(t *testing.T) {
	fp := planFP()
	fp.ask = func(context.Context, string) (*app.PlanTurn, error) {
		q := acctQuestion()
		q.Hint = "pick the account the agent will read"
		q.Options = append(q.Options, app.PlanOption{Value: "sbx", Label: "sandbox", Hint: "local profile"})
		return &app.PlanTurn{Message: "Got it: a new agent with AWS read access. I'll ask 3 things.", Question: q}, nil
	}
	m := aiSetupWith(t, fp, 80, 24)
	typeText(t, m, "Deploy an agent for me with AWS access that reads all the resources")
	press(t, m, "enter", "enter")
	wantIn(t, m.View(), "Which account?", "Step 1 of 3", "● prod")
	press(t, m, "down", "down")
	wantIn(t, m.View(), "Which account?", "Step 1 of 3", "● sandbox")
	press(t, m, "down")
	wantIn(t, m.View(), "Which account?", "Step 1 of 3", "● Other…")
}

func TestReviewCardShowsLabels(t *testing.T) {
	m := aiSetupWith(t, planFP(), 120, 36)
	typeText(t, m, "go")
	press(t, m, "enter", "enter", "enter")
	wantIn(t, m.View(), "Claude Code (CLI)", "in Docker")
	wantNotIn(t, m.View(), "agent        claude-code", "runs in      docker", "Docker container")
}

func TestAgentListDropsColumnsNextToPanel(t *testing.T) {
	m := aiSetupWith(t, planFP(), 120, 36)
	mustAgent(t, m.app, "alpha-agent", "local")
	m.ai().pct = 50
	press(t, m, "tab", "r")
	v := m.View()
	wantIn(t, v, "Name", "Status", "Schedule")
	wantNotIn(t, v, "Activity", "Runtime", "Modules", "Kind")
}

func TestReviewWarningsNeedAcceptance(t *testing.T) {
	fp := planFP()
	fp.plan.Warnings = []string{"can read your data: S3 objects"}
	m := aiSetupWith(t, fp, 120, 36)
	typeText(t, m, "go")
	press(t, m, "enter", "enter", "enter", "ctrl+s")
	wantIn(t, m.View(), "Accept these warnings and create everything?", "can read your data")
	if fp.execs != 0 {
		t.Fatal("executed before accepting")
	}
	press(t, m, "esc")
	wantNotIn(t, m.View(), "Accept these warnings")
	press(t, m, "ctrl+s")
	m.View() // the last warning has been on screen
	press(t, m, "enter")
	if fp.execs != 1 || fp.edits[len(fp.edits)-1] != [2]string{"accept_warnings", "true"} {
		t.Fatalf("execs %d edits %v", fp.execs, fp.edits)
	}
}

func TestReviewExecuteRefusalReturnsToReview(t *testing.T) {
	fp := planFP()
	fp.exec = func(func(string)) (*app.PlanResult, error) {
		return nil, errors.New("the plan changed; review it again")
	}
	m := aiSetupWith(t, fp, 120, 36)
	typeText(t, m, "go")
	press(t, m, "enter", "enter", "enter", "ctrl+s")
	wantIn(t, m.View(), "the plan changed; review it again", "Review")
	if m.aiCard.phase != rvReview {
		t.Fatal("not back at the review")
	}
}

func TestReviewInstructionsWrapAndStripControls(t *testing.T) {
	fp := planFP()
	fp.plan.Agent.Instructions = "line one \x1b[31mred\x07\nline two " + strings.Repeat("word ", 30) + "END"
	m := aiSetupWith(t, fp, 120, 50)
	typeText(t, m, "go")
	press(t, m, "enter", "enter", "enter")
	v := m.View()
	wantIn(t, v, "line one [31mred line two", "END")
	wantNotIn(t, v, "\x07")
}

func TestExecuteReturningNothingIsAFailure(t *testing.T) {
	fp := planFP()
	fp.exec = func(func(string)) (*app.PlanResult, error) { return nil, nil }
	m := aiSetupWith(t, fp, 120, 36)
	typeText(t, m, "go")
	press(t, m, "enter", "enter", "enter", "ctrl+s")
	wantIn(t, m.View(), "nothing was reported; check agentctl agent list")
}

func TestReviewCardScrollsAt80x24(t *testing.T) {
	fp := planFP()
	fp.plan.Steps = append(fp.plan.Steps, "Step four", "Step five", "Step six")
	m := aiSetupWith(t, fp, 80, 24)
	typeText(t, m, "go")
	press(t, m, "enter", "enter", "enter")
	wantIn(t, m.View(), "name", "↓ more")
	press(t, m, "down", "down", "down", "down", "down", "down")
	wantIn(t, m.View(), "task")
	press(t, m, "pgdown", "pgdown", "pgdown", "pgdown")
	wantIn(t, m.View(), "Start aws-reader-1", "↑ more")
}

const evil = "A\x1b]52;c;SGVsbG8=\x07B\x1b[2JC\x07D\u0085E\u009bF\u009dG"

func noControls(t *testing.T, v string) {
	t.Helper()
	for _, r := range v {
		if r == '\x07' || r == '\u0085' || (r >= 0x80 && r < 0xa0) {
			t.Fatalf("control %U in the view:\n%q", r, v)
		}
	}
	for _, bad := range []string{"\x1b]", "\x1b[2J"} {
		if strings.Contains(v, bad) {
			t.Fatalf("%q in the view", bad)
		}
	}
}

func TestModelTextNeverReachesTheTerminalWithControls(t *testing.T) {
	fp := planFP()
	e := func(s string) string { return s + evil }
	fp.ask = func(context.Context, string) (*app.PlanTurn, error) {
		return &app.PlanTurn{Message: e("msg"), Question: &app.PlanQuestion{ID: "q", Module: e("mod"), Prompt: e("prompt"), Hint: e("hint"), Kind: "choice", AllowOther: true,
			Next:    []string{e("next")},
			Options: []app.PlanOption{{Value: "a", Label: e("label"), Hint: e("ohint"), Warning: e("owarn")}}}}, nil
	}
	fp.answer = func(context.Context, string, string) (*app.PlanTurn, error) {
		fp.plan = &app.Plan{Agent: app.PlanAgent{Name: e("name"), Kind: e("kind"), Runtime: e("rt"), Model: e("mdl"), Instructions: e("instr")},
			NewRoles: []app.PlanRole{{Name: e("role"), Summary: e("sum"), Warnings: []string{e("rwarn")}, Errors: []string{e("rerr")}}},
			Grants:   []string{e("grant")}, Steps: []string{e("step")}, CLI: e("cli"), Warnings: []string{e("pwarn")}, Errors: []string{e("perr")}}
		return &app.PlanTurn{Plan: fp.plan}, nil
	}
	fp.exec = func(func(string)) (*app.PlanResult, error) {
		return &app.PlanResult{Agent: e("ag"), Created: []string{e("made")}, Failed: e("failed"), Err: errors.New(e("boom"))}, nil
	}
	m := aiSetupWith(t, fp, 120, 50)
	typeText(t, m, "go")
	press(t, m, "enter", "enter")
	v := m.View()
	noControls(t, v)
	wantIn(t, v, "msgA", "promptA")
	press(t, m, "down") // warning of the focused option is checked on the first one
	press(t, m, "up")
	noControls(t, m.View())
	press(t, m, "enter")
	noControls(t, m.View())
	fp.plan.Errors, fp.plan.NewRoles[0].Errors = nil, nil
	m.aiCard.plan = cleanPlan(fp.plan)
	press(t, m, "ctrl+s") // warnings first
	noControls(t, m.View())
	press(t, m, "enter") // accept, execute
	noControls(t, m.View())
	wantIn(t, m.View(), "failed")
	press(t, m, "esc")
	noControls(t, m.View())
	// errors from the planner
	fp.ask = func(context.Context, string) (*app.PlanTurn, error) { return nil, errors.New(e("ask failed")) }
	m.ai().planner = fp
	typeText(t, m, "again")
	press(t, m, "enter")
	noControls(t, m.View())
}

func TestDelegateTextNeverReachesTheTerminalWithControls(t *testing.T) {
	b := &tuiScripted{answers: []string{`{"message":"hi\u001b]52;c;QQ==\u0007there","steps":[{"argv":["role","list"],"why":"why\u001b[2Jwhy"},{"argv":["secret","set","x\u001b]52;"],"why":"r"}]}`}}
	m, _ := assistSetup(t, b)
	typeText(t, m, "x")
	press(t, m, "enter", "enter")
	noControls(t, m.View())
	press(t, m, "y")
	noControls(t, m.View())
	wantIn(t, m.View(), "message hidden", "refused")
}

// Typing at the review reaches the input bar and sends a follow-up; the review
// keys (e, c, i, j, k, space) stay review keys while the bar is empty.
func TestReviewTypedChangeIsAFollowUp(t *testing.T) {
	fp := planFP()
	m := aiSetupWith(t, fp, 120, 36)
	typeText(t, m, "deploy an aws reader")
	press(t, m, "enter", "enter", "enter")
	wantIn(t, m.View(), "Review", "or change anything")
	typeText(t, m, "make it hourly")
	wantIn(t, m.View(), "make it hourly")
	wantNotIn(t, m.View(), "or change anything")
	press(t, m, "enter")
	if len(fp.asked) < 2 || fp.asked[len(fp.asked)-1] != "make it hourly" {
		t.Fatalf("asked %v", fp.asked)
	}
}

func TestEmptyStateQuestionMarkOpensHelp(t *testing.T) {
	a := setup(t)
	m := start(t, a)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 36})
	m.ai().away = false
	m.aiFocus()
	press(t, m, "?")
	if !m.help {
		t.Fatal("? did not open help in the empty state")
	}
}
