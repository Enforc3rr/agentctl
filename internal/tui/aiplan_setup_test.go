package tui

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Enforc3rr/agentctl/internal/app"
)

// setupPlan is the sample plan with the setup steps of a fresh docker agent.
func setupPlan() *app.Plan {
	p := samplePlan()
	p.Steps = []string{"Get Docker ready", "Set up the agent's sandbox: Claude Code, gcloud", "Let containers on this machine reach agentctl (port 7443)",
		"create role aws-read-all-prod", "create agent aws-reader-1", "give aws-read-all-prod to aws-reader-1"}
	p.Setup = []app.SetupStep{
		{ID: app.SetupDocker, Step: 0, Title: p.Steps[0], Detail: "Docker is installed but not running."},
		{ID: app.SetupImage, Step: 1, Title: p.Steps[1], Detail: "first time only, about 1.2 GB; built on this machine"},
		{ID: app.SetupListener, Step: 2, Title: p.Steps[2], Detail: "so the agent in the container can talk to this machine"},
	}
	return p
}

// toReview walks the panel to the review card of fp.
func toReview(t *testing.T, fp *fakePlanner, w, h int) *Model {
	t.Helper()
	m := aiSetupWith(t, fp, w, h)
	typeText(t, m, "deploy an aws reader")
	press(t, m, "enter", "enter", "enter")
	if m.aiCard == nil {
		t.Fatalf("no review card:\n%s", m.View())
	}
	return m
}

func TestReviewShowsSetupStepsInsteadOfErrors(t *testing.T) {
	fp := planFP()
	fp.plan = setupPlan()
	m := toReview(t, fp, 120, 40)
	v := m.View()
	wantIn(t, v, "When you press ctrl+s", "Get Docker ready", "Set up the agent's sandbox: Claude Code, gcloud",
		"first time only, about 1.2 GB", "Let containers on this machine reach agentctl (port 7443)", "Nothing left for you to set up")
	for _, bad := range []string{"Errors", "ctrl+s is off", "agentctl image build"} {
		if strings.Contains(v, bad) {
			t.Fatalf("%q in the review:\n%s", bad, v)
		}
	}
}

func TestReviewWrapsLongMessagesInsteadOfCuttingThem(t *testing.T) {
	fp := planFP()
	fp.plan = setupPlan()
	long := "the quick brown fox jumps over the lazy dog again and again until the line is far too long for the card to hold in one row and ends with THE-END"
	fp.plan.Warnings = []string{long}
	m := toReview(t, fp, 100, 50)
	v := m.View()
	wantIn(t, v, "THE-END")
	if strings.Contains(v, "…") {
		t.Fatalf("a message was cut with an ellipsis:\n%s", v)
	}
}

func TestRunningViewShowsMarksProgressAndElapsed(t *testing.T) {
	fp := planFP()
	fp.plan = setupPlan()
	m := toReview(t, fp, 120, 40)
	rv := m.aiCard
	rv.phase = rvRunning
	rv.report(app.PlanProgress{Index: 0, Step: fp.plan.Steps[0], State: app.StepDone})
	rv.report(app.PlanProgress{Index: 1, Step: fp.plan.Steps[1], State: app.StepRunning, Done: 2, Total: 3, Label: "installing gcloud", Elapsed: 64e9})
	v := m.View()
	wantIn(t, v, "✓", "◐", "○", "2 of 3", "installing gcloud", "1m 04s", "Only the first agent waits for this", "keep using agentctl meanwhile")
	wantIn(t, m.aiCard.keys(), "setup log", "stop")
	// tab puts the card aside so the rest stays usable; esc stops
	canceled := false
	rv.cancel = func() { canceled = true }
	press(t, m, "tab")
	if !rv.hidden || m.aiCardShown() {
		t.Fatal("tab did not put the card aside")
	}
	rv.hidden = false
	press(t, m, "esc")
	if !canceled {
		t.Fatal("esc did not cancel the run")
	}
}

