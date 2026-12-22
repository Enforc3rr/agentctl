package tui

import (
	"strings"
	"testing"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/model"
)

func TestReviewShowsScheduleCommandsAccessAndAlerts(t *testing.T) {
	fp := planFP()
	p := setupPlan()
	p.Agent.Schedule = &model.Schedule{Every: "5m", Session: model.SessionFresh}
	p.Agent.ScheduleText, p.Agent.ScheduleWords, p.Agent.SessionText, p.Agent.FirstRun = "every 5 min", "every 5 minutes, all day, every day", "fresh session each run, with the last result", "the first run is when it starts"
	p.Agent.AccessText = "may read files in its own folder and run only the commands below"
	p.Agent.Start = true
	p.Commands = []app.PlanCommandSet{{Module: "gcp", Label: "GCP", ID: "read-vms", Title: "Read VM status", Commands: []string{"gcloud compute instances list", "gcloud compute operations list"}}}
	p.Alerts = &app.PlanAlerts{Source: "your defaults from Settings", Rows: []app.PlanAlertRow{{Level: "ok", Text: "transcript only"}, {Level: "warning", Text: "chat"}, {Level: "alert", Text: "chat + webhook ops"}}}
	fp.plan = p
	m := toReview(t, fp, 130, 70)
	v := m.View()
	wantIn(t, v, "every 5 minutes, all day, every day", "fresh session each run", "the first run is when it starts", "run only the commands below",
		"Commands it may run", "Read VM status", "gcloud compute instances list", "Alerts", "your defaults from Settings", "chat + webhook ops")
}

func TestReviewShowsAWarningOnceWhenTheRoleShowsIt(t *testing.T) {
	fp := planFP()
	p := setupPlan()
	w := "roles/viewer: sensitive: viewer roles can read data as well as metadata"
	p.NewRoles = []app.PlanRole{{Name: "gcp-x", Module: "gcp", Summary: "GCP x", Warnings: []string{w}}}
	p.Grants = []string{"gcp-x"}
	p.Warnings = []string{"role gcp-x: " + w, "GCP: " + w}
	fp.plan = p
	m := toReview(t, fp, 130, 70)
	if n := strings.Count(m.View(), "viewer roles can read data"); n != 1 {
		t.Fatalf("shown %d times:\n%s", n, m.View())
	}
}
