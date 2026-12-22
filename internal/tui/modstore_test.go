package tui

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Enforc3rr/agentctl/internal/app"
)

func accountPlan() *app.Plan {
	p := setupPlan()
	p.Steps = append([]string{"Connect GCP prateek-devbox with your gcloud"}, p.Steps...)
	for i := range p.Setup {
		p.Setup[i].Step++
	}
	p.Setup = append([]app.SetupStep{{ID: "account:gcp", Step: 0, Title: p.Steps[0], Detail: "you@example.com"}}, p.Setup...)
	p.Accounts = []app.PlanAccount{{Module: "gcp", Label: "GCP", Name: "prateek-devbox", Target: "prateek-devbox-project", Identity: "you@example.com",
		Source: "your gcloud, configuration default", Connect: true}}
	return p
}

func TestReviewNamesTheAccountAndConnectsFirst(t *testing.T) {
	fp := planFP()
	fp.plan = accountPlan()
	m := toReview(t, fp, 140, 50)
	v := m.View()
	wantIn(t, v, "GCP  prateek-devbox", "signed in", "your gcloud, configuration default", "you@example.com", "found on this",
		"1  Connect GCP prateek-devbox with your gcloud")
	if strings.Index(v, "Connect GCP prateek-devbox with your gcloud") > strings.Index(v, "Get Docker ready") {
		t.Fatal("the account is connected after the sandbox")
	}
}

func TestExpiredSignInScreenOffersTheFix(t *testing.T) {
	fp := planFP()
	fp.plan = accountPlan()
	res := &app.PlanResult{Agent: "vm-monitor", Failed: fp.plan.Steps[0], Err: errors.New("Your gcloud sign-in has expired, so Google refused it."),
		Issue: &app.SetupIssue{StepID: "account:gcp", Fix: &app.FixIssue{Problem: "Your gcloud sign-in has expired, so Google refused it.", Command: []string{"gcloud", "auth", "login"}}}}
	m := finishWith(t, fp, res)
	wantIn(t, m.View(), "Connect GCP prateek-devbox", "Your gcloud sign-in has expired", "Fix", "gcloud auth login",
		"run it here, then carry on", "try again, if you ran it yourself", "Nothing was created")
	wantIn(t, m.aiCard.footer(), "sign in", "retry", "back to review")
	press(t, m, "esc")
	if m.aiCard.phase != rvReview {
		t.Fatalf("phase %v", m.aiCard.phase)
	}
}

func TestModuleStoreOpensOverTheConversationAndEscReturns(t *testing.T) {
	fp := planFP()
	m := aiSetupWith(t, fp, 160, 40)
	typeText(t, m, "watch my machines")
	press(t, m, "enter", "enter")
	before := len(m.ai().lines)
	if before == 0 {
		t.Fatal("no conversation")
	}
	press(t, m, "ctrl+g")
	v := m.View()
	wantIn(t, v, "Modules", "what the assistant may use, and with which account", "Signed in with", "A module that is off is never offered")
	wantIn(t, m.aiFooter(), "on/off", "accounts", "back")
	press(t, m, "esc")
	if m.ai().store != nil || len(m.ai().lines) != before {
		t.Fatal("esc did not return to the conversation as it was")
	}
	// ctrl+o still toggles the full width; the store did not take it
	press(t, m, "ctrl+o")
	if m.aiLayout().mode != aiSolo {
		t.Fatal("ctrl+o lost its meaning")
	}
}

func TestPanelHeaderListsModulesEvenWhenNoneIsSetUp(t *testing.T) {
	a := setup(t)
	m := start(t, a)
	m.ai().pct = 0
	wantIn(t, m.View(), "ctrl+g to change")
}

// The list at 30% of 120 and 220 columns stays readable: the name with its
// status dot and when it last ran, and the line under it wraps instead of
// being cut.
func TestListAtThirtyPercentIsReadable(t *testing.T) {
	a := setup(t)
	st, last, _, _, _ := SampleSchedule(time.Now())
	for _, w := range []int{120, 220} {
		m := NewPreview(a, st, w, 36)
		m.PreviewLastRuns(last)
		m.ai().pct = 70
		lay := m.aiLayout()
		if lay.mode != aiSide {
			t.Fatalf("width %d: layout %+v", w, lay)
		}
		v := stripANSI(m.View())
		for _, want := range []string{"vm-monitor", "reviewer", "Status"} {
			if !strings.Contains(v, want) {
				t.Errorf("width %d: %q missing:\n%s", w, want, v)
			}
		}
		for _, l := range strings.Split(v, "\n") {
			if i := strings.Index(l, "│"); i >= 0 && len([]rune(l[:i])) > lay.listW+2 {
				t.Errorf("width %d: list column wider than the list: %q", w, l)
			}
		}
	}
}

func TestReviewSaysOnceThatTheCloudCheckWaitsForTheAccount(t *testing.T) {
	fp := planFP()
	fp.plan = accountPlan()
	fp.plan.NewRoles[0].Deferred = true
	fp.plan.Notes = []string{"GCP: the new role is checked against the GCP catalogue right after the account is connected. If that finds a problem, only the account is connected and nothing else is created."}
	m := toReview(t, fp, 160, 60)
	v := strings.Join(strings.Fields(strings.ReplaceAll(stripANSI(strings.Join(m.aiCard.paneLines(m, 90, 60), "\n")), "│", " ")), " ")
	if n := strings.Count(v, "checked against the GCP catalogue right after the account is connected"); n != 1 {
		t.Fatalf("said %d times:\n%s", n, v)
	}
	wantNotIn(t, v, "cannot check against")
}

func TestSameProblemAppearsOnceInTheReview(t *testing.T) {
	fp := planFP()
	fp.plan = accountPlan()
	fp.plan.NewRoles[0].Errors = []string{"gamma is not found in the catalogue"}
	fp.plan.NewRoles[0].Warnings = []string{"write/admin permission"}
	fp.plan.Errors = []string{"role " + fp.plan.NewRoles[0].Name + ": gamma is not found in the catalogue"}
	fp.plan.Warnings = []string{"role " + fp.plan.NewRoles[0].Name + ": write/admin permission"}
	m := toReview(t, fp, 160, 60)
	v := m.View()
	for _, s := range []string{"gamma is not found in the catalogue", "write/admin permission"} {
		if n := strings.Count(v, s); n != 1 {
			t.Fatalf("%q appears %d times:\n%s", s, n, v)
		}
	}
}

func TestCheckThatWaitedFindsAProblemGoesBackToTheReview(t *testing.T) {
	fp := planFP()
	fp.plan = accountPlan()
	again := accountPlan()
	again.Accounts[0].Connect = false
	again.Errors = []string{"role x: gamma is not found in the catalogue"}
	res := &app.PlanResult{Agent: "vm-monitor", Created: []string{fp.plan.Steps[0]}, Review: again,
		Notice: "The account is connected, but the new role did not pass the check against the cloud, so nothing else was created: role x: gamma is not found in the catalogue"}
	m := finishWith(t, fp, res)
	if m.aiCard.phase != rvReview {
		t.Fatalf("phase %v", m.aiCard.phase)
	}
	v := strings.Join(strings.Fields(strings.ReplaceAll(stripANSI(strings.Join(m.aiCard.paneLines(m, 90, 60), "\n")), "│", " ")), " ")
	wantIn(t, v, "did not pass the check against the cloud", "nothing else was created")
}