func finishWith(t *testing.T, fp *fakePlanner, res *app.PlanResult) *Model {
	t.Helper()
	fp.exec = func(progress func(string)) (*app.PlanResult, error) { return res, nil }
	m := toReview(t, fp, 120, 44)
	press(t, m, "ctrl+s")
	return m
}

func TestDockerMissingScreenOffersTheFixAndLocal(t *testing.T) {
	fp := planFP()
	fp.plan = setupPlan()
	res := &app.PlanResult{Agent: "aws-reader-1", Failed: fp.plan.Steps[0], Err: errors.New("Docker is not installed."),
		Issue: &app.SetupIssue{StepID: app.SetupDocker, Docker: &app.DockerIssue{State: app.DockerNoBinary,
			Fix: app.DockerFix{Problem: "Docker is not installed.", Title: "Install it", Argv: []string{"brew", "install", "--cask", "docker"}, Note: "Installs Docker Desktop with Homebrew.", Wait: true}}}}
	m := finishWith(t, fp, res)
	wantIn(t, m.View(), "Docker is not installed on this machine", "Install it", "brew install --cask docker", "run it here, then carry on",
		"check again", "Or run without Docker", "run aws-reader-1 directly on this machine", "it can then read what you can read", "Nothing was created")
	wantIn(t, m.aiCard.keys(), "run it", "check again", "without Docker", "back to review")
	// enter runs the fixed command through the terminal (no shell)
	if _, cmd := m.aiDockerKey(key("enter")); cmd == nil {
		t.Fatal("enter did not start the fix")
	}
	// w: the plan goes to local, back to the review, never automatically
	press(t, m, "w")
	if len(fp.edits) == 0 || fp.edits[len(fp.edits)-1] != [2]string{"no_docker", "true"} {
		t.Fatalf("edits %v", fp.edits)
	}
	if m.aiCard.phase != rvReview {
		t.Fatalf("phase %v", m.aiCard.phase)
	}
}

func TestDockerScreenEscGoesBackToTheReview(t *testing.T) {
	fp := planFP()
	fp.plan = setupPlan()
	res := &app.PlanResult{Agent: "x", Failed: fp.plan.Steps[0], Err: errors.New("Docker is installed but not running."),
		Issue: &app.SetupIssue{StepID: app.SetupDocker, Docker: &app.DockerIssue{State: app.DockerStopped,
			Fix: app.DockerFix{Problem: "Docker is installed but not running.", Title: "Start Docker", Argv: []string{"sudo", "systemctl", "start", "docker"}, Note: "Starts the service.", Wait: true}}}}
	m := finishWith(t, fp, res)
	wantIn(t, m.View(), "Docker is not running", "sudo systemctl start docker")
	press(t, m, "esc")
	if m.aiCard == nil || m.aiCard.phase != rvReview || fp.execs != 1 {
		t.Fatal("esc must go back to the review without running again")
	}
}

func TestListenerConfirmationScreen(t *testing.T) {
	fp := planFP()
	fp.plan = setupPlan()
	res := &app.PlanResult{Agent: "x", Failed: fp.plan.Steps[2], Err: errors.New("this needs your yes"),
		Issue: &app.SetupIssue{StepID: app.SetupListener, Confirm: "Containers can only reach this machine through every network interface here, so port 7443 is open to your network."}}
	m := finishWith(t, fp, res)
	wantIn(t, m.View(), "needs your yes", "open to your network", "yes, open the port")
	press(t, m, "enter")
	if fp.edits[len(fp.edits)-1] != [2]string{"accept_listener", "true"} || fp.execs != 2 {
		t.Fatalf("edits %v execs %d", fp.edits, fp.execs)
	}
}

func TestSetupFailureKeepsThePlanAndRetries(t *testing.T) {
	fp := planFP()
	fp.plan = setupPlan()
	why := "docker could not build the image: exit status 1\n#4 ERROR: curl: (6) Could not resolve host: registry.npmjs.org and then a long tail of words that must wrap and not be cut off at the end END-OF-WHY"
	res := &app.PlanResult{Agent: "x", Failed: fp.plan.Steps[1], Err: errors.New(why)}
	m := finishWith(t, fp, res)
	v := m.View()
	wantIn(t, v, "Stopped part way", "Could not resolve host", "END-OF-WHY", "Nothing was created. Your plan is kept.")
	if strings.Contains(v, "…") {
		t.Fatalf("cut with an ellipsis:\n%s", v)
	}
	wantIn(t, m.aiCard.keys(), "try again", "setup log")
	press(t, m, "r")
	if fp.execs != 2 {
		t.Fatalf("r did not run again (%d)", fp.execs)
	}
	fp.exec = func(progress func(string)) (*app.PlanResult, error) { return res, nil }
	press(t, m, "esc")
	if m.aiCard == nil || m.aiCard.phase != rvReview {
		t.Fatal("esc must return to the review")
	}
}

func TestSignInQuestionStoresBeforeItAnswers(t *testing.T) {
	fp := planFP()
	fp.ask = func(context.Context, string) (*app.PlanTurn, error) {
		return &app.PlanTurn{Question: &app.PlanQuestion{ID: app.SignInQuestionID, Provider: "anthropic", Prompt: "How should the agent sign in?", Kind: "choice",
			Options: []app.PlanOption{{Value: app.SignInSubscription, Label: "With my Claude subscription"}, {Value: app.SignInAPIKey, Label: "With an Anthropic API key"}}}}, nil
	}
	m := aiSetupWith(t, fp, 120, 36)
	typeText(t, m, "monitor my vms")
	press(t, m, "enter", "enter")
	wantIn(t, m.View(), "How should the agent sign in?")
	press(t, m, "down", "enter") // the API key
	if len(fp.answered) != 0 {
		t.Fatalf("answered before the key was stored: %v", fp.answered)
	}
	if m.form == nil || !strings.Contains(m.View(), "anthropic") {
		t.Fatalf("no masked field for the key:\n%s", m.View())
	}
	press(t, m, "esc")
	if len(fp.answered) != 0 || m.ai().q == nil {
		t.Fatal("cancelling must leave the question open")
	}
	press(t, m, "up", "enter") // the subscription
	if m.modal == nil || !strings.Contains(m.View(), "claude setup-token") {
		t.Fatalf("no explanation for the subscription:\n%s", m.View())
	}
}

func TestBuildFailureShowsAPlainSentenceAndKeepsTheRawOutputBehindL(t *testing.T) {
	fp := planFP()
	fp.plan = setupPlan()
	res := &app.PlanResult{Agent: "x", Failed: fp.plan.Steps[1], Err: errors.New("docker could not build the image: exit status 1\n#4 ERROR: curl: (6) Could not resolve host"),
		Issue: &app.SetupIssue{StepID: app.SetupImage, BuildLog: "/nonexistent/log", Plain: "Setting up the sandbox did not finish. The setup log has the details."}}
	m := finishWith(t, fp, res)
	v := m.View()
	wantIn(t, v, "Setting up the sandbox did not finish", "setup log")
	for _, bad := range []string{"BuildKit", "#4 ERROR", "exit status", "image build log", "Image build log"} {
		if strings.Contains(v, bad) {
			t.Fatalf("internal word %q shown:\n%s", bad, v)
		}
	}
}

func TestAnotherServeAsksToRestartAndOffersCheckAgain(t *testing.T) {
	fp := planFP()
	fp.plan = setupPlan()
	why := "Another `agentctl serve` is running. Stop it and start `agentctl serve` again so it listens on 172.17.0.1:7443, then check again."
	res := &app.PlanResult{Agent: "x", Created: []string{fp.plan.Steps[0], fp.plan.Steps[1]}, Failed: fp.plan.Steps[2], Err: errors.New(why),
		Issue: &app.SetupIssue{StepID: app.SetupListener, Restart: why}}
	m := finishWith(t, fp, res)
	wantIn(t, m.View(), "Another `agentctl serve` is running", "Already done and kept")
	wantIn(t, m.aiCard.keys(), "check again")
	press(t, m, "r")
	if fp.execs != 2 {
		t.Fatalf("r did not check again (%d)", fp.execs)
	}
}

func TestReviewNamesTheSignInAndLetsYouChangeIt(t *testing.T) {
	fp := planFP()
	fp.plan = setupPlan()
	fp.plan.SignIn = &app.PlanSignIn{Method: app.SignInSubscription, Text: "your Claude subscription (counts against your plan)", Change: []string{app.SignInSubscription, app.SignInAPIKey}}
	m := toReview(t, fp, 120, 44)
	wantIn(t, m.View(), "sign-in", "your Claude subscription (counts against your plan)", "ctrl+t to change it")
	press(t, m, "ctrl+t")
	wantIn(t, m.View(), "How should the agent sign in?", "an Anthropic API key")
	press(t, m, "a")
	if got := fp.edits[len(fp.edits)-1]; got != [2]string{"signin", app.SignInAPIKey} {
		t.Fatalf("edits %v", fp.edits)
	}
}

func TestSignInChoiceWhenBothAreStoredAsksForNoSecret(t *testing.T) {
	fp := planFP()
	fp.ask = func(context.Context, string) (*app.PlanTurn, error) {
		return &app.PlanTurn{Question: &app.PlanQuestion{ID: app.SignInQuestionID, Provider: "anthropic", Prompt: "How should the agent sign in?", Kind: "choice",
			Stored:  []string{app.SignInSubscription, app.SignInAPIKey},
			Options: []app.PlanOption{{Value: app.SignInSubscription, Label: "With my Claude subscription"}, {Value: app.SignInAPIKey, Label: "With an Anthropic API key"}}}}, nil
	}
	fp.answer = func(context.Context, string, string) (*app.PlanTurn, error) {
		return &app.PlanTurn{Message: "ok"}, nil
	}
	m := aiSetupWith(t, fp, 120, 36)
	typeText(t, m, "monitor my vms")
	press(t, m, "enter", "enter")
	press(t, m, "down", "enter")
	if m.form != nil || m.modal != nil {
		t.Fatal("asked for a secret that is already stored")
	}
	if fp.answered[0] != [2]string{app.SignInQuestionID, app.SignInAPIKey} {
		t.Fatalf("answered %v", fp.answered)
	}
}

func TestFirewallFixCardShowsTheCommandAndGoesOnWithoutChat(t *testing.T) {
	fp := planFP()
	fp.plan = setupPlan()
	res := &app.PlanResult{Agent: "x", Failed: fp.plan.Steps[2], Err: errors.New("firewall"),
		Issue: &app.SetupIssue{StepID: app.SetupReach, Fix: &app.FixIssue{
			Problem: "This machine's firewall blocks containers from reaching agentctl, so the agent could not chat with you or report in. This opens TCP port 7443 for containers arriving on docker0 (the containers on this machine) and for nothing else.",
			Command: []string{"sudo", "ufw", "allow", "in", "on", "docker0", "to", "any", "port", "7443", "proto", "tcp"},
			Skip:    app.ReachSkipNote}}}
	m := finishWith(t, fp, res)
	wantIn(t, m.View(), "firewall blocks containers", "docker0", "sudo ufw allow in on docker0 to any port 7443 proto tcp", "try again", "Continue without chat", "scheduled runs still work")
	press(t, m, "c")
	if fp.edits[len(fp.edits)-1] != [2]string{"no_chat", "true"} || fp.execs != 2 {
		t.Fatalf("edits %v execs %d", fp.edits, fp.execs)
	}
}
